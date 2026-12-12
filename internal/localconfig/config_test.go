package localconfig

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProviderSecretsPersistenceAndDiscovery(t *testing.T) {
	const secret = "fixture-upstream-key"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+secret {
			t.Errorf("unexpected discovery request")
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"model-a"},{"id":"model-b"}]}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	if err := WritePrivate(filepath.Join(dir, "connections.json"), Data{Providers: map[string]map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"id": "fixture", "api": "openai-completions", "base_url": srv.URL + "/v1", "api_key": secret, "models": []any{map[string]any{"id": "model-a", "reasoning": true, "compat": map[string]any{"thinkingFormat": "zai"}}}})
	if _, err = s.SaveProvider(payload); err != nil {
		t.Fatal(err)
	}
	public, _ := json.Marshal(s.Public())
	if strings.Contains(string(public), secret) || strings.Contains(string(public), "apiKey") {
		t.Fatal("public configuration exposed credentials")
	}
	if _, err = s.Discover(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	var edit map[string]any
	_ = json.Unmarshal(payload, &edit)
	delete(edit, "api_key")
	delete(edit, "models")
	body, _ := json.Marshal(edit)
	if _, err = s.SaveProvider(body); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	provider, _ := restored.Provider("fixture")
	if provider["apiKey"] != secret {
		t.Fatal("blank edit lost stored credential")
	}
	if _, err = restored.ModelConfig("fixture/model-a"); err != nil {
		t.Fatal(err)
	}
	if _, err = restored.ModelConfig("fixture/not-registered"); err == nil {
		t.Fatal("unregistered remote model accepted")
	}
	info, _ := os.Stat(filepath.Join(dir, "connections.json"))
	if info.Mode().Perm() != 0600 {
		t.Fatal("private config permissions")
	}
}

func TestConnectionValidation(t *testing.T) {
	dir := t.TempDir()
	_ = WritePrivate(filepath.Join(dir, "connections.json"), Data{Providers: map[string]map[string]any{}})
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"id":"x","api":"unknown","base_url":"https://example.com"}`,
		`{"id":"x","api":"openai-completions","base_url":"https://user:pass@example.com"}`,
		`{"id":"x","api":"openai-completions","base_url":"https://example.com","api_key":"!echo unsafe"}`,
		`{"id":"x","api":"openai-completions","base_url":"https://example.com","models":[{"id":"a"},{"id":"a"}]}`,
		`{"id":"x","api":"openai-completions","base_url":"https://example.com","models":[{"id":"a","api":"bad"}]}`,
	} {
		if _, err := s.SaveProvider(json.RawMessage(body)); err == nil {
			t.Errorf("accepted invalid config: %s", body)
		}
	}
	for _, host := range []string{"-oProxyCommand=bad", "user@host;echo bad", "host\nother"} {
		if err := s.SaveNode(Node{ID: "n", SSHHost: host, Binary: "/opt/relay"}); err == nil {
			t.Fatal("unsafe SSH host")
		}
	}
	if err := s.SaveDingTalk(DingTalk{Enabled: true}); err == nil {
		t.Fatal("enabled unconfigured DingTalk")
	}
	if err := s.SaveDingTalk(DingTalk{Enabled: true, ClientID: "app", ClientSecret: "secret", WebURL: "https://relay.example.com/"}); err != nil {
		t.Fatalf("SaveDingTalk minimal config failed: %v", err)
	}
	if err := s.SaveDingTalk(DingTalk{Enabled: true, ClientID: "app"}); err != nil {
		t.Fatalf("SaveDingTalk did not retain secret/web_url: %v", err)
	}
	if got := s.DingTalk(); got.WebURL != "https://relay.example.com" || got.ClientSecret != "secret" {
		t.Fatalf("unexpected retained DingTalk config: %+v", got)
	}
	if err := s.BindDWSProfile(s.DingTalk().Revision, "", "", "corp-1", "owner-1"); err != nil {
		t.Fatalf("BindDWSProfile without prefilled CorpID/OwnerIDs failed: %v", err)
	}
	if got := s.DingTalk(); got.CorpID != "corp-1" || got.DWSProfile != "corp-1:owner-1" {
		t.Fatalf("unexpected DWS binding state: %+v", got)
	}
}

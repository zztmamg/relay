package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/engine"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
	"relay/internal/wikifs"
)

func TestSuperagentSourceTransportIsPrivate(t *testing.T) {
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(&model.Data{})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	calls := 0
	s := New(e, Config{OwnerToken: "owner-token", SourceReply: func(_ context.Context, project string, message superagent.SourceReply) (string, error) {
		calls++
		if project != "alpha" || message.ID != "one" {
			t.Fatal(project, message)
		}
		return "sent", nil
	}})
	defer s.Close()
	body := `{"id":"one","text":"Actual Router result","kind":"reply","channel":{"source":"relay","thread":"original","address":{"entry":"im","inputId":"input","actorId":"person"}}}`
	w := httptest.NewRecorder()
	s.superagentPlatform(w, httptest.NewRequest("POST", "/v1/source-reply/alpha", strings.NewReader(body)))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"sent"`) || calls != 1 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	for _, path := range []string{"/v1/source-reply/alpha", "/api/superagent/source-reply/alpha"} {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer owner-token")
		w = httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if calls != 1 {
			t.Fatal("browser reached private Source transport", path)
		}
	}
}

func TestSuperagentPrivatePlatformModels(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-models-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	connections, err := localconfig.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	save := func(key string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"id": "wire", "base_url": "https://example.com/v1", "api": "openai-completions", "api_key": key, "models": []map[string]any{{"id": "model-one"}}})
		if _, err := connections.SaveProvider(body); err != nil {
			t.Fatal(err)
		}
	}
	save("private-test-key-one")
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(&model.Data{})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{Connections: connections, OwnerToken: "owner-token"})
	defer s.Close()
	socket := filepath.Join(dir, "product.sock")
	closePlatform, err := s.ServeSuperagentPlatform(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer closePlatform()
	info, err := os.Stat(socket)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("product socket is not private")
	}
	client := superagent.New(socket)
	public, err := client.Request(context.Background(), model.Actor{}, http.MethodGet, "/v1/models", nil)
	if err != nil || !strings.Contains(string(public), "model-one") || strings.Contains(string(public), "private-test-key") {
		t.Fatal("catalog leaked credentials or omitted configured models", err)
	}
	readKey := func() string {
		t.Helper()
		body, err := client.Request(context.Background(), model.Actor{}, http.MethodGet, "/v1/model-credential?provider=wire", nil)
		if err != nil {
			t.Fatal(err)
		}
		var value struct{ Value string }
		_ = json.Unmarshal(body, &value)
		return value.Value
	}
	if readKey() != "private-test-key-one" {
		t.Fatal("initial credential mismatch")
	}
	save("private-test-key-two")
	if readKey() != "private-test-key-two" {
		t.Fatal("credential rotation did not reach the next request")
	}
	r := httptest.NewRequest("GET", "/v1/model-credential?provider=wire", nil)
	r.Header.Set("Authorization", "Bearer owner-token")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if strings.Contains(w.Body.String(), "private-test-key") {
		t.Fatal("private product capability mounted on browser listener")
	}
}

// Agents that are not on the Wiki's node read it through the private service:
// only their own project's Wiki, read-only, and "not enabled" is said plainly.
func TestAgentWikiAccessStaysInProjectAndIsReadOnly(t *testing.T) {
	alpha, beta := t.TempDir(), t.TempDir()
	for root, text := range map[string]string{alpha: "Alpha 用 PostgreSQL 18", beta: "Beta 的秘密"} {
		if _, err := wikifs.Execute(context.Background(), wikifs.Call{Operation: "init", Root: root}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "db.md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(&model.Data{
		Projects:    []model.Project{{ID: "alpha"}, {ID: "beta"}, {ID: "off"}},
		WikiConfigs: []model.WikiConfig{{ProjectID: "alpha", Enabled: true, NodeID: "local", Root: alpha}, {ProjectID: "beta", Enabled: true, NodeID: "local", Root: beta}},
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{})
	read := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.superagentPlatform(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	if w := read("/v1/wiki/alpha/search?query=postgresql"); w.Code != 200 || !strings.Contains(w.Body.String(), "db.md") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := read("/v1/wiki/alpha/read?path=db.md"); w.Code != 200 || !strings.Contains(w.Body.String(), "PostgreSQL 18") || strings.Contains(w.Body.String(), "秘密") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := read("/v1/wiki/alpha/read?path=../" + filepath.Base(beta) + "/db.md"); w.Code == 200 {
		t.Fatal("read left the project's Wiki", w.Body.String())
	}
	if w := read("/v1/wiki/alpha/info"); w.Code != 200 || !strings.Contains(w.Body.String(), `"directory"`) || !strings.Contains(w.Body.String(), "index.md") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := read("/v1/wiki/off/search?query=x"); w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatal("disabled Wiki not said plainly", w.Body.String())
	}
	for _, op := range []string{"revert", "note", "init", "history"} {
		if w := read("/v1/wiki/alpha/" + op); w.Code == 200 {
			t.Fatal("agent service allowed", op)
		}
	}
}

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"relay/internal/engine"
	"relay/internal/execnode"
	"relay/internal/localconfig"
	"relay/internal/store"
	"strings"
	"testing"
	"time"
)

func TestConnectionsRequireOwnerAndNeverReturnKeys(t *testing.T) {
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(nil)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	dir := t.TempDir()
	_ = localconfig.WritePrivate(dir+"/connections.json", localconfig.Data{Providers: map[string]map[string]any{}})
	connections, err := localconfig.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := New(e, Config{OwnerToken: "owner-test", MemberToken: "member-test", Connections: connections})
	body := `{"id":"demo","base_url":"https://example.com/v1","api":"openai-completions","api_key":"do-not-expose","models":[{"id":"model"}]}`
	for _, tt := range []struct {
		token string
		want  int
	}{{"", 401}, {"member-test", 403}, {"owner-test", 200}} {
		req := httptest.NewRequest("POST", "/api/connections/provider", strings.NewReader(body))
		if tt.token != "" {
			req.Header.Set("Authorization", "Bearer "+tt.token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tt.want {
			t.Fatalf("status %d want %d: %s", w.Code, tt.want, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "do-not-expose") {
			t.Fatal("key leaked from save response")
		}
	}
	req := httptest.NewRequest("GET", "/api/connections", nil)
	req.Header.Set("Authorization", "Bearer member-test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "do-not-expose") {
		t.Fatal("public connection read exposed secrets or failed")
	}
	// Members see the provider and its models, not where it points.
	if strings.Contains(w.Body.String(), "example.com") || !strings.Contains(w.Body.String(), `"model"`) {
		t.Fatal("member connection view", w.Body.String())
	}
	get := func(path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := get("/api/connections", "owner-test"); !strings.Contains(w.Body.String(), "example.com") {
		t.Fatal("owner lost the provider address", w.Body.String())
	}
	if w := get("/api/connections/dingtalk/doctor", "member-test"); w.Code != 403 {
		t.Fatal("member ran the DingTalk diagnostics", w.Code)
	}
	// Health: anyone learns whether the service works; IM detail is the owner's.
	for _, token := range []string{"", "member-test"} {
		if w := get("/api/health", token); w.Code != 200 || strings.Contains(w.Body.String(), `"im"`) || !strings.Contains(w.Body.String(), `"ok":true`) {
			t.Fatal("health for", token, w.Body.String())
		}
	}
	w = get("/api/health", "owner-test")
	if !strings.Contains(w.Body.String(), `"im"`) {
		t.Fatal("owner lost IM health", w.Body.String())
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatal("missing response headers", w.Header())
	}
}

func TestNodeInspectionDoesNotWaitForAnotherNode(t *testing.T) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "inspected")
	script := `#!/bin/sh
read request
case "$*" in
  *slow-host*) printf 'slow\n' >> "$RELAY_TEST_NODE_TRACE"; exec /bin/sleep 30 ;;
  *fast-host*) printf 'fast\n' >> "$RELAY_TEST_NODE_TRACE"; printf '%s\n' '{"kind":"info","info":{"status":"online","wiki_protocol":1,"hostname":"fast","observed_at":"2026-11-09T00:00:00Z"}}' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("RELAY_TEST_NODE_TRACE", trace)
	configDir := filepath.Join(dir, "config")
	if err := localconfig.WritePrivate(filepath.Join(configDir, "connections.json"), localconfig.Data{Nodes: []localconfig.Node{
		{ID: "slow", Name: "Slow", SSHHost: "slow-host", Binary: "/relay-node"},
		{ID: "fast", Name: "Fast", SSHHost: "fast-host", Binary: "/relay-node"},
	}}); err != nil {
		t.Fatal(err)
	}
	connections, err := localconfig.Open(configDir)
	if err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(nil)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := New(e, Config{OwnerToken: "owner-test", Connections: connections})
	call := func(ctx context.Context, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer owner-test")
		response := httptest.NewRecorder()
		h.ServeHTTP(response, req)
		return response
	}
	decode := func(response *httptest.ResponseRecorder) []execnode.Info {
		t.Helper()
		if response.Code != http.StatusOK {
			t.Fatalf("status %d: %s", response.Code, response.Body.String())
		}
		var value struct {
			Nodes []execnode.Info `json:"nodes"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		return value.Nodes
	}
	if response := call(context.Background(), "/api/nodes?node=missing"); response.Code != http.StatusNotFound {
		t.Fatalf("unknown node: %d", response.Code)
	}
	if nodes := decode(call(context.Background(), "/api/nodes?node=local")); len(nodes) != 1 || nodes[0].ID != "local" {
		t.Fatalf("local node: %+v", nodes)
	}
	if _, err := os.Stat(trace); !os.IsNotExist(err) {
		t.Fatal("unknown and local lookups must not start SSH")
	}
	slowCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); call(slowCtx, "/api/nodes?node=slow") }()
	// Starting the fixture is setup, not the behaviour under test; the whole
	// package runs in parallel, so give the shell script time to launch.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if body, _ := os.ReadFile(trace); strings.Contains(string(body), "slow\n") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("slow SSH fixture did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	started := time.Now()
	nodes := decode(call(context.Background(), "/api/nodes?node=fast"))
	if len(nodes) != 1 || nodes[0].ID != "fast" || nodes[0].Status != "online" || time.Since(started) > 2*time.Second {
		t.Fatalf("fast node waited for slow node: %+v after %v", nodes, time.Since(started))
	}
	if !nodes[0].ComponentOutdated || nodes[0].ComponentVersion != 0 || nodes[0].AvailableComponentVersion != execnode.ComponentVersion {
		t.Fatalf("legacy node missing upgrade information: %+v", nodes[0])
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled SSH inspection did not return")
	}
	legacyCtx, legacyCancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer legacyCancel()
	nodes = decode(call(legacyCtx, "/api/nodes"))
	if len(nodes) != 3 || nodes[0].ID != "local" || nodes[1].ID != "slow" || nodes[2].ID != "fast" || nodes[2].Status != "online" {
		t.Fatalf("legacy all-node response changed: %+v", nodes)
	}
	if nodes[0].ComponentOutdated || nodes[1].ComponentOutdated || !nodes[2].ComponentOutdated {
		t.Fatal("only a responsive remote legacy node should prompt for an upgrade")
	}
}

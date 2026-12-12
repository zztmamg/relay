package httpapi

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/http/httptest"
	"relay/internal/engine"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
	"strings"
	"testing"
)

func TestProjectToolsAuthorizationBindingProbeAndSecretRedaction(t *testing.T) {
	upstream := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	mcp.AddTool(upstream, &mcp.Tool{Name: "lookup", Description: "lookup fixture-secret"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		t.Error("probe executed a tool")
		return nil, nil, nil
	})
	endpoint := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return upstream }, nil))
	defer endpoint.Close()
	dir := t.TempDir()
	if err := localconfig.WritePrivate(dir+"/connections.json", localconfig.Data{}); err != nil {
		t.Fatal(err)
	}
	connections, err := localconfig.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	data := store.Empty()
	data.Projects = []model.Project{{ID: "project", Path: t.TempDir()}}
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(&data)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	h := New(e, Config{OwnerToken: "owner-test", MemberToken: "member-test", CookieName: "relay-test", Connections: connections})
	raw, _ := json.Marshal(map[string]any{"id": "docs", "name": "Docs", "url": endpoint.URL, "enabled": true, "secret_headers": map[string]string{"Authorization": "Bearer fixture-secret"}})
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), "fixture-secret") {
			t.Fatal("response leaked stored credential")
		}
		return w
	}
	for _, tc := range []struct {
		token  string
		status int
	}{{"", 401}, {"member-test", 403}, {"owner-test", 200}} {
		if w := request("POST", "/api/projects/project/mcp", tc.token, string(raw)); w.Code != tc.status {
			t.Fatalf("save: %d %s", w.Code, w.Body.String())
		}
	}
	for _, body := range []string{`{"project_id":"other","id":"docs"}`, string(raw) + ` {}`} {
		if w := request("POST", "/api/projects/project/mcp", "owner-test", body); w.Code != 400 {
			t.Fatalf("invalid binding/body accepted: %d", w.Code)
		}
	}
	if w := request("GET", "/api/projects/missing/mcp", "owner-test", ""); w.Code != 404 {
		t.Fatal("unregistered project exposed")
	}
	if w := request("GET", "/api/projects/project/mcp", "member-test", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"has_secret":true`) {
		t.Fatal("public view missing safe state")
	}
	if w := request("POST", "/api/projects/project/mcp/docs/probe", "member-test", ""); w.Code != 403 {
		t.Fatal("member probe allowed")
	}
	w := request("POST", "/api/projects/project/mcp/docs/probe", "owner-test", "")
	var probe struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		Reports []struct{ Status string }
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &probe) != nil || len(probe.Tools) != 1 || probe.Tools[0].Name == "" || probe.Reports[0].Status != "ready" {
		t.Fatalf("probe shape: %s", w.Body.String())
	}
	r := httptest.NewRequest("DELETE", "/api/projects/project/mcp/docs", nil)
	r.AddCookie(&http.Cookie{Name: "relay-test", Value: "owner-test"})
	r.Header.Set("Origin", "https://different.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin cookie mutation allowed")
	}
	if w := request("DELETE", "/api/projects/project/mcp/docs", "owner-test", ""); w.Code != 200 {
		t.Fatal("delete failed")
	}
	if len(connections.MCPView("project")) != 0 {
		t.Fatal("deleted server remains")
	}
}

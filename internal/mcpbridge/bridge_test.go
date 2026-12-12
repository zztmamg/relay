package mcpbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"relay/internal/localconfig"
	"relay/internal/native"
)

func TestProjectBindingAuthenticationRevocationAndNoDuplicateCalls(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	var authorized atomic.Bool
	authorized.Store(true)
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "lookup", Description: "Lookup project information"}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Query string `json:"query"`
	}) (*mcp.CallToolResult, any, error) {
		calls.Add(1)
		if in.Query == "wait" {
			select {
			case <-ctx.Done():
			case <-release:
			}
			return nil, nil, context.Canceled
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "reply to " + in.Query + " fixture-secret"}}}, nil, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-secret" {
			http.Error(w, "denied", 401)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer endpoint.Close()
	config := localconfig.MCPServer{ProjectID: "project", ID: "docs", Name: "Docs", URL: endpoint.URL, Transport: "streamable_http", SecretHeaders: map[string]string{"Authorization": "Bearer fixture-secret"}, Enabled: true, Revision: 1, Roles: []string{"worker"}}
	authorize := func(project, id string, revision int64, role string) bool {
		return authorized.Load() && project == "project" && id == "docs" && revision == 1 && role == "worker"
	}
	session, err := Open(context.Background(), Scope{SessionID: "agent", ProjectIDs: []string{"project"}, Role: "worker", SecretsProtected: true, Timeout: time.Second}, []localconfig.MCPServer{config}, authorize)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if len(session.Definitions()) != 1 {
		t.Fatalf("tool discovery failed: %+v", session.Reports())
	}
	name := session.Definitions()[0].Name
	request := native.Request{ID: "agent", OnTool: func(context.Context, native.ToolCall) (json.RawMessage, error) {
		return json.RawMessage(`{"platform":true}`), nil
	}}
	if err := session.Attach(&request); err != nil {
		t.Fatal(err)
	}
	call := native.ToolCall{ID: "call", Name: name, Arguments: json.RawMessage(`{"query":"documentation"}`)}
	for range 2 {
		result, err := request.OnTool(context.Background(), call)
		if err != nil || strings.Contains(string(result), "fixture-secret") || !strings.Contains(string(result), "[redacted]") {
			t.Fatalf("unsafe/failed result: %s %v", result, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate identity repeated external call")
	}
	result, err := request.OnTool(context.Background(), native.ToolCall{Name: "relay_tasks"})
	if err != nil || !strings.Contains(string(result), "platform") {
		t.Fatal("MCP replaced Supervisor callback")
	}
	authorized.Store(false)
	if _, err := session.Call(context.Background(), native.ToolCall{ID: "revoked", Name: name, Arguments: call.Arguments}); err == nil {
		t.Fatal("revoked configuration remained usable")
	}
	if calls.Load() != 1 {
		t.Fatal("revoked call reached upstream")
	}
	other, err := Open(context.Background(), Scope{SessionID: "other", ProjectIDs: []string{"different"}, Role: "worker", SecretsProtected: true}, []localconfig.MCPServer{config}, authorize)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if len(other.Definitions()) != 0 {
		t.Fatal("unrelated project tools exposed")
	}
	authorized.Store(true)
	missingProtection, err := Open(context.Background(), Scope{SessionID: "unsafe", ProjectIDs: []string{"project"}, Role: "worker"}, []localconfig.MCPServer{config}, authorize)
	if err != nil {
		t.Fatal(err)
	}
	defer missingProtection.Close()
	if len(missingProtection.Definitions()) != 0 || missingProtection.Reports()[0].Status != "unsupported" {
		t.Fatal("file modes treated as isolation proof")
	}
	short, err := Open(context.Background(), Scope{SessionID: "short", ProjectIDs: []string{"project"}, Role: "worker", SecretsProtected: true, Timeout: 100 * time.Millisecond}, []localconfig.MCPServer{config}, authorize)
	if err != nil {
		t.Fatal(err)
	}
	defer short.Close()
	defer close(release)
	if len(short.Definitions()) != 1 {
		t.Fatalf("short session discovery failed: %+v", short.Reports())
	}
	if short.Definitions()[0].Name != name {
		t.Fatal("native tool identity changed between sessions")
	}
	wait := native.ToolCall{ID: "timeout", Name: name, Arguments: json.RawMessage(`{"query":"wait"}`)}
	for range 2 {
		if _, err := short.Call(context.Background(), wait); err == nil || !strings.Contains(err.Error(), "unknown") {
			t.Fatalf("timeout was not preserved as unknown: %v", err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("unknown call retried: %d", calls.Load())
	}
}

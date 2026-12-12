package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestSuperagentProjectMCPAuthorityAndReceipts(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-mcp-product-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	connections, err := localconfig.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "lookup"}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct {
		Query string `json:"query"`
	}) (*mcp.CallToolResult, any, error) {
		calls.Add(1)
		if in.Query == "wait" {
			close(entered)
			<-release
			return nil, nil, context.Canceled
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "MCP_DELIVERY_FACT protected-sentinel"}}}, nil, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/private" && r.Header.Get("Authorization") != "Bearer protected-sentinel" {
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer endpoint.Close()
	defer close(release)
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	config := localconfig.MCPServer{ID: "docs", ProjectID: "p", Name: "Docs", URL: endpoint.URL, Transport: "streamable_http", Enabled: true, Roles: []string{"worker"}}
	if err := connections.SaveMCP(owner, config); err != nil {
		t.Fatal(err)
	}
	secretConfig := config
	secretConfig.ID = "private"
	secretConfig.URL += "/private"
	secretConfig.SecretHeaders = map[string]string{"Authorization": "Bearer protected-sentinel"}
	if err := connections.SaveMCP(owner, secretConfig); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "d.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var approved atomic.Bool
	dsh := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects/p/tasks" {
			http.NotFound(w, r)
			return
		}
		approval := "null"
		if approved.Load() {
			approval = `{"actorId":"owner"}`
		}
		_, _ = w.Write([]byte(`{"tasks":[{"id":"ticket","execution":{"directory":"/fixture"},"plan":{"version":1,"approval":` + approval + `}}]}`))
	})}
	go dsh.Serve(listener)
	defer dsh.Close()
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "p"}, {ID: "other"}}})
	newEngine := func() *Engine {
		e, err := New(context.Background(), Config{Store: st, Connections: connections, Superagent: superagent.New(filepath.Join(dir, "d.sock")), SuperagentOwner: "owner", ProjectToolsProtected: true})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := newEngine()
	defer func() { e.Close() }()
	catalog, err := e.SuperagentToolCatalog(context.Background(), "p", "ticket")
	if err != nil || len(catalog.Tools) != 2 {
		t.Fatal(catalog, err)
	}
	public, _ := json.Marshal(catalog)
	if strings.Contains(string(public), "protected-sentinel") {
		t.Fatal("credential in catalog")
	}
	tool := catalog.Tools[0]
	for _, candidate := range catalog.Tools {
		if candidate.ServerID == "private" {
			tool = candidate
		}
	}
	if tool.ServerID != "private" {
		t.Fatal("trusted execution did not enable authenticated MCP")
	}
	input := ProjectToolInput{ID: "one", PlanVersion: 1, ServerID: tool.ServerID, Revision: tool.Revision, Name: tool.Name, Arguments: json.RawMessage(`{"query":"read"}`)}
	if _, err := e.CallSuperagentTool(context.Background(), "p", "ticket", input); err == nil || calls.Load() != 0 {
		t.Fatal("unapproved MCP executed", err)
	}
	approved.Store(true)
	for range 2 {
		result, err := e.CallSuperagentTool(context.Background(), "p", "ticket", input)
		if err != nil || !strings.Contains(string(result), "MCP_DELIVERY_FACT") || strings.Contains(string(result), "protected-sentinel") || !strings.Contains(string(result), "[redacted]") {
			t.Fatal(string(result), err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate external action")
	}
	if _, err := e.CallSuperagentTool(context.Background(), "other", "ticket", input); err == nil {
		t.Fatal("cross-project call")
	}
	changed := input
	changed.Arguments = json.RawMessage(`{"query":"different"}`)
	if _, err := e.CallSuperagentTool(context.Background(), "p", "ticket", changed); !errors.Is(err, ErrConflict) {
		t.Fatal("call input changed", err)
	}
	wait := input
	wait.ID = "unknown"
	wait.Arguments = json.RawMessage(`{"query":"wait"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := e.CallSuperagentTool(ctx, "p", "ticket", wait); done <- err }()
	<-entered
	newID := wait
	newID.ID = "different-id"
	if _, err := e.CallSuperagentTool(context.Background(), "p", "ticket", newID); !errors.Is(err, ErrConflict) || calls.Load() != 2 {
		t.Fatal("pending call was replayed under a new ID", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, ErrConflict) {
		t.Fatal("ambiguous result not retained", err)
	}
	e.Close()
	e = newEngine()
	if _, err := e.CallSuperagentTool(context.Background(), "p", "ticket", wait); !errors.Is(err, ErrConflict) || calls.Load() != 2 {
		t.Fatal("unknown call replayed after restart", err)
	}
	if _, err := e.CallSuperagentTool(context.Background(), "p", "ticket", newID); !errors.Is(err, ErrConflict) || calls.Load() != 2 {
		t.Fatal("unknown call was replayed under a new ID", err)
	}
	independent := input
	independent.ID = "independent-read"
	if _, err := e.CallSuperagentTool(context.Background(), "p", "ticket", independent); err != nil || calls.Load() != 3 {
		t.Fatal("unrelated read blocked by unknown operation", err)
	}
	if _, err := e.Execute(context.Background(), owner, model.Command{Type: "project.delete", Payload: map[string]any{"id": "p"}}); !errors.Is(err, ErrConflict) {
		t.Fatal("unknown MCP project deleted", err)
	}
	secretConfig.Enabled = false
	if err := connections.SaveMCP(owner, secretConfig); err != nil {
		t.Fatal(err)
	}
	if _, err := e.CallSuperagentTool(context.Background(), "p", "ticket", input); !errors.Is(err, ErrForbidden) || calls.Load() != 3 {
		t.Fatal("revoked MCP reused", err)
	}
}

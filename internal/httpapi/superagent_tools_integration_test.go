//go:build linux || darwin

package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"relay/internal/engine"
	"relay/internal/localconfig"
)

// Actual Web approval -> DSH Worker -> private platform socket -> MCP SDK.
// Only model decisions and the external resource are deterministic fixtures.
func TestSuperagentProjectMCPIntegration(t *testing.T) {
	f := newRuntimeFixture(t)
	ctx, dir, connections, owner, st := f.ctx, f.dir, f.connections, f.owner, f.store
	api, poll := f.api, f.poll
	var calls atomic.Int32
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "project-resource", Version: "1"}, nil)
	mcp.AddTool(mcpServer, &mcp.Tool{Name: "lookup", Description: "Read the project fact"}, func(_ context.Context, _ *mcp.CallToolRequest, input struct {
		Query string `json:"query"`
	}) (*mcp.CallToolResult, any, error) {
		calls.Add(1)
		if input.Query != "proof" {
			return nil, nil, fmt.Errorf("unexpected resource query")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "MCP_DELIVERY_FACT trusted-root-secret"}}}, nil, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer }, nil)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer trusted-root-secret" {
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(endpoint.Close)
	projectIDs := []string{}
	for _, name := range []string{"Alpha research", "Beta research"} {
		id := strings.ToLower(strings.Fields(name)[0])
		input := map[string]any{"id": id, "name": name, "nodeId": "local", "directory": filepath.Join(dir, "projects", id)}
		first := api("POST", "/api/projects", "fixture-owner", input, 200)
		retry := api("POST", "/api/projects", "fixture-owner", input, 200)
		if first.Body.String() != retry.Body.String() {
			t.Fatal("project initialization retry changed identity")
		}
		var created struct{ ID string }
		if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil || created.ID != id {
			t.Fatal("project registration receipt", first.Body.String(), err)
		}
		projectIDs = append(projectIDs, created.ID)
		api("PUT", "/api/projects/"+id+"/members", "fixture-owner", map[string]any{"expectedVersion": 1, "members": []string{"member"}}, 200)
		if err := connections.SaveMCP(owner, localconfig.MCPServer{ID: "docs", ProjectID: created.ID, Name: name, URL: endpoint.URL, Transport: "streamable_http", Enabled: true, Roles: []string{"worker"}, SecretHeaders: map[string]string{"Authorization": "Bearer trusted-root-secret"}}); err != nil {
			t.Fatal(err)
		}
		prefix := "/api/superagent/projects/" + created.ID
		api("PUT", prefix, "fixture-owner", map[string]any{"routerModel": map[string]string{"provider": "relay-test", "model": "router-test"}, "workerModel": map[string]string{"provider": "relay-test", "model": "worker-test"}}, 200)
		draft := engine.SuperagentDraftInput{ID: "same-draft", Title: "Resource finding", Goal: "MCP_TASK: Read the opened project resource and report its verified fact.", Acceptance: "MCP_DELIVERY_FACT", Delivery: "Verified resource response", Constraints: name}
		api("POST", prefix+"/drafts", "fixture-member", draft, 200)
		draft.ExpectedVersion, draft.Constraints = 1, name+"; only the opened tool"
		api("POST", prefix+"/drafts", "fixture-member", draft, 200)
		api("POST", prefix+"/drafts/same-draft/start", "fixture-member", map[string]int{"version": 1}, 409)
		response := api("GET", prefix+"/tasks", "fixture-member", nil, 200)
		var page struct{ Tasks []json.RawMessage }
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || page.Tasks == nil || len(page.Tasks) != 0 {
			t.Fatal("saving a draft created execution", response.Body.String())
		}
	}
	if trace, err := os.ReadFile(f.requestTrace); err != nil && !os.IsNotExist(err) || len(trace) != 0 {
		t.Fatal("project creation, binding or draft saving invoked a model", err)
	}
	tickets := map[string]string{}
	for i, projectID := range projectIDs {
		prefix := "/api/superagent/projects/" + projectID
		first := api("POST", prefix+"/drafts/same-draft/start", "fixture-member", map[string]int{"version": 2}, 202)
		retry := api("POST", prefix+"/drafts/same-draft/start", "fixture-member", map[string]int{"version": 2}, 202)
		if first.Body.String() != retry.Body.String() {
			t.Fatal("duplicate draft start changed receipt")
		}
		var tasks struct {
			Tasks []struct {
				ID, SessionID string
				Plan          *struct{ Version int }
				Ended         *struct{ Outcome string }
				Completion    json.RawMessage
			}
		}
		readTasks := func() {
			t.Helper()
			response := api("GET", prefix+"/tasks", "fixture-member", nil, 200)
			if err := json.Unmarshal(response.Body.Bytes(), &tasks); err != nil {
				t.Fatal(err)
			}
		}
		poll("unapproved plan", func() bool { readTasks(); return len(tasks.Tasks) == 1 && tasks.Tasks[0].Plan != nil })
		if calls.Load() != int32(i) {
			t.Fatal("MCP call executed before its plan approval")
		}
		task := tasks.Tasks[0]
		tickets[projectID] = task.ID
		otherPrefix := "/api/superagent/projects/" + projectIDs[1-i]
		api("POST", otherPrefix+"/tasks/"+task.ID+"/approval", "fixture-member", map[string]any{"version": task.Plan.Version, "decision": "approve"}, 409)
		api("POST", prefix+"/tasks/"+task.ID+"/approval", "fixture-member", map[string]any{"version": task.Plan.Version, "decision": "approve"}, 200)
		poll("verified completion", func() bool {
			readTasks()
			return tasks.Tasks[0].Ended != nil && tasks.Tasks[0].Ended.Outcome == "completed"
		})
		if calls.Load() != int32(i+1) || !strings.Contains(string(tasks.Tasks[0].Completion), "mcp-run") {
			t.Fatal("duplicate MCP action or missing completion evidence", calls.Load(), string(tasks.Tasks[0].Completion))
		}
		transcript := api("GET", prefix+"/sessions/"+task.SessionID, "fixture-member", nil, 200).Body.String()
		if strings.Contains(transcript, "trusted-root-secret") {
			t.Fatal("managed MCP credential leaked into the DSH transcript")
		}
		for _, fact := range []string{"mcp-denied", "mcp-run", "mcp-repeat", "MCP_DELIVERY_FACT"} {
			if !strings.Contains(transcript, fact) {
				t.Fatalf("workbench lacks %s", fact)
			}
		}
		api("GET", otherPrefix+"/sessions/"+task.SessionID, "fixture-member", nil, 404)
	}
	data, err := st.Load(ctx)
	if err != nil || len(data.ProjectToolCalls) != 2 || len(data.SuperagentDrafts) != 2 || len(data.SuperagentApprovals) != 2 {
		t.Fatal("product MCP receipt missing", data.ProjectToolCalls, err)
	}
	for _, receipt := range data.ProjectToolCalls {
		if receipt.TicketID != tickets[receipt.ProjectID] || receipt.ID != "mcp-receipt" || receipt.Status != "completed" {
			t.Fatal("receipt associated with wrong project/Ticket", receipt)
		}
	}
	for _, project := range data.Projects {
		if _, err := os.Stat(filepath.Join(project.Path, ".git")); !project.WorkspaceOnly || !os.IsNotExist(err) {
			t.Fatal("research project unexpectedly requires Git", err)
		}
	}
	if len(data.Tasks) != 0 || len(data.Agents) != 0 {
		t.Fatal("MCP integration created a second task authority")
	}
}

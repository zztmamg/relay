//go:build linux || darwin

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"relay/internal/engine"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

// Actual Web approval -> DSH Worker -> private platform socket -> MCP SDK.
// Only model decisions and the external resource are deterministic fixtures.
func TestSuperagentProjectMCPIntegration(t *testing.T) {
	if os.Getenv("RELAY_DSH_INTEGRATION") != "1" {
		t.Skip("requires installed and built DSH runtime")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp("/tmp", "relay-mcp-chain-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	writeJSON := func(path string, value any) {
		t.Helper()
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON(filepath.Join(dir, "connections.json"), map[string]any{"providers": map[string]any{}})
	connections, err := localconfig.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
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
	defer endpoint.Close()
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	settings := model.DefaultSettings()
	settings.LocalProjectRoot = filepath.Join(dir, "projects")
	st := store.NewMemory(&model.Data{Settings: settings})
	bridge := superagent.New(filepath.Join(dir, "runtime.sock"))
	e, err := engine.New(ctx, engine.Config{Store: st, Connections: connections, Superagent: bridge, SuperagentOwner: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{Connections: connections, Superagent: bridge, OwnerToken: "fixture-owner", MemberToken: "fixture-member"})
	closePlatform, err := s.ServeSuperagentPlatform(filepath.Join(dir, "platform.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer closePlatform()
	wd, _ := os.Getwd()
	runtimeDir := filepath.Clean(filepath.Join(wd, "../../runtime"))
	fixture := filepath.Join(runtimeDir, "lib", fmt.Sprintf("mcp-fixture-%d.js", os.Getpid()))
	defer os.Remove(fixture)
	build := exec.CommandContext(ctx, filepath.Join(runtimeDir, "node_modules/.bin/esbuild"), filepath.Join(runtimeDir, "test/fixture-provider.ts"), "--bundle", "--packages=external", "--platform=node", "--format=esm", "--outfile="+fixture)
	build.Dir = runtimeDir
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("fixture build: %s %v", output, err)
	}
	patch := filepath.Join(dir, "fixture.patch.yml")
	requestTrace := filepath.Join(dir, "requests.jsonl")
	writeJSON(patch, []any{map[string]any{"insert": []any{map[string]any{"id": "mcp-fixture", "name": fixture, "config": map[string]any{"requestTrace": requestTrace}}}}})
	config := filepath.Join(dir, "runtime.json")
	writeJSON(config, map[string]any{"stateDir": filepath.Join(dir, "state"), "dshHome": filepath.Join(dir, "dsh"), "cwd": dir,
		"nodes": []any{}, "socketPath": filepath.Join(dir, "runtime.sock"), "platformSocket": filepath.Join(dir, "platform.sock"),
		"provider": "relay-test", "model": "router-test", "patches": []string{patch}})
	log, err := os.Create(filepath.Join(dir, "runtime.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	command := exec.CommandContext(ctx, "node", filepath.Join(runtimeDir, "start.mjs"), config)
	command.Dir, command.Stdout, command.Stderr = runtimeDir, log, log
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	running := true
	defer func() {
		if running {
			_ = command.Process.Signal(syscall.SIGTERM)
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
				<-done
			}
		}
		if t.Failed() {
			body, _ := os.ReadFile(filepath.Join(dir, "runtime.log"))
			if len(body) > 10000 {
				body = body[len(body)-10000:]
			}
			t.Log(string(body))
		}
	}()
	poll := func(label string, read func() bool) {
		t.Helper()
		for ctx.Err() == nil {
			select {
			case err := <-done:
				running = false
				t.Fatalf("runtime exited waiting for %s: %v", label, err)
			default:
			}
			if read() {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("timed out: " + label)
	}
	poll("runtime ready", func() bool {
		raw, err := bridge.Request(ctx, owner, "GET", "/v1/health", nil)
		return err == nil && strings.Contains(string(raw), `"ready":true`)
	})
	api := func(method, path, token string, value any, status int) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(value)
		req := httptest.NewRequest(method, path, bytes.NewReader(body)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		s.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s: HTTP %d %s", method, path, response.Code, response.Body.String())
		}
		return response
	}
	projectIDs := []string{}
	for _, name := range []string{"Alpha research", "Beta research"} {
		input := model.Command{Type: "project.initialize", Payload: map[string]any{"request_id": strings.Fields(name)[0], "workspace_only": true, "name": name, "node_id": "local"}}
		first := api("POST", "/api/commands", "fixture-owner", input, 200)
		retry := api("POST", "/api/commands", "fixture-owner", input, 200)
		if first.Body.String() != retry.Body.String() {
			t.Fatal("project initialization retry changed identity")
		}
		var created struct{ ID string }
		if err := json.Unmarshal(first.Body.Bytes(), &created); err != nil || created.ID == "" {
			t.Fatal("project registration receipt", first.Body.String(), err)
		}
		projectIDs = append(projectIDs, created.ID)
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
		if strings.TrimSpace(response.Body.String()) != `{"tasks":[]}` {
			t.Fatal("saving a draft created execution", response.Body.String())
		}
	}
	if trace, err := os.ReadFile(requestTrace); err != nil && !os.IsNotExist(err) || len(trace) != 0 {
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

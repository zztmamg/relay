//go:build linux || darwin

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"relay/internal/engine"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

// Both integration tests use real platform and DSH sockets. Only the model
// adapter is scripted, and every runtime owns its own home and working tree.
type runtimeFixture struct {
	t                                     *testing.T
	ctx                                   context.Context
	dir, runtimeDir, config, requestTrace string
	owner                                 model.Actor
	store                                 *store.MemoryStore
	connections                           *localconfig.Store
	bridge                                *superagent.Client
	server                                *Server
	command                               *exec.Cmd
	done                                  chan error
}

func newRuntimeFixture(t *testing.T) *runtimeFixture {
	t.Helper()
	if os.Getenv("RELAY_DSH_INTEGRATION") != "1" {
		t.Skip("requires installed and built DSH runtime")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	dir, err := os.MkdirTemp("/tmp", "relay-dsh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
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
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	settings := model.DefaultSettings()
	settings.LocalProjectRoot = filepath.Join(dir, "projects")
	st := store.NewMemory(&model.Data{Settings: settings})
	bridge := superagent.New(filepath.Join(dir, "runtime.sock"))
	e, err := engine.New(ctx, engine.Config{Store: st, Connections: connections, Superagent: bridge, SuperagentOwner: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	s := New(e, Config{Connections: connections, Superagent: bridge, OwnerToken: "fixture-owner", MemberToken: "fixture-member"})
	closePlatform, err := s.ServeSuperagentPlatform(filepath.Join(dir, "platform.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	t.Cleanup(closePlatform)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Clean(filepath.Join(wd, "../../runtime"))
	file, err := os.CreateTemp(filepath.Join(runtimeDir, "lib"), "integration-*.js")
	if err != nil {
		t.Fatal(err)
	}
	fixture := file.Name()
	t.Cleanup(func() { os.Remove(fixture) })
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(ctx, filepath.Join(runtimeDir, "node_modules/.bin/esbuild"), filepath.Join(runtimeDir, "test/fixture-provider.ts"), "--bundle", "--packages=external", "--platform=node", "--format=esm", "--outfile="+fixture)
	build.Dir = runtimeDir
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("fixture build: %s %v", output, err)
	}
	patch := filepath.Join(dir, "fixture.patch.yml")
	requestTrace := filepath.Join(dir, "requests.jsonl")
	writeJSON(patch, []any{map[string]any{"insert": []any{map[string]any{"id": "relay-fixture", "name": fixture, "config": map[string]any{"requestTrace": requestTrace}}}}})
	config := filepath.Join(dir, "runtime.json")
	writeJSON(config, map[string]any{"stateDir": filepath.Join(dir, "state"), "dshHome": filepath.Join(dir, "dsh"), "cwd": dir,
		"nodes": []any{}, "socketPath": filepath.Join(dir, "runtime.sock"), "platformSocket": filepath.Join(dir, "platform.sock"),
		"provider": "relay-test", "model": "router-test", "patches": []string{patch}})
	f := &runtimeFixture{t: t, ctx: ctx, dir: dir, runtimeDir: runtimeDir, config: config, requestTrace: requestTrace,
		owner: owner, store: st, connections: connections, bridge: bridge, server: s}
	t.Cleanup(func() {
		f.stop()
		if t.Failed() {
			body, _ := os.ReadFile(filepath.Join(dir, "runtime.log"))
			if len(body) > 10000 {
				body = body[len(body)-10000:]
			}
			t.Log(string(body))
		}
	})
	f.start()
	return f
}

func (f *runtimeFixture) start() {
	t := f.t
	t.Helper()
	log, err := os.OpenFile(filepath.Join(f.dir, "runtime.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	command := exec.CommandContext(f.ctx, "node", filepath.Join(f.runtimeDir, "start.mjs"), f.config)
	command.Dir, command.Stdout, command.Stderr = f.runtimeDir, log, log
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + f.dir, "GIT_CONFIG_NOSYSTEM=1"}
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	f.done, f.command = done, command
	f.poll("runtime ready", func() bool {
		raw, err := f.bridge.Request(f.ctx, f.owner, "GET", "/v1/health", nil)
		return err == nil && strings.Contains(string(raw), `"ready":true`)
	})
}

func (f *runtimeFixture) stop() {
	if f.done == nil {
		return
	}
	_ = f.command.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-f.done:
		if err != nil {
			f.t.Errorf("runtime shutdown: %v", err)
		}
	case <-time.After(30 * time.Second):
		_ = f.command.Cancel()
		<-f.done
		f.t.Error("runtime shutdown timed out")
	}
	f.done = nil
}

func (f *runtimeFixture) poll(label string, read func() bool) {
	t := f.t
	t.Helper()
	for f.ctx.Err() == nil {
		select {
		case err := <-f.done:
			f.done = nil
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

func (f *runtimeFixture) api(method, path, token string, value any, status int) *httptest.ResponseRecorder {
	t := f.t
	t.Helper()
	var body []byte
	if value != nil {
		var err error
		body, err = json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(body)).WithContext(f.ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	f.server.ServeHTTP(response, req)
	if response.Code != status {
		t.Fatalf("%s %s: expected HTTP %d, got %d %s", method, path, status, response.Code, response.Body.String())
	}
	return response
}

// TestSuperagentProductIntegration exports real product API traffic for
// api/contract-test.mjs --runtime. Polling requests are excluded so the
// captured scenarios are independent of machine speed.
func TestSuperagentProductIntegration(t *testing.T) {
	f := newRuntimeFixture(t)
	const (
		owner   = "fixture-owner"
		member  = "fixture-member"
		project = "/api/projects/alpha"
		tasks   = project + "/tasks"
		task    = tasks + "/fix-sum"
	)
	var rows []map[string]any
	call := func(method, path, token string, input any, status int) json.RawMessage {
		t.Helper()
		response := f.api(method, path, token, input, status)
		body := json.RawMessage(response.Body.Bytes())
		rows = append(rows, map[string]any{"method": method, "path": strings.SplitN(path, "?", 2)[0], "request": input, "status": response.Code, "response": body})
		return body
	}
	source := filepath.Join(f.dir, "projects", "alpha")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	const original = "export const sum = (a, b) => a - b;\n"
	for name, content := range map[string]string{
		"sum.mjs":      original,
		"sum.test.mjs": "import test from 'node:test'; import assert from 'node:assert/strict'; import {sum} from './sum.mjs'; test('sum',()=>assert.equal(sum(2,3),5));\n",
	} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "sum.mjs", "sum.test.mjs"}, {"-c", "user.name=Relay fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "Initial sum fixture"}} {
		command := exec.CommandContext(f.ctx, "git", args...)
		command.Dir = source
		command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + f.dir, "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("fixture git: %v %s", err, out)
		}
	}

	call("POST", "/api/workspaces", owner, map[string]any{"id": "space", "name": "Private workspace", "expectedVersion": 0}, 200)
	call("POST", "/api/projects", owner, map[string]any{"id": "alpha", "workspaceId": "space", "name": "Alpha", "nodeId": "local", "directory": source}, 200)
	call("GET", project, member, nil, 404)
	call("PUT", project+"/members", owner, map[string]any{"expectedVersion": 1, "members": []string{"member"}}, 200)
	call("GET", project, member, nil, 200)
	call("GET", "/api/workspaces/space", member, nil, 404)
	// Runtime model binding is an adapter endpoint outside the product OpenAPI.
	f.api("PUT", "/api/superagent/projects/alpha", owner, map[string]any{"routerModel": map[string]string{"provider": "relay-test", "model": "router-test"}, "workerModel": map[string]string{"provider": "relay-test", "model": "worker-test"}}, 200)
	input := map[string]any{"id": "fix-sum", "title": "Fix the sum function", "goal": "CODE_TASK " + source, "acceptance": "The arithmetic test passes", "delivery": "Verified worktree", "constraints": "Keep the original code intact", "startMode": "discussion"}
	var draft struct{ ConversationID string }
	if err := json.Unmarshal(call("POST", tasks, member, input, 200), &draft); err != nil || draft.ConversationID == "" {
		t.Fatal("missing discussion", err)
	}
	messages := "/api/conversations/" + draft.ConversationID + "/messages"
	call("POST", messages, member, map[string]any{"id": "original", "text": "Retain the original source file.", "delivery": "discussion_only"}, 200)
	call("GET", messages, owner, nil, 200)
	call("POST", task+"/dispatch", member, map[string]int{"version": 2}, 409)
	if trace, err := os.ReadFile(f.requestTrace); err != nil && !os.IsNotExist(err) || len(trace) > 0 {
		t.Fatal("discussion or stale dispatch invoked a model", err)
	}
	var dispatched, retry model.SuperagentDraft
	if err := json.Unmarshal(call("POST", task+"/dispatch", member, map[string]int{"version": 1}, 200), &dispatched); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(call("POST", task+"/dispatch", member, map[string]int{"version": 1}, 200), &retry); err != nil {
		t.Fatal(err)
	}
	if dispatched.Start == nil || retry.Start == nil || dispatched.Start.ActorID != "member" || dispatched.Start.DiscussionThrough != 1 || dispatched.Start.InputID == "" || dispatched.Start.InputID != retry.Start.InputID {
		t.Fatal("lost handoff identity, requester or source boundary", dispatched.Start, retry.Start)
	}
	type ticket struct {
		ID, SessionID string
		Plan          *struct {
			Version  int
			Approval *struct{ ActorID string }
		}
		Mandate    struct{ Actor struct{ ID string } }
		Execution  struct{ Directory string }
		Completion json.RawMessage
		Ended      *struct{ Outcome string }
	}
	readTicket := func() ticket {
		t.Helper()
		var result struct {
			Runtime       ticket
			RuntimeStatus string
		}
		if err := json.Unmarshal(f.api("GET", task, member, nil, 200).Body.Bytes(), &result); err != nil || result.RuntimeStatus != "available" {
			t.Fatal("task projection unavailable", result, err)
		}
		if result.Runtime.Ended != nil && result.Runtime.Ended.Outcome != "completed" {
			t.Fatal("task ended unexpectedly", result.Runtime)
		}
		return result.Runtime
	}
	f.poll("initial plan", func() bool { return readTicket().Plan != nil })
	initial := readTicket()
	if initial.ID == "" || initial.SessionID == "" || initial.Plan.Version != 1 || initial.Plan.Approval != nil || initial.Mandate.Actor.ID != "member" || initial.Ended != nil || initial.Execution.Directory == "" {
		t.Fatal("unexpected planning state", initial)
	}
	call("GET", task, member, nil, 200)
	call("POST", task+"/approval", member, map[string]any{"version": 2, "decision": "approve"}, 409)
	if _, err := os.Stat(filepath.Join(initial.Execution.Directory, "worktree")); !os.IsNotExist(err) {
		t.Fatal("unapproved worktree exists", err)
	}
	call("POST", task+"/approval", member, map[string]any{"version": 1, "decision": "approve"}, 200)
	f.poll("verified Git worktree", func() bool { return readTicket().Ended != nil })
	completed := readTicket()
	if completed.ID != initial.ID || completed.SessionID != initial.SessionID || !bytes.Contains(completed.Completion, []byte("call-code-execute")) {
		t.Fatal("completion lacks execution evidence", completed)
	}
	if body, err := os.ReadFile(filepath.Join(source, "sum.mjs")); err != nil || string(body) != original {
		t.Fatal("source changed", err)
	}
	call("GET", task, member, nil, 200)
	call("GET", project+"/sessions", owner, nil, 200)
	f.stop()
	f.start()
	recovered := readTicket()
	if recovered.ID != completed.ID || recovered.SessionID != completed.SessionID || recovered.Ended == nil || recovered.Plan == nil || recovered.Plan.Approval == nil || recovered.Plan.Approval.ActorID != "member" || !bytes.Equal(recovered.Completion, completed.Completion) {
		t.Fatal("DSH restart lost task or evidence", recovered)
	}
	var list struct{ Tasks []engine.ProductTask }
	if err := json.Unmarshal(call("GET", tasks, owner, nil, 200), &list); err != nil || len(list.Tasks) != 1 || list.Tasks[0].Entry.TicketID != completed.ID || list.Tasks[0].ConversationID != draft.ConversationID {
		t.Fatal("restart duplicated or detached the original task", err)
	}
	events := call("GET", "/api/sessions/"+completed.SessionID+"/events", member, nil, 200)
	if !bytes.Contains(events, []byte("call-code-execute")) {
		t.Fatal("completed worker transcript missing")
	}
	files := call("GET", task+"/files?path=worktree/sum.mjs", member, nil, 200)
	if !bytes.Contains(files, []byte("a + b")) {
		t.Fatal("verified worktree file unavailable", string(files))
	}
	// The owner can explicitly share one quote through their personal assistant.
	// The whole private request and the forged quote must stay out of the project.
	var assistant struct{ ID string }
	if err := json.Unmarshal(call("GET", "/api/workspaces/space/assistant", owner, nil, 200), &assistant); err != nil || assistant.ID == "" {
		t.Fatal("missing personal assistant", err)
	}
	personal := "/api/conversations/" + assistant.ID
	if view := call("GET", personal+"/session/files?path=.", owner, nil, 200); !strings.Contains(string(view), `"kind":"unstarted"`) {
		t.Fatal("new assistant reported files before its first input", string(view))
	}
	request := map[string]string{"id": "owner-private", "text": "PRIVATE_OWNER_ONLY WSS_DISPATCH"}
	var accepted model.DiscussionMessage
	if err := json.Unmarshal(call("POST", personal+"/messages", owner, request, 202), &accepted); err != nil || accepted.DeliveryState != "accepted" {
		t.Fatal("personal assistant did not accept request", accepted, err)
	}
	call("POST", personal+"/messages", owner, request, 200)
	call("GET", personal+"/session", member, nil, 404)
	f.poll("personal assistant handoff", func() bool {
		var events struct {
			Events []struct {
				Type string
				Data struct {
					CallID  string
					IsError bool
				}
			}
		}
		if err := json.Unmarshal(f.api("GET", personal+"/session", owner, nil, 200).Body.Bytes(), &events); err != nil {
			t.Fatal(err)
		}
		var refused, shared bool
		for _, event := range events.Events {
			if event.Type != "tool/result" {
				continue
			}
			switch event.Data.CallID {
			case "call-wss-fake-quote":
				refused = event.Data.IsError
			case "call-wss-dispatch":
				shared = !event.Data.IsError
			case "call-wss-read":
				if !refused || !shared {
					t.Fatal("personal assistant did not enforce source quotes", refused, shared)
				}
				return true
			}
		}
		return false
	})
	call("GET", personal+"/session", owner, nil, 200)
	if view := call("GET", personal+"/session/files?path=.", owner, nil, 200); !strings.Contains(string(view), `"kind":"directory"`) {
		t.Fatal("unable to browse the workspace after sending an input", string(view))
	}
	f.poll("project handoff plan", func() bool {
		var page struct{ Tasks []struct{ Runtime ticket } }
		if err := json.Unmarshal(f.api("GET", tasks, member, nil, 200).Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Tasks {
			if item.Runtime.ID == completed.ID || item.Runtime.Plan == nil {
				continue
			}
			if len(page.Tasks) != 2 || item.Runtime.Ended != nil || item.Runtime.Plan.Approval != nil || item.Runtime.Mandate.Actor.ID != "owner" {
				t.Fatal("duplicate or pre-approved handoff")
			}
			return true
		}
		return false
	})
	public := call("GET", tasks, member, nil, 200)
	router := call("GET", "/api/sessions/relay-router-alpha/events", member, nil, 200)
	if !bytes.Contains(router, []byte("WSS_DISPATCH")) {
		t.Fatal("selected quote did not reach the project Router")
	}
	if bytes.Contains(router, []byte("PRIVATE_OWNER_ONLY")) || bytes.Contains(router, []byte("The user never said this")) {
		t.Fatal("private input or forged quote leaked to router")
	}
	if bytes.Contains(public, []byte("PRIVATE_OWNER_ONLY")) || bytes.Contains(public, []byte("The user never said this")) {
		t.Fatal("private input or forged quote leaked to project")
	}
	if capture := os.Getenv("RELAY_API_RUNTIME_CONTRACT_CAPTURE"); capture != "" {
		data, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(capture, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// Reading the file panel must not create a private Session or wake a model.
func TestPersonalFilesBeforeFirstMessage(t *testing.T) {
	f := newRuntimeFixture(t)
	const owner = "fixture-owner"
	f.api("POST", "/api/workspaces", owner, map[string]any{"id": "fresh", "name": "Fresh", "expectedVersion": 0}, 200)
	var assistant model.Conversation
	response := f.api("GET", "/api/workspaces/fresh/assistant", owner, nil, 200)
	if err := json.Unmarshal(response.Body.Bytes(), &assistant); err != nil || assistant.ID == "" {
		t.Fatal("missing assistant", err)
	}
	base := "/api/conversations/" + assistant.ID + "/session"
	f.api("GET", base, owner, nil, 200)
	for range 2 {
		files := f.api("GET", base+"/files?path=.&offset=0", owner, nil, 200)
		var view struct{ Kind, Path, Directory, Message string }
		if err := json.Unmarshal(files.Body.Bytes(), &view); err != nil || view.Kind != "unstarted" || view.Path != "." || view.Directory != "" || view.Message == "" {
			t.Fatalf("empty panel: %s", files.Body)
		}
	}
	f.api("GET", base+"/files?path=.", "fixture-member", nil, 404)
	f.api("GET", base+"/files?path=absent&download=true", owner, nil, 409)
	f.api("POST", base+"/model", owner, map[string]string{"provider": "relay-test", "model": "router-test"}, 200)
	files := f.api("GET", base+"/files?path=.", owner, nil, 200)
	var view struct{ Kind, Directory string }
	expected := filepath.Join(f.dir, "state", "workspaces", "fresh")
	if err := json.Unmarshal(files.Body.Bytes(), &view); err != nil || view.Kind != "directory" || view.Directory != expected {
		t.Fatalf("wrong workspace %s", files.Body)
	}
	if err := os.WriteFile(filepath.Join(expected, "result.txt"), []byte("workspace proof"), 0600); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.start()
	result := f.api("GET", base+"/files?path=result.txt", owner, nil, 200)
	if !strings.Contains(result.Body.String(), "workspace proof") {
		t.Fatal("missing file after restart")
	}
	if trace, err := os.ReadFile(f.requestTrace); err != nil && !os.IsNotExist(err) || len(trace) > 0 {
		t.Fatal("file access triggered a model", err)
	}
}

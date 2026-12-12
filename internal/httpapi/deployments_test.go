package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"relay/internal/deployment"
	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

type deploymentCallerFixture struct {
	mu        sync.Mutex
	requests  []model.DeploymentRequest
	manifests map[string]model.DeploymentManifest
	receipts  map[string]model.DeploymentReceipt
	block     bool
	lose      bool
	started   chan struct{}
}

func (*deploymentCallerFixture) Resources() []model.DeploymentResource {
	return []model.DeploymentResource{{ID: "web", ProjectID: "alpha", NodeID: "remote-node", Revision: 1, Enabled: true, Kind: "systemd", Environment: "production", Name: "Web"}}
}
func (f *deploymentCallerFixture) Call(ctx context.Context, request model.DeploymentRequest) (model.DeploymentReply, error) {
	f.mu.Lock()
	f.requests = append(f.requests, request)
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	envelope, _ := deployment.Sign(key, request)
	if _, err := deployment.Verify(key.Public().(ed25519.PublicKey), envelope, time.Now().UTC()); err != nil {
		f.mu.Unlock()
		return model.DeploymentReply{}, err
	}
	if request.Operation == "stage" {
		manifest := model.DeploymentManifest{ID: request.DeploymentID, ResourceID: "web", ResourceRevision: 1, ProjectID: "alpha", NodeID: "remote-node", TicketID: request.TicketID, PlanVersion: request.PlanVersion, SourceDirectory: request.SourceDirectory, SourceRevision: request.SourceRevision, PipelineVersion: request.PipelineVersion, MigrationDirectory: request.MigrationDirectory, CreatedAt: time.Now().UTC(), Files: []model.DeploymentFile{{Path: "index.html", Size: 10}}}
		f.manifests[manifest.ID] = manifest
		f.mu.Unlock()
		return model.DeploymentReply{Manifest: &manifest}, nil
	}
	if request.Operation == "revoke" {
		f.mu.Unlock()
		return model.DeploymentReply{Receipt: &model.DeploymentReceipt{ID: request.DeploymentID, ResourceID: "web", State: "revocation_recorded"}}, nil
	}
	manifest := f.manifests[request.DeploymentID]
	if request.Operation == "read" {
		f.mu.Unlock()
		if request.Path != "index.html" || request.Offset != 0 {
			return model.DeploymentReply{}, errors.New("invalid candidate file")
		}
		return model.DeploymentReply{Manifest: &manifest, File: &model.DeploymentFileContent{Path: "index.html", Size: 10, Data: []byte("0123456789")}}, nil
	}
	if request.Operation == "reconcile" {
		receipt, ok := f.receipts[request.DeploymentID]
		if !ok {
			receipt = model.DeploymentReceipt{ID: request.DeploymentID, ResourceID: "web", State: "prepared"}
		}
		f.mu.Unlock()
		return model.DeploymentReply{Manifest: &manifest, Receipt: &receipt}, nil
	}
	block, lose := f.block, f.lose
	if block {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	receipt := model.DeploymentReceipt{ID: request.DeploymentID, ResourceID: "web", ApprovalID: request.ApprovalID, State: "succeeded", Phase: request.Operation, CurrentRelease: request.DeploymentID, Service: model.DeploymentServiceStatus{Active: true, Health: "healthy", ObservedAt: time.Now().UTC()}, UpdatedAt: time.Now().UTC()}
	f.receipts[request.DeploymentID] = receipt
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return model.DeploymentReply{}, ctx.Err()
	}
	if lose {
		return model.DeploymentReply{}, errors.New("node reply lost")
	}
	return model.DeploymentReply{Manifest: &manifest, Receipt: &receipt}, nil
}

func TestDeploymentProductApprovalStopAndRecovery(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-release-api-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "r.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var stopped atomic.Bool
	var codeMode atomic.Bool
	var codeResponse atomic.Value
	codeResponse.Store(map[string]any{})
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/v1/projects/alpha/tasks/ticket-one/code" {
			writeJSON(w, 200, codeResponse.Load())
			return
		}
		if r.Method != "GET" || r.URL.Path != "/v1/projects/alpha/tasks" {
			writeError(w, 404, "unexpected fixture route")
			return
		}
		var ended any
		if stopped.Load() {
			ended = map[string]any{"by": "human"}
		}
		var codeBase any
		if codeMode.Load() {
			codeBase = map[string]any{}
		}
		writeJSON(w, 200, map[string]any{"tasks": []any{map[string]any{"id": "ticket-one", "nodeId": "remote-node", "ended": ended, "execution": map[string]any{"directory": "/srv/project/tasks/ticket-one"}, "plan": map[string]any{"version": 2, "approval": map[string]any{"actorId": "member"}, "codeBase": codeBase, "deliveryTargets": []any{map[string]any{"resourceId": "web", "kind": "deployment"}}}}}})
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	caller := &deploymentCallerFixture{manifests: map[string]model.DeploymentManifest{}, receipts: map[string]model.DeploymentReceipt{}, started: make(chan struct{}, 1)}
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "alpha"}, {ID: "beta"}}})
	bridge := superagent.New(socket)
	var e *engine.Engine
	var server *Server
	open := func() {
		e, err = engine.New(context.Background(), engine.Config{Store: st, Superagent: bridge, SuperagentOwner: "owner", Deployments: caller})
		if err != nil {
			t.Fatal(err)
		}
		server = New(e, Config{OwnerToken: "owner", MemberToken: "member", Superagent: bridge})
	}
	open()
	defer func() { server.Close(); e.Close() }()
	call := func(project, suffix, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/superagent/projects/"+project+"/deployments"+suffix, bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Relay-Actor", "forged-owner")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		return w
	}
	check := func(w *httptest.ResponseRecorder, code int) {
		t.Helper()
		if w.Code != code {
			t.Fatalf("status %d wanted %d: %s", w.Code, code, w.Body.String())
		}
	}
	wait := func(id, status string) model.Deployment {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for {
			_, values, err := e.DeploymentList(model.Actor{ID: "member", Role: model.RoleMember}, "alpha", "")
			if err != nil {
				t.Fatal(err)
			}
			for _, value := range values {
				if value.ID == id && value.Status == status {
					return value
				}
			}
			if time.Now().After(deadline) {
				t.Fatal("missing deployment status", id, status, values)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	stage := func(id string) {
		t.Helper()
		body, _ := json.Marshal(engine.DeploymentStageInput{ID: id, ResourceID: "web", TicketID: "ticket-one", PlanVersion: 2, PipelineVersion: "pipeline-one"})
		check(call("alpha", "", "member", string(body)), 202)
		wait(id, "awaiting_approval")
	}
	check(call("alpha", "", "member", `{"id":"invalid","resource_id":"web","ticket_id":"ticket-one","plan_version":1,"pipeline_version":"p"}`), 409)
	check(call("alpha", "", "member", `{"id":"invalid","resource_id":"web","ticket_id":"ticket-one","plan_version":2,"pipeline_version":"p","source_directory":"/root"}`), 400)
	stage("release-one")
	check(call("alpha", "/release-one/actions", "member", `{"operation":"switch"}`), 403)
	check(call("alpha", "/release-one/decision", "member", `{"decision":"approve"}`), 403)
	check(call("beta", "/release-one/decision", "owner", `{"decision":"approve"}`), 404)
	check(call("alpha", "/release-one/decision", "owner", `{"decision":"approve","actor_id":"member"}`), 400)
	check(call("alpha", "/release-one/decision", "owner", `{"decision":"approve"}`), 202)
	value := wait("release-one", "approved")
	if value.Approval.ActorID != "owner" || value.Manifest.SourceDirectory != "/srv/project/tasks/ticket-one" {
		t.Fatal(value)
	}
	check(call("alpha", "/release-one/decision", "owner", `{"decision":"reject"}`), 409)
	caller.mu.Lock()
	caller.lose = true
	caller.mu.Unlock()
	check(call("alpha", "/release-one/actions", "member", `{"operation":"switch"}`), 202)
	wait("release-one", "unknown")
	check(call("alpha", "/release-one/actions", "member", `{"operation":"switch"}`), 409)
	server.Close()
	e.Close()
	open()
	wait("release-one", "unknown")
	caller.mu.Lock()
	before := len(caller.requests)
	caller.lose = false
	caller.mu.Unlock()
	check(call("alpha", "/release-one/actions", "member", `{"operation":"reconcile"}`), 202)
	wait("release-one", "succeeded")
	caller.mu.Lock()
	if len(caller.requests) != before+1 || caller.requests[len(caller.requests)-1].Operation != "reconcile" {
		t.Error("recovery replayed publishing")
	}
	caller.mu.Unlock()
	// Reconciliation and file reads cannot replace a candidate with a reply
	// bound to another task/resource or edited after the concrete approval.
	for name, mutate := range map[string]func(*model.DeploymentManifest){
		"resource": func(m *model.DeploymentManifest) { m.ResourceID = "other" },
		"ticket":   func(m *model.DeploymentManifest) { m.TicketID = "other" },
		"source":   func(m *model.DeploymentManifest) { m.SourceRevision = "other" },
		"pipeline": func(m *model.DeploymentManifest) { m.PipelineVersion = "other" },
		"files":    func(m *model.DeploymentManifest) { m.Files = []model.DeploymentFile{{Path: "changed"}} },
		"sql": func(m *model.DeploymentManifest) {
			m.Migrations = []model.DeploymentMigration{{Path: "1.up.sql", SQL: "DROP TABLE important"}}
		},
	} {
		t.Run("mismatched-"+name, func(t *testing.T) {
			caller.mu.Lock()
			original := caller.manifests["release-one"]
			changed := original
			mutate(&changed)
			caller.manifests["release-one"] = changed
			caller.mu.Unlock()
			observed, err := e.InspectDeployment(context.Background(), model.Actor{ID: "member"}, "alpha", "release-one")
			if err == nil || observed.Status != "unknown" {
				t.Fatal("mismatched read accepted", observed, err)
			}
			if _, err := e.DeploymentFile(context.Background(), model.Actor{ID: "member"}, "alpha", "release-one", "index.html", 0); err == nil {
				t.Fatal("mismatched file read accepted")
			}
			caller.mu.Lock()
			caller.manifests["release-one"] = original
			caller.mu.Unlock()
		})
	}
	if _, err := e.InspectDeployment(context.Background(), model.Actor{ID: "member"}, "alpha", "release-one"); err != nil {
		t.Fatal(err)
	}
	stage("release-stopped")
	check(call("alpha", "/release-stopped/decision", "owner", `{"decision":"approve"}`), 202)
	caller.mu.Lock()
	caller.block = true
	caller.mu.Unlock()
	check(call("alpha", "/release-stopped/actions", "member", `{"operation":"migrate"}`), 202)
	select {
	case <-caller.started:
	case <-time.After(time.Second):
		t.Fatal("node operation did not start")
	}
	stopped.Store(true)
	value = wait("release-stopped", "unknown")
	if value.Approval.RevokedAt == nil {
		t.Fatal("task stop left approval valid")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, values, _ := e.DeploymentList(model.Actor{ID: "member"}, "alpha", "")
		found := false
		for _, d := range values {
			if d.ID == "release-stopped" {
				for _, op := range d.Operations {
					if op.Operation == "revoke" && op.State == "succeeded" {
						found = true
					}
				}
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("node revocation result was not persisted")
		}
		time.Sleep(10 * time.Millisecond)
	}
	check(call("alpha", "/release-stopped/actions", "member", `{"operation":"switch"}`), 409)
	data, _ := st.Load(context.Background())
	if len(data.Tasks)+len(data.Agents)+len(data.TaskIntakes) != 0 || len(data.Deployments) != 2 {
		t.Fatal("deployment created another task authority")
	}
	// A private tool cannot use a guessed candidate from another Worker or
	// manufacture an approval through the host product capability endpoint.
	for _, entry := range []struct {
		ticket, body string
		code         int
	}{{"ticket-other", `{"id":"release-one","operation":"reconcile"}`, 404}, {"ticket-one", `{"id":"release-one","operation":"approve"}`, 400}} {
		r := httptest.NewRequest("POST", "/v1/deployments/alpha/"+entry.ticket, bytes.NewBufferString(entry.body))
		w := httptest.NewRecorder()
		server.superagentPlatform(w, r)
		check(w, entry.code)
	}
	server.Close()
	e.Close()
	data, _ = st.Load(context.Background())
	data.Deployments[0].Approval.ExpiresAt = time.Now().UTC().Add(-time.Hour)
	if err := st.Save(context.Background(), data, nil); err != nil {
		t.Fatal(err)
	}
	open()
	file, err := e.DeploymentFile(context.Background(), model.Actor{ID: "member"}, "alpha", "release-one", "index.html", 0)
	if err != nil || string(file.Data) != "0123456789" {
		t.Fatal("expired approval prevented historical candidate read", file, err)
	}
	stopped.Store(false)
	codeMode.Store(true)
	code := map[string]any{"candidateCommit": "actual-commit", "directory": "/srv/project/tasks/ticket-one/worktree", "planVersion": 2, "nodeId": "remote-node", "projectId": "alpha", "taskId": "ticket-one"}
	codeResponse.Store(code)
	body := `{"id":"code-release","resource_id":"web","ticket_id":"ticket-one","plan_version":2,"pipeline_version":"pipeline-one","worktree_path":"worktree"}`
	check(call("alpha", "", "member", `{"id":"code-release","resource_id":"web","ticket_id":"ticket-one","plan_version":2,"pipeline_version":"pipeline-one","worktree_path":"../other"}`), 400)
	for name, invalid := range map[string]any{"candidateCommit": "", "directory": "/srv/project/other", "planVersion": 3, "nodeId": "wrong-node", "projectId": "beta", "taskId": "other-ticket"} {
		changed := map[string]any{}
		for key, value := range code {
			changed[key] = value
		}
		changed[name] = invalid
		codeResponse.Store(changed)
		check(call("alpha", "", "member", body), 409)
	}
	codeResponse.Store(code)
	check(call("alpha", "", "member", body), 202)
	codeCandidate := wait("code-release", "awaiting_approval")
	if codeCandidate.Manifest.SourceDirectory != code["directory"] || codeCandidate.Manifest.SourceRevision != code["candidateCommit"] {
		t.Fatal("candidate ignored actual worktree", codeCandidate.Manifest)
	}
}

package engine

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestProjectDeleteRequiresRuntimeClosure(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-delete-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "r.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var e *Engine
	var attempt atomic.Int32
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.URL.Path != "/v1/projects/p" || r.Header.Get("X-Relay-Role") != "owner" {
			t.Error("invalid closure request")
		}
		// A real runtime rechecks access by calling Go. Holding e.mu while
		// waiting for this response would deadlock both services.
		_, projects := e.SuperagentAccess([]model.Actor{{ID: "owner", Role: model.RoleOwner}})
		if len(projects) != 1 {
			t.Error("platform deleted before runtime closure")
		}
		switch attempt.Add(1) {
		case 1:
			http.Error(w, "lost closure receipt", http.StatusBadGateway)
		case 2:
			_, _ = w.Write([]byte(`{"id":"another-project","deleted":true}`))
		default:
			_, _ = w.Write([]byte(`{"id":"p","deleted":true}`))
		}
	})}
	go server.Serve(listener)
	defer server.Close()
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "p", Path: dir}},
		WikiConfigs: []model.WikiConfig{{ProjectID: "p"}},
		Deployments: []model.Deployment{{ID: "published", Manifest: model.DeploymentManifest{ProjectID: "p"}, Status: "succeeded"}}})
	e, err = New(context.Background(), Config{Store: st, Superagent: superagent.New(socket)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	call := func(role model.Role) error {
		_, err := e.Execute(context.Background(), model.Actor{ID: "owner", Role: role}, model.Command{Type: "project.delete", Payload: map[string]any{"id": "p"}})
		return err
	}
	if !errors.Is(call(model.RoleMember), ErrForbidden) || attempt.Load() != 0 {
		t.Fatal("member deleted project")
	}
	for i := 0; i < 2; i++ {
		if call(model.RoleOwner) == nil {
			t.Fatal("unconfirmed deletion accepted")
		}
		snapshot, _ := st.Load(context.Background())
		if len(snapshot.Projects) != 1 || len(snapshot.WikiConfigs) != 1 {
			t.Fatal("preflight mutated project data")
		}
	}
	if err := call(model.RoleOwner); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := st.Load(context.Background())
	if len(snapshot.Projects) != 0 || len(snapshot.WikiConfigs) != 0 || len(snapshot.Deployments) != 1 {
		t.Fatal("incorrect aggregate deletion")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("project directory removed", err)
	}
}

func TestProjectDeleteBlocksUnreconciledWork(t *testing.T) {
	for _, kind := range []string{"deployment", "dirty", "legacy", "runtime-offline"} {
		t.Run(kind, func(t *testing.T) {
			data := &model.Data{Projects: []model.Project{{ID: "p"}}}
			switch kind {
			case "deployment":
				data.Deployments = []model.Deployment{{ID: "d", Manifest: model.DeploymentManifest{ProjectID: "p"}, Status: "unknown"}}
			case "dirty":
				data.Deployments = []model.Deployment{{ID: "d", Manifest: model.DeploymentManifest{ProjectID: "p"}, Receipt: &model.DeploymentReceipt{MigrationDirty: true}}}
			case "legacy":
				data.Tasks = []model.Task{{ID: "t", ProjectID: "p", State: model.TaskUnknown, Phase: model.PhaseExecuting, RunID: "old-run"}}
			case "runtime-offline":
				data.Orchestration.NewTasks = model.EngineDSH
			}
			e, err := New(context.Background(), Config{Store: store.NewMemory(data)})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if kind == "legacy" {
				// Startup can settle a synthetic task with no process records.
				// Model a newly unconfirmed stop after that startup reconciliation.
				e.mu.Lock()
				e.data.Tasks[0].State = model.TaskUnknown
				e.mu.Unlock()
			}
			_, err = e.Execute(context.Background(), model.Actor{ID: "owner", Role: model.RoleOwner}, model.Command{Type: "project.delete", Payload: map[string]any{"id": "p"}})
			if err == nil {
				t.Fatal("unreconciled project deleted")
			}
			state, _ := e.State(model.Actor{Role: model.RoleOwner})
			if len(state.Projects) != 1 {
				t.Fatal("project disappeared")
			}
		})
	}
}

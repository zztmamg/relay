package engine

import (
	"context"
	"relay/internal/model"
	"relay/internal/native"
	"relay/internal/store"
	"testing"
)

type historyRunner struct {
	fakeRunner
	request native.HistoryRequest
}

func (r *historyRunner) History(_ context.Context, req native.HistoryRequest) (native.HistoryPage, error) {
	r.request = req
	return native.HistoryPage{Status: "ready", Messages: []native.HistoryMessage{{ID: "one", Role: "user", Text: "hello"}}}, nil
}
func TestHistoryUsesRegisteredAgentIdentity(t *testing.T) {
	data := store.Empty()
	data.Agents = []model.Agent{{ID: "agent", ThreadID: "native", Cwd: t.TempDir(), Role: "worker", Runtime: "pi", Status: "idle"}, {ID: "remote", NodeID: "ssh", ThreadID: "native", Status: "idle"}}
	runner := &historyRunner{fakeRunner: fakeRunner{active: map[string]bool{}}}
	e, err := New(context.Background(), Config{Store: store.NewMemory(&data), Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	actor := model.Actor{ID: "member", Role: model.RoleMember}
	if _, err = e.AgentHistory(context.Background(), model.Actor{}, "agent", "", 1); err != ErrForbidden {
		t.Fatal("unauthenticated history allowed")
	}
	if _, err = e.AgentHistory(context.Background(), actor, "missing", "", 1); err != ErrNotFound {
		t.Fatal("unregistered history allowed")
	}
	page, err := e.AgentHistory(context.Background(), actor, "agent", "20", 2)
	if err != nil || page.Status != "ready" || runner.request.ThreadID != "native" || runner.request.Cwd != data.Agents[0].Cwd || runner.request.Cursor != "20" {
		t.Fatal("registered identity not preserved")
	}
	page, err = e.AgentHistory(context.Background(), actor, "remote", "", 2)
	if err != nil || page.Status != "unavailable" {
		t.Fatal("remote history falsely advertised")
	}
}

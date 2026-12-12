package httpapi

import (
	"bytes"
	"context"
	"net/http/httptest"
	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
	"testing"
)

func TestRetiredTaskEndpointsCannotExecute(t *testing.T) {
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(&model.Data{Orchestration: model.Orchestration{NewTasks: model.EngineDSH, LegacyRetired: true}})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "owner-token"})
	defer s.Close()
	call := func(method, path, body string) int {
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer owner-token")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	for _, path := range []string{"/api/agents/old/history", "/api/tasks/old/changes", "/api/runtimes"} {
		if status := call("GET", path, ""); status != 410 {
			t.Fatalf("%s: %d", path, status)
		}
	}
	for _, command := range []string{"task.create", "task.resume", "task.continue", "task.transfer", "task.message", "agent.message", "session.create", "session.message", "supervisor.message", "approval.resolve", "worker.replace"} {
		if status := call("POST", "/api/commands", `{"type":"`+command+`","payload":{"id":"old","confirmed":true}}`); status != 409 {
			t.Fatalf("%s: %d", command, status)
		}
	}
	if status := call("GET", "/api/state", ""); status != 200 {
		t.Fatalf("platform state unavailable: %d", status)
	}
}

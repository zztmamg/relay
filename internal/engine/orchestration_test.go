package engine

import (
	"context"
	"errors"
	"os"
	"testing"

	"relay/internal/model"
	"relay/internal/store"
)

func TestOrchestrationPostgresRestart(t *testing.T) {
	dsn := os.Getenv("RELAY_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("requires a new dedicated PostgreSQL database")
	}
	ctx := context.Background()
	st, err := store.NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.Load(ctx)
	if err != nil {
		st.Close()
		t.Fatal(err)
	}
	if d.Revision != 0 || len(d.Projects)+len(d.Tasks)+len(d.Agents) != 0 {
		st.Close()
		t.Fatal("refusing to use an existing database for the installation test")
	}
	e, err := New(ctx, Config{Store: st, NewTaskEngine: model.EngineDSH})
	if err != nil {
		t.Fatal(err)
	}
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	s, _ := e.State(owner)
	if s.Orchestration.NewTasks != model.EngineDSH || s.Orchestration.ActivatedAt.IsZero() {
		t.Fatal("new installation ownership missing")
	}
	activatedAt := s.Orchestration.ActivatedAt
	e.Close()
	e, err = New(ctx, Config{DBDSN: dsn, NewTaskEngine: model.EngineLegacy})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s, _ = e.State(owner)
	if s.Orchestration.NewTasks != model.EngineDSH || !s.Orchestration.ActivatedAt.Equal(activatedAt) {
		t.Fatal("startup defaults overwrote durable ownership")
	}
	for _, command := range []string{"task.create", "session.create", "supervisor.message"} {
		if _, err := e.Execute(ctx, owner, model.Command{Type: command, Payload: map[string]any{}}); !errors.Is(err, ErrConflict) {
			t.Fatal("restarted database authorized fallback", command, err)
		}
	}
}

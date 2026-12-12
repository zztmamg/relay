package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestDSHProjectRegistrationChecksGitWithoutNativeRunner(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "git-project")
	if _, _, _, err := initializeRepository(ctx, path, "git-project"); err != nil {
		t.Fatal(err)
	}
	e, err := New(ctx, Config{Store: store.NewMemory(nil), Superagent: superagent.New(filepath.Join(t.TempDir(), "offline.sock"))})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	actor := model.Actor{ID: "owner", Role: model.RoleOwner}
	if _, err := e.Execute(ctx, actor, model.Command{Type: "project.create", Payload: map[string]any{"name": "代码项目", "path": path}}); err != nil {
		t.Fatal(err)
	}
	state, _ := e.State(actor)
	if len(state.Projects) != 1 || state.Projects[0].Branch == "" || len(state.Agents) != 0 {
		t.Fatal("repository registration lost actual baseline")
	}
	if _, err := e.Execute(ctx, actor, model.Command{Type: "project.create", Payload: map[string]any{"name": "不是仓库", "path": t.TempDir()}}); !errors.Is(err, ErrBadRequest) {
		t.Fatal("invalid repository accepted", err)
	}
}

package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
)

func TestRepositoryInitializationResumesAndPreservesOtherDirectories(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	path := filepath.Join(root, "project-1")
	for i := 0; i < 2; i++ {
		p, b, head, err := initializeRepository(context.Background(), path, "project-1")
		if err != nil || p != path || b != "main" || head == "" {
			t.Fatalf("initialization %d: %s %s %s %v", i, p, b, head, err)
		}
	}
	existing := filepath.Join(root, "existing")
	if err := os.Mkdir(existing, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existing, "keep.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := initializeRepository(context.Background(), existing, "existing"); !errors.Is(err, ErrConflict) {
		t.Fatalf("existing directory accepted: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(existing, "keep.txt"))
	if string(b) != "keep" {
		t.Fatal("existing content changed")
	}
	symlink := filepath.Join(root, "link")
	if err := os.Symlink(existing, symlink); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := initializeRepository(context.Background(), symlink, "link"); !errors.Is(err, ErrConflict) {
		t.Fatalf("symlink accepted: %v", err)
	}
}

func TestGroupBindingIdempotenceAndExclusivity(t *testing.T) {
	d := store.Empty()
	d.Projects = []model.Project{{ID: "a"}, {ID: "b"}}
	connections, err := localconfig.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(context.Background(), Config{Store: store.NewMemory(&d), Connections: connections})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	b := verifiedGroupBinding{GroupBinding: model.GroupBinding{ProjectID: "a", CorpID: "org", AccountID: "bot", ConversationID: "group"}}
	for i := 0; i < 2; i++ {
		if _, err := e.Execute(context.Background(), owner, model.Command{Type: "project.group.bind", Payload: b}); err != nil {
			t.Fatal(err)
		}
	}
	b.ProjectID = "b"
	if _, err := e.Execute(context.Background(), owner, model.Command{Type: "project.group.bind", Payload: b}); !errors.Is(err, ErrConflict) {
		t.Fatalf("group reused: %v", err)
	}
}

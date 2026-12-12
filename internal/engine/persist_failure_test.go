package engine

import (
	"context"
	"errors"
	"testing"

	"relay/internal/model"
	"relay/internal/store"
)

type failingStore struct {
	*store.MemoryStore
	fail bool
}

func (s *failingStore) Save(ctx context.Context, d model.Data, ev *model.Event) error {
	if s.fail {
		return errors.New("writer connection is closed")
	}
	return s.MemoryStore.Save(ctx, d, ev)
}

// A failed save leaves memory ahead of the database. The engine must signal
// that so the process exits and reloads, instead of serving unsaved state.
func TestFailedSaveSignalsRestart(t *testing.T) {
	st := &failingStore{MemoryStore: store.NewMemory(nil)}
	e, err := New(context.Background(), Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	if _, err := e.SaveWorkspace(context.Background(), owner, "first", "First", 0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.Failed():
		t.Fatal("engine reported failure before any save failed")
	default:
	}
	if e.PersistError() != nil {
		t.Fatal(e.PersistError())
	}
	st.fail = true
	if _, err := e.SaveWorkspace(context.Background(), owner, "second", "Second", 0); err == nil {
		t.Fatal("save failure was not returned")
	}
	select {
	case <-e.Failed():
	default:
		t.Fatal("failed save did not signal a restart")
	}
	if e.PersistError() == nil {
		t.Fatal("persist error was not recorded")
	}
	// A second failure must not close the channel twice.
	_, _ = e.SaveWorkspace(context.Background(), owner, "third", "Third", 0)
}

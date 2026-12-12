package engine

import (
	"context"
	"errors"
	"testing"

	"relay/internal/model"
	"relay/internal/store"
)

func TestOwnerRenamesAndArchivesTheirChat(t *testing.T) {
	ctx := context.Background()
	e, err := New(ctx, Config{Store: store.NewMemory(&model.Data{})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	owner, other := model.Actor{ID: "alice", Role: model.RoleMember}, model.Actor{ID: "bob", Role: model.RoleMember}
	c, err := e.CreateChat(ctx, owner, CreateChatInput{ID: "chat-1", Title: "草稿"})
	if err != nil {
		t.Fatal(err)
	}
	name := "部署问题"
	if _, err := e.UpdateChat(ctx, other, c.ID, c.Version, &name, nil); !errors.Is(err, ErrNotFound) {
		t.Fatal("someone else renamed the chat", err)
	}
	renamed, err := e.UpdateChat(ctx, owner, c.ID, c.Version, &name, nil)
	if err != nil || renamed.Title != name {
		t.Fatal(renamed, err)
	}
	if _, err := e.UpdateChat(ctx, owner, c.ID, c.Version, &name, nil); !errors.Is(err, ErrConflict) {
		t.Fatal("stale version accepted", err)
	}
	yes := true
	archived, err := e.UpdateChat(ctx, owner, c.ID, renamed.Version, nil, &yes)
	if err != nil || archived.ArchivedAt == nil {
		t.Fatal(archived, err)
	}
	if list := e.Conversations(owner, "", "", "chat"); len(list) != 0 {
		t.Fatal("archived chat still listed", list)
	}
	if list := e.Conversations(owner, "", "", "chat", true); len(list) != 1 || list[0].Title != name {
		t.Fatal("archived chat not in the archive", list)
	}
	no := false
	if back, err := e.UpdateChat(ctx, owner, c.ID, archived.Version, nil, &no); err != nil || back.ArchivedAt != nil {
		t.Fatal(back, err)
	}
	if list := e.Conversations(owner, "", "", "chat"); len(list) != 1 {
		t.Fatal("restored chat not listed", list)
	}
}

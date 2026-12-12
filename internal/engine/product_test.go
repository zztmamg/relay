package engine

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"relay/internal/model"
	"relay/internal/store"
)

func TestProductRetiredContextDoesNotBlockDiscussion(t *testing.T) {
	var data model.Data
	if err := json.Unmarshal([]byte(`{"conversations":[{"id":"chat","kind":"chat","ownerId":"owner","sessionId":"session","version":1,"context":{"directory":"/before"},"pendingContext":{"expectedVersion":1,"context":{"directory":"/after"}}}]}`), &data); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	e, err := New(ctx, Config{Store: store.NewMemory(&data)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	actor := model.Actor{ID: "owner", Role: model.RoleOwner}
	if _, err := e.SaveDiscussion(ctx, actor, "chat", model.DiscussionInput{ID: "one", Text: "continue", Delivery: "discussion_only"}, "", ""); err != nil {
		t.Fatal("obsolete intent blocked the conversation", err)
	}
	actual := model.ChatContext{NodeID: "local", Directory: "/actual"}
	for i := 0; i < 2; i++ {
		c, err := e.RecoverLegacyChatBinding(ctx, actor, "chat", 1, 2, actual)
		if err != nil || c.Version != 2 || c.SessionID != "session" || c.Context != actual {
			t.Fatal(c, err)
		}
	}
	if _, err := e.RecoverLegacyChatBinding(ctx, model.Actor{ID: "other", Role: model.RoleMember}, "chat", 2, 3, actual); !errors.Is(err, ErrNotFound) {
		t.Fatal("private binding changed by another actor", err)
	}
	if _, err := e.RecoverLegacyChatBinding(ctx, actor, "chat", 1, 3, actual); !errors.Is(err, ErrConflict) {
		t.Fatal("stale binding replaced recovered state", err)
	}
}

func TestProductDiscussionReplyAncestryAndVisibility(t *testing.T) {
	ctx := context.Background()
	actor := model.Actor{ID: "member", Role: model.RoleMember}
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "p", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1}},
		Conversations: []model.Conversation{{ID: "discussion", ProjectID: "p", Kind: "task"}},
		DiscussionMessages: []model.DiscussionMessage{
			{ConversationID: "discussion", Sequence: 1, DiscussionInput: model.DiscussionInput{ID: "root", Text: "ask"}, Effect: "worker"},
			{ConversationID: "discussion", Sequence: 2, DiscussionInput: model.DiscussionInput{ID: "human", Text: "side", ReplyTo: "root"}, Effect: "discussion_only"},
		},
	})
	e, err := New(ctx, Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	in := model.DiscussionInput{ID: "reply", Text: "follow up", ReplyTo: "human"}
	p, err := e.PreviewDiscussion(actor, "discussion", in, "ticket", "thread")
	if err != nil || p.Effect != "worker" {
		t.Fatal(p, err)
	}
	in.Mentions = []string{"owner"}
	p, err = e.PreviewDiscussion(actor, "discussion", in, "ticket", "thread")
	if err != nil || p.Effect != "discussion_only" {
		t.Fatal(p, err)
	}
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	if _, err = e.ProjectMembers(ctx, owner, "p", 1, nil, []string{"member", "owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Conversation(actor, "discussion"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err = e.Execute(ctx, actor, model.Command{Type: "knowledge.archive", Payload: map[string]any{"project_id": "p", "text": "private request", "source_kind": "explicit_archive"}}); !errors.Is(err, ErrNotFound) {
		t.Fatal("compatibility command bypass", err)
	}
	if _, err = e.RecordSuperagentApproval(ctx, actor, "p", "ticket", 1, "approve"); !errors.Is(err, ErrNotFound) {
		t.Fatal("approval bypass", err)
	}
}

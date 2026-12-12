package engine

import (
	"context"
	"strings"
	"testing"

	"relay/internal/model"
	"relay/internal/store"
)

// The personal assistant works on the person's chosen node. Members have no
// fallback to the control host; changing the node starts a new session, and
// assistants from before files and a shell were available start over.
func TestPersonalAssistantWorkNode(t *testing.T) {
	ctx := context.Background()
	old := model.Conversation{ID: "a1", Kind: "assistant", OwnerID: "alice", WorkspaceID: "s1", SessionID: "relay-wss-alice", Version: 1}
	e, err := New(ctx, Config{Store: store.NewMemory(&model.Data{
		Accounts:           []model.Account{{ID: "alice", Username: "alice", Name: "Alice", Role: model.RoleMember}},
		PersonalWorkspaces: []model.PersonalWorkspace{{ID: "s1", OwnerID: "alice", Name: "空间", Version: 1, AssistantID: "a1"}},
		Conversations:      []model.Conversation{old},
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	alice, owner := model.Actor{ID: "alice", Role: model.RoleMember}, model.Actor{ID: "owner", Role: model.RoleOwner}
	if node := e.DefaultNode(alice); node != "" {
		t.Fatal("a member fell back to", node)
	}
	if node := e.DefaultNode(owner); node != "local" {
		t.Fatal("owner default", node)
	}
	if _, err := e.PersonalWorkspaces(ctx, alice); err != nil {
		t.Fatal(err)
	}
	c, _ := e.Conversation(alice, "a1")
	if !strings.HasPrefix(c.SessionID, "relay-assistant-v2-") || c.Version != 2 {
		t.Fatal("old assistant session kept", c)
	}
	if err := e.SetWorkNode(ctx, alice, "alice-box"); err != nil {
		t.Fatal(err)
	}
	if node := e.DefaultNode(alice); node != "alice-box" {
		t.Fatal(node)
	}
	moved, _ := e.Conversation(alice, "a1")
	if moved.SessionID == c.SessionID || moved.Version != 3 {
		t.Fatal("changing the node did not start a new session", moved)
	}
	fork, err := e.RegisterChatFork(ctx, alice, "a1", "branch", "branch-session", "alice-box")
	if err != nil || fork.Kind != "chat" || fork.Context.NodeID != "alice-box" {
		t.Fatal("fork lost the assistant's original node", fork, err)
	}
}

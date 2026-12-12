package im

import (
	"context"
	"strings"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
)

// An unlinked sender gets a one-time link in a private chat only, and after
// redeeming it acts as their own account with that account's role.
func TestUnlinkedSenderLinksOwnAccount(t *testing.T) {
	ctx := context.Background()
	e, err := engine.New(ctx, engine.Config{Store: store.NewMemory(nil)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	owner := model.Actor{ID: "owner", Role: model.RoleOwner, Channel: "web"}
	code, _, err := e.CreateInvite(ctx, owner, "")
	if err != nil {
		t.Fatal(err)
	}
	alice, err := e.AcceptInvite(ctx, code, "alice", "Alice", "alice-password")
	if err != nil {
		t.Fatal(err)
	}
	r := &Router{AccountID: "app", WebURL: "https://relay.example.com", memory: &memoryStorage{},
		Resolve: func(corp, sender string) (model.Actor, bool) {
			return e.LinkedActor("dingtalk", corp, "app", "dingtalk:"+sender)
		},
		MintBinding: func(ctx context.Context, corp, sender string) (string, error) {
			return e.MintBinding(ctx, model.Actor{Channel: "dingtalk", OriginID: "dingtalk:" + sender, CorpID: corp, AccountID: "app"})
		}}
	say := func(id, kind string) string {
		t.Helper()
		out, err := r.HandleResponse(ctx, Message{ID: id, SenderID: "staff-1", CorpID: "org", AccountID: "app", ConversationID: "c-" + kind, ConversationType: kind, Text: "你好"})
		if err != nil {
			t.Fatal(err)
		}
		return out.Summary
	}
	if text := say("m1", "2"); strings.Contains(text, "bind=") || !strings.Contains(text, "私聊") {
		t.Fatal("a group must never receive the link:", text)
	}
	text := say("m2", "1")
	at := strings.Index(text, "?bind=")
	if at < 0 {
		t.Fatal(text)
	}
	token := strings.Fields(text[at+len("?bind="):])[0]
	if _, ok := r.actor("org", "staff-1"); ok {
		t.Fatal("sender is linked before redeeming")
	}
	if _, err := e.RedeemBinding(ctx, alice, "not-the-token"); err == nil {
		t.Fatal("a wrong token was accepted")
	}
	if _, err := e.RedeemBinding(ctx, alice, token); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RedeemBinding(ctx, owner, token); err == nil {
		t.Fatal("a spent token was accepted again")
	}
	actor, ok := r.actor("org", "staff-1")
	if !ok || actor.Role != model.RoleMember || e.CanonicalActor(actor).ID != alice.ID {
		t.Fatal("linked sender does not act as their own account", actor, ok)
	}
	// Disabling the account also ends its IM access.
	if err := e.SetAccountDisabled(ctx, owner, alice.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.actor("org", "staff-1"); ok {
		t.Fatal("a disabled account can still act through IM")
	}
}

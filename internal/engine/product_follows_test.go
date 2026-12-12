package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestProductAutomaticFollowsSaveWithTaskAndDiscussion(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "p", OwnerID: "owner", Members: []string{"member", "reader", "mentioned"}, AccessVersion: 1}}})
	e, err := New(ctx, Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.Close() }()
	actor := func(id string) model.Actor { return model.Actor{ID: id, Role: model.RoleMember} }
	input := SuperagentDraftInput{ID: "task", Title: "Shared work"}
	if _, err := e.SaveProductTask(ctx, actor("owner"), "p", input); err != nil {
		t.Fatal(err)
	}
	saved, err := st.Load(ctx)
	if err != nil || len(saved.Conversations) != 1 || len(saved.ConversationFollows) != 1 || !saved.ConversationFollows[0].Following || saved.ConversationFollows[0].ActorID != "owner" {
		t.Fatalf("task, conversation and creator follow were not saved together: conversations=%+v follows=%+v err=%v", saved.Conversations, saved.ConversationFollows, err)
	}
	conversation := saved.Conversations[0].ID
	post := func(who, id string, mentions ...string) {
		t.Helper()
		if _, err := e.SaveDiscussion(ctx, actor(who), conversation, model.DiscussionInput{ID: id, Text: id, Delivery: "discussion_only", Mentions: mentions}, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	check := func(who string, ids ...string) {
		t.Helper()
		actual := []string{}
		for _, message := range e.Inbox(actor(who)) {
			actual = append(actual, message.ID)
		}
		if !slices.Equal(actual, ids) {
			t.Fatalf("%s inbox=%v, want %v", who, actual, ids)
		}
	}
	zero := 0
	if _, err := e.FollowConversation(ctx, actor("reader"), conversation, nil, &zero); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e, err = New(ctx, Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	post("member", "comment", "mentioned", "member")
	check("owner", "comment")
	check("member") // A person's own comment is not a notification.
	check("mentioned", "comment")
	check("reader") // Reading a task alone does not subscribe to it.
	saved, _ = st.Load(ctx)
	if !slices.ContainsFunc(saved.ConversationFollows, func(f model.ConversationFollow) bool { return f.ActorID == "member" && f.Following }) {
		t.Fatal("commenter follow was not persisted with the comment", saved.ConversationFollows)
	}
	post("owner", "reply")
	check("member", "reply")
	check("mentioned", "comment") // A comment mention is a direct notice, not a follow.
	post("reader", "read-then-comment")
	post("owner", "after-reader")
	check("reader", "comment", "reply", "after-reader")

	follow := false
	if _, err := e.FollowConversation(ctx, actor("member"), conversation, &follow, nil); err != nil {
		t.Fatal(err)
	}
	post("member", "comment-after-unfollow")
	post("owner", "ordinary-update")
	check("member")
	post("owner", "direct-after-unfollow", "member")
	check("member", "direct-after-unfollow")
	read := 7
	if _, err := e.FollowConversation(ctx, actor("member"), conversation, nil, &read); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e, err = New(ctx, Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.SaveProductTask(ctx, actor("owner"), "p", input); err != nil {
		t.Fatal("save retry", err)
	}
	if _, err := e.ProductTasks(ctx, actor("owner"), "p"); err != nil {
		t.Fatal(err)
	}
	post("member", "retry-after-restart")
	post("owner", "after-restart")
	check("member")
	saved, _ = st.Load(ctx)
	if len(saved.Conversations) != 1 || len(saved.ConversationFollows) != 3 {
		t.Fatal("retry duplicated follows or subscribed a mention recipient", saved.ConversationFollows)
	}
	if _, err := e.ProjectMember(ctx, actor("owner"), "p", "reader", "remove", 1, []string{"owner", "member", "reader", "mentioned"}); err != nil {
		t.Fatal(err)
	}
	check("reader")
	if _, err := e.FollowConversation(ctx, actor("reader"), conversation, nil, &zero); !errors.Is(err, ErrNotFound) {
		t.Fatal("withdrawn member retained follow access", err)
	}
}

func TestProductInboxExcludesOnlyTheProvenHumanStopActor(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "relay-own-stop-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	data := &model.Data{Projects: []model.Project{{ID: "p", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1}}}
	facts := []any{}
	for _, scenario := range []struct{ id, by, actor, end string }{
		{"own", "human", "owner", "current"}, {"other", "human", "member", "current"},
		{"stale", "human", "owner", "old"}, {"worker", "executor", "owner", "current"}, {"legacy", "human", "", ""},
	} {
		data.SuperagentDrafts = append(data.SuperagentDrafts, model.SuperagentDraft{ID: scenario.id, ProjectID: "p", OwnerID: "owner", TicketID: scenario.id, Version: 1})
		data.Conversations = append(data.Conversations, model.Conversation{ID: scenario.id, ProjectID: "p", TaskID: scenario.id, Kind: "task"})
		data.ConversationFollows = append(data.ConversationFollows, model.ConversationFollow{ConversationID: scenario.id, ActorID: "member", Following: true})
		facts = append(facts, map[string]any{"id": scenario.id, "ended": map[string]any{"at": "current", "by": scenario.by, "outcome": "stopped"}, "executionStop": map[string]any{"actorId": scenario.actor, "endedAt": scenario.end}})
	}
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/projects/p/tasks" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tasks": facts})
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	e, err := New(ctx, Config{Store: store.NewMemory(data), Superagent: superagent.New(socket)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for who, excluded := range map[string]string{"owner": "own", "member": "other"} {
		view, err := e.ProductInbox(ctx, model.Actor{ID: who})
		if err != nil {
			t.Fatal(err)
		}
		notifications := view.(map[string]any)["notifications"].([]ProductNotification)
		if len(notifications) != 4 || slices.ContainsFunc(notifications, func(n ProductNotification) bool { return n.TaskID == excluded }) {
			t.Fatalf("%s notifications incorrectly excluded other people's/worker/historical results: %+v", who, notifications)
		}
	}
}

func TestProductAutomaticFollowsUseRealInitiatorForInboxAndDispatch(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "relay-follow-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/projects/p/tasks":
			_ = json.NewEncoder(w).Encode(map[string]any{"tasks": []any{
				map[string]any{"id": "router-ticket", "title": "Router work", "mandate": map[string]any{"actor": map[string]any{"id": "initiator"}}, "plan": map[string]any{"version": 1, "goal": "Approve work"}, "attention": map[string]any{"id": "q", "question": "Choose"}},
				map[string]any{"id": "imported-ticket", "title": "Existing work", "mandate": map[string]any{"actor": map[string]any{"id": "initiator"}}, "plan": map[string]any{"version": 1, "goal": "Earlier plan"}},
			}})
		case "POST /v1/projects/p/inputs":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "trigger"})
		default:
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	st := store.NewMemory(&model.Data{
		Projects:           []model.Project{{ID: "p", OwnerID: "owner", Members: []string{"initiator", "viewer", "commenter", "mentioned"}, AccessVersion: 1}},
		SuperagentDrafts:   []model.SuperagentDraft{{ID: "imported", ProjectID: "p", OwnerID: "owner", TicketID: "imported-ticket", Version: 1}},
		Conversations:      []model.Conversation{{ID: "imported-discussion", ProjectID: "p", Kind: "task", TaskID: "imported"}},
		DiscussionMessages: []model.DiscussionMessage{{ConversationID: "imported-discussion", ActorID: "owner", Sequence: 1, DiscussionInput: model.DiscussionInput{ID: "prior-comment", Text: "Existing discussion"}}},
	})
	e, err := New(ctx, Config{Store: st, Superagent: superagent.New(socket)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	actor := func(id string) model.Actor { return model.Actor{ID: id, Role: model.RoleMember} }
	firstInbox, err := e.ProductInbox(ctx, actor("initiator"))
	if err != nil {
		t.Fatal(err)
	}
	if first := firstInbox.(map[string]any); len(first["messages"].([]model.DiscussionMessage)) != 1 || !slices.ContainsFunc(first["notifications"].([]ProductNotification), func(n ProductNotification) bool { return n.MessageID == "prior-comment" }) {
		t.Fatal("first inbox read disagreed about the recovered real initiator", first)
	}
	tasks, err := e.ProductTasks(ctx, actor("viewer"), "p")
	if err != nil || len(tasks) != 2 || tasks[1].Entry.OwnerID != "initiator" {
		t.Fatal(tasks, err)
	}
	conversation := tasks[1].ConversationID
	if _, err := e.SaveDiscussion(ctx, actor("commenter"), conversation, model.DiscussionInput{ID: "comment", Text: "Discuss", Mentions: []string{"mentioned"}, Delivery: "discussion_only"}, "router-ticket", "thread"); err != nil {
		t.Fatal(err)
	}
	notices := func(who string) []ProductNotification {
		t.Helper()
		v, err := e.ProductInbox(ctx, actor(who))
		if err != nil {
			t.Fatal(err)
		}
		return v.(map[string]any)["notifications"].([]ProductNotification)
	}
	for who, want := range map[string]int{"initiator": 5, "commenter": 2, "viewer": 0, "owner": 1, "mentioned": 1} {
		if got := notices(who); len(got) != want {
			t.Fatalf("%s notifications=%+v, want %d", who, got, want)
		}
	}
	follow := false
	if _, err := e.FollowConversation(ctx, actor("commenter"), conversation, &follow, nil); err != nil {
		t.Fatal(err)
	}
	if got := notices("commenter"); len(got) != 0 {
		t.Fatal("runtime notices ignored explicit unsubscribe", got)
	}

	draft, err := e.SaveProductTask(ctx, actor("owner"), "p", SuperagentDraftInput{ID: "dispatch", Title: "Someone else dispatches"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.startSuperagentDraft(ctx, actor("initiator"), "p", draft.ID, draft.Version, true); err != nil {
		t.Fatal(err)
	}
	saved, _ := st.Load(ctx)
	var dispatchedConversation string
	for _, c := range saved.Conversations {
		if c.TaskID == draft.ID {
			dispatchedConversation = c.ID
		}
	}
	for _, who := range []string{"owner", "initiator"} {
		if !slices.ContainsFunc(saved.ConversationFollows, func(f model.ConversationFollow) bool {
			return f.ConversationID == dispatchedConversation && f.ActorID == who && f.Following
		}) {
			t.Fatal("creator and real dispatcher must both follow in the saved dispatch transaction", saved.ConversationFollows)
		}
	}
}

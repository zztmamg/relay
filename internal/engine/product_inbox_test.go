package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestProductInboxTracksOriginalFactsAndSeparatesProjectsAndReaders(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-inbox-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.RWMutex
	facts := map[string]map[string]any{}
	unavailable := map[string]bool{}
	var executionRequests atomic.Int32
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			executionRequests.Add(1)
			http.Error(w, "browsing must not execute", http.StatusBadRequest)
			return
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) != 4 || parts[0] != "v1" || parts[1] != "projects" || parts[3] != "tasks" {
			http.NotFound(w, r)
			return
		}
		mu.RLock()
		defer mu.RUnlock()
		if unavailable[parts[2]] {
			http.Error(w, "fixture unavailable", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tasks": []any{facts[parts[2]]}})
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	data := &model.Data{}
	for _, project := range []string{"p", "q"} {
		data.Projects = append(data.Projects, model.Project{ID: project, OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1})
		data.SuperagentDrafts = append(data.SuperagentDrafts, model.SuperagentDraft{ID: "same-entry", ProjectID: project, OwnerID: "member", TicketID: "ticket-" + project, Version: 1})
		data.Conversations = append(data.Conversations, model.Conversation{ID: "conversation-" + project, ProjectID: project, TaskID: "same-entry", Kind: "task"})
		facts[project] = map[string]any{"id": "ticket-" + project, "plan": map[string]any{"version": 1, "goal": "Plan " + project}, "attention": map[string]any{"id": "same-question", "question": "Question " + project}}
	}
	data.DiscussionMessages = []model.DiscussionMessage{{ConversationID: "conversation-q", ActorID: "owner", Sequence: 1, DiscussionInput: model.DiscussionInput{ID: "mention", Text: "Human discussion remains readable", Mentions: []string{"member"}}}}
	st := store.NewMemory(data)
	ctx := context.Background()
	e, err := New(ctx, Config{Store: st, Superagent: superagent.New(socket)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.Close() }()
	member, owner := model.Actor{ID: "member", Role: model.RoleMember}, model.Actor{ID: "owner", Role: model.RoleOwner}
	view := func(actor model.Actor) map[string]any {
		t.Helper()
		value, err := e.ProductInbox(ctx, actor)
		if err != nil {
			t.Fatal(err)
		}
		return value.(map[string]any)
	}
	notices := func(actor model.Actor) []ProductNotification {
		return view(actor)["notifications"].([]ProductNotification)
	}
	find := func(rows []ProductNotification, project, kind string) ProductNotification {
		t.Helper()
		for _, row := range rows {
			if row.ProjectID == project && row.Kind == kind {
				return row
			}
		}
		t.Fatalf("missing %s %s in %+v", project, kind, rows)
		return ProductNotification{}
	}
	initial := notices(member)
	p, q := find(initial, "p", "approval"), find(initial, "q", "approval")
	if p.ID == q.ID {
		t.Fatal("project-scoped task IDs collided in personal read state", p, q)
	}
	if _, err := e.ReadNotifications(ctx, member, []string{p.ID}); err != nil {
		t.Fatal(err)
	}
	if rows := notices(member); !find(rows, "p", "approval").Read || find(rows, "q", "approval").Read {
		t.Fatal("one project's read changed another", rows)
	}
	follow := true
	if _, err := e.FollowConversation(ctx, owner, "conversation-p", &follow, nil); err != nil {
		t.Fatal(err)
	}
	if find(notices(owner), "p", "approval").Read {
		t.Fatal("one person's read changed another")
	}
	mu.Lock()
	facts["p"]["planDecision"] = map[string]any{"version": 1, "decision": "reject"}
	facts["p"]["questions"] = []any{map[string]any{"id": "same-question", "answer": map[string]any{"text": "Already answered"}}}
	mu.Unlock()
	if rows := notices(member); slices.ContainsFunc(rows, func(n ProductNotification) bool {
		return n.ProjectID == "p" && (n.Kind == "approval" || n.Kind == "question")
	}) {
		t.Fatal("decided plan or answered question remained actionable", rows)
	}
	mu.Lock()
	facts["p"]["plan"] = map[string]any{"version": 2, "goal": "Revised plan"}
	facts["p"]["attention"] = map[string]any{"id": "new-question", "question": "New question"}
	facts["q"]["plan"] = map[string]any{"version": 1, "goal": "Approved plan", "approval": map[string]any{"actorId": "owner"}}
	mu.Unlock()
	revisedNotices := notices(member)
	if revised := find(revisedNotices, "p", "approval"); revised.ID == p.ID || revised.Read || revised.Version != 2 {
		t.Fatal("old decision/read hid the new plan", revised)
	}
	if question := find(revisedNotices, "p", "question"); question.QuestionID != "new-question" || question.Read {
		t.Fatal("old answer hid the new question", question)
	}
	if slices.ContainsFunc(revisedNotices, func(n ProductNotification) bool { return n.ProjectID == "q" && n.Kind == "approval" }) {
		t.Fatal("approved plan without separate decision remained actionable", revisedNotices)
	}
	mu.Lock()
	for _, project := range []string{"p", "q"} {
		facts[project]["ended"] = map[string]any{"at": "2026-11-06T00:00:00Z", "outcome": "delivered"}
		facts[project]["report"] = map[string]any{"id": "report", "summary": "Actual result " + project}
	}
	mu.Unlock()
	result := notices(member)
	if find(result, "p", "result").ID == find(result, "q", "result").ID || slices.ContainsFunc(result, func(n ProductNotification) bool { return n.Kind == "approval" || n.Kind == "question" }) {
		t.Fatal("terminal facts retained stale actions or collided", result)
	}
	resultID := find(result, "p", "result").ID
	if _, err := e.ReadNotifications(ctx, member, []string{resultID}); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e, err = New(ctx, Config{Store: st, Superagent: superagent.New(socket)})
	if err != nil {
		t.Fatal(err)
	}
	if !find(notices(member), "p", "result").Read {
		t.Fatal("restart lost personal read state")
	}
	if _, err := e.ProjectMember(ctx, owner, "p", "member", "remove", 1, []string{"owner", "member"}); err != nil {
		t.Fatal(err)
	}
	if rows := notices(member); slices.ContainsFunc(rows, func(n ProductNotification) bool { return n.ProjectID == "p" }) {
		t.Fatal("withdrawn project leaked through inbox", rows)
	}
	if _, err := e.ReadNotifications(ctx, member, []string{resultID}); !errors.Is(err, ErrNotFound) {
		t.Fatal("withdrawn notification could still be read", err)
	}
	mu.Lock()
	unavailable["q"] = true
	mu.Unlock()
	offline := view(member)
	if !slices.Contains(offline["unavailableProjects"].([]string), "q") || len(offline["messages"].([]model.DiscussionMessage)) != 1 {
		t.Fatal("runtime outage hid the human discussion", offline)
	}
	if executionRequests.Load() != 0 {
		t.Fatal("inbox operations sent runtime execution requests", executionRequests.Load())
	}
}

type notificationReadCountingStore struct {
	*store.MemoryStore
	reads    atomic.Int64
	lists    atomic.Int64
	lastKeys atomic.Int64
}

func (s *notificationReadCountingStore) Record(ctx context.Context, collection, key string) (*store.Record, error) {
	if collection == "notification_reads" {
		s.reads.Add(1)
	}
	return s.MemoryStore.Record(ctx, collection, key)
}

func (s *notificationReadCountingStore) Records(ctx context.Context, q store.Query) ([]store.Record, error) {
	if q.Collection == "notification_reads" {
		s.lists.Add(1)
		s.lastKeys.Store(int64(len(q.Keys)))
	}
	return s.MemoryStore.Records(ctx, q)
}

// The inbox used to read notification_reads once per notification. With many
// unread messages that made the request cost grow with the notification count.
func TestProductInboxReadsNotificationReceiptsInOneBatch(t *testing.T) {
	ctx := context.Background()
	created := time.Unix(1_700_000_000, 0).UTC()
	counting := &notificationReadCountingStore{MemoryStore: store.NewMemory(&model.Data{
		Projects: []model.Project{{ID: "p", Name: "P", OwnerID: "owner", Members: []string{"owner", "member"}, AccessVersion: 1}},
		Conversations: []model.Conversation{
			{ID: "c", Kind: "project_group", ProjectID: "p", Title: "Group", Version: 1},
		},
		ConversationFollows: []model.ConversationFollow{{ConversationID: "c", ActorID: "owner", Following: true}},
		DiscussionMessages: []model.DiscussionMessage{
			{ConversationID: "c", Sequence: 1, ActorID: "member", CreatedAt: created, DiscussionInput: model.DiscussionInput{ID: "m1", Text: "one", Delivery: "discussion_only"}},
			{ConversationID: "c", Sequence: 2, ActorID: "member", CreatedAt: created.Add(time.Minute), DiscussionInput: model.DiscussionInput{ID: "m2", Text: "two", Delivery: "discussion_only"}},
		},
	})}
	e, err := New(ctx, Config{Store: counting})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	view, err := e.ProductInbox(ctx, model.Actor{ID: "owner", Role: model.RoleOwner})
	if err != nil {
		t.Fatal(err)
	}
	notifications := view.(map[string]any)["notifications"].([]ProductNotification)
	if len(notifications) < 2 {
		t.Fatalf("expected at least two notifications, got %d", len(notifications))
	}
	if got := counting.reads.Load(); got != 0 {
		t.Fatalf("inbox read notification receipts one by one: %d Record calls", got)
	}
	if got := counting.lists.Load(); got != 1 {
		t.Fatalf("inbox should list notification receipts once, got %d", got)
	}
	if got, want := counting.lastKeys.Load(), int64(len(notifications)); got != want {
		t.Fatalf("inbox read %d receipt keys, want only the %d visible notifications", got, want)
	}
}

// An empty inbox must not read the actor's accumulated receipt history at all.
func TestProductInboxSkipsReceiptReadsWhenNothingIsVisible(t *testing.T) {
	ctx := context.Background()
	counting := &notificationReadCountingStore{MemoryStore: store.NewMemory(&model.Data{})}
	e, err := New(ctx, Config{Store: counting})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	view, err := e.ProductInbox(ctx, model.Actor{ID: "owner", Role: model.RoleOwner})
	if err != nil {
		t.Fatal(err)
	}
	notifications := view.(map[string]any)["notifications"].([]ProductNotification)
	if len(notifications) != 0 {
		t.Fatalf("expected an empty inbox, got %d notifications", len(notifications))
	}
	if got := counting.lists.Load(); got != 0 {
		t.Fatalf("empty inbox read notification receipts %d times", got)
	}
	if got := counting.reads.Load(); got != 0 {
		t.Fatalf("empty inbox read notification receipts one by one: %d", got)
	}
}

// Bounded key reads must ignore the actor's unrelated receipt history even when
// it is much larger than the current inbox.
func TestProductInboxReadsOnlyVisibleReceiptKeys(t *testing.T) {
	ctx := context.Background()
	created := time.Unix(1_700_000_000, 0).UTC()
	data := &model.Data{
		Projects: []model.Project{{ID: "p", Name: "P", OwnerID: "owner", Members: []string{"owner", "member"}, AccessVersion: 1}},
		Conversations: []model.Conversation{
			{ID: "c", Kind: "project_group", ProjectID: "p", Title: "Group", Version: 1},
		},
		ConversationFollows: []model.ConversationFollow{{ConversationID: "c", ActorID: "owner", Following: true}},
		DiscussionMessages: []model.DiscussionMessage{
			{ConversationID: "c", Sequence: 1, ActorID: "member", CreatedAt: created, DiscussionInput: model.DiscussionInput{ID: "m1", Text: "one", Delivery: "discussion_only"}},
			{ConversationID: "c", Sequence: 2, ActorID: "member", CreatedAt: created.Add(time.Minute), DiscussionInput: model.DiscussionInput{ID: "m2", Text: "two", Delivery: "discussion_only"}},
		},
		NotificationReads: []model.NotificationRead{{ID: "message/c/m1", ActorID: "owner"}},
	}
	for i := 0; i < 500; i++ {
		data.NotificationReads = append(data.NotificationReads, model.NotificationRead{ID: "old-" + fmt.Sprint(i), ActorID: "owner"})
	}
	counting := &notificationReadCountingStore{MemoryStore: store.NewMemory(data)}
	e, err := New(ctx, Config{Store: counting})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	view, err := e.ProductInbox(ctx, model.Actor{ID: "owner", Role: model.RoleOwner})
	if err != nil {
		t.Fatal(err)
	}
	notifications := view.(map[string]any)["notifications"].([]ProductNotification)
	if len(notifications) != 2 {
		t.Fatalf("expected two notifications, got %d", len(notifications))
	}
	if got, want := counting.lastKeys.Load(), int64(2); got != want {
		t.Fatalf("read %d receipt keys, want the two visible ones", got)
	}
	for _, n := range notifications {
		want := n.ID == "message/c/m1"
		if n.Read != want {
			t.Fatalf("notification %s read=%v, want %v", n.ID, n.Read, want)
		}
	}
}

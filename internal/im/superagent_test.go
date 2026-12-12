package im

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

type saCall struct {
	Actor, Role, Method, Path string
	Body                      map[string]any
}

func TestSuperagentSourceReplyUsesOriginalEntryAndCurrentBinding(t *testing.T) {
	f := newSAFixture(t)
	f.message(t, "source-input", "alice", "group", "Inspect the project")
	call := f.posts("/v1/projects/project-a/inputs")[0]
	message := superagent.SourceReply{ID: "reply-one", Kind: "reply", Text: "Inspection result"}
	message.Channel.Source, message.Channel.Thread = "relay", call.Body["threadId"].(string)
	message.Channel.Address = map[string]string{"entry": "im", "actorId": call.Actor, "inputId": call.Body["id"].(string)}
	attempts := 0
	f.router.DeliverNotification = func(_ context.Context, c conversation, n notification) error {
		attempts++
		if c.Key != `["org","dingtalk","app","group","project-group"]` || n.Response.Summary != message.Text || n.ID != receiptKey("project-a", message.ID) {
			t.Fatal("reply changed its original entry, payload or idempotency key", c.Key, n)
		}
		if attempts == 1 {
			return errors.New("transport unavailable")
		}
		return nil
	}
	if _, err := f.router.deliverSuperagentReply(context.Background(), "project-a", message); err == nil {
		t.Fatal("delivery failure was swallowed")
	}
	if status, err := f.router.deliverSuperagentReply(context.Background(), "project-a", message); err != nil || status != "sent" {
		t.Fatal(status, err)
	}
	f.unbound = true
	if status, err := f.router.deliverSuperagentReply(context.Background(), "project-a", message); err != nil || status != "gone" || attempts != 2 {
		t.Fatal("unbound group received a reply", status, err, attempts)
	}
	f.unbound = false
	message.Channel.Address["inputId"] = "unknown-input"
	if status, err := f.router.deliverSuperagentReply(context.Background(), "project-a", message); err != nil || status != "waiting" || attempts != 2 {
		t.Fatal("unrelated entry received a reply", status, err, attempts)
	}
}

func TestIMResultIsBriefButRequestedAnswerKeepsDetail(t *testing.T) {
	f := newSAFixture(t)
	f.message(t, "source-detail", "alice", "group", "Explain the implementation")
	call := f.posts("/v1/projects/project-a/inputs")[0]
	full := "已修复记录保存。\n\n" + strings.Repeat("具体实现和依据。", 100)
	message := superagent.SourceReply{ID: "details", Kind: "reply", Text: full, TicketID: "ticket-a", Purpose: "answer"}
	message.Channel.Source, message.Channel.Thread = "relay", call.Body["threadId"].(string)
	message.Channel.Address = map[string]string{"entry": "im", "actorId": call.Actor, "inputId": call.Body["id"].(string)}
	var delivered notification
	f.router.DeliverNotification = func(_ context.Context, _ conversation, n notification) error { delivered = n; return nil }
	if _, err := f.router.deliverSuperagentReply(context.Background(), "project-a", message); err != nil {
		t.Fatal(err)
	}
	if delivered.Response.Summary != full {
		t.Fatal("requested details were shortened")
	}
	message.ID = "result-summary"
	message.Purpose = "result"
	if _, err := f.router.deliverSuperagentReply(context.Background(), "project-a", message); err != nil {
		t.Fatal(err)
	}
	if len(delivered.Response.Summary) >= len(full) || !strings.Contains(delivered.Response.Summary, "已修复") || delivered.TicketID != "ticket-a" {
		t.Fatal(delivered)
	}
	if message.Text != full {
		t.Fatal("source reply changed")
	}
}

type saFixture struct {
	router                     *Router
	engine                     *engine.Engine
	calls                      []saCall
	version                    int
	approved, stopped, unbound bool
	privateEvents              []map[string]any
	privateReplies             []map[string]any
	privateFacts               []saProjectFact
	actorOverride              string
	observe                    func(saCall)
	triggers                   []string
	questions                  []any
}

func newSAFixture(t *testing.T) *saFixture {
	t.Helper()
	f := &saFixture{version: 1}
	dir, err := os.MkdirTemp("/tmp", "relay-im-sa-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := saCall{Actor: r.Header.Get("X-Relay-Actor"), Role: r.Header.Get("X-Relay-Role"), Method: r.Method, Path: r.URL.Path}
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&call.Body)
		}
		f.calls = append(f.calls, call)
		if f.observe != nil {
			f.observe(call)
		}
		var result any = map[string]any{"ok": true}
		if r.URL.Path == "/v1/projects/project-a/tasks" {
			plan := map[string]any{"version": f.version, "goal": "Fix input", "scope": "task directory", "steps": []string{"Read", "Fix", "Verify"}, "acceptance": []string{"Actual test passes"}, "completionTarget": "Verified change"}
			task := map[string]any{"id": "ticket-a", "title": "Input fix", "threadId": "source-a", "plan": plan, "questions": f.questions, "primaryTriggerIds": f.triggers}
			if f.questions == nil {
				task["questions"] = []any{}
			}
			if f.approved {
				plan["approval"] = map[string]any{"actorId": "person-alice"}
				task["planDecision"] = map[string]any{"decision": "approve"}
			}
			if f.stopped {
				task["ended"] = map[string]any{"by": "human", "outcome": "stopped"}
				task["executionStop"] = map[string]any{"state": "stopped"}
			}
			result = map[string]any{"tasks": []any{task}}
		} else if r.URL.Path == "/v1/wss" {
			events := []map[string]any{}
			if r.URL.Query().Has("after") {
				after, _ := strconv.Atoi(r.URL.Query().Get("after"))
				for _, event := range f.privateEvents {
					if event["seq"].(int) > after {
						events = append(events, event)
					}
				}
			}
			replies := []map[string]any{}
			next := 9
			if r.URL.Query().Has("after") {
				after, _ := strconv.Atoi(r.URL.Query().Get("after"))
				for _, reply := range f.privateReplies {
					seq := reply["seq"].(int)
					if seq > after {
						replies = append(replies, reply)
					}
					if seq > next {
						next = seq
					}
				}
			}
			result = map[string]any{"latestSequence": 7, "nextAfter": next, "imReplies": replies, "events": events, "projectFacts": f.privateFacts}
		} else if r.URL.Path == "/v1/media" {
			result = map[string]any{"id": call.Body["id"]}
		} else if strings.HasSuffix(r.URL.Path, "/approval") {
			f.approved = true
		} else if strings.HasSuffix(r.URL.Path, "/stop") {
			f.stopped = true
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	data := &model.Data{Projects: []model.Project{{ID: "project-a", Name: "Alpha", Path: dir}},
		GroupBindings: []model.GroupBinding{{ProjectID: "project-a", CorpID: "org", AccountID: "app", ConversationID: "group"}},
		IdentityLinks: []model.IdentityLink{{OriginID: "dingtalk:alice", PersonID: "person-alice", Channel: "dingtalk", CorpID: "org", AccountID: "app"}}}
	f.engine, err = engine.New(context.Background(), engine.Config{Store: store.NewMemory(data)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.engine.Close() })
	f.router = &Router{Actors: BindActors("owner", "alice,bob"), CorpID: "org", AccountID: "app",
		Superagent: superagent.New(socket), SuperagentApprovals: f.engine,
		Execute: func(context.Context, model.Actor, model.Command) (map[string]any, error) {
			t.Error("DSH input entered old engine command path")
			return nil, errors.New("unexpected legacy command")
		},
		Snapshot: func(actor model.Actor) (model.State, error) {
			state, err := f.engine.State(actor)
			if f.actorOverride != "" {
				state.Actor.ID = f.actorOverride
			}
			if f.unbound {
				state.GroupBindings = nil
			}
			return state, err
		}}
	for id, actor := range f.router.Actors {
		actor.Channel, actor.OriginID, actor.CorpID, actor.AccountID = "dingtalk", actor.ID, "org", "app"
		f.router.Actors[id] = actor
	}
	return f
}
func (f *saFixture) message(t *testing.T, id, sender, chat, text string) Response {
	t.Helper()
	kind := "1"
	if chat == "group" {
		kind = "2"
	}
	response, err := f.router.HandleResponse(context.Background(), Message{ID: id, SenderID: sender, CorpID: "org", AccountID: "app", ConversationID: chat, ConversationType: kind, Text: text})
	if err != nil {
		t.Fatal(err)
	}
	return response
}
func (f *saFixture) posts(path string) []saCall {
	var calls []saCall
	for _, call := range f.calls {
		if call.Method == http.MethodPost && call.Path == path {
			calls = append(calls, call)
		}
	}
	return calls
}

func TestSuperagentPrivateFactsCursorAndPendingIdentitySurviveRestore(t *testing.T) {
	f := newSAFixture(t)
	f.message(t, "private", "alice", "private", "Delegate a project request")
	f.privateFacts = []saProjectFact{{ProjectID: "project-a", TicketID: "ticket-a"}}
	f.privateReplies = []map[string]any{{"seq": 9, "requestId": "private", "purpose": "result", "text": "Private project result"}}
	if err := f.router.CaptureNotifications(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.router.mem().Outbox) != 2 {
		t.Fatalf("WSS fact or reply missing: %+v", f.router.mem().Outbox)
	}
	// Reconstruct the JSON records used by the durable conversation/outbox store.
	data, err := json.Marshal(f.router.mem())
	if err != nil {
		t.Fatal(err)
	}
	f.router.memory = &memoryStorage{}
	if err := json.Unmarshal(data, f.router.memory); err != nil {
		t.Fatal(err)
	}
	if err := f.router.CaptureNotifications(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.router.mem().Outbox) != 2 {
		t.Fatal("restored cursor replayed private replies")
	}
	f.actorOverride = "different-person"
	deliveries := 0
	f.router.DeliverNotification = func(context.Context, conversation, notification) error { deliveries++; return nil }
	if err := f.router.FlushNotifications(context.Background(), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if deliveries != 0 {
		t.Fatal("pending private result reached a different bound person")
	}
	f.message(t, "new-person", "alice", "private", "My own request")
	last := f.posts("/v1/wss/inputs")
	if last[len(last)-1].Actor != "different-person" {
		t.Fatal("new identity retained the old WSS")
	}
}

func TestSuperagentNotificationsPollWithoutPlatformRevision(t *testing.T) {
	f := newSAFixture(t)
	f.message(t, "group", "alice", "group", "Fix input")
	// The plan is announced where its request came from.
	f.triggers = []string{saTriggerKey("project-a", f.posts("/v1/projects/project-a/inputs")[0].Body["id"].(string))}
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	reads, deliveries := 0, 0
	f.observe = func(call saCall) {
		if call.Path == "/v1/projects/project-a/tasks" {
			reads++
			if reads == 2 {
				f.version = 2
			}
		}
	}
	f.router.DeliverNotification = func(_ context.Context, _ conversation, notice notification) error {
		deliveries++
		if notice.Response.Action != nil && notice.Response.Action.Version == 2 {
			cancel()
		}
		return nil
	}
	f.router.runNotifications(ctx, make(chan int64), nil, func(err error) { t.Error(err) })
	if deliveries != 2 || reads != 2 {
		t.Fatalf("DSH changes required a Go revision: reads=%d deliveries=%d", reads, deliveries)
	}
}

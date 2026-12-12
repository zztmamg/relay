package im

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"relay/internal/model"

	"github.com/google/uuid"
)

type conversationFixture struct {
	router   *Router
	state    model.State
	commands []model.Command
	actors   []model.Actor
	serial   int
}

func newConversationFixture() *conversationFixture {
	f := &conversationFixture{state: model.State{Projects: []model.Project{{ID: "project-a", Name: "Alpha"}, {ID: "project-b", Name: "Beta"}}}}
	f.router = &Router{Actors: BindActors("owner", "alice,bob"), CorpID: "org", AccountID: "app"}
	f.router.Snapshot = func(model.Actor) (model.State, error) { return f.state, nil }
	f.router.Execute = func(_ context.Context, a model.Actor, c model.Command) (map[string]any, error) {
		f.commands = append(f.commands, c)
		f.actors = append(f.actors, a)
		p := c.Payload.(map[string]any)
		switch c.Type {
		case "task.create":
			id := fmt.Sprintf("task-%d", len(f.commands))
			f.state.Tasks = append(f.state.Tasks, model.Task{ID: id, ProjectID: p["project_id"].(string), Title: p["title"].(string), State: model.TaskActive, Phase: model.PhasePlanning})
			return map[string]any{"id": id}, nil
		case "session.create":
			id := fmt.Sprintf("session-%d", len(f.commands))
			f.state.Agents = append(f.state.Agents, model.Agent{ID: id, ProjectID: p["project_id"].(string), Name: p["title"].(string), Status: "running", SessionMode: "direct"})
			return map[string]any{"id": id}, nil
		case "approval.resolve":
			for i := range f.state.Approvals {
				if f.state.Approvals[i].ID == p["id"] {
					f.state.Approvals[i].Status = "approved"
				}
			}
		}
		return map[string]any{"ok": true}, nil
	}
	return f
}
func (f *conversationFixture) message(t *testing.T, sender, conversation, text string) Response {
	t.Helper()
	f.serial++
	response, err := f.router.HandleResponse(context.Background(), Message{ID: fmt.Sprint(f.serial), SenderID: sender, CorpID: "org", AccountID: "app", ConversationID: conversation, Text: text})
	if err != nil {
		t.Fatal(err)
	}
	return response
}
func TestPostgresConversationAndReceiptRestart(t *testing.T) {
	dsn := os.Getenv("RELAY_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set RELAY_TEST_DB_DSN to a dedicated PostgreSQL test database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f := newConversationFixture()
	f.router.DB = db
	ctx := context.Background()
	if err = f.router.Init(ctx); err != nil {
		t.Fatal(err)
	}
	scope := "fixture-" + uuid.NewString()
	m := Message{ID: scope, CorpID: "org", SenderID: "alice", ConversationID: scope, Text: "新建 project-a 测试"}
	key := f.router.conversationKey(m)
	defer db.ExecContext(ctx, `DELETE FROM relay_im_conversations WHERE id=$1`, key)
	defer db.ExecContext(ctx, `DELETE FROM relay_im_message_receipts WHERE id=$1`, receiptKey(key, m.ID))
	first, _ := f.router.HandleResponse(ctx, m)
	restored := &Router{DB: db, Actors: f.router.Actors, CorpID: f.router.CorpID, AccountID: f.router.AccountID, Snapshot: f.router.Snapshot, Execute: f.router.Execute}
	response, _ := restored.HandleResponse(ctx, m)
	if response.Text() != first.Text() || len(f.commands) != 1 {
		t.Fatal("PostgreSQL restart lost receipt")
	}
	c, err := restored.loadConversation(ctx, key, "alice")
	if err != nil || c.ProjectID != "project-a" || c.TaskID != "task-1" {
		t.Fatalf("PostgreSQL lost target: %+v %v", c, err)
	}
	defer db.ExecContext(ctx, `DELETE FROM relay_im_outbox WHERE conversation_id=$1`, key)
	defer db.ExecContext(ctx, `DELETE FROM relay_im_cards WHERE data->>'conversation_id'=$1`, key)
	c.Webhook = "https://oapi.dingtalk.com/robot/sendBySession?session=fixture"
	c.WebhookExpires = time.Now().Add(time.Hour).UnixMilli()
	n := notification{ID: receiptKey(key, "task:task-1"), ConversationID: key, SenderID: "alice", Watch: "task:task-1", Fingerprint: "fixture-stage", Response: say("等待你确认方案")}
	if err := restored.saveNotification(ctx, c, n); err != nil {
		t.Fatal(err)
	}
	deliveryCalls := 0
	now := time.Now()
	if err := restored.FlushNotifications(ctx, func(context.Context, string, string) error {
		deliveryCalls++
		return errors.New("fixture lost response")
	}, now); err != nil {
		t.Fatal(err)
	}
	recovered := &Router{DB: db, Actors: restored.Actors, CorpID: restored.CorpID, AccountID: restored.AccountID, Snapshot: restored.Snapshot, Execute: restored.Execute}
	if err := recovered.FlushNotifications(ctx, func(context.Context, string, string) error { deliveryCalls++; return nil }, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if deliveryCalls != 2 || len(f.commands) != 1 {
		t.Fatal("PostgreSQL outbox did not recover without business replay")
	}
	rows, err := recovered.pendingNotifications(ctx, now.Add(2*time.Minute))
	if err != nil || len(rows) != 0 {
		t.Fatal("PostgreSQL notification acknowledgement not persisted")
	}
	legacyID := scope + "-legacy"
	if _, err := db.ExecContext(ctx, `INSERT INTO relay_im_receipts(id,status,response) VALUES($1,'done','private old response')`, "org:"+legacyID); err != nil {
		t.Fatal(err)
	}
	defer db.ExecContext(ctx, `DELETE FROM relay_im_receipts WHERE id=$1`, "org:"+legacyID)
	m.ID = legacyID
	oldReply, _ := recovered.HandleResponse(ctx, m)
	if !strings.Contains(oldReply.Text(), "升级前已受理") || strings.Contains(oldReply.Text(), "private old response") || len(f.commands) != 1 {
		t.Fatal("legacy receipt was replayed or disclosed")
	}
}

func TestConfigurationReplacementDoesNotSendOldOrganizationNotifications(t *testing.T) {
	f := newConversationFixture()
	f.message(t, "alice", "private", "新建 project-a 修复测试")
	ctx := context.Background()
	f.router.CaptureNotifications(ctx)
	// A different application can bind the same staff ID without inheriting the
	// previous application's delivery targets or task subscriptions.
	f.router.AccountID = "replacement-app"
	for _, c := range f.router.mem().Conversations {
		c.Webhook = "https://oapi.dingtalk.com/robot/sendBySession?session=fixture"
		c.WebhookExpires = time.Now().Add(time.Hour).UnixMilli()
		f.router.mem().Conversations[c.Key] = c
	}
	if err := f.router.FlushNotifications(ctx, func(context.Context, string, string) error {
		t.Fatal("old application's notification sent")
		return nil
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

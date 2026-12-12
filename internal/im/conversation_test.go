package im

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresConversationAndReceiptRestart(t *testing.T) {
	dsn := os.Getenv("RELAY_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set RELAY_TEST_DB_DSN to a dedicated PostgreSQL test database")
	}
	ctx := context.Background()
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	// FlushNotifications reads all pending messages for the fixture's account.
	// Give each run its own schema, including when a test database is reused.
	schema := pgx.Identifier{"im_" + uuid.NewString()}.Sanitize()
	config.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*config)
	defer db.Close()
	if _, err = db.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer db.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE")
	restart := func() *saFixture {
		t.Helper()
		f := newSAFixture(t)
		f.router.DB = db
		if err := f.router.Init(ctx); err != nil {
			t.Fatal(err)
		}
		return f
	}
	const inputs = "/v1/projects/project-a/inputs"
	first := restart()
	accepted := first.message(t, "original", "alice", "group", "请整理项目说明")
	restored := restart()
	repeated := restored.message(t, "original", "alice", "group", "请整理项目说明")
	if accepted.InputID == "" || repeated.InputID != accepted.InputID || !repeated.Repeated || repeated.Text() != accepted.Text() ||
		len(first.posts(inputs)) != 1 || len(restored.posts(inputs)) != 0 {
		t.Fatalf("PostgreSQL restart lost receipt: first=%+v retry=%+v", accepted, repeated)
	}
	key := restored.router.conversationKey(Message{CorpID: "org", ConversationID: "group", ConversationType: "2"})
	c, err := restored.router.loadConversation(ctx, key, "alice")
	if err != nil || c.ProjectID != "project-a" || c.InputActors[accepted.InputID] != "person-alice" || c.InputMessages[accepted.InputID] != "original" {
		t.Fatalf("PostgreSQL lost target: %+v %v", c, err)
	}
	restored.triggers = []string{saTriggerKey("project-a", accepted.InputID)}
	if err := restored.router.CaptureNotifications(ctx); err != nil {
		t.Fatal(err)
	}
	var delivered string
	restored.router.DeliverNotification = func(_ context.Context, _ conversation, n notification) error {
		if n.Purpose != "plan" || n.TicketID != "ticket-a" || n.ActorID != "person-alice" || n.SenderID != "alice" {
			t.Fatal("plan notification lost its requester or task", n)
		}
		delivered = n.ID
		return errors.New("fixture transport detail")
	}
	now := time.Now()
	if err := restored.router.FlushNotifications(ctx, nil, now); err == nil || delivered == "" {
		t.Fatal("delivery failure was not reported")
	}
	recovered := restart()
	retries := 0
	recovered.router.DeliverNotification = func(_ context.Context, _ conversation, n notification) error {
		retries++
		if n.ID != delivered || n.Attempts != 1 || n.LastError == "" || strings.Contains(n.LastError, "fixture transport detail") {
			t.Fatal("outbox lost retry state or leaked transport details", n)
		}
		return nil
	}
	if err := recovered.router.FlushNotifications(ctx, nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if retries != 1 || len(restored.posts(inputs)) != 0 || len(recovered.posts(inputs)) != 0 {
		t.Fatal("PostgreSQL outbox did not recover without business replay")
	}
	rows, err := recovered.router.pendingNotifications(ctx, now.Add(2*time.Minute))
	if err != nil || len(rows) != 0 {
		t.Fatal("PostgreSQL notification acknowledgement not persisted", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO relay_im_receipts(id,status,response) VALUES('org:legacy','done','private old response')`); err != nil {
		t.Fatal(err)
	}
	oldReply := recovered.message(t, "legacy", "alice", "group", "请整理项目说明")
	if !strings.Contains(oldReply.Text(), "升级前已受理") || strings.Contains(oldReply.Text(), "private old response") || len(recovered.posts(inputs)) != 0 {
		t.Fatal("legacy receipt was replayed or disclosed")
	}
}

func TestConfigurationReplacementDoesNotSendOldOrganizationNotifications(t *testing.T) {
	f := newSAFixture(t)
	response := f.message(t, "original", "alice", "group", "请整理项目说明")
	f.triggers = []string{saTriggerKey("project-a", response.InputID)}
	ctx := context.Background()
	if err := f.router.CaptureNotifications(ctx); err != nil || len(f.router.mem().Outbox) != 1 {
		t.Fatal("missing original application's pending notification", err)
	}
	// A different application can bind the same staff ID without inheriting the
	// previous application's delivery targets or task subscriptions.
	f.router.AccountID = "replacement-app"
	f.router.DeliverNotification = func(context.Context, conversation, notification) error {
		t.Fatal("old application's notification sent")
		return nil
	}
	if err := f.router.FlushNotifications(ctx, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
}

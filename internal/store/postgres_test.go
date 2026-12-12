package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"relay/internal/model"
)

func TestPostgresMaintenancePrecedesSchemaCreation(t *testing.T) {
	dsn := os.Getenv("RELAY_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("requires a dedicated PostgreSQL test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	schema := fmt.Sprintf("maintenance_%d", time.Now().UnixNano())
	name := pgx.Identifier{schema}.Sanitize()
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+name); err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(ctx, "DROP SCHEMA "+name+" CASCADE")
	if err := LockWriter(ctx, conn); err != nil {
		t.Fatal(err)
	}
	schemaDSN := dsn + " search_path=" + schema
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		schemaDSN = u.String()
	}
	// A new pool in an empty schema must not create schema before discovering that
	// maintenance owns the database. The lock itself requires no Relay tables.
	blocked, err := NewPostgres(ctx, schemaDSN)
	if err == nil {
		blocked.Close()
		t.Fatal("maintenance did not exclude startup")
	}
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema=$1", schema).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("blocked startup mutated schema: %d tables", count)
	}
	if binary := os.Getenv("RELAY_TEST_CONTROL_BINARY"); binary != "" {
		config := filepath.Join(t.TempDir(), "config-must-not-exist")
		command := exec.CommandContext(ctx, binary)
		command.Env = append(os.Environ(), "RELAY_DB_DSN="+dsn, "RELAY_CONFIG_DIR="+config)
		if output, err := command.CombinedOutput(); err == nil || !strings.Contains(string(output), "already owns") {
			t.Fatalf("control startup ignored maintenance: %s %v", output, err)
		}
		if _, err := os.Stat(config); !os.IsNotExist(err) {
			t.Fatal("blocked control startup wrote configuration", err)
		}
	}
}

// Use a dedicated test database. No task data is deleted, but the test does
// advance its aggregate and simulate a disconnected writer connection.
func TestPostgresWriterOwnershipAndRestart(t *testing.T) {
	dsn := os.Getenv("RELAY_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set RELAY_TEST_DB_DSN to a dedicated PostgreSQL test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	second, err := NewPostgres(ctx, dsn)
	if err == nil {
		second.Close()
		t.Fatal("second live writer acquired database")
	}
	d, err := s.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d.Revision++
	d.Tasks = []model.Task{{ID: "restart-probe", State: model.TaskActive}}
	if err := s.Save(ctx, d, nil); err != nil {
		t.Fatal(err)
	}
	stale := d
	stale.Tasks = nil
	if err := s.Save(ctx, stale, nil); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale state write: %v", err)
	}
	loaded, err := s.Load(ctx)
	if err != nil || len(loaded.Tasks) != 1 {
		t.Fatalf("stale write altered aggregate: %v", err)
	}
	d.Revision++
	evidence := model.Event{ID: fmt.Sprintf("evidence-%d", d.Revision), Type: "native_tool_completed", Text: "tests passed", CreatedAt: time.Now().UTC()}
	if err := s.Save(ctx, d, &evidence); err != nil {
		t.Fatal(err)
	}
	d.Revision++
	delta := model.Event{ID: fmt.Sprintf("delta-%d", d.Revision), Type: "native_text_delta", Text: "a", CreatedAt: time.Now().UTC()}
	d.Events = []model.Event{delta}
	if err := s.Save(ctx, d, &delta); err != nil {
		t.Fatal(err)
	}
	loaded, err = s.Load(ctx)
	if err != nil || len(loaded.Events) == 0 || loaded.Events[len(loaded.Events)-1].ID != evidence.ID {
		t.Fatalf("journal did not restore evidence lost from streaming snapshot: %+v, %v", loaded.Events, err)
	}
	// A severed lock connection must not silently use a new pooled connection.
	if err := s.lockConn.Conn().Close(ctx); err != nil {
		t.Fatal(err)
	}
	d.Revision++
	if err := s.Save(ctx, d, nil); err == nil {
		t.Fatal("disconnected writer continued saving")
	}
	s.Close()
	restarted, err := NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	reconciled, err := restarted.MarkUnfinishedUnknown(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(reconciled.Tasks) != 1 || reconciled.Tasks[0].State != model.TaskUnknown {
		t.Fatalf("restart silently retried unfinished task: %+v", reconciled.Tasks)
	}
}

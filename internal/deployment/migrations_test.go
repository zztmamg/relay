//go:build linux || darwin

package deployment

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"relay/internal/model"
)

// A fresh isolated database must contain schema app owned by the dedicated
// non-administrative role in RELAY_RELEASE_TEST_DB. This never resets a DB.
func TestApprovedMigrationVersionAndInterruption(t *testing.T) {
	dsn := os.Getenv("RELAY_RELEASE_TEST_DB")
	if dsn == "" || os.Geteuid() != 0 {
		t.Skip("requires isolated migration-role database and privileged fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	dir := t.TempDir()
	credential := filepath.Join(dir, "migration.dsn")
	if err := os.WriteFile(credential, []byte(dsn), 0600); err != nil {
		t.Fatal(err)
	}
	resource := NodeResource{MigrationDSNFile: credential, MigrationSchema: "app", MigrationTable: "schema_migrations", ApplicationDBUser: "release_app", QueryDBUser: "release_query"}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema='app'").Scan(&count); err != nil || count != 0 {
		t.Fatal("migration fixture must start with an empty schema", count, err)
	}
	rootPath := filepath.Join(dir, "candidate")
	os.Mkdir(rootPath, 0700)
	os.Mkdir(filepath.Join(rootPath, "migrations"), 0700)
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	manifest := model.DeploymentManifest{ID: "migration-one"}
	add := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(rootPath, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		manifest.Files = append(manifest.Files, model.DeploymentFile{Path: path, Size: int64(len(body))})
	}
	add("migrations/1_create.up.sql", "CREATE TABLE app.items(id integer PRIMARY KEY);")
	add("migrations/2_insert.up.sql", "INSERT INTO app.items VALUES (1);")
	add("migrations/3_unreviewed.up.txt", "INSERT INTO app.items VALUES (999);")
	add("migrations/4_insert.up.sql", "INSERT INTO app.items VALUES (2);")
	if err := prepareMigrations(ctx, resource, root, "migrations", &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.MigrationFrom != -1 || manifest.MigrationTo != 4 || len(manifest.Migrations) != 3 {
		t.Fatal("wrong reviewed migration range", manifest)
	}
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema='app'").Scan(&count); err != nil || count != 0 {
		t.Fatal("preapproval inspection wrote schema", count, err)
	}
	// This call stands for the protected approved node step; product command
	// authorization and task/approval handoff are verified separately.
	after, err := applyMigrations(ctx, resource, manifest, time.Now().Add(20*time.Second))
	if err != nil || after.Dirty || after.Version != 4 {
		t.Fatal("approved migrations", after, err)
	}
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM app.items").Scan(&count); err != nil || count != 2 {
		t.Fatal("unreviewed migration ran or approved SQL missing", count, err)
	}
	if _, err := applyMigrations(ctx, resource, manifest, time.Now().Add(10*time.Second)); err == nil {
		t.Fatal("same initial version was blindly replayed")
	}
	manifest = model.DeploymentManifest{ID: "migration-cancelled", Files: manifest.Files}
	add("migrations/5_interrupted.up.sql", "CREATE TABLE app.incomplete(id integer); SELECT pg_sleep(25);")
	if err := prepareMigrations(ctx, resource, root, "migrations", &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.MigrationFrom != 4 || len(manifest.Migrations) != 2 || !manifest.Migrations[0].AlreadyApplied {
		t.Fatal("missing actual baseline", manifest)
	}
	runningCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() {
		_, err := applyMigrations(runningCtx, resource, manifest, time.Now().Add(30*time.Second))
		done <- err
	}()
	for {
		var active bool
		err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND state='active' AND query LIKE '%pg_sleep%')", "relay-deploy-"+manifest.ID).Scan(&active)
		if err != nil {
			t.Fatal(err)
		}
		if active {
			break
		}
		select {
		case err := <-done:
			t.Fatal("migration ended before cancellation", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	stop()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled migration reported success")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("active PostgreSQL query did not cancel")
	}
	state, err := inspectMigrations(ctx, resource)
	if err != nil || !state.Dirty || state.Version != 5 {
		t.Fatal("interrupted migration did not retain dirty evidence", state, err)
	}
	if _, err := applyMigrations(ctx, resource, manifest, time.Now().Add(10*time.Second)); err == nil {
		t.Fatal("dirty migration was replayed")
	}
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('app.incomplete') IS NOT NULL").Scan(&exists); err != nil || exists {
		t.Fatal("cancelled transaction was not rolled back", err)
	}
}

func TestNodeRevocationCancelsRunningMigration(t *testing.T) {
	dsn := os.Getenv("RELAY_RELEASE_REVOKE_DB")
	if dsn == "" || os.Geteuid() != 0 {
		t.Skip("requires isolated fresh migration-role database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	dir := t.TempDir()
	credential := filepath.Join(dir, "migration.dsn")
	if err := os.WriteFile(credential, []byte(dsn), 0600); err != nil {
		t.Fatal(err)
	}
	releases, state := filepath.Join(dir, "releases"), filepath.Join(dir, "state")
	for _, path := range []string{releases, state, filepath.Join(state, "web")} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	resource := NodeResource{Binding: model.DeploymentResource{ID: "web", ProjectID: "alpha", NodeID: "node", Revision: 1, Enabled: true, Kind: "systemd"}, ReleaseRoot: releases, MigrationDSNFile: credential, MigrationSchema: "app", MigrationTable: "schema_migrations", ApplicationDBUser: "release_app", QueryDBUser: "release_query"}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema='app'").Scan(&count); err != nil || count != 0 {
		t.Fatal("fixture schema must be empty", count, err)
	}
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	node := &Node{config: NodeConfig{NodeID: "node", StateDir: state, PublicKey: public, Resources: []NodeResource{resource}}, services: &fixtureServices{}}
	manifest := model.DeploymentManifest{ID: "revocation", ResourceID: "web", ResourceRevision: 1, ProjectID: "alpha", NodeID: "node", MigrationFrom: -1, MigrationTo: 1, Migrations: []model.DeploymentMigration{{Path: "migrations/1_revoked.up.sql", Version: 1, SQL: "CREATE TABLE app.cancelled(id integer); SELECT pg_sleep(25);"}}}
	if err := os.Mkdir(filepath.Join(releases, manifest.ID), 0555); err != nil {
		t.Fatal(err)
	}
	resourceDir := filepath.Join(state, "web")
	if err := durableWrite(filepath.Join(resourceDir, manifest.ID+".manifest.json"), manifest); err != nil {
		t.Fatal(err)
	}
	if err := durableWrite(filepath.Join(resourceDir, manifest.ID+".service.json"), json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	request := model.DeploymentRequest{Operation: "migrate", ResourceID: "web", ResourceRevision: 1, DeploymentID: manifest.ID, ApprovalID: "approval-revocation", IssuedAt: now, ExpiresAt: now.Add(30 * time.Second)}
	envelope, _ := Sign(private, request)
	type result struct {
		reply model.DeploymentReply
		err   error
	}
	done := make(chan result, 1)
	go func() { reply, err := node.Execute(ctx, envelope); done <- result{reply, err} }()
	for {
		var active bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND state='active' AND query LIKE '%pg_sleep%')", "relay-deploy-"+manifest.ID).Scan(&active); err != nil {
			t.Fatal(err)
		}
		if active {
			break
		}
		select {
		case result := <-done:
			t.Fatal("migration ended before revocation", result)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	revoke := request
	revoke.Operation = "revoke"
	revocation, _ := Sign(private, revoke)
	if reply, err := node.Execute(ctx, revocation); err != nil || reply.Receipt.State != "revocation_recorded" {
		t.Fatal(reply, err)
	}
	select {
	case result := <-done:
		if result.err != nil || result.reply.Receipt.State != "unknown" || !result.reply.Receipt.MigrationDirty || result.reply.Receipt.MigrationVersion != 1 {
			t.Fatal(result.reply, result.err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("revocation did not cancel the running database operation")
	}
	if _, err := node.Execute(ctx, envelope); err == nil {
		t.Fatal("revoked migration replayed")
	}
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('app.cancelled') IS NOT NULL").Scan(&exists); err != nil || exists {
		t.Fatal("revoked SQL transaction did not roll back", err)
	}
}

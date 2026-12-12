//go:build linux || darwin

package deployment

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	migratepgx "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source"
	bindata "github.com/golang-migrate/migrate/v4/source/go_bindata"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"relay/internal/model"
)

type migrationState struct {
	Version int
	Dirty   bool
}

// Keep the upstream migration lock, but check the exact approved starting
// version *inside* it. A preflight query alone races another migration and could
// otherwise make Migrate(target) select a down migration or a different range.
type expectedMigrationVersion struct {
	database.Driver
	expected int
}

func (d *expectedMigrationVersion) Lock() error {
	if err := d.Driver.Lock(); err != nil {
		return err
	}
	version, dirty, err := d.Driver.Version()
	if err != nil || dirty || version != d.expected {
		_ = d.Driver.Unlock()
		return errors.New("migration precondition changed under the database lock")
	}
	return nil
}

func migrationConfig(resource NodeResource) (*pgx.ConnConfig, error) {
	if resource.MigrationDSNFile == "" || !identifier.MatchString(resource.MigrationSchema) || !identifier.MatchString(resource.MigrationTable) {
		return nil, errors.New("dedicated migration resource is not configured")
	}
	body, err := privateFile(resource.MigrationDSNFile)
	if err != nil {
		return nil, errors.New("migration credentials are not protected by the publishing identity")
	}
	config, err := pgx.ParseConfig(strings.TrimSpace(string(body)))
	if err != nil {
		return nil, errors.New("invalid migration database configuration")
	}
	config.ConnectTimeout = 10 * time.Second
	return config, nil
}

// Do not instantiate migrate.WithInstance here: it can create the version
// table. Staging/status before production approval must remain read-only.
func inspectMigrations(ctx context.Context, resource NodeResource) (migrationState, error) {
	state := migrationState{Version: -1}
	config, err := migrationConfig(resource)
	if err != nil {
		return state, err
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return state, errors.New("migration database is unavailable")
	}
	defer conn.Close(ctx)
	var username string
	var super, createRole, createDB, bypass bool
	if err := conn.QueryRow(ctx, "SELECT current_user, rolsuper, rolcreaterole, rolcreatedb, rolbypassrls FROM pg_roles WHERE rolname=current_user").Scan(&username, &super, &createRole, &createDB, &bypass); err != nil {
		return state, errors.New("cannot verify the dedicated migration role")
	}
	if super || createRole || createDB || bypass || username == resource.ApplicationDBUser || username == resource.QueryDBUser {
		return state, errors.New("migration requires a separate non-administrative database role")
	}
	var privileged bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_roles WHERE (rolsuper OR rolcreaterole OR rolcreatedb OR rolbypassrls OR rolname IN ('pg_execute_server_program','pg_read_server_files','pg_write_server_files')) AND pg_has_role(current_user,oid,'MEMBER'))`).Scan(&privileged); err != nil || privileged {
		return state, errors.New("migration role has unverified or excessive inherited privileges")
	}
	table := pgx.Identifier{resource.MigrationSchema, resource.MigrationTable}.Sanitize()
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil {
		return state, errors.New("cannot read migration version")
	}
	if !exists {
		return state, nil
	}
	if err := conn.QueryRow(ctx, "SELECT version,dirty FROM "+table+" LIMIT 1").Scan(&state.Version, &state.Dirty); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return state, errors.New("cannot read migration version")
	}
	return state, nil
}

func prepareMigrations(ctx context.Context, resource NodeResource, target *os.Root, relative string, manifest *model.DeploymentManifest) error {
	if relative == "" {
		return nil
	}
	if !safeRelative(relative) {
		return errors.New("migration directory must be inside the immutable candidate")
	}
	state, err := inspectMigrations(ctx, resource)
	if err != nil {
		return err
	}
	if state.Dirty {
		return errors.New("migration database is dirty; inspect the earlier operation before preparing another migration")
	}
	manifest.MigrationFrom, manifest.MigrationDirectory = state.Version, relative
	seen := map[uint]bool{}
	for _, file := range manifest.Files {
		if filepath.Dir(file.Path) != relative || !strings.HasSuffix(file.Path, ".up.sql") {
			continue
		}
		parsed, err := source.Parse(filepath.Base(file.Path))
		if err != nil || parsed.Direction != source.Up || parsed.Version == 0 || parsed.Version > uint(^uint(0)>>1) {
			return errors.New("migration files require positive numeric versions and .up.sql names")
		}
		if int64(parsed.Version) < int64(state.Version) {
			continue
		}
		if seen[parsed.Version] {
			return errors.New("duplicate migration version")
		}
		seen[parsed.Version] = true
		if file.Size > 1<<20 {
			return errors.New("a migration exceeds the reviewable 1 MiB SQL limit")
		}
		input, err := target.Open(file.Path)
		if err != nil {
			return err
		}
		body, err := io.ReadAll(io.LimitReader(input, (1<<20)+1))
		input.Close()
		if err != nil {
			return err
		}
		manifest.Migrations = append(manifest.Migrations, model.DeploymentMigration{Path: file.Path, Version: parsed.Version, SQL: string(body), AlreadyApplied: int(parsed.Version) == state.Version})
	}
	if len(manifest.Migrations) == 0 {
		return errors.New("requested migration directory has no unapplied SQL migrations")
	}
	sort.Slice(manifest.Migrations, func(i, j int) bool { return manifest.Migrations[i].Version < manifest.Migrations[j].Version })
	manifest.MigrationTo = manifest.Migrations[len(manifest.Migrations)-1].Version
	if int(manifest.MigrationTo) <= state.Version {
		return errors.New("requested migration directory has no unapplied SQL migrations")
	}
	if state.Version >= 0 && !seen[uint(state.Version)] {
		return errors.New("the migration library requires the current baseline file alongside the new migrations")
	}
	return nil
}

// Called only after a matching production/migration approval has been verified
// and the node has persisted the in-flight receipt. Dirty is never force-cleared.
func applyMigrations(ctx context.Context, resource NodeResource, manifest model.DeploymentManifest, expires time.Time) (migrationState, error) {
	before, err := inspectMigrations(ctx, resource)
	if err != nil {
		return before, err
	}
	if before.Dirty || before.Version != manifest.MigrationFrom {
		return before, errors.New("migration version changed or is dirty; the approved precondition no longer holds")
	}
	if len(manifest.Migrations) == 0 || int(manifest.MigrationTo) <= manifest.MigrationFrom {
		return before, errors.New("manifest contains no approved migrations")
	}
	config, err := migrationConfig(resource)
	if err != nil {
		return before, err
	}
	ctx, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	remaining := time.Until(expires)
	if remaining <= 0 {
		return before, errors.New("migration authorization expired")
	}
	config.RuntimeParams["statement_timeout"] = strconv.FormatInt(remaining.Milliseconds(), 10)
	config.RuntimeParams["application_name"] = "relay-deploy-" + manifest.ID
	finished := make(chan struct{})
	defer close(finished)
	db := sql.OpenDB(stdlib.GetConnector(*config, stdlib.OptionAfterConnect(func(_ context.Context, conn *pgx.Conn) error {
		go func() {
			select {
			case <-finished:
				return
			case <-ctx.Done():
				cancelCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
				defer stop()
				_ = conn.PgConn().CancelRequest(cancelCtx)
			}
		}()
		return nil
	})))
	db.SetMaxOpenConns(1)
	defer db.Close()
	driver, err := migratepgx.WithInstance(db, &migratepgx.Config{SchemaName: resource.MigrationSchema, MigrationsTable: resource.MigrationTable, StatementTimeout: remaining})
	if err != nil {
		return before, errors.New("could not initialize the approved migration ledger")
	}
	names := []string{}
	sqlByName := map[string][]byte{}
	for _, migration := range manifest.Migrations {
		name := filepath.Base(migration.Path)
		names = append(names, name)
		sqlByName[name] = []byte(migration.SQL)
	}
	// Reuse the upstream asset source with only the SQL actually shown in the
	// approved manifest. Unreviewed .up.<other extension> files are not executed.
	files, err := bindata.WithInstance(bindata.Resource(names, func(name string) ([]byte, error) {
		body, ok := sqlByName[name]
		if !ok {
			return nil, os.ErrNotExist
		}
		return body, nil
	}))
	if err != nil {
		driver.Close()
		return before, errors.New("approved migration files are unavailable")
	}
	migrator, err := migrate.NewWithInstance("go-bindata", files, "pgx5", &expectedMigrationVersion{Driver: driver, expected: manifest.MigrationFrom})
	if err != nil {
		files.Close()
		driver.Close()
		return before, errors.New("cannot create the fixed migration runner")
	}
	defer migrator.Close()
	go func() {
		select {
		case <-finished:
			return
		case <-ctx.Done():
			select {
			case migrator.GracefulStop <- true:
			default:
			}
		}
	}()
	runErr := migrator.Migrate(manifest.MigrationTo)
	checkCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	after, inspectErr := inspectMigrations(checkCtx, resource)
	if inspectErr != nil {
		return after, errors.New("migration result is unknown; database version could not be read")
	}
	if runErr != nil || ctx.Err() != nil || after.Dirty || after.Version != int(manifest.MigrationTo) {
		return after, errors.New("migration did not establish the approved clean version; inspect the ledger and database before continuing")
	}
	return after, nil
}

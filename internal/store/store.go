// Package store persists platform records and atomic revisioned changes.
// DSH retains ownership of its sessions, task loop, and execution history.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"relay/internal/model"
)

type Store interface {
	Load(context.Context) (model.Data, error)
	Activity(context.Context, model.ActivityQuery) (model.ActivityPage, error)
	Save(context.Context, model.Data, *model.Event) error
	MarkUnfinishedUnknown(context.Context) (model.Data, error)
	Close()
	Persistent() bool
}

var ErrNotConfigured = errors.New("relay store is not configured")
var ErrStaleRevision = errors.New("relay state revision is stale")

func Empty() model.Data {
	return model.Data{Projects: []model.Project{}, Tasks: []model.Task{}, Agents: []model.Agent{}, Approvals: []model.Approval{}, Events: []model.Event{}, Settings: model.DefaultSettings(), Evidence: map[string][]model.CommandEvidence{}}
}

// MemoryStore is used by unit tests and by an intentionally explicit
// RELAY_MEMORY_DB development mode. It has the same commit semantics as
// Postgres, while making tests independent of a live database.
type MemoryStore struct {
	mu      sync.Mutex
	data    model.Data
	journal []model.Event
}

func NewMemory(data *model.Data) *MemoryStore {
	d := Empty()
	if data != nil {
		d = cloneData(*data)
		ensureData(&d)
	}
	// A seeded legacy in-memory snapshot may predate event revisions.
	// Import those rows at new monotonic positions so revision pagination
	// cannot repeatedly return a zero cursor. Do not infer any slice identity.
	revision := d.Revision
	for _, ev := range d.Events {
		if ev.Revision > revision {
			revision = ev.Revision
		}
	}
	for i := range d.Events {
		if d.Events[i].Revision == 0 {
			revision++
			d.Events[i].Revision = revision
		}
	}
	d.Revision = revision
	return &MemoryStore{data: d, journal: append([]model.Event(nil), d.Events...)}
}

func (s *MemoryStore) Load(context.Context) (model.Data, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneData(s.data), nil
}

func (s *MemoryStore) Save(_ context.Context, data model.Data, ev *model.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := applyMemoryRecords(&data, s.data); err != nil {
		return err
	}
	s.data = cloneData(data)
	if ev != nil {
		saved := *ev
		saved.Revision = data.Revision
		exists := false
		for _, previous := range s.journal {
			if previous.ID == saved.ID {
				exists = true
				break
			}
		}
		if !exists {
			s.journal = append(s.journal, saved)
		}
		found := false
		for _, existing := range s.data.Events {
			if existing.ID == ev.ID {
				found = true
				break
			}
		}
		if !found {
			s.data.Events = append(s.data.Events, *ev)
		}
	}
	return nil
}

func (s *MemoryStore) MarkUnfinishedUnknown(context.Context) (model.Data, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := cloneData(s.data)
	markUnknown(&d)
	s.data = cloneData(d)
	return d, nil
}

func (s *MemoryStore) Close()           {}
func (s *MemoryStore) Persistent() bool { return false }

type PostgresStore struct {
	writeMu  sync.Mutex
	db       *pgxpool.Pool
	lockConn *pgxpool.Conn
	records  map[string]Record
}

func NewPostgres(ctx context.Context, dsn string) (*PostgresStore, error) {
	if dsn == "" {
		return nil, ErrNotConfigured
	}
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connect relay database: %w", err)
	}
	if err := db.Ping(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping relay database: %w", err)
	}
	s := &PostgresStore{db: db}
	// The in-memory control plane assumes one writer. Hold a
	// session-level advisory lock for the lifetime of this store so a second
	// server cannot load stale records and overwrite the first server's
	// changes. A transaction lock alone would not protect the read phase.
	conn, err := db.Acquire(ctx)
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("acquire relay server lock: %w", err)
	}
	if err := LockWriter(ctx, conn.Conn()); err != nil {
		conn.Release()
		s.Close()
		return nil, err
	}
	s.lockConn = conn
	var restoring bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('public.relay_restore_guard') IS NOT NULL`).Scan(&restoring); err != nil {
		s.Close()
		return nil, fmt.Errorf("check restore status: %w", err)
	}
	if restoring {
		s.Close()
		return nil, errors.New("restored database requires deletion, credential and external-operation reconciliation before startup")
	}
	if err := s.createSchema(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// LockWriter excludes both live control planes and offline maintenance before
// any schema/data mutation. Closing this exact connection releases ownership.
func LockWriter(ctx context.Context, conn *pgx.Conn) error {
	var acquired bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended('relay_mvp_server',0))`).Scan(&acquired); err != nil {
		return fmt.Errorf("acquire relay server lock: %w", err)
	}
	if !acquired {
		return errors.New("another Relay server or maintenance operation already owns the database")
	}
	return nil
}

func (s *PostgresStore) createSchema(ctx context.Context) error {
	_, err := s.lockConn.Exec(ctx, `
CREATE TABLE IF NOT EXISTS relay_revision (
 id boolean PRIMARY KEY DEFAULT true CHECK (id),
 revision bigint NOT NULL DEFAULT 0
);
INSERT INTO relay_revision(id,revision) VALUES(true,0) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS relay_records (
 collection text NOT NULL, key text NOT NULL, scope text NOT NULL DEFAULT '',
 actor text NOT NULL DEFAULT '', sequence bigint NOT NULL DEFAULT 0,
 ordinal bigint NOT NULL DEFAULT 0, body jsonb NOT NULL,
 PRIMARY KEY(collection,key)
);
CREATE INDEX IF NOT EXISTS relay_records_scope_sequence ON relay_records(collection,scope,sequence);
CREATE INDEX IF NOT EXISTS relay_records_scope_actor ON relay_records(collection,scope,actor);
CREATE INDEX IF NOT EXISTS relay_records_unsettled ON relay_records(collection,scope,actor) WHERE body->>'status' IN ('running','unknown');
CREATE TABLE IF NOT EXISTS relay_journal (
  id text PRIMARY KEY,
  revision bigint NOT NULL,
  task_id text NOT NULL DEFAULT '',
  agent_id text NOT NULL DEFAULT '',
  project_id text NOT NULL DEFAULT '',
  slice_id text NOT NULL DEFAULT '',
  type text NOT NULL,
  text text NOT NULL,
  detail jsonb,
  created_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS relay_journal_revision_idx ON relay_journal(revision);
CREATE INDEX IF NOT EXISTS relay_journal_agent_revision_idx ON relay_journal(agent_id,revision);
CREATE INDEX IF NOT EXISTS relay_journal_task_revision_idx ON relay_journal(task_id,revision);
CREATE INDEX IF NOT EXISTS relay_journal_slice_revision_idx ON relay_journal(slice_id,revision);
`)
	if err != nil {
		return fmt.Errorf("create relay database schema: %w", err)
	}
	return nil
}

func (s *PostgresStore) Load(ctx context.Context) (model.Data, error) {
	return s.loadRecords(ctx, false)
}
func (s *PostgresStore) WorkingSet(ctx context.Context) (model.Data, error) {
	return s.loadRecords(ctx, true)
}

func (s *PostgresStore) loadRecords(ctx context.Context, working bool) (model.Data, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var revision int64
	if err := s.db.QueryRow(ctx, "SELECT revision FROM relay_revision WHERE id=true").Scan(&revision); err != nil {
		return model.Data{}, err
	}
	query := "SELECT collection,key,scope,actor,sequence,ordinal,body FROM relay_records"
	if working {
		query += " WHERE collection NOT IN ('discussion_messages','product_mutation_receipts','project_tool_calls','notification_reads')"
	}
	rows, err := s.db.Query(ctx, query)
	if err != nil {
		return model.Data{}, err
	}
	records := []Record{}
	s.records = map[string]Record{}
	for rows.Next() {
		var r Record
		if err := rows.Scan(&r.Collection, &r.Key, &r.Scope, &r.Actor, &r.Sequence, &r.Order, &r.Body); err != nil {
			rows.Close()
			return model.Data{}, err
		}
		records = append(records, r)
		if !histories[r.Collection] {
			s.records[composite(r.Collection, r.Key)] = r
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return model.Data{}, err
	}
	d, err := decodeRecords(records, revision, working)
	if err != nil {
		return d, err
	}
	canonical, err := encodeRecords(d)
	if err != nil {
		return d, err
	}
	s.records = map[string]Record{}
	for k, r := range canonical {
		if !histories[r.Collection] {
			s.records[k] = r
		}
	}
	events, err := s.db.Query(ctx, `SELECT id,revision,project_id,slice_id,task_id,agent_id,type,text,detail,created_at FROM (
 SELECT * FROM relay_journal WHERE revision <= $1 AND type NOT LIKE '%\_delta' ESCAPE '\' ORDER BY revision DESC LIMIT 500
 ) recent ORDER BY revision`, revision)
	if err != nil {
		return d, err
	}
	defer events.Close()
	for events.Next() {
		var ev model.Event
		var detail []byte
		if err := events.Scan(&ev.ID, &ev.Revision, &ev.ProjectID, &ev.SliceID, &ev.TaskID, &ev.AgentID, &ev.Type, &ev.Text, &detail, &ev.CreatedAt); err != nil {
			return d, err
		}
		if len(detail) > 0 {
			if err := json.Unmarshal(detail, &ev.Detail); err != nil {
				return d, err
			}
		}
		d.Events = append(d.Events, ev)
	}
	return d, events.Err()
}

func (s *PostgresStore) Save(ctx context.Context, data model.Data, ev *model.Event) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.lockConn == nil {
		return errors.New("relay writer connection is closed")
	}
	records, err := encodeRecords(data)
	if err != nil {
		return err
	}
	tx, err := s.lockConn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	changed, err := tx.Exec(ctx, "UPDATE relay_revision SET revision=$1 WHERE id=true AND revision<$1", data.Revision)
	if err != nil {
		return err
	}
	if changed.RowsAffected() != 1 {
		return ErrStaleRevision
	}
	batch := &pgx.Batch{}
	put := func(r Record) {
		batch.Queue(`INSERT INTO relay_records(collection,key,scope,actor,sequence,ordinal,body) VALUES($1,$2,$3,$4,$5,$6,$7)
 ON CONFLICT(collection,key) DO UPDATE SET scope=EXCLUDED.scope,actor=EXCLUDED.actor,sequence=EXCLUDED.sequence,ordinal=EXCLUDED.ordinal,body=EXCLUDED.body`, r.Collection, r.Key, r.Scope, r.Actor, r.Sequence, r.Order, r.Body)
	}
	for k, r := range records {
		if previous, ok := s.records[k]; !ok || !sameRecord(previous, r) {
			put(r)
		}
	}
	for k, r := range s.records {
		if _, ok := records[k]; !ok {
			batch.Queue("DELETE FROM relay_records WHERE collection=$1 AND key=$2", r.Collection, r.Key)
		}
	}
	for _, r := range data.RecordChanges {
		if r.DeleteScope {
			batch.Queue("DELETE FROM relay_records WHERE collection=$1 AND scope=$2", r.Collection, r.Scope)
		} else if r.Delete {
			batch.Queue("DELETE FROM relay_records WHERE collection=$1 AND key=$2", r.Collection, r.Key)
		} else {
			put(r)
		}
	}
	if ev != nil {
		detail, err := json.Marshal(ev.Detail)
		if err != nil {
			return err
		}
		batch.Queue(`INSERT INTO relay_journal(id,revision,task_id,agent_id,type,text,detail,created_at,project_id,slice_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT(id) DO NOTHING`, ev.ID, data.Revision, ev.TaskID, ev.AgentID, ev.Type, ev.Text, detail, ev.CreatedAt, ev.ProjectID, ev.SliceID)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.records = map[string]Record{}
	for k, r := range records {
		if !histories[r.Collection] {
			s.records[k] = r
		}
	}
	return nil
}

func (s *PostgresStore) Records(ctx context.Context, q Query) ([]Record, error) {
	order := "sequence,ordinal"
	if q.Desc {
		order = "sequence DESC,ordinal"
	}
	var keys []string
	if len(q.Keys) > 0 {
		keys = q.Keys
	}
	rows, err := s.db.Query(ctx, `SELECT collection,key,scope,actor,sequence,ordinal,body FROM relay_records WHERE collection=$1 AND ($2='' OR scope=$2) AND ($3='' OR actor=$3) AND sequence>$4 AND (NOT $8 OR body->>'status' IN ('running','unknown')) AND ($6='' OR (actor<>$6 AND ($7 OR body->>'mentionAll'='true' OR body->'mentions' ? $6))) AND ($9::text[] IS NULL OR key = ANY($9)) ORDER BY `+order+` LIMIT NULLIF($5,0)`, q.Collection, q.Scope, q.Actor, q.After, q.Limit, q.UnreadBy, q.Following, q.Unsettled, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		var r Record
		if err := rows.Scan(&r.Collection, &r.Key, &r.Scope, &r.Actor, &r.Sequence, &r.Order, &r.Body); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (s *PostgresStore) Record(ctx context.Context, c, k string) (*Record, error) {
	r := Record{Collection: c, Key: k}
	err := s.db.QueryRow(ctx, "SELECT scope,actor,sequence,ordinal,body FROM relay_records WHERE collection=$1 AND key=$2", c, k).Scan(&r.Scope, &r.Actor, &r.Sequence, &r.Order, &r.Body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

func (s *PostgresStore) MarkUnfinishedUnknown(ctx context.Context) (model.Data, error) {
	d, err := s.WorkingSet(ctx)
	if err != nil {
		return model.Data{}, err
	}
	markUnknown(&d)
	d.Revision++
	if err := s.Save(ctx, d, nil); err != nil {
		return model.Data{}, err
	}
	return d, nil
}

func (s *PostgresStore) Close() {
	if s == nil {
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.lockConn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, _ = s.lockConn.Exec(ctx, `SELECT pg_advisory_unlock(hashtextextended('relay_mvp_server',0))`)
		cancel()
		s.lockConn.Release()
		s.lockConn = nil
	}
	if s.db != nil {
		s.db.Close()
	}
}
func (s *PostgresStore) Persistent() bool { return true }

func ensureData(d *model.Data) {
	if d.Projects == nil {
		d.Projects = []model.Project{}
	}
	if d.Tasks == nil {
		d.Tasks = []model.Task{}
	}
	if d.Agents == nil {
		d.Agents = []model.Agent{}
	}
	if d.Approvals == nil {
		d.Approvals = []model.Approval{}
	}
	if d.Events == nil {
		d.Events = []model.Event{}
	}
	if d.Evidence == nil {
		d.Evidence = map[string][]model.CommandEvidence{}
	}
	if d.Settings.MaxParallel == 0 {
		d.Settings = model.DefaultSettings()
	}
}

func markUnknown(d *model.Data) {
	now := timeNow()
	for i := range d.Deployments {
		deployment := &d.Deployments[i]
		for j := range deployment.Operations {
			op := &deployment.Operations[j]
			if op.State == "running" {
				op.State, op.Error = "unknown", "control process restarted; reconcile the node receipt before continuing"
				deployment.Status, deployment.Error = "unknown", op.Error
			}
		}
	}
	for i := range d.ExecutionSlices {
		s := &d.ExecutionSlices[i]
		if s.Status == "queued" {
			s.Status = "interrupted"
			s.Error = "service restarted before native dispatch; execution was not started"
			s.FinishedAt = now
			s.EndRevision = d.Revision + 1
		} else if s.Status == "running" {
			s.Status = "unknown"
			s.Error = "service restarted; execution requires reconciliation"
		}
	}
	for i := range d.Tasks {
		switch d.Tasks[i].State {
		case model.TaskActive, model.TaskStopping:
			d.Tasks[i].State = model.TaskUnknown
			// A task waiting for a person keeps its reason: when no native run is
			// in doubt the engine restores it as it was.
			if d.Tasks[i].Phase != model.PhaseAwaitingInput && d.Tasks[i].Phase != model.PhaseAwaitingPlan {
				d.Tasks[i].Error = "service restarted while this task was running; reconcile before resuming"
			}
			d.Tasks[i].UpdatedAt = now
		}
	}
	for i := range d.Agents {
		if d.Agents[i].SessionMode == "direct" && d.Agents[i].Status == "queued" {
			// Dispatch is durably marked running before launching a process.
			// Queued direct inputs therefore never started and need no auto-retry.
			d.Agents[i].Status = "interrupted"
			d.Agents[i].Error = "service restarted before dispatch; send input to continue"
			d.Agents[i].FinishedAt = now
		}
		if d.Agents[i].Status == "running" || d.Agents[i].Status == "waiting" {
			d.Agents[i].Status = "unknown"
			d.Agents[i].Error = "service restarted; native run requires reconciliation"
			d.Agents[i].FinishedAt = now
		}
	}
}

// Kept as a variable to make restart tests deterministic without exposing a
// clock through the public store API.
var timeNow = func() time.Time { return time.Now().UTC() }

func cloneData(d model.Data) model.Data {
	b, _ := json.Marshal(d)
	var c model.Data
	_ = json.Unmarshal(b, &c)
	ensureData(&c)
	return c
}

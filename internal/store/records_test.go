package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"relay/internal/model"
	"testing"
	"time"
)

func TestRecordWritesDoNotRewriteHistory(t *testing.T) {
	dsn := os.Getenv("RELAY_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("requires dedicated PostgreSQL test database")
	}
	ctx := context.Background()
	s, err := NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d, err := s.WorkingSet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d.Projects = []model.Project{{ID: "incremental", Name: "One"}}
	d.Revision++
	for i := 1; i <= 2000; i++ {
		m := model.DiscussionMessage{ConversationID: "record-conversation", Sequence: i, ActorID: "owner", DiscussionInput: model.DiscussionInput{ID: fmt.Sprint(i), Text: "A retained message"}}
		d.RecordChanges = append(d.RecordChanges, Record{Collection: "discussion_messages", Key: composite(m.ConversationID, m.ID), Scope: m.ConversationID, Actor: m.ActorID, Sequence: i, Order: i, Body: mustRecordJSON(t, m)})
	}
	if err := s.Save(ctx, d, nil); err != nil {
		t.Fatal(err)
	}
	var before, after string
	if err := s.db.QueryRow(ctx, "SELECT xmin::text FROM relay_records WHERE collection='discussion_messages' AND key=$1", composite("record-conversation", "1")).Scan(&before); err != nil {
		t.Fatal(err)
	}
	d, err = s.WorkingSet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.DiscussionMessages) != 0 {
		t.Fatal("history loaded into working set")
	}
	d.Projects[0].Name = "Two"
	d.Revision++
	if err := s.Save(ctx, d, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(ctx, "SELECT xmin::text FROM relay_records WHERE collection='discussion_messages' AND key=$1", composite("record-conversation", "1")).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatal("unrelated save rewrote history")
	}
	rows, err := s.Records(ctx, Query{Collection: "discussion_messages", Scope: "record-conversation", After: 1995, Limit: 3})
	if err != nil || len(rows) != 3 || rows[0].Sequence != 1996 {
		t.Fatal(rows, err)
	}
	keys, err := s.Records(ctx, Query{Collection: "discussion_messages", Keys: []string{composite("record-conversation", "1998"), composite("record-conversation", "2999")}})
	if err != nil || len(keys) != 1 || keys[0].Sequence != 1998 {
		t.Fatal(keys, err)
	}
	unread, err := s.Records(ctx, Query{Collection: "discussion_messages", Scope: "record-conversation", After: 0, Limit: 2, Desc: true, UnreadBy: "member", Following: true})
	if err != nil || len(unread) != 2 || unread[0].Sequence != 2000 {
		t.Fatal("bounded latest unread", unread, err)
	}
	own, err := s.Records(ctx, Query{Collection: "discussion_messages", Scope: "record-conversation", After: 0, Limit: 2, Desc: true, UnreadBy: "owner", Following: true})
	if err != nil || len(own) != 0 {
		t.Fatal("own input in unread", own, err)
	}
	s.Close()
	s, err = NewPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d, err = s.WorkingSet(ctx)
	if err != nil || d.Projects[0].Name != "Two" {
		t.Fatal(d.Projects, err)
	}
	d.Revision++
	d.RecordChanges = []Record{{Collection: "discussion_messages", Scope: "record-conversation", DeleteScope: true}}
	if err := s.Save(ctx, d, nil); err != nil {
		t.Fatal(err)
	}
	rows, err = s.Records(ctx, Query{Collection: "discussion_messages", Scope: "record-conversation", After: 0})
	if err != nil || len(rows) != 0 {
		t.Fatal("scope delete", err, len(rows))
	}
}

func mustRecordJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMemoryRecordsReadOnlyRequestedKeys(t *testing.T) {
	created := time.Unix(1_700_000_000, 0).UTC()
	s := NewMemory(&model.Data{DiscussionMessages: []model.DiscussionMessage{
		{ConversationID: "c", Sequence: 1, ActorID: "owner", CreatedAt: created, DiscussionInput: model.DiscussionInput{ID: "a", Text: "a"}},
		{ConversationID: "c", Sequence: 2, ActorID: "owner", CreatedAt: created, DiscussionInput: model.DiscussionInput{ID: "b", Text: "b"}},
	}})
	rows, err := s.Records(context.Background(), Query{Collection: "discussion_messages", Keys: []string{composite("c", "b")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Key != composite("c", "b") {
		t.Fatalf("key read returned %v", rows)
	}
	none, err := s.Records(context.Background(), Query{Collection: "discussion_messages", Keys: []string{composite("c", "missing")}})
	if err != nil || len(none) != 0 {
		t.Fatalf("missing key read returned %v, %v", none, err)
	}
}

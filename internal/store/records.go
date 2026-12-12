package store

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"relay/internal/model"
)

// Records are platform data, not a second task/event engine. Large histories
// are read by scope; only pending changes join the next atomic platform save.
type Record = model.StoredRecord
type Query struct {
	Unsettled                bool
	Collection, Scope, Actor string
	// Keys restricts a read to specific record keys (for bounded point reads
	// such as this actor's visible notification receipts).
	Keys      []string
	UnreadBy  string
	Following bool
	After     int
	Limit     int
	Desc      bool
}
type RecordStore interface {
	WorkingSet(context.Context) (model.Data, error)
	Records(context.Context, Query) ([]Record, error)
	Record(context.Context, string, string) (*Record, error)
}

var histories = map[string]bool{"discussion_messages": true, "product_mutation_receipts": true, "project_tool_calls": true, "notification_reads": true}

func composite(parts ...string) string { b, _ := json.Marshal(parts); return string(b) }
func recordKey(collection string, value reflect.Value, index int) string {
	field := func(name string) string {
		f := value.FieldByName(name)
		if f.IsValid() {
			return fmt.Sprint(f.Interface())
		}
		return ""
	}
	switch collection {
	case "superagent_drafts", "superagent_approvals":
		return composite(field("ProjectID"), field("ID"))
	case "node_shares":
		return composite(field("NodeID"), field("ProjectID"))
	case "project_associations":
		return composite(field("WorkspaceID"), field("ProjectID"))
	case "conversation_follows":
		return composite(field("ConversationID"), field("ActorID"))
	case "discussion_messages":
		return composite(field("ConversationID"), field("ID"))
	case "product_mutation_receipts":
		return composite(field("Resource"), field("Version"))
	case "project_tool_calls":
		return composite(field("ProjectID"), field("TicketID"), field("ID"))
	case "notification_reads":
		return composite(field("ActorID"), field("ID"))
	}
	for _, name := range []string{"ID", "TokenHash", "CodeHash", "Code", "ProjectID"} {
		if id := field(name); id != "" {
			return id
		}
	}
	return strconv.Itoa(index)
}

func encodeRecords(data model.Data) (map[string]Record, error) {
	records := map[string]Record{}
	value := reflect.ValueOf(data)
	typ := value.Type()
	add := func(collection, key string, order int, value any) error {
		body, err := json.Marshal(value)
		if err != nil {
			return err
		}
		r := Record{Collection: collection, Key: key, Order: order, Body: body}
		switch v := value.(type) {
		case model.DiscussionMessage:
			r.Scope = v.ConversationID
			r.Sequence = v.Sequence
			r.Actor = v.ActorID
		case model.ProductMutationReceipt:
			r.Scope = v.Resource
			r.Sequence = v.Version
			r.Actor = v.ActorID
		case model.ProjectToolCall:
			r.Scope = v.ProjectID
			r.Actor = v.TicketID
		case model.NotificationRead:
			r.Scope = v.ActorID
		}
		records[composite(collection, key)] = r
		return nil
	}
	for i := 0; i < value.NumField(); i++ {
		f := value.Field(i)
		name := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if name == "-" || name == "revision" || name == "events" {
			continue
		}
		if f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.Struct {
			for j := 0; j < f.Len(); j++ {
				if err := add(name, recordKey(name, f.Index(j), j), j, f.Index(j).Interface()); err != nil {
					return nil, err
				}
			}
		} else if err := add(name, "value", 0, f.Interface()); err != nil {
			return nil, err
		}
	}
	return records, nil
}

func decodeRecords(records []Record, revision int64, working bool) (model.Data, error) {
	d := Empty()
	v := reflect.ValueOf(&d).Elem()
	fields := map[string]int{}
	for i := 0; i < v.NumField(); i++ {
		fields[strings.Split(v.Type().Field(i).Tag.Get("json"), ",")[0]] = i
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Collection != records[j].Collection {
			return records[i].Collection < records[j].Collection
		}
		return records[i].Order < records[j].Order
	})
	for _, r := range records {
		if working && histories[r.Collection] {
			continue
		}
		i, ok := fields[r.Collection]
		if !ok {
			continue
		}
		f := v.Field(i)
		if f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.Struct {
			item := reflect.New(f.Type().Elem())
			if err := json.Unmarshal(r.Body, item.Interface()); err != nil {
				return d, err
			}
			f.Set(reflect.Append(f, item.Elem()))
		} else if err := json.Unmarshal(r.Body, f.Addr().Interface()); err != nil {
			return d, err
		}
	}
	d.Revision = revision
	ensureData(&d)
	return d, nil
}

func sameRecord(a, b Record) bool {
	return a.Order == b.Order && a.Scope == b.Scope && a.Sequence == b.Sequence && a.Actor == b.Actor && bytes.Equal(a.Body, b.Body)
}
func selectRecords(records map[string]Record, q Query) []Record {
	result := []Record{}
	var keys map[string]bool
	if len(q.Keys) > 0 {
		keys = make(map[string]bool, len(q.Keys))
		for _, key := range q.Keys {
			keys[key] = true
		}
	}
	for _, r := range records {
		if keys != nil && !keys[r.Key] {
			continue
		}
		if r.Collection == q.Collection && (q.Scope == "" || r.Scope == q.Scope) && (q.Actor == "" || r.Actor == q.Actor) && r.Sequence > q.After {
			if q.Unsettled {
				var call model.ProjectToolCall
				if json.Unmarshal(r.Body, &call) != nil || (call.Status != "running" && call.Status != "unknown") {
					continue
				}
			}
			if q.UnreadBy != "" {
				var message model.DiscussionMessage
				if json.Unmarshal(r.Body, &message) != nil || message.ActorID == q.UnreadBy {
					continue
				}
				mentioned := false
				for _, id := range message.Mentions {
					mentioned = mentioned || id == q.UnreadBy
				}
				if !q.Following && !message.MentionAll && !mentioned {
					continue
				}
			}
			r.Body = bytes.Clone(r.Body)
			result = append(result, r)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Sequence != result[j].Sequence {
			if q.Desc {
				return result[i].Sequence > result[j].Sequence
			}
			return result[i].Sequence < result[j].Sequence
		}
		return result[i].Order < result[j].Order
	})
	if q.Limit > 0 && len(result) > q.Limit {
		result = result[:q.Limit]
	}
	return result
}

func (s *MemoryStore) WorkingSet(ctx context.Context) (model.Data, error) {
	d, err := s.Load(ctx)
	d.DiscussionMessages = nil
	d.ProductMutationReceipts = nil
	d.ProjectToolCalls = nil
	d.NotificationReads = nil
	return d, err
}
func (s *MemoryStore) Records(_ context.Context, q Query) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rs, err := encodeRecords(s.data)
	if err != nil {
		return nil, err
	}
	return selectRecords(rs, q), nil
}
func (s *MemoryStore) Record(ctx context.Context, c, k string) (*Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rs, err := encodeRecords(s.data)
	if err != nil {
		return nil, err
	}
	r, ok := rs[composite(c, k)]
	if !ok {
		return nil, nil
	}
	return &r, nil
}

func applyMemoryRecords(data *model.Data, previous model.Data) error {
	rs, err := encodeRecords(*data)
	if err != nil {
		return err
	}
	old, err := encodeRecords(previous)
	if err != nil {
		return err
	}
	for k, r := range old {
		if histories[r.Collection] {
			if _, exists := rs[k]; !exists {
				rs[k] = r
			}
		}
	}
	for _, r := range data.RecordChanges {
		if r.DeleteScope {
			for k, v := range rs {
				if v.Collection == r.Collection && v.Scope == r.Scope {
					delete(rs, k)
				}
			}
			continue
		}
		k := composite(r.Collection, r.Key)
		if r.Delete {
			delete(rs, k)
		} else {
			rs[k] = r
		}
	}
	all := make([]Record, 0, len(rs))
	for _, r := range rs {
		all = append(all, r)
	}
	next, err := decodeRecords(all, data.Revision, false)
	if err != nil {
		return err
	}
	next.Events = data.Events
	*data = next
	return nil
}

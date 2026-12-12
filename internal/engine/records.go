package engine

import (
	"context"
	"encoding/json"
	"relay/internal/model"
	"relay/internal/store"
	"sort"
)

func recordID(parts ...string) string { b, _ := json.Marshal(parts); return string(b) }
func (e *Engine) recordLocked(collection, key string, out any) (bool, error) {
	deletedScopes := map[string]bool{}
	for i := len(e.data.RecordChanges) - 1; i >= 0; i-- {
		r := e.data.RecordChanges[i]
		if r.Collection == collection && r.DeleteScope {
			deletedScopes[r.Scope] = true
			continue
		}
		if r.Collection == collection && r.Key == key {
			if r.Delete || deletedScopes[r.Scope] {
				return false, nil
			}
			return true, json.Unmarshal(r.Body, out)
		}
	}
	r, err := e.st.(store.RecordStore).Record(e.closeCtx, collection, key)
	if err != nil || r == nil || deletedScopes[r.Scope] {
		return false, err
	}
	return true, json.Unmarshal(r.Body, out)
}
func (e *Engine) recordsLocked(q store.Query) ([]store.Record, error) {
	// The engine lock orders a read with staged changes. Only changed records
	// live in the engine; settled history is owned and indexed by the store.
	pending := false
	for _, r := range e.data.RecordChanges {
		if r.Collection == q.Collection {
			pending = true
			break
		}
	}
	if !pending {
		return e.st.(store.RecordStore).Records(e.closeCtx, q)
	}
	limit := q.Limit
	if limit > 0 {
		q.Limit += len(e.data.RecordChanges)
	}
	rows, err := e.st.(store.RecordStore).Records(e.closeCtx, q)
	if err != nil {
		return nil, err
	}
	found := map[string]store.Record{}
	for _, r := range rows {
		found[r.Key] = r
	}
	var keys map[string]bool
	if len(q.Keys) > 0 {
		keys = make(map[string]bool, len(q.Keys))
		for _, key := range q.Keys {
			keys[key] = true
		}
	}
	for _, r := range e.data.RecordChanges {
		if r.Collection != q.Collection {
			continue
		}
		if keys != nil && !keys[r.Key] {
			continue
		}
		if r.DeleteScope {
			for k, v := range found {
				if v.Scope == r.Scope {
					delete(found, k)
				}
			}
			continue
		}
		delete(found, r.Key)
		visible := true
		if q.Unsettled && !r.Delete {
			var c model.ProjectToolCall
			visible = json.Unmarshal(r.Body, &c) == nil && (c.Status == "running" || c.Status == "unknown")
		}
		if q.UnreadBy != "" && !r.Delete {
			var m model.DiscussionMessage
			if json.Unmarshal(r.Body, &m) != nil {
				visible = false
			} else {
				mentioned := false
				for _, id := range m.Mentions {
					mentioned = mentioned || id == q.UnreadBy
				}
				visible = m.ActorID != q.UnreadBy && (q.Following || m.MentionAll || mentioned)
			}
		}
		if visible && !r.Delete && (q.Scope == "" || q.Scope == r.Scope) && (q.Actor == "" || q.Actor == r.Actor) && r.Sequence > q.After {
			found[r.Key] = r
		}
	}
	result := make([]store.Record, 0, len(found))
	for _, r := range found {
		result = append(result, r)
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
	if limit > 0 && len(result) > limit {
		result = result[:limit]
	}
	return result, nil
}
func (e *Engine) stageRecord(r store.Record) { e.data.RecordChanges = append(e.data.RecordChanges, r) }
func (e *Engine) stageDiscussion(m model.DiscussionMessage) {
	e.stageRecord(store.Record{Collection: "discussion_messages", Key: recordID(m.ConversationID, m.ID), Scope: m.ConversationID, Actor: m.ActorID, Sequence: m.Sequence, Order: m.Sequence, Body: mustJSON(m)})
}
func (e *Engine) discussionLatestLocked(id string) (int, error) {
	rows, err := e.recordsLocked(store.Query{Collection: "discussion_messages", Scope: id, After: 0, Limit: 1, Desc: true})
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	return rows[0].Sequence, nil
}
func (e *Engine) discussionRowsLocked(id string, after, limit int) ([]model.DiscussionMessage, error) {
	rows, err := e.recordsLocked(store.Query{Collection: "discussion_messages", Scope: id, After: after, Limit: limit})
	if err != nil {
		return nil, err
	}
	result := make([]model.DiscussionMessage, 0, len(rows))
	for _, r := range rows {
		var m model.DiscussionMessage
		if err := json.Unmarshal(r.Body, &m); err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, nil
}
func (e *Engine) toolCallsLocked(project, ticket string) ([]model.ProjectToolCall, error) {
	rows, err := e.recordsLocked(store.Query{Collection: "project_tool_calls", Scope: project, Actor: ticket, After: -1, Unsettled: true})
	if err != nil {
		return nil, err
	}
	out := []model.ProjectToolCall{}
	for _, r := range rows {
		var c model.ProjectToolCall
		if err := json.Unmarshal(r.Body, &c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}
func (e *Engine) stageTool(c model.ProjectToolCall) {
	e.stageRecord(store.Record{Collection: "project_tool_calls", Key: recordID(c.ProjectID, c.TicketID, c.ID), Scope: c.ProjectID, Actor: c.TicketID, Body: mustJSON(c)})
}

func workingSet(ctx context.Context, st store.Store) (model.Data, error) {
	return st.(store.RecordStore).WorkingSet(ctx)
}

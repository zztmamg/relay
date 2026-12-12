package store

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"

	"relay/internal/model"
)

func activityPage(events []model.Event, q model.ActivityQuery) model.ActivityPage {
	p := model.ActivityPage{Events: []model.Event{}, SnapshotRevision: q.Snapshot}
	if q.Limit < 1 || q.Limit > 100 {
		q.Limit = 50
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].Revision > events[j].Revision })
	p.HasMore = len(events) > q.Limit
	if p.HasMore {
		events = events[:q.Limit]
	}
	if len(events) > 0 {
		p.NextCursor = strconv.FormatInt(events[len(events)-1].Revision, 10)
	}
	for i := len(events) - 1; i >= 0; i-- {
		p.Events = append(p.Events, events[i])
	}
	return p
}

func (s *MemoryStore) Activity(_ context.Context, q model.ActivityQuery) (model.ActivityPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q.Snapshot <= 0 {
		q.Snapshot = s.data.Revision
	}
	events := []model.Event{}
	for _, ev := range s.journal {
		if ev.AgentID != q.AgentID || q.SliceID != "" && ev.SliceID != q.SliceID || ev.Revision > q.Snapshot || q.Before > 0 && ev.Revision >= q.Before || q.After > 0 && ev.Revision <= q.After {
			continue
		}
		events = append(events, ev)
	}
	// Copy details as well: callers cannot mutate the journal.
	raw, _ := json.Marshal(events)
	_ = json.Unmarshal(raw, &events)
	return activityPage(events, q), nil
}

func (s *PostgresStore) Activity(ctx context.Context, q model.ActivityQuery) (model.ActivityPage, error) {
	if q.Limit < 1 || q.Limit > 100 {
		q.Limit = 50
	}
	rows, err := s.db.Query(ctx, `SELECT id,revision,project_id,slice_id,task_id,agent_id,type,text,detail,created_at
 FROM relay_journal WHERE agent_id=$1 AND ($2='' OR slice_id=$2) AND revision<=$3
 AND ($4::bigint=0 OR revision<$4) AND ($5::bigint=0 OR revision>$5)
 ORDER BY revision DESC LIMIT $6`, q.AgentID, q.SliceID, q.Snapshot, q.Before, q.After, q.Limit+1)
	if err != nil {
		return model.ActivityPage{}, err
	}
	defer rows.Close()
	events := []model.Event{}
	for rows.Next() {
		var ev model.Event
		var detail []byte
		if err = rows.Scan(&ev.ID, &ev.Revision, &ev.ProjectID, &ev.SliceID, &ev.TaskID, &ev.AgentID, &ev.Type, &ev.Text, &detail, &ev.CreatedAt); err != nil {
			return model.ActivityPage{}, err
		}
		if len(detail) > 0 {
			if err = json.Unmarshal(detail, &ev.Detail); err != nil {
				return model.ActivityPage{}, err
			}
		}
		events = append(events, ev)
	}
	if err = rows.Err(); err != nil {
		return model.ActivityPage{}, err
	}
	return activityPage(events, q), nil
}

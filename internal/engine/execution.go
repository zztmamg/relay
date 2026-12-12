package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"relay/internal/model"
)

func boundedDisplay(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	s = s[:limit]
	// Preserve valid UTF-8 in API strings without changing ordinary content.
	return strings.ToValidUTF8(s, ""), true
}

func (e *Engine) executionLocked(id string) *model.ExecutionSlice {
	for i := range e.data.ExecutionSlices {
		if e.data.ExecutionSlices[i].ID == id {
			return &e.data.ExecutionSlices[i]
		}
	}
	return nil
}

func (e *Engine) canReadAgentLocked(actor model.Actor, id string) error {
	if !actor.IsOwner() && actor.Role != model.RoleMember {
		return ErrForbidden
	}
	a := e.agent(id)
	if a == nil {
		return ErrNotFound
	}
	if a.ProjectID != "" && !e.canAccessProjectLocked(e.canonicalActorLocked(actor), a.ProjectID) {
		return ErrNotFound
	}
	if a.TaskID != "" && e.task(a.TaskID) == nil {
		return ErrNotFound
	}
	if a.SessionMode == "coordinator" && a.ProjectID == "" {
		actorID := e.canonicalActorLocked(actor).ID
		for _, c := range e.data.Coordinations {
			owns := c.AgentID == id
			if !owns {
				for _, input := range e.data.CoordinationInputs {
					if input.AgentID == id && input.ContextID == c.ID {
						owns = true
						break
					}
				}
			}
			if owns && c.ProjectID == "" {
				if c.ActorID == actorID {
					return nil
				}
				return ErrForbidden
			}
		}
		// Rotation may leave an Agent without a retained input. Absence of
		// provenance does not grant access to another person's old WSS.
		return ErrForbidden
	}
	return nil
}
func (e *Engine) visibleExecutionsLocked(actor model.Actor) []model.ExecutionSlice {
	out := []model.ExecutionSlice{}
	for _, s := range e.data.ExecutionSlices {
		if e.canReadAgentLocked(actor, s.AgentID) == nil {
			out = append(out, s)
		}
	}
	if len(out) > 300 {
		out = out[len(out)-300:]
	}
	// State callers receive immutable copies, including nested provenance IDs.
	b, _ := json.Marshal(out)
	_ = json.Unmarshal(b, &out)
	return out
}
func (e *Engine) AgentExecutions(actor model.Actor, id string, before int64, limit int, snapshots ...int64) (model.ExecutionPage, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if err := e.canReadAgentLocked(actor, id); err != nil {
		return model.ExecutionPage{}, err
	}
	if limit < 1 || limit > 100 {
		limit = 50
	}
	snapshot := e.data.Revision
	if len(snapshots) > 0 && snapshots[0] != 0 {
		snapshot = snapshots[0]
	}
	if snapshot < 0 || snapshot > e.data.Revision {
		return model.ExecutionPage{}, ErrBadRequest
	}
	p := model.ExecutionPage{Slices: []model.ExecutionSlice{}, SnapshotRevision: snapshot}
	for i := len(e.data.ExecutionSlices) - 1; i >= 0; i-- {
		s := e.data.ExecutionSlices[i]
		if s.AgentID != id || s.StartRevision > snapshot || before > 0 && s.StartRevision >= before {
			continue
		}
		if len(p.Slices) == limit {
			p.HasMore = true
			break
		}
		p.Slices = append(p.Slices, s)
		p.NextCursor = strconv.FormatInt(s.StartRevision, 10)
	}
	b, _ := json.Marshal(p)
	_ = json.Unmarshal(b, &p)
	return p, nil
}
func (e *Engine) AgentActivity(ctx context.Context, actor model.Actor, q model.ActivityQuery) (model.ActivityPage, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if err := e.canReadAgentLocked(actor, q.AgentID); err != nil {
		return model.ActivityPage{}, err
	}
	if q.SliceID != "" {
		s := e.executionLocked(q.SliceID)
		if s == nil || s.AgentID != q.AgentID {
			return model.ActivityPage{}, ErrNotFound
		}
	}
	if q.Snapshot == 0 {
		q.Snapshot = e.data.Revision
	}
	if q.Snapshot < 0 || q.Snapshot > e.data.Revision || q.Before < 0 || q.After < 0 {
		return model.ActivityPage{}, fmt.Errorf("%w: invalid activity revision", ErrBadRequest)
	}
	return e.st.Activity(ctx, q)
}

package engine

import (
	"relay/internal/model"
)

func (e *Engine) visibleCoordinationsLocked(actor model.Actor) []model.Coordination {
	out := []model.Coordination{}
	for _, c := range e.data.Coordinations {
		if c.ProjectID != "" || c.ActorID == actor.ID {
			c.Checkpoint = nil
			out = append(out, c)
		}
	}
	return out
}
func (e *Engine) visibleDelegationsLocked(actor model.Actor) []model.Delegation {
	out := []model.Delegation{}
	for _, d := range e.data.Delegations {
		if d.Actor.ID != actor.ID {
			d.ContextID = ""
			d.AuthorityID = ""
		}
		d.TaskIDs = append([]string{}, d.TaskIDs...)
		out = append(out, d)
	}
	return out
}
func (e *Engine) visibleReportsLocked(actor model.Actor) []model.CoordinationReport {
	out := []model.CoordinationReport{}
	for _, r := range e.data.CoordinationReports {
		if r.ContextID != "" {
			c := e.coordinationLocked(r.ContextID)
			if c == nil || c.ActorID != actor.ID {
				continue
			}
		}
		r.Detail = ""
		out = append(out, r)
	}
	if len(out) > 100 {
		return out[len(out)-100:]
	}
	return out
}

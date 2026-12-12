package engine

import "relay/internal/model"

// LiveChanges contains only the bounded, authorized invalidation journal.
// SSE never constructs a full platform snapshot for a message receipt.
type LiveChanges struct {
	Revision       int64
	Events         []model.Event
	Gap            bool
	Health         model.IMHealth
	DatabaseFailed bool
}

func (e *Engine) LiveChanges(actor model.Actor, after int64) LiveChanges {
	e.mu.RLock()
	defer e.mu.RUnlock()
	actor = e.canonicalActorLocked(actor)
	result := LiveChanges{Revision: e.data.Revision, Health: e.im, DatabaseFailed: e.persistErr != nil}
	if len(e.data.Events) > 0 && after >= 0 && after < e.data.Events[0].Revision-1 {
		result.Gap = true
	}
	for _, event := range e.data.Events {
		if event.Revision <= after {
			continue
		}
		switch event.Type {
		case "project_members_changed", "project_member_changed", "project_deleted", "project_access_changed":
			result.Gap = true
		}
		detail, _ := event.Detail.(map[string]any)
		if private, _ := detail["private"].(bool); private && detail["actor"] != actor.ID {
			continue
		}
		if event.ProjectID != "" && event.Type != "project_deleted" && !e.canAccessProjectLocked(actor, event.ProjectID) {
			continue
		}
		if event.AgentID != "" && e.canReadAgentLocked(actor, event.AgentID) != nil {
			continue
		}
		if event.TaskID != "" {
			t := e.task(event.TaskID)
			if t == nil || !e.canAccessProjectLocked(actor, t.ProjectID) {
				continue
			}
		}
		result.Events = append(result.Events, event)
	}
	return result
}

package engine

import (
	"context"
)

func (e *Engine) projectGroupResult(ctx context.Context, id, conversation, step string, operationErr error) (any, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	groupStatus := step
	if groupStatus == "" {
		groupStatus = "not_started"
	}
	if step == "completed" {
		groupStatus = "bound"
	}
	for _, binding := range e.data.GroupBindings {
		if binding.ProjectID == id && binding.ConversationID == conversation {
			groupStatus = "bound"
		}
	}
	message := ""
	if operationErr != nil {
		message = operationErr.Error()
	}
	for i := range e.data.ProjectInitializations {
		j := &e.data.ProjectInitializations[i]
		if j.ProjectID == id {
			j.GroupStatus, j.GroupError = groupStatus, message
		}
	}
	p := e.projectLocked(id)
	handoff, delegationID := "not_started", ""
	if p.Brief != nil && p.Brief.DelegationID != "" {
		delegationID = p.Brief.DelegationID
		if d := e.delegationLocked(delegationID); d != nil {
			handoff = d.Status
		}
	}
	status := "completed"
	if operationErr != nil {
		status = "blocked"
	}
	if err := e.commitLocked(ctx, "", "", "project_group_progress", "Project group setup state recorded", map[string]any{"project_id": id, "group_status": groupStatus, "handoff_status": handoff}); err != nil {
		return nil, err
	}
	return map[string]any{"project_id": id, "conversation_id": conversation, "status": status, "repository_status": "completed", "group_status": groupStatus, "notification_status": step, "handoff_status": handoff, "delegation_id": delegationID, "error": message}, nil
}

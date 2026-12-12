package engine

import (
	"encoding/json"
	"relay/internal/model"
)

// History endpoints and the live state window share the same visibility.
// Otherwise a private WSS transcript hidden in pagination could still leak
// through /state, including events rebuilt from deleted objects on restart.
func (e *Engine) visibleExecutionStateLocked(actor model.Actor) ([]model.Agent, []model.Message, []model.Event, []model.Approval) {
	agents := []model.Agent{}
	messages := []model.Message{}
	events := []model.Event{}
	approvals := []model.Approval{}
	allowed := map[string]bool{}
	for _, a := range e.data.Agents {
		if e.canReadAgentLocked(actor, a.ID) == nil {
			allowed[a.ID] = true
			agents = append(agents, a)
		}
	}
	visible := func(agent, task, project string) bool {
		if agent != "" && !allowed[agent] {
			return false
		}
		if task != "" {
			t := e.task(task)
			if t == nil || !e.canAccessProjectLocked(actor, t.ProjectID) {
				return false
			}
		}
		if project != "" && !e.canAccessProjectLocked(actor, project) {
			return false
		}
		return true
	}
	for _, m := range e.data.Messages {
		if visible(m.AgentID, m.TaskID, "") {
			messages = append(messages, m)
		}
	}
	for _, ev := range e.data.Events {
		detail, _ := ev.Detail.(map[string]any)
		if private, _ := detail["private"].(bool); private && detail["actor"] != actor.ID {
			continue
		}
		if visible(ev.AgentID, ev.TaskID, ev.ProjectID) {
			events = append(events, ev)
		}
	}
	for _, a := range e.data.Approvals {
		if visible(a.AgentID, a.TaskID, "") {
			approvals = append(approvals, a)
		}
	}
	return cloneAgents(agents), cloneMessages(messages), cloneEvents(events), cloneApprovals(approvals)
}

// Resolve object references before a compatibility command accesses files or
// models. Web and IM use this same service-level admission check.
func (e *Engine) commandProjectAccessLocked(actor model.Actor, cmd model.Command) error {
	var in struct {
		ProjectID      string `json:"project_id"`
		ProjectIDCamel string `json:"projectId"`
		TaskID         string `json:"task_id"`
		AgentID        string `json:"agent_id"`
		ApprovalID     string `json:"approval_id"`
		ContextID      string `json:"context_id"`
	}
	if err := json.Unmarshal(mustJSON(cmd.Payload), &in); err != nil {
		return nil
	}
	projects := []string{in.ProjectID, in.ProjectIDCamel}
	if t := e.task(in.TaskID); t != nil {
		projects = append(projects, t.ProjectID)
	}
	if a := e.agent(in.AgentID); a != nil {
		if err := e.canReadAgentLocked(actor, a.ID); err != nil {
			return err
		}
		projects = append(projects, a.ProjectID)
	}
	for _, a := range e.data.Approvals {
		if a.ID == in.ApprovalID {
			if t := e.task(a.TaskID); t != nil {
				projects = append(projects, t.ProjectID)
			}
		}
	}
	if c := e.coordinationLocked(in.ContextID); c != nil {
		if c.ProjectID == "" && c.ActorID != actor.ID {
			return ErrNotFound
		}
		projects = append(projects, c.ProjectID)
	}
	for _, project := range projects {
		if project != "" && !e.canAccessProjectLocked(actor, project) {
			return ErrNotFound
		}
	}
	return nil
}

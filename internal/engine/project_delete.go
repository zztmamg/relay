package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

// Do not hold the Go aggregate lock over the runtime call: the private DSH
// endpoint checks current platform access through this same Engine.
func (e *Engine) projectDelete(ctx context.Context, actor model.Actor, raw any) (any, error) {
	e.mu.Lock()
	actor = e.canonicalActorLocked(actor)
	_, err := e.projectDeleteCheckedLocked(ctx, actor, raw, true)
	client := e.superagent
	requiresRuntime := client != nil || e.data.Orchestration.NewTasks == model.EngineDSH
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var unconfirmedStops json.RawMessage
	if requiresRuntime {
		if client == nil {
			return nil, ErrUnavailable
		}
		var in struct {
			ID string `json:"id"`
		}
		_ = decode(raw, &in)
		result, err := client.Request(ctx, actor, "DELETE", "/v1/projects/"+url.PathEscape(in.ID), nil)
		if err != nil {
			kind := ErrUnavailable
			var remote *superagent.Error
			if errors.As(err, &remote) {
				switch remote.Status {
				case 400:
					kind = ErrBadRequest
				case 403:
					kind = ErrForbidden
				case 404:
					kind = ErrNotFound
				case 409:
					kind = ErrConflict
				}
			}
			return nil, fmt.Errorf("%w: %s", kind, err)
		}
		var receipt struct {
			ID               string          `json:"id"`
			Deleted          bool            `json:"deleted"`
			UnconfirmedStops json.RawMessage `json:"unconfirmedStops"`
		}
		if json.Unmarshal(result, &receipt) != nil || receipt.ID != in.ID || !receipt.Deleted {
			return nil, fmt.Errorf("%w: runtime did not confirm project closure", ErrConflict)
		}
		unconfirmedStops = receipt.UnconfirmedStops
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	value, err := e.projectDeleteLocked(ctx, e.canonicalActorLocked(actor), raw)
	if result, ok := value.(map[string]any); ok && len(unconfirmedStops) > 0 {
		result["unconfirmedStops"] = unconfirmedStops
	}
	return value, err
}

// Delete Relay's project state as one aggregate update. Repositories and
// external groups are separate resources; this command only unbinds the group.
func (e *Engine) projectDeleteLocked(ctx context.Context, actor model.Actor, raw any) (any, error) {
	return e.projectDeleteCheckedLocked(ctx, actor, raw, false)
}

func (e *Engine) projectDeleteCheckedLocked(ctx context.Context, actor model.Actor, raw any, checkOnly bool) (any, error) {
	if !actor.IsOwner() {
		return nil, ErrForbidden
	}
	if e.closed || e.persistErr != nil {
		return nil, ErrUnavailable
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := decode(raw, &in); err != nil {
		return nil, bad(err)
	}
	p := e.projectLocked(in.ID)
	if p.ID == "" {
		return nil, ErrNotFound
	}
	for _, d := range e.data.Deployments {
		if d.Manifest.ProjectID != p.ID {
			continue
		}
		if e.deploymentRunning[d.ID] != nil || d.Status == "unknown" || d.Status == "running" || d.Status == "preparing" ||
			d.Receipt != nil && (d.Receipt.State == "unknown" || d.Receipt.State == "running" || d.Receipt.MigrationDirty) {
			return nil, fmt.Errorf("%w: project deployment or migration is still running or unreconciled", ErrConflict)
		}
	}
	calls, err := e.toolCallsLocked(p.ID, "")
	if err != nil {
		return nil, err
	}
	for _, call := range calls {
		if call.ProjectID == p.ID && (call.Status == "running" || call.Status == "unknown") {
			return nil, fmt.Errorf("%w: project MCP operation is still running or unreconciled", ErrConflict)
		}
	}
	tasks, agents, contexts, inputs, delegations := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, t := range e.data.Tasks {
		if t.ProjectID != p.ID {
			continue
		}
		if e.running[t.ID] != nil || t.State == model.TaskUnknown || t.State == model.TaskStopping ||
			(t.State == model.TaskActive && t.Phase != model.PhaseAwaitingInput && t.Phase != model.PhaseAwaitingPlan) {
			return nil, fmt.Errorf("%w: project task is still running or unreconciled", ErrConflict)
		}
		tasks[t.ID] = true
	}
	for _, c := range e.data.Coordinations {
		if c.ProjectID == p.ID {
			contexts[c.ID], agents[c.AgentID] = true, true
		}
	}
	for _, a := range e.data.Agents {
		if a.ProjectID != p.ID && !tasks[a.TaskID] && !agents[a.ID] {
			continue
		}
		if e.direct[a.ID] != nil || a.Status == "running" || a.Status == "queued" || a.Status == "unknown" || e.runner != nil && e.runner.Active(a.ID) {
			return nil, fmt.Errorf("%w: project agent is still running or unreconciled", ErrConflict)
		}
		agents[a.ID] = true
	}
	for key, queue := range e.messageQueues {
		if (tasks[key] || agents[key]) && (queue.running || len(queue.pending) > 0) {
			return nil, fmt.Errorf("%w: project message delivery is still pending", ErrConflict)
		}
	}
	for _, approval := range e.data.Approvals {
		if !tasks[approval.TaskID] && !agents[approval.AgentID] {
			continue
		}
		for _, waiter := range e.waiters {
			if waiter.approvalID == approval.ID {
				return nil, fmt.Errorf("%w: project approval has an active waiter", ErrConflict)
			}
		}
	}
	for _, d := range e.data.Delegations {
		if d.ProjectID == p.ID || contexts[d.ProjectContextID] {
			delegations[d.ID] = true
		}
	}
	for _, input := range e.data.CoordinationInputs {
		if !contexts[input.ContextID] && !delegations[input.DelegationID] {
			continue
		}
		if input.Status == "running" || input.Status == "unknown" {
			return nil, fmt.Errorf("%w: project input is still running or unreconciled", ErrConflict)
		}
		inputs[input.ID] = true
	}
	if checkOnly {
		return nil, nil
	}
	// The Wiki directory stays on its node; only Relay's pointer to it goes.
	e.data.WikiConfigs = slices.DeleteFunc(e.data.WikiConfigs, func(c model.WikiConfig) bool { return c.ProjectID == p.ID })
	e.data.SuperagentDrafts = slices.DeleteFunc(e.data.SuperagentDrafts, func(d model.SuperagentDraft) bool { return d.ProjectID == p.ID })
	e.dropProductProjectLocked(p.ID)
	// Keep only non-executable tombstones for old idempotency keys: a retry
	// must not report a deleted project as successful or recreate it.
	for i := range e.data.ProjectInitializations {
		j := &e.data.ProjectInitializations[i]
		if j.ProjectID == p.ID {
			j.Status, j.Error = "deleted", "项目已由所有者删除，原创建请求不可重放"
			j.GroupStatus, j.GroupError = "unbound", ""
			j.SourceInputID, j.References = "", nil
		}
	}
	for i := range e.data.CoordinationReceipts {
		r := &e.data.CoordinationReceipts[i]
		inputID, _, _ := strings.Cut(r.Key, ":")
		var result struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(r.Result, &result)
		if inputs[inputID] || result.ID == p.ID || tasks[result.ID] {
			r.Result, r.Error = nil, "项目已由所有者删除，原操作不可重放"
		}
	}
	for taskID := range tasks {
		e.invalidateTaskIntakesLocked(taskID, "project deleted")
	}
	e.data.TaskIntakes = slices.DeleteFunc(e.data.TaskIntakes, func(x model.TaskIntake) bool { return tasks[x.TaskID] })
	e.data.ExecutionSlices = slices.DeleteFunc(e.data.ExecutionSlices, func(x model.ExecutionSlice) bool { return x.ProjectID == p.ID || tasks[x.TaskID] || agents[x.AgentID] })
	e.data.Projects = slices.DeleteFunc(e.data.Projects, func(x model.Project) bool { return x.ID == p.ID })
	e.data.ChangeComments = slices.DeleteFunc(e.data.ChangeComments, func(x model.ChangeComment) bool { return tasks[x.TaskID] })
	e.data.Tasks = slices.DeleteFunc(e.data.Tasks, func(x model.Task) bool { return tasks[x.ID] })
	e.data.Agents = slices.DeleteFunc(e.data.Agents, func(x model.Agent) bool { return agents[x.ID] })
	e.data.Subtasks = slices.DeleteFunc(e.data.Subtasks, func(x model.Subtask) bool { return tasks[x.TaskID] })
	e.data.Approvals = slices.DeleteFunc(e.data.Approvals, func(x model.Approval) bool { return tasks[x.TaskID] || agents[x.AgentID] })
	e.data.Messages = slices.DeleteFunc(e.data.Messages, func(x model.Message) bool { return tasks[x.TaskID] || agents[x.AgentID] })
	e.data.Events = slices.DeleteFunc(e.data.Events, func(x model.Event) bool { return x.ProjectID == p.ID || tasks[x.TaskID] || agents[x.AgentID] })
	e.data.Coordinations = slices.DeleteFunc(e.data.Coordinations, func(x model.Coordination) bool { return contexts[x.ID] })
	e.data.CoordinationInputs = slices.DeleteFunc(e.data.CoordinationInputs, func(x model.CoordinationInput) bool { return inputs[x.ID] })
	e.data.GroupBindings = slices.DeleteFunc(e.data.GroupBindings, func(x model.GroupBinding) bool { return x.ProjectID == p.ID })
	e.data.Delegations = slices.DeleteFunc(e.data.Delegations, func(x model.Delegation) bool { return delegations[x.ID] })
	e.data.DelegationActions = slices.DeleteFunc(e.data.DelegationActions, func(x model.DelegationAction) bool { return delegations[x.DelegationID] || inputs[x.InputID] })
	e.data.CoordinationReports = slices.DeleteFunc(e.data.CoordinationReports, func(x model.CoordinationReport) bool {
		return x.ProjectID == p.ID || tasks[x.TaskID] || contexts[x.ContextID] || delegations[x.DelegationID]
	})
	for id := range tasks {
		delete(e.data.Evidence, id)
		delete(e.messageQueues, id)
	}
	for id := range agents {
		delete(e.messageQueues, id)
	}
	return map[string]any{"ok": true, "id": p.ID}, e.commitLocked(ctx, "", "", "project_deleted", "Project and related Relay state deleted by owner", map[string]any{"id": p.ID, "actor": actor.ID, "tasks": len(tasks), "agents": len(agents), "contexts": len(contexts)})
}

// Delete project-owned product records while leaving private Chats and their
// independent history intact. The project and task lifecycle stay in the
// existing Super-agent runtime.
func (e *Engine) dropProductProjectLocked(project string) {
	conversations := map[string]bool{}
	for _, c := range e.data.Conversations {
		if c.ProjectID == project && (c.Kind == "task" || c.Kind == "project_group" || c.Kind == "project_assistant") {
			conversations[c.ID] = true
		}
	}
	e.data.Conversations = slices.DeleteFunc(e.data.Conversations, func(c model.Conversation) bool { return conversations[c.ID] })
	for id := range conversations {
		e.stageRecord(store.Record{Collection: "discussion_messages", Scope: id, DeleteScope: true})
	}
	e.stageRecord(store.Record{Collection: "project_tool_calls", Scope: project, DeleteScope: true})
	e.data.ConversationFollows = slices.DeleteFunc(e.data.ConversationFollows, func(f model.ConversationFollow) bool { return conversations[f.ConversationID] })
	e.data.ProjectAssociations = slices.DeleteFunc(e.data.ProjectAssociations, func(a model.ProjectAssociation) bool { return a.ProjectID == project })
	e.stageRecord(store.Record{Collection: "product_mutation_receipts", Scope: "project/" + project, DeleteScope: true})
	for _, node := range e.data.NodeShares {
		if node.ProjectID != project {
			continue
		}
		e.stageRecord(store.Record{Collection: "product_mutation_receipts", Scope: "node-share/" + node.NodeID + "/" + project, DeleteScope: true})
	}
	e.data.NodeShares = slices.DeleteFunc(e.data.NodeShares, func(s model.NodeShare) bool { return s.ProjectID == project })
	e.data.NodeAccessRequests = slices.DeleteFunc(e.data.NodeAccessRequests, func(r model.NodeAccessRequest) bool { return r.ProjectID == project })
}

// Older project deletion did not remove its product projections. This owner
// operation only cleans records of a project which is already absent.
func (e *Engine) purgeDeletedProjectLocked(ctx context.Context, actor model.Actor, raw any) (any, error) {
	if !actor.IsOwner() {
		return nil, ErrForbidden
	}
	if e.closed || e.persistErr != nil {
		return nil, ErrUnavailable
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := decode(raw, &in); err != nil || !draftIDPattern.MatchString(in.ID) {
		return nil, ErrBadRequest
	}
	if e.projectLocked(in.ID).ID != "" {
		return nil, ErrConflict
	}
	e.dropProductProjectLocked(in.ID)
	e.data.Events = slices.DeleteFunc(e.data.Events, func(event model.Event) bool { return event.ProjectID == in.ID })
	return map[string]any{"ok": true, "id": in.ID}, e.commitLocked(ctx, "", "", "deleted_project_data_purged", "Deleted project product records purged", map[string]any{"id": in.ID, "actor": actor.ID})
}

func (e *Engine) visibleProjectInitializationsLocked() []model.ProjectInitialization {
	return slices.DeleteFunc(append([]model.ProjectInitialization{}, e.data.ProjectInitializations...), func(j model.ProjectInitialization) bool { return j.Status == "deleted" })
}

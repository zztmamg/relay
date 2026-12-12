package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"relay/internal/localconfig"
	"relay/internal/mcpbridge"
	"relay/internal/model"
	"relay/internal/native"
)

type ProjectToolCatalog struct {
	Tools   []mcpbridge.BoundTool    `json:"tools"`
	Servers []mcpbridge.ServerReport `json:"servers"`
}

type ProjectToolInput struct {
	ID          string          `json:"id"`
	PlanVersion int             `json:"plan_version"`
	ServerID    string          `json:"server_id"`
	Revision    int64           `json:"revision"`
	Name        string          `json:"name"`
	Arguments   json.RawMessage `json:"arguments"`
}

func (e *Engine) projectToolAllowed(project, server string, revision int64, role string) bool {
	e.mu.RLock()
	valid := !e.closed && e.persistErr == nil && e.projectLocked(project).ID != ""
	e.mu.RUnlock()
	return valid && e.connections != nil && e.connections.MCPAllowed(project, server, revision, role)
}

func (e *Engine) openSuperagentTools(ctx context.Context, project, ticket string, configs []localconfig.MCPServer) (*mcpbridge.Session, error) {
	// The confirmed DSH deployment trusts root execution. This authorizes
	// managed credentials without claiming that root cannot read them; native
	// sandbox flags do not establish DSH isolation. Live scope checks remain.
	return mcpbridge.Open(ctx, mcpbridge.Scope{SessionID: "worker:" + ticket, ProjectIDs: []string{project}, Role: "worker", TrustedExecution: true}, configs, e.projectToolAllowed)
}

func (e *Engine) SuperagentToolCatalog(ctx context.Context, project, ticket string) (ProjectToolCatalog, error) {
	result := ProjectToolCatalog{Tools: []mcpbridge.BoundTool{}, Servers: []mcpbridge.ServerReport{}}
	e.mu.RLock()
	valid := !e.closed && e.persistErr == nil && e.projectLocked(project).ID != ""
	e.mu.RUnlock()
	if !valid {
		return result, ErrNotFound
	}
	if e.connections == nil {
		return result, nil
	}
	session, err := e.openSuperagentTools(ctx, project, ticket, e.connections.MCPSnapshot([]string{project}))
	if err != nil {
		return result, err
	}
	defer session.Close()
	result.Tools, result.Servers = session.BoundTools(), session.Reports()
	return result, nil
}

func (e *Engine) CallSuperagentTool(ctx context.Context, project, ticket string, input ProjectToolInput) (json.RawMessage, error) {
	if !draftIDPattern.MatchString(input.ID) || !draftIDPattern.MatchString(input.ServerID) || input.Revision < 1 || input.PlanVersion < 1 || len(input.Arguments) > 1<<20 {
		return nil, ErrBadRequest
	}
	var arguments map[string]any
	if json.Unmarshal(input.Arguments, &arguments) != nil || arguments == nil {
		return nil, ErrBadRequest
	}
	canonical, _ := json.Marshal(arguments)
	if _, err := e.deploymentTask(ctx, project, ticket, input.PlanVersion); err != nil {
		return nil, err
	}
	if !e.projectToolAllowed(project, input.ServerID, input.Revision, "worker") {
		return nil, ErrForbidden
	}
	// Consult receipts before opening a new connection. A lost response does
	// not cause a second external tool call, even after a process restart.
	e.mu.RLock()
	calls, readErr := e.toolCallsLocked(project, ticket)
	var prior model.ProjectToolCall
	found, lookupErr := e.recordLocked("project_tool_calls", recordID(project, ticket, input.ID), &prior)
	if lookupErr != nil {
		e.mu.RUnlock()
		return nil, lookupErr
	}
	if found {
		calls = append(calls, prior)
	}
	if readErr != nil {
		e.mu.RUnlock()
		return nil, readErr
	}
	for _, call := range calls {
		if unresolvedProjectTool(call, project, ticket, input, canonical) && call.ID != input.ID {
			e.mu.RUnlock()
			return nil, fmt.Errorf("%w: the same MCP operation has a pending or unknown result; changing its ID cannot replay it", ErrConflict)
		}
		if call.ProjectID == project && call.TicketID == ticket && call.ID == input.ID {
			e.mu.RUnlock()
			if call.PlanVersion != input.PlanVersion || call.ServerID != input.ServerID || call.Revision != input.Revision || call.Name != input.Name || string(call.Arguments) != string(canonical) {
				return nil, fmt.Errorf("%w: MCP call identity belongs to different input or version", ErrConflict)
			}
			if call.Status == "completed" || call.Status == "failed" {
				return append(json.RawMessage(nil), call.Result...), nil
			}
			return nil, fmt.Errorf("%w: MCP call is pending or unknown; inspect the external result before new work", ErrConflict)
		}
	}
	e.mu.RUnlock()
	configs := []localconfig.MCPServer{}
	for _, config := range e.connections.MCPSnapshot([]string{project}) {
		if config.ID == input.ServerID && config.Revision == input.Revision {
			configs = append(configs, config)
		}
	}
	session, err := e.openSuperagentTools(ctx, project, ticket, configs)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	known := false
	for _, tool := range session.Definitions() {
		if tool.Name == input.Name {
			known = true
		}
	}
	if !known {
		return nil, fmt.Errorf("%w: MCP tool is unavailable in this project configuration", ErrConflict)
	}
	// Discovery may take time. Recheck the current plan before dispatch.
	if _, err := e.deploymentTask(ctx, project, ticket, input.PlanVersion); err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.closed || e.persistErr != nil || e.projectLocked(project).ID == "" {
		e.mu.Unlock()
		return nil, ErrUnavailable
	}
	calls, readErr = e.toolCallsLocked(project, ticket)
	found, lookupErr = e.recordLocked("project_tool_calls", recordID(project, ticket, input.ID), &prior)
	if lookupErr != nil {
		e.mu.Unlock()
		return nil, lookupErr
	}
	if found {
		calls = append(calls, prior)
	}
	if readErr != nil {
		e.mu.Unlock()
		return nil, readErr
	}
	for _, call := range calls {
		if call.ProjectID == project && call.TicketID == ticket && call.ID == input.ID || unresolvedProjectTool(call, project, ticket, input, canonical) {
			e.mu.Unlock()
			return nil, fmt.Errorf("%w: MCP call already admitted; read its result with the same input", ErrConflict)
		}
	}
	call := &model.ProjectToolCall{ID: input.ID, ProjectID: project, TicketID: ticket,
		PlanVersion: input.PlanVersion, ServerID: input.ServerID, Revision: input.Revision, Name: input.Name, Arguments: canonical, Status: "running", UpdatedAt: now()}
	e.stageTool(*call)
	err = e.commitEventLocked(ctx, &model.Event{ID: newID("evt"), ProjectID: project, Type: "superagent_tool_started", Text: "Project MCP call admitted", CreatedAt: now(), Detail: map[string]any{"id": input.ID, "ticket_id": ticket, "server_id": input.ServerID, "revision": input.Revision}})
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	result, callErr := session.Call(ctx, native.ToolCall{ID: input.ID, Name: input.Name, Arguments: canonical})
	e.mu.Lock()
	defer e.mu.Unlock()
	call.UpdatedAt, call.Result = now(), result
	if callErr != nil {
		call.Status, call.Error = "unknown", callErr.Error()
		var detail *mcpbridge.CallError
		if errors.As(callErr, &detail) && (detail.Status == "forbidden" || detail.Status == "cancelled") {
			call.Status = "failed"
			call.Result, _ = json.Marshal(map[string]any{"status": "failed", "is_error": true, "content": []map[string]string{{"type": "text", "text": detail.Error()}}})
		}
	} else {
		var receipt struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(result, &receipt) != nil || receipt.Status != "completed" && receipt.Status != "failed" {
			call.Status, call.Error = "unknown", "MCP returned an invalid receipt"
		} else {
			call.Status = receipt.Status
		}
	}
	e.stageTool(*call)
	if err := e.commitEventLocked(context.Background(), &model.Event{ID: newID("evt"), ProjectID: project, Type: "superagent_tool_finished", Text: "Project MCP call result recorded", CreatedAt: now(), Detail: map[string]any{"id": input.ID, "ticket_id": ticket, "status": call.Status}}); err != nil {
		return nil, err
	}
	if call.Status == "unknown" {
		return nil, fmt.Errorf("%w: MCP result unknown; external effects may have occurred", ErrConflict)
	}
	return append(json.RawMessage(nil), call.Result...), nil
}

// A new call ID or plan revision cannot resolve an ambiguous external action.
// Other inputs remain usable; completed reads may be explicitly queried again.
func unresolvedProjectTool(call model.ProjectToolCall, project, ticket string, input ProjectToolInput, canonical json.RawMessage) bool {
	return call.ProjectID == project && call.TicketID == ticket && call.ServerID == input.ServerID && call.Name == input.Name &&
		string(call.Arguments) == string(canonical) && (call.Status == "running" || call.Status == "unknown")
}

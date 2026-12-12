package engine

import (
	"context"
	"relay/internal/model"
	"relay/internal/native"
)

func (e *Engine) AgentHistory(ctx context.Context, actor model.Actor, id, cursor string, limit int) (native.HistoryPage, error) {
	if !actor.IsOwner() && actor.Role != model.RoleMember {
		return native.HistoryPage{}, ErrForbidden
	}
	e.mu.RLock()
	if err := e.canReadAgentLocked(actor, id); err != nil {
		e.mu.RUnlock()
		return native.HistoryPage{}, err
	}
	stored := e.agent(id)
	if stored == nil {
		e.mu.RUnlock()
		return native.HistoryPage{}, ErrNotFound
	}
	agent := *stored
	e.mu.RUnlock()
	if agent.NodeID != "" && agent.NodeID != "local" {
		return native.HistoryPage{Status: "unavailable", Messages: []native.HistoryMessage{}, Reason: "Remote node history paging is not available in this protocol version"}, nil
	}
	reader, ok := e.runner.(native.HistoryReader)
	if !ok {
		return native.HistoryPage{Status: "unavailable", Messages: []native.HistoryMessage{}, Reason: "Runtime history is unavailable"}, nil
	}
	return reader.History(ctx, native.HistoryRequest{Runtime: agent.Runtime, NodeID: agent.NodeID, ThreadID: agent.ThreadID, Cwd: agent.Cwd, Role: agent.Role, Cursor: cursor, Limit: limit})
}

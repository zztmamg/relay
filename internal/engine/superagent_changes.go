package engine

import (
	"context"
	"fmt"
	"strings"

	"relay/internal/model"
)

// SuperagentChanges reuses the existing node Git reader. Runtime metadata is
// supplied by the authenticated bridge, never by browser fields or an old Task.
func (e *Engine) SuperagentChanges(ctx context.Context, actor model.Actor, code model.SuperagentCode, scope string) (model.ChangeSet, error) {
	e.mu.RLock()
	p := e.projectLocked(code.ProjectID)
	valid := p.ID != "" && actor.ID != "" && nodeName(p.NodeID) == nodeName(code.NodeID)
	e.mu.RUnlock()
	if !valid {
		return model.ChangeSet{}, ErrNotFound
	}
	if code.TaskID == "" || code.Directory == "" || code.BaseCommit == "" || code.CandidateCommit == "" || code.PlanVersion < 1 {
		return model.ChangeSet{}, ErrConflict
	}
	ctx, err := e.nodeContext(ctx, code.NodeID)
	if err != nil {
		return model.ChangeSet{}, err
	}
	// Recheck on the actual node. A task directory nested in its source repo
	// must never silently select the ancestor repository for inspection.
	root, err := gitOutput(ctx, code.Directory, "rev-parse", "--show-toplevel")
	if err != nil || strings.TrimSpace(root) != code.Directory {
		return model.ChangeSet{}, fmt.Errorf("%w: task worktree has changed; reopen its directory", ErrConflict)
	}
	out, err := inspectChanges(ctx, model.Task{ID: code.TaskID, ProjectID: code.ProjectID, NodeID: code.NodeID,
		WorkDir: code.Directory, BaseCommit: code.BaseCommit, CandidateCommit: code.CandidateCommit, Epoch: code.PlanVersion}, scope)
	if err != nil {
		return out, err
	}
	if out.Directory != code.Directory {
		return out, fmt.Errorf("%w: update the execution node for versioned task directory inspection", ErrUnavailable)
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, comment := range e.data.ChangeComments {
		if comment.Engine == "superagent" && comment.ProjectID == code.ProjectID && comment.TaskID == code.TaskID && comment.Directory == code.Directory {
			out.Comments = append(out.Comments, comment)
		}
	}
	return out, nil
}

// Comments are platform records on an observed version. They neither prompt a
// model nor approve code changes, and they never enter the old task scheduler.
func (e *Engine) CommentSuperagentChanges(ctx context.Context, actor model.Actor, code model.SuperagentCode, changes model.ChangeSet, input model.ChangeComment) (model.ChangeComment, error) {
	if strings.TrimSpace(input.Text) == "" || len(input.Text) > 10000 || input.Line < 1 || (input.Side != "additions" && input.Side != "deletions") {
		return model.ChangeComment{}, ErrBadRequest
	}
	if input.Version == "" || input.Version != changes.Version || input.Scope != changes.Scope {
		return model.ChangeComment{}, fmt.Errorf("%w: changes have moved; refresh before commenting", ErrConflict)
	}
	valid := false
	for _, file := range changes.Files {
		if file.Path == input.Path && !file.Binary && !file.Truncated && file.Error == "" {
			valid = diffContainsLine(file.Diff, input.Side, input.Line)
		}
	}
	if !valid {
		return model.ChangeComment{}, ErrBadRequest
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.persistErr != nil {
		return model.ChangeComment{}, ErrUnavailable
	}
	actor = e.canonicalActorLocked(actor)
	if actor.ID == "" || e.projectLocked(code.ProjectID).ID == "" {
		return model.ChangeComment{}, ErrNotFound
	}
	comment := model.ChangeComment{ID: newID("comment"), Engine: "superagent", ProjectID: code.ProjectID,
		TaskID: code.TaskID, Directory: code.Directory, Epoch: code.PlanVersion, Scope: changes.Scope, Version: changes.Version,
		Path: input.Path, Side: input.Side, Line: input.Line, Text: input.Text, Actor: actor, CreatedAt: now()}
	e.data.ChangeComments = append(e.data.ChangeComments, comment)
	err := e.commitEventLocked(ctx, &model.Event{ID: newID("evt"), ProjectID: code.ProjectID,
		Type: "superagent_change_commented", Text: "Comment attached to a versioned task diff", CreatedAt: comment.CreatedAt,
		Detail: map[string]any{"ticket_id": code.TaskID, "comment_id": comment.ID, "version": comment.Version}})
	return comment, err
}

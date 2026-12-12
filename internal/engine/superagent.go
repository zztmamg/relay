package engine

import (
	"context"
	"fmt"

	"relay/internal/model"
)

// SuperagentAccess projects existing workspace sharing and canonical identities.
// Origins are supplied only by the control plane's authenticated account config.
func (e *Engine) SuperagentAccess(origins []model.Actor) ([]model.Actor, []string) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	actors := []model.Actor{}
	seen := map[string]bool{}
	for _, origin := range origins {
		actor := e.canonicalActorLocked(origin)
		key := actor.ID + ":" + string(actor.Role)
		if actor.ID != "" && !seen[key] {
			actors = append(actors, model.Actor{ID: actor.ID, Role: actor.Role})
			seen[key] = true
		}
	}
	for _, actor := range e.activeAccountActorsLocked() {
		if key := actor.ID + ":" + string(actor.Role); !seen[key] {
			actors = append(actors, actor)
			seen[key] = true
		}
	}
	projects := []string{}
	if !e.closed && e.persistErr == nil {
		for _, project := range e.data.Projects {
			projects = append(projects, project.ID)
		}
	}
	return actors, projects
}

// RecordSuperagentApproval durably records a human decision before the runtime
// receives it. A retry returns the same decision; it does not start an old task.
func (e *Engine) RecordSuperagentApproval(ctx context.Context, actor model.Actor, projectID, ticketID string, version int, decision string) (model.SuperagentApproval, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if e.closed || e.persistErr != nil {
		return model.SuperagentApproval{}, ErrUnavailable
	}
	if actor.ID == "" {
		return model.SuperagentApproval{}, ErrForbidden
	}
	if !e.canAccessProjectLocked(actor, projectID) {
		return model.SuperagentApproval{}, ErrNotFound
	}
	if ticketID == "" || version < 1 || (decision != "approve" && decision != "reject") {
		return model.SuperagentApproval{}, ErrBadRequest
	}
	for _, a := range e.data.SuperagentApprovals {
		if a.ProjectID == projectID && a.TicketID == ticketID && a.Version == version {
			if a.Decision != decision {
				recorded := map[string]string{"approve": "批准", "reject": "要求修订"}[a.Decision]
				return model.SuperagentApproval{}, fmt.Errorf("%w: 这一版方案已记录为“%s”，同一版本不能改成相反的决定。如果界面仍显示待决定，说明上次没有送达执行端，请再点一次“%s”完成送达", ErrConflict, recorded, recorded)
			}
			return a, nil
		}
	}
	a := model.SuperagentApproval{ID: newID("sa-approval"), ProjectID: projectID, TicketID: ticketID,
		Version: version, ActorID: actor.ID, Decision: decision, CreatedAt: now()}
	e.data.SuperagentApprovals = append(e.data.SuperagentApprovals, a)
	err := e.commitEventLocked(ctx, &model.Event{ID: newID("evt"), ProjectID: projectID, Type: "superagent_approval_decided",
		Text: "Super-agent plan decision recorded", CreatedAt: a.CreatedAt, Detail: map[string]any{"approval": a}})
	return a, err
}

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"relay/internal/model"
)

// The private runtime resolves the identity from a human trigger, never from
// a field supplied by the model. The project share identifies the node.
type NodeAccessDraft struct {
	ProjectID   string `json:"projectId"`
	TicketID    string `json:"ticketId"`
	TriggerID   string `json:"triggerId"`
	RequesterID string `json:"requesterId"`
	NodeID      string `json:"nodeId"`
	PlanVersion int    `json:"planVersion"`
	Reason      string `json:"reason"`
	Minutes     int    `json:"minutes"`
}

type NodeAccessView struct {
	model.NodeAccessRequest
	CanForward  bool   `json:"canForward"`
	CanDecide   bool   `json:"canDecide"`
	CanCancel   bool   `json:"canCancel"`
	NodeName    string `json:"nodeName"`
	ProjectName string `json:"projectName"`
}

func (e *Engine) requestedShareLocked(project, node string) *model.NodeShare {
	for i := range e.data.NodeShares {
		s := &e.data.NodeShares[i]
		if s.ProjectID == project && s.NodeID == node && s.RequireApproval && s.State == "active" {
			return s
		}
	}
	return nil
}

func (e *Engine) nodeNeedsApprovalLocked(project, node string) bool {
	for _, s := range e.data.NodeShares {
		if s.ProjectID == project && s.NodeID == node && s.RequireApproval {
			return true
		}
	}
	return false
}

func (e *Engine) nodeRequestCurrentLocked(d model.NodeAccessRequest) bool {
	s := e.requestedShareLocked(d.ProjectID, d.NodeID)
	return s != nil && s.Version == d.ShareVersion && e.canAccessProjectLocked(model.Actor{ID: d.RequesterID}, d.ProjectID)
}

// Drafting never posts a group message, calls an IM or wakes another agent.
// The same ticket, human input, plan and node represent one decision. A retry
// after rejection returns that rejection instead of starting a new request.
func (e *Engine) DraftNodeAccess(ctx context.Context, in NodeAccessDraft) (model.NodeAccessRequest, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var empty model.NodeAccessRequest
	if err := e.productReadyLocked(); err != nil {
		return empty, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.RequesterID == "" || in.TriggerID == "" || in.TicketID == "" || in.PlanVersion < 0 || in.Minutes < 1 || in.Minutes > 30 || len([]rune(in.Reason)) > 300 || in.Reason == "" {
		return empty, ErrBadRequest
	}
	actor := model.Actor{ID: in.RequesterID}
	share := e.requestedShareLocked(in.ProjectID, in.NodeID)
	if share == nil || !e.canAccessProjectLocked(actor, in.ProjectID) {
		return empty, ErrNotFound
	}
	for _, d := range e.data.NodeAccessRequests {
		if d.ProjectID != in.ProjectID || d.TicketID != in.TicketID || d.NodeID != in.NodeID || d.TriggerID != in.TriggerID || d.ShareVersion != share.Version || d.PlanVersion != in.PlanVersion {
			continue
		}
		if d.RequesterID != in.RequesterID || d.Minutes != in.Minutes || d.Reason != in.Reason {
			return empty, fmt.Errorf("%w: 这条交办已有节点申请，无法替换原申请内容", ErrConflict)
		}
		return d, nil
	}
	d := model.NodeAccessRequest{ID: newID("access"), ProjectID: in.ProjectID, TicketID: in.TicketID, TriggerID: in.TriggerID, RequesterID: actor.ID, NodeID: in.NodeID, ShareVersion: share.Version, PlanVersion: in.PlanVersion, Minutes: in.Minutes, Reason: in.Reason, State: "draft", Version: 1, CreatedAt: now()}
	e.data.NodeAccessRequests = append(e.data.NodeAccessRequests, d)
	return d, e.productCommitLocked(ctx, actor, "", "node_access_draft", d.ID)
}

func (e *Engine) nodeAccessViewLocked(actor model.Actor, d model.NodeAccessRequest) (NodeAccessView, bool) {
	p := e.projectLocked(d.ProjectID)
	self := actor.ID == d.RequesterID
	// Unsent requests (including a private decline or self-approval) never
	// appear in the project group, even for a project administrator.
	if (!self && d.SentAt == nil) || !e.canAccessProjectLocked(actor, d.ProjectID) {
		return NodeAccessView{}, false
	}
	if d.State != "rejected" && d.State != "cancelled" {
		if !e.nodeRequestCurrentLocked(d) {
			d.State = "invalid"
		} else if d.ExpiresAt != nil && !d.ExpiresAt.After(now()) {
			d.State = "expired"
		}
	}
	role := e.projectAdminLocked(actor, p)
	name := d.NodeID
	if e.connections != nil {
		if n, err := e.connections.Node(d.NodeID); err == nil {
			name = n.DisplayName()
		}
	}
	return NodeAccessView{NodeAccessRequest: d, NodeName: name, ProjectName: p.Name,
		CanForward: self && d.State == "draft",
		CanDecide:  role && (d.State == "pending" || self && d.State == "draft"),
		CanCancel:  self && (d.State == "draft" || d.State == "pending")}, true
}

// The inbox and project group project the same decisions with different
// audiences. Closing a notification leaves the decision intact.
func (e *Engine) NodeAccessViews(actor model.Actor, project string) []NodeAccessView {
	e.mu.RLock()
	defer e.mu.RUnlock()
	actor = e.canonicalActorLocked(actor)
	out := []NodeAccessView{}
	for i := len(e.data.NodeAccessRequests) - 1; i >= 0; i-- {
		d := e.data.NodeAccessRequests[i]
		if project != "" && (d.ProjectID != project || d.SentAt == nil) {
			continue
		}
		v, ok := e.nodeAccessViewLocked(actor, d)
		if !ok || project == "" && d.RequesterID != actor.ID && !v.CanDecide {
			continue
		}
		out = append(out, v)
	}
	return out
}

// Read actual runtime state immediately before a decision. Never call the
// platform while holding the engine lock: the runtime rechecks /v1/access.
func (e *Engine) verifyAccessTicket(ctx context.Context, actor model.Actor, d model.NodeAccessRequest) error {
	if e.superagent == nil {
		return ErrUnavailable
	}
	raw, err := e.superagent.Request(ctx, actor, http.MethodGet, "/v1/projects/"+url.PathEscape(d.ProjectID)+"/tasks", nil)
	if err != nil {
		return err
	}
	var rows struct {
		Tasks []struct {
			ID    string    `json:"id"`
			Ended *struct{} `json:"ended"`
			Plan  *struct {
				Version int `json:"version"`
			} `json:"plan"`
			Origin struct {
				TriggerID  string   `json:"triggerId"`
				TriggerIDs []string `json:"triggerIds"`
			} `json:"origin"`
			Inputs []struct {
				TriggerID string `json:"triggerId"`
				Human     bool   `json:"human"`
				Context   bool   `json:"context"`
			} `json:"inputs"`
		} `json:"tasks"`
	}
	if err = json.Unmarshal(raw, &rows); err != nil {
		return ErrUnavailable
	}
	for _, t := range rows.Tasks {
		if t.ID != d.TicketID || t.Ended != nil {
			continue
		}
		version := 0
		if t.Plan != nil {
			version = t.Plan.Version
		}
		if version != d.PlanVersion {
			break
		}
		if t.Origin.TriggerID == d.TriggerID || slices.Contains(t.Origin.TriggerIDs, d.TriggerID) {
			return nil
		}
		for _, m := range t.Inputs {
			if m.Human && !m.Context && m.TriggerID == d.TriggerID {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: 任务、交办来源或方案版本已经变化，无法继续这次申请", ErrConflict)
}

func (e *Engine) DecideNodeAccess(ctx context.Context, actor model.Actor, id string, version int, action string) (NodeAccessView, error) {
	var empty NodeAccessView
	e.mu.RLock()
	actor = e.canonicalActorLocked(actor)
	index := slices.IndexFunc(e.data.NodeAccessRequests, func(d model.NodeAccessRequest) bool { return d.ID == id })
	if index < 0 {
		e.mu.RUnlock()
		return empty, ErrNotFound
	}
	d := e.data.NodeAccessRequests[index]
	v, ok := e.nodeAccessViewLocked(actor, d)
	e.mu.RUnlock()
	if !ok {
		return empty, ErrNotFound
	}
	if version != d.Version {
		return empty, ErrConflict
	}
	switch action {
	case "forward":
		if !v.CanForward {
			return empty, ErrForbidden
		}
	case "approve", "reject":
		if !v.CanDecide {
			return empty, ErrForbidden
		}
	case "cancel":
		if !v.CanCancel {
			return empty, ErrForbidden
		}
	default:
		return empty, ErrBadRequest
	}
	if action == "forward" || action == "approve" {
		if err := e.verifyAccessTicket(ctx, actor, d); err != nil {
			return empty, err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return empty, err
	}
	index = slices.IndexFunc(e.data.NodeAccessRequests, func(d model.NodeAccessRequest) bool { return d.ID == id })
	if index < 0 {
		return empty, ErrNotFound
	}
	saved := &e.data.NodeAccessRequests[index]
	if saved.Version != version || !e.nodeRequestCurrentLocked(*saved) {
		return empty, ErrConflict
	}
	v, ok = e.nodeAccessViewLocked(actor, *saved)
	if !ok {
		return empty, ErrNotFound
	}
	at := now()
	switch action {
	case "forward":
		if !v.CanForward {
			return empty, ErrForbidden
		}
		saved.State, saved.SentAt = "pending", &at
	case "approve", "reject":
		if !v.CanDecide {
			return empty, ErrForbidden
		}
		saved.State, saved.DecidedAt, saved.DecidedBy = "rejected", &at, actor.ID
		if action == "approve" {
			exp := at.Add(time.Duration(saved.Minutes) * time.Minute)
			saved.State, saved.ExpiresAt = "approved", &exp
		}
	case "cancel":
		if !v.CanCancel {
			return empty, ErrForbidden
		}
		saved.State, saved.DecidedAt, saved.DecidedBy = "cancelled", &at, actor.ID
	}
	saved.Version++
	project := ""
	if saved.SentAt != nil {
		project = saved.ProjectID
	}
	v, _ = e.nodeAccessViewLocked(actor, *saved)
	return v, e.productCommitLocked(ctx, actor, project, "node_access_changed", id)
}

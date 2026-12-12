package engine

import (
	"context"
	"fmt"
	"relay/internal/model"
	"slices"
)

func (e *Engine) NodeShares(actor model.Actor, node string) []model.NodeShare {
	e.mu.RLock()
	defer e.mu.RUnlock()
	actor = e.canonicalActorLocked(actor)
	out := []model.NodeShare{}
	for _, s := range e.data.NodeShares {
		if (node == "" || node == s.NodeID) && (actor.IsOwner() || s.OwnerID == actor.ID || e.canAccessProjectLocked(actor, s.ProjectID)) {
			out = append(out, s)
		}
	}
	return out
}

func (e *Engine) RuntimeNodeShares() []model.NodeShare {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Clone(e.data.NodeShares)
}

func (e *Engine) drainMemberSharesLocked(project, person string) []model.NodeShare {
	out := []model.NodeShare{}
	for i := range e.data.NodeShares {
		s := &e.data.NodeShares[i]
		if s.ProjectID == project && s.OwnerID == person && s.State == "active" {
			s.State = "draining"
			s.Version++
			s.RequestID = newID("withdraw")
			s.RequestedAt = now()
			s.Reason = "等待已有任务与同步收尾"
			out = append(out, *s)
		}
	}
	return out
}

// Only the server calls this with ownership resolved from configured nodes.
// It records already-existing project/node bindings without altering files.
func (e *Engine) ImportProjectShares(ctx context.Context, project string, owners map[string]string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return err
	}
	if e.projectLocked(project).ID == "" {
		return ErrNotFound
	}
	changed := false
	for node, owner := range owners {
		if slices.ContainsFunc(e.data.NodeShares, func(s model.NodeShare) bool { return s.ProjectID == project && s.NodeID == node }) {
			continue
		}
		e.data.NodeShares = append(e.data.NodeShares, model.NodeShare{NodeID: node, OwnerID: owner, ProjectID: project, Version: 1, State: "active"})
		changed = true
	}
	if changed {
		return e.saveLocked(ctx, nil)
	}
	return nil
}

func (e *Engine) SaveNodeShare(ctx context.Context, actor model.Actor, node, project, owner string, version int, withdraw bool) (model.NodeShare, error) {
	return e.SaveNodeShareMode(ctx, actor, node, project, owner, version, withdraw, false)
}

func (e *Engine) SaveNodeShareMode(ctx context.Context, actor model.Actor, node, project, owner string, version int, withdraw, requireApproval bool) (model.NodeShare, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.NodeShare{}, err
	}
	if owner != actor.ID && !actor.IsOwner() {
		return model.NodeShare{}, ErrForbidden
	}
	if version < 0 {
		return model.NodeShare{}, ErrBadRequest
	}
	if !withdraw && !e.canAccessProjectLocked(actor, project) {
		return model.NodeShare{}, ErrNotFound
	}
	input := map[string]any{"withdraw": withdraw}
	if requireApproval && !withdraw {
		input["requireApproval"] = true
	}
	resource := "node-share/" + node + "/" + project
	var prior model.NodeShare
	if found, err := e.productMutationLocked(actor, resource, version, input, &prior); found {
		return prior, err
	}
	if requireApproval && !withdraw {
		// The task host needs to be usable even before a task can request
		// an additional node. A wiki must also remain readable separately.
		p := e.projectLocked(project)
		if node == "local" || node == p.NodeID {
			return model.NodeShare{}, fmt.Errorf("%w: 需要申请的节点仅支持额外的远程节点", ErrBadRequest)
		}
		if w := e.wikiConfigLocked(project); w != nil && w.Enabled && w.NodeID == node {
			return model.NodeShare{}, fmt.Errorf("%w: 请先调整项目 Wiki 的所在节点", ErrConflict)
		}
	}
	index := slices.IndexFunc(e.data.NodeShares, func(s model.NodeShare) bool { return s.NodeID == node && s.ProjectID == project })
	if index >= 0 && !withdraw {
		existing := e.data.NodeShares[index]
		if existing.State == "draining" || (existing.State == "active" && existing.RequireApproval != requireApproval) {
			return model.NodeShare{}, fmt.Errorf("%w: 请先收回原共享并等已有工作收尾，再选择访问方式", ErrConflict)
		}
	}
	if index < 0 {
		if withdraw {
			return model.NodeShare{}, ErrNotFound
		}
		if !e.canAccessProjectLocked(actor, project) || version != 0 {
			return model.NodeShare{}, ErrNotFound
		}
		e.data.NodeShares = append(e.data.NodeShares, model.NodeShare{NodeID: node, ProjectID: project, OwnerID: owner, State: "active"})
		index = len(e.data.NodeShares) - 1
	}
	s := &e.data.NodeShares[index]
	if s.OwnerID != actor.ID && !actor.IsOwner() {
		return model.NodeShare{}, ErrForbidden
	}
	if s.Version != version {
		return model.NodeShare{}, ErrConflict
	}
	if withdraw && (s.State == "draining" || s.State == "withdrawn") {
		return *s, nil
	}
	if withdraw {
		s.State = "draining"
		s.RequestID = newID("withdraw")
		s.RequestedAt = now()
		s.Reason = "等待运行时停止接收新工作并核对已有任务与同步"
	} else {
		if !e.canAccessProjectLocked(actor, project) {
			return model.NodeShare{}, ErrNotFound
		}
		s.State = "active"
		s.RequireApproval = requireApproval
		s.RequestID = ""
		s.Reason = ""
		s.SettledAt = nil
	}
	s.Version++
	e.recordProductMutationLocked(actor, resource, version, input, *s)
	return *s, e.productCommitLocked(ctx, actor, "", "node_share_changed", node)
}

func (e *Engine) NodeRemovalBlocker(node string) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, project := range e.data.Projects {
		if project.NodeID == node {
			return "节点仍关联项目，请先处理项目"
		}
	}
	for _, share := range e.data.NodeShares {
		if share.NodeID == node && share.State != "withdrawn" {
			return "节点仍共享给项目，请先收回共享并等待收尾"
		}
	}
	return ""
}

func (e *Engine) LeaveProject(ctx context.Context, actor model.Actor, project, owner string, legacy []string) ([]model.NodeShare, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return nil, err
	}
	for i := range e.data.Projects {
		next := cloneProduct(e.data.Projects[i])
		p := &next
		if p.ID != project {
			continue
		}
		if p.AccessVersion == 0 {
			p.OwnerID = owner
			p.Members = slices.Clone(legacy)
			p.AccessVersion = 1
		}
		if p.OwnerID == actor.ID {
			return nil, ErrConflict
		}
		if !slices.Contains(p.Members, actor.ID) {
			return []model.NodeShare{}, nil
		}
		p.Members = slices.DeleteFunc(p.Members, func(id string) bool { return id == actor.ID })
		p.Admins = slices.DeleteFunc(p.Admins, func(id string) bool { return id == actor.ID })
		p.AccessVersion++
		e.data.Projects[i] = next
		out := e.drainMemberSharesLocked(project, actor.ID)
		return out, e.productCommitLocked(ctx, actor, project, "project_member_left", project)
	}
	return nil, ErrNotFound
}

// The runtime reports real remaining work; browsers cannot mark it settled.
func (e *Engine) UpdateShareSettlement(ctx context.Context, node, project, request, state, reason string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return err
	}
	for i := range e.data.NodeShares {
		s := &e.data.NodeShares[i]
		if s.NodeID != node || s.ProjectID != project || s.RequestID != request || s.State != "draining" {
			continue
		}
		if state == "withdrawn" {
			if pending := e.nodeSharePendingLocked(node, project); pending != "" {
				state, reason = "draining", pending
			}
		}
		// Compare after the downgrade: the runtime repeats its report every
		// tick, and while Go still has blockers the share stays "draining" with
		// the same reason. That is no change and must not be committed again.
		if s.State == state && s.Reason == reason {
			return nil
		}
		s.Reason = reason
		if state == "withdrawn" {
			s.State = state
			at := now()
			s.SettledAt = &at
		}
		return e.productCommitLocked(ctx, model.Actor{ID: s.OwnerID}, "", "node_share_changed", node)
	}
	return ErrNotFound
}

func (e *Engine) nodeSharePendingLocked(node, project string) string {
	for _, d := range e.data.Deployments {
		if d.Manifest.ProjectID != project || d.Manifest.NodeID != node {
			continue
		}
		if slices.Contains([]string{"staging", "awaiting_approval", "approved", "running", "unknown"}, d.Status) {
			return "等待已登记的发布、迁移或结果核对"
		}
		for _, op := range d.Operations {
			if op.FinishedAt == nil {
				return "等待发布操作回执"
			}
		}
	}
	return ""
}

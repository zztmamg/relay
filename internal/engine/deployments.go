package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"relay/internal/deployment"
	"relay/internal/model"
)

type DeploymentStageInput struct {
	ID                 string `json:"id"`
	ResourceID         string `json:"resource_id"`
	TicketID           string `json:"ticket_id"`
	PlanVersion        int    `json:"plan_version"`
	PipelineVersion    string `json:"pipeline_version"`
	MigrationDirectory string `json:"migration_directory,omitempty"`
	WorktreePath       string `json:"worktree_path,omitempty"`
}

type deploymentTask struct {
	ID        string          `json:"id"`
	NodeID    string          `json:"nodeId"`
	Ended     json.RawMessage `json:"ended"`
	Execution *struct {
		Directory string `json:"directory"`
	} `json:"execution"`
	Plan *struct {
		Version         int       `json:"version"`
		Approval        *struct{} `json:"approval"`
		CodeBase        *struct{} `json:"codeBase"`
		DeliveryTargets []struct {
			ResourceID string `json:"resourceId"`
			Kind       string `json:"kind"`
		} `json:"deliveryTargets"`
	} `json:"plan"`
}

func (task deploymentTask) deliveryTarget(resource string) string {
	if task.Plan != nil {
		for _, target := range task.Plan.DeliveryTargets {
			if target.ResourceID == resource {
				return target.Kind
			}
		}
	}
	return ""
}

func copyDeployment(value model.Deployment) model.Deployment {
	body, _ := json.Marshal(value)
	var copied model.Deployment
	_ = json.Unmarshal(body, &copied)
	return copied
}

// Stage may fill node-owned details once. Every later read must refer to the
// same frozen candidate, including the service definition and migration SQL.
func deploymentManifestMatches(saved, actual model.DeploymentManifest) bool {
	if actual.CreatedAt.IsZero() || actual.ID != saved.ID || actual.ProjectID != saved.ProjectID || actual.NodeID != saved.NodeID || actual.ResourceID != saved.ResourceID || actual.ResourceRevision != saved.ResourceRevision || actual.TicketID != saved.TicketID || actual.PlanVersion != saved.PlanVersion || actual.SourceDirectory != saved.SourceDirectory || actual.SourceRevision != saved.SourceRevision || actual.PipelineVersion != saved.PipelineVersion || actual.MigrationDirectory != saved.MigrationDirectory {
		return false
	}
	if saved.CreatedAt.IsZero() {
		return true
	}
	// JSON normalizes RawMessage whitespace and time locations without changing
	// the candidate contents; this is not a file checksum.
	return reflect.DeepEqual(copyDeployment(model.Deployment{Manifest: saved}).Manifest, copyDeployment(model.Deployment{Manifest: actual}).Manifest)
}

func deploymentPreparedStatus(d *model.Deployment) {
	if d.Status != "prepared" || d.Manifest.CreatedAt.IsZero() {
		return
	}
	d.Status = "awaiting_approval"
	if d.Approval != nil {
		d.Status = "approved"
		if d.Approval.Decision == "reject" {
			d.Status = "rejected"
		}
	}
}

func (e *Engine) deploymentLocked(project, id string) *model.Deployment {
	for i := range e.data.Deployments {
		d := &e.data.Deployments[i]
		if d.ID == id && d.Manifest.ProjectID == project {
			return d
		}
	}
	return nil
}

func (e *Engine) deploymentResourceLocked(project, id string) (model.DeploymentResource, error) {
	if e.deployments == nil {
		return model.DeploymentResource{}, fmt.Errorf("%w: 受保护发布连接尚未配置", ErrUnavailable)
	}
	for _, resource := range e.deployments.Resources() {
		if resource.ID == id && resource.ProjectID == project {
			return resource, nil
		}
	}
	return model.DeploymentResource{}, ErrNotFound
}

func (e *Engine) DeploymentList(actor model.Actor, project, ticket string) ([]model.DeploymentResource, []model.Deployment, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed || e.persistErr != nil {
		return nil, nil, ErrUnavailable
	}
	if actor.ID == "" {
		return nil, nil, ErrForbidden
	}
	if e.projectLocked(project).ID == "" {
		return nil, nil, ErrNotFound
	}
	resources := []model.DeploymentResource{}
	if e.deployments != nil {
		for _, resource := range e.deployments.Resources() {
			if resource.ProjectID == project {
				resources = append(resources, resource)
			}
		}
	}
	values := []model.Deployment{}
	for _, value := range e.data.Deployments {
		if value.Manifest.ProjectID == project && (ticket == "" || value.Manifest.TicketID == ticket) {
			values = append(values, copyDeployment(value))
		}
	}
	return resources, values, nil
}

func (e *Engine) deploymentTask(ctx context.Context, project, ticket string, version int) (deploymentTask, error) {
	e.mu.RLock()
	client := e.superagent
	actor := e.canonicalActorLocked(model.Actor{ID: e.superagentOwner, Role: model.RoleOwner})
	e.mu.RUnlock()
	if client == nil || actor.ID == "" {
		return deploymentTask{}, ErrUnavailable
	}
	body, err := client.Request(ctx, actor, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/tasks", nil)
	if err != nil {
		return deploymentTask{}, err
	}
	var result struct {
		Tasks []deploymentTask `json:"tasks"`
	}
	if json.Unmarshal(body, &result) != nil {
		return deploymentTask{}, ErrUnavailable
	}
	for _, task := range result.Tasks {
		if task.ID != ticket {
			continue
		}
		if len(task.Ended) > 0 && string(task.Ended) != "null" {
			return task, fmt.Errorf("%w: 任务已结束，不能沿原执行权限发布", ErrConflict)
		}
		if task.Plan == nil || task.Plan.Version != version || task.Plan.Approval == nil || task.Execution == nil || !filepath.IsAbs(task.Execution.Directory) {
			return task, fmt.Errorf("%w: 需要当前获批方案及实际任务目录", ErrConflict)
		}
		return task, nil
	}
	return deploymentTask{}, ErrNotFound
}

func (e *Engine) StageDeployment(ctx context.Context, actor model.Actor, project string, in DeploymentStageInput) (model.Deployment, error) {
	if !draftIDPattern.MatchString(in.ID) || !draftIDPattern.MatchString(in.ResourceID) || !draftIDPattern.MatchString(in.TicketID) || in.PlanVersion < 1 || strings.TrimSpace(in.PipelineVersion) == "" || len(in.PipelineVersion) > 500 || (in.MigrationDirectory != "" && !filepath.IsLocal(in.MigrationDirectory)) || (in.WorktreePath != "" && !filepath.IsLocal(in.WorktreePath)) {
		return model.Deployment{}, ErrBadRequest
	}
	task, err := e.deploymentTask(ctx, project, in.TicketID, in.PlanVersion)
	if err != nil {
		return model.Deployment{}, err
	}
	if kind := task.deliveryTarget(in.ResourceID); kind != "deployment" && kind != "migration" {
		return model.Deployment{}, fmt.Errorf("%w: 当前获批方案未声明此发布资源及终点", ErrConflict)
	}
	sourceVersion := "snapshot:" + in.ID
	sourceDirectory := task.Execution.Directory
	if task.Plan.CodeBase == nil && in.WorktreePath != "" && in.WorktreePath != "." {
		return model.Deployment{}, fmt.Errorf("%w: 无代码来源的任务使用原执行目录", ErrBadRequest)
	}
	if task.Plan.CodeBase != nil {
		e.mu.RLock()
		client, reader := e.superagent, e.canonicalActorLocked(model.Actor{ID: e.superagentOwner, Role: model.RoleOwner})
		e.mu.RUnlock()
		path := in.WorktreePath
		if path == "" {
			path = "."
		}
		body, err := client.Request(ctx, reader, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/tasks/"+url.PathEscape(in.TicketID)+"/code?"+url.Values{"path": []string{path}}.Encode(), nil)
		if err != nil {
			return model.Deployment{}, err
		}
		var code struct {
			Candidate   string `json:"candidateCommit"`
			Directory   string `json:"directory"`
			PlanVersion int    `json:"planVersion"`
			NodeID      string `json:"nodeId"`
			TaskID      string `json:"taskId"`
			ProjectID   string `json:"projectId"`
		}
		decodeErr := json.Unmarshal(body, &code)
		relative, pathErr := filepath.Rel(task.Execution.Directory, code.Directory)
		if decodeErr != nil || code.Candidate == "" || pathErr != nil || !filepath.IsLocal(relative) || code.Directory != filepath.Join(task.Execution.Directory, path) || code.PlanVersion != in.PlanVersion || code.NodeID != task.NodeID || code.TaskID != in.TicketID || code.ProjectID != project {
			return model.Deployment{}, fmt.Errorf("%w: 无法核对实际候选代码版本", ErrConflict)
		}
		sourceVersion = code.Candidate
		sourceDirectory = code.Directory
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if e.closed || e.persistErr != nil {
		return model.Deployment{}, ErrUnavailable
	}
	if actor.ID == "" {
		return model.Deployment{}, ErrForbidden
	}
	if e.projectLocked(project).ID == "" {
		return model.Deployment{}, ErrNotFound
	}
	resource, err := e.deploymentResourceLocked(project, in.ResourceID)
	if err != nil {
		return model.Deployment{}, err
	}
	if !resource.Enabled || resource.NodeID != task.NodeID {
		return model.Deployment{}, fmt.Errorf("%w: 发布资源未开放或不属于任务节点", ErrForbidden)
	}
	if prior := e.deploymentLocked(project, in.ID); prior != nil {
		m := prior.Manifest
		if m.ResourceID != in.ResourceID || m.TicketID != in.TicketID || m.PlanVersion != in.PlanVersion || m.PipelineVersion != in.PipelineVersion || m.MigrationDirectory != in.MigrationDirectory || m.SourceDirectory != sourceDirectory {
			return model.Deployment{}, ErrConflict
		}
		return copyDeployment(*prior), nil
	}
	for _, prior := range e.data.Deployments {
		if prior.ID == in.ID {
			return model.Deployment{}, ErrConflict
		}
	}
	value := model.Deployment{ID: in.ID, Manifest: model.DeploymentManifest{ID: in.ID, ResourceID: resource.ID, ResourceRevision: resource.Revision, ProjectID: project, NodeID: resource.NodeID, TicketID: in.TicketID, PlanVersion: in.PlanVersion, PipelineVersion: in.PipelineVersion, SourceRevision: sourceVersion, SourceDirectory: sourceDirectory, MigrationDirectory: in.MigrationDirectory}, Status: "staging", CreatedBy: actor.ID, UpdatedAt: now()}
	e.data.Deployments = append(e.data.Deployments, value)
	d := &e.data.Deployments[len(e.data.Deployments)-1]
	if err := e.startDeploymentLocked(ctx, actor, d, "stage"); err != nil {
		return model.Deployment{}, err
	}
	return copyDeployment(*d), nil
}

func (e *Engine) DecideDeployment(ctx context.Context, actor model.Actor, project, id, decision string, rollback bool, minutes int) (model.Deployment, error) {
	if decision != "approve" && decision != "reject" && decision != "revoke" {
		return model.Deployment{}, ErrBadRequest
	}
	if minutes < 1 || minutes > 30 {
		return model.Deployment{}, ErrBadRequest
	}
	if decision != "revoke" {
		e.mu.RLock()
		current := e.deploymentLocked(project, id)
		var saved model.Deployment
		if current != nil {
			saved = copyDeployment(*current)
		}
		e.mu.RUnlock()
		if saved.ID == "" {
			return saved, ErrNotFound
		}
		if _, err := e.deploymentTask(ctx, project, saved.Manifest.TicketID, saved.Manifest.PlanVersion); err != nil {
			return saved, err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if actor.ID == "" {
		return model.Deployment{}, ErrForbidden
	}
	if e.closed || e.persistErr != nil {
		return model.Deployment{}, ErrUnavailable
	}
	if e.projectLocked(project).ID == "" {
		return model.Deployment{}, ErrNotFound
	}
	d := e.deploymentLocked(project, id)
	if d == nil {
		return model.Deployment{}, ErrNotFound
	}
	resource, err := e.deploymentResourceLocked(project, d.Manifest.ResourceID)
	if err != nil {
		return model.Deployment{}, err
	}
	allowed := actor.ID != "" && actor.IsOwner()
	for _, approver := range resource.Approvers {
		if approver == actor.ID {
			allowed = true
		}
	}
	if !allowed {
		return model.Deployment{}, ErrForbidden
	}
	if resource.Revision != d.Manifest.ResourceRevision {
		return model.Deployment{}, ErrConflict
	}
	if decision == "revoke" {
		if d.Approval == nil || d.Approval.Decision != "approve" {
			return model.Deployment{}, ErrConflict
		}
		if d.Approval.RevokedAt == nil {
			at := now()
			d.Approval.RevokedAt = &at
			if err := e.deploymentEventLocked(ctx, d, "deployment_approval_revoked", "发布批准已撤销", actor.ID); err != nil {
				return model.Deployment{}, err
			}
			if cancel := e.deploymentRunning[id]; cancel != nil {
				cancel()
			}
		}
		err := e.sendDeploymentRevocationLocked(ctx, d, actor.ID)
		return copyDeployment(*d), err
	}
	if d.Approval != nil {
		if d.Approval.Decision == decision && d.Approval.AllowRollback == rollback {
			return copyDeployment(*d), nil
		}
		return model.Deployment{}, ErrConflict
	}
	if d.Status != "awaiting_approval" || d.Manifest.CreatedAt.IsZero() || !resource.Enabled {
		return model.Deployment{}, fmt.Errorf("%w: 需先取得节点固化的完整候选", ErrConflict)
	}
	at := now()
	d.Approval = &model.DeploymentApproval{ID: newID("release-approval"), ActorID: actor.ID, Decision: decision, AllowRollback: rollback, CreatedAt: at, ExpiresAt: at.Add(time.Duration(minutes) * time.Minute)}
	d.Status = "approved"
	if decision == "reject" {
		d.Status = "rejected"
	}
	err = e.deploymentEventLocked(ctx, d, "deployment_approval_decided", "已记录具体发布版本的人工决定", actor.ID)
	return copyDeployment(*d), err
}

func (e *Engine) RunDeployment(ctx context.Context, actor model.Actor, project, id, operation string) (model.Deployment, error) {
	if operation != "migrate" && operation != "switch" && operation != "health" && operation != "rollback" && operation != "reconcile" {
		return model.Deployment{}, ErrBadRequest
	}
	e.mu.RLock()
	d := e.deploymentLocked(project, id)
	var saved model.Deployment
	if d != nil {
		saved = copyDeployment(*d)
	}
	e.mu.RUnlock()
	if saved.ID == "" {
		return saved, ErrNotFound
	}
	if operation != "reconcile" {
		task, err := e.deploymentTask(ctx, project, saved.Manifest.TicketID, saved.Manifest.PlanVersion)
		if err != nil {
			return saved, err
		}
		kind := task.deliveryTarget(saved.Manifest.ResourceID)
		if kind != "deployment" && !(kind == "migration" && operation == "migrate") {
			return saved, fmt.Errorf("%w: 动作超出已批准的交付终点", ErrConflict)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if e.closed || e.persistErr != nil {
		return saved, ErrUnavailable
	}
	if actor.ID == "" {
		return saved, ErrForbidden
	}
	if e.projectLocked(project).ID == "" {
		return saved, ErrNotFound
	}
	d = e.deploymentLocked(project, id)
	if d == nil {
		return saved, ErrNotFound
	}
	resource, err := e.deploymentResourceLocked(project, d.Manifest.ResourceID)
	if err != nil {
		return saved, err
	}
	if resource.Revision != d.Manifest.ResourceRevision {
		return saved, ErrConflict
	}
	if operation != "reconcile" {
		approval := d.Approval
		if !resource.Enabled || approval == nil || approval.Decision != "approve" || approval.RevokedAt != nil || !approval.ExpiresAt.After(now()) || (operation == "rollback" && !approval.AllowRollback) {
			return saved, fmt.Errorf("%w: 此资源动作没有有效的具体版本批准", ErrForbidden)
		}
		if d.Status == "unknown" && operation != "rollback" {
			return saved, fmt.Errorf("%w: 先核对节点实际回执", ErrConflict)
		}
	}
	if e.deploymentRunning[id] != nil {
		return copyDeployment(*d), nil
	}
	if err := e.startDeploymentLocked(ctx, actor, d, operation); err != nil {
		return saved, err
	}
	return copyDeployment(*d), nil
}

func deploymentRequest(d model.Deployment, operation string) model.DeploymentRequest {
	m := d.Manifest
	at := now()
	request := model.DeploymentRequest{Operation: operation, ResourceID: m.ResourceID, ResourceRevision: m.ResourceRevision, DeploymentID: d.ID, TicketID: m.TicketID, PlanVersion: m.PlanVersion, SourceDirectory: m.SourceDirectory, SourceRevision: m.SourceRevision, PipelineVersion: m.PipelineVersion, MigrationDirectory: m.MigrationDirectory, IssuedAt: at, ExpiresAt: at.Add(deployment.MaxAuthorization)}
	if d.Approval != nil {
		request.ApprovalID, request.AllowRollback = d.Approval.ID, d.Approval.AllowRollback
		if operation != "revoke" && operation != "reconcile" && operation != "read" && d.Approval.ExpiresAt.Before(request.ExpiresAt) {
			request.ExpiresAt = d.Approval.ExpiresAt
		}
	}
	return request
}

func (e *Engine) startDeploymentLocked(ctx context.Context, actor model.Actor, d *model.Deployment, operation string) error {
	if e.deploymentRunning[d.ID] != nil {
		return nil
	}
	op := model.DeploymentOperation{ID: newID("release-op"), Operation: operation, ActorID: actor.ID, State: "running", StartedAt: now()}
	d.Operations = append(d.Operations, op)
	d.Status = "running"
	d.Error = ""
	if err := e.deploymentEventLocked(ctx, d, "deployment_operation_started", "已记录发布操作，等待节点实际回执", actor.ID); err != nil {
		return err
	}
	request := deploymentRequest(*d, operation)
	workCtx, cancel := context.WithCancel(e.closeCtx)
	e.deploymentRunning[d.ID] = cancel
	saved := copyDeployment(*d)
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer cancel()
		done := make(chan struct{})
		if operation != "stage" && operation != "reconcile" {
			e.wg.Add(1)
			go func() { defer e.wg.Done(); e.watchDeploymentTask(workCtx, done, saved, cancel) }()
		}
		reply, err := e.deployments.Call(workCtx, request)
		close(done)
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.deploymentRunning, saved.ID)
		current := e.deploymentLocked(saved.Manifest.ProjectID, saved.ID)
		if current == nil {
			return
		}
		finished := now()
		for i := range current.Operations {
			if current.Operations[i].ID != op.ID {
				continue
			}
			step := &current.Operations[i]
			step.FinishedAt = &finished
			if err != nil {
				step.State, step.Error = "unknown", err.Error()
				current.Status, current.Error = "unknown", err.Error()
			} else {
				step.State = "succeeded"
				if reply.Manifest != nil {
					m := reply.Manifest
					if !deploymentManifestMatches(saved.Manifest, *m) {
						step.State, step.Error = "unknown", "节点候选与已登记任务或版本不匹配"
						current.Status, current.Error = step.State, step.Error
						break
					}
					current.Manifest = *m
				}
				if reply.Receipt != nil {
					if reply.Receipt.ID != saved.ID || reply.Receipt.ResourceID != saved.Manifest.ResourceID || (operation != "reconcile" && operation != "stage" && (saved.Approval == nil || reply.Receipt.ApprovalID != saved.Approval.ID)) {
						step.State, step.Error = "unknown", "节点回执对象不匹配"
						current.Status, current.Error = step.State, step.Error
						break
					}
					current.Receipt = reply.Receipt
					current.Status = reply.Receipt.State
					current.Error = reply.Receipt.Error
					deploymentPreparedStatus(current)
					if current.Status == "unknown" || current.Status == "failed" {
						step.State = current.Status
						step.Error = current.Error
					}
				} else if operation == "stage" && reply.Manifest != nil {
					current.Status = "awaiting_approval"
				} else {
					step.State = "unknown"
					current.Status = "unknown"
					current.Error = "缺少实际节点动作回执"
				}
			}
			break
		}
		persistCtx, stop := context.WithTimeout(context.Background(), saveTimeout)
		defer stop()
		_ = e.deploymentEventLocked(persistCtx, current, "deployment_operation_result", "发布操作已返回实际状态", actor.ID)
	}()
	return nil
}

// InspectDeployment reads the actual node ledger and process/DB state. It does
// not execute a publish step or revive the owning task; an in-flight operation
// retains its running status until its own result arrives.
func (e *Engine) InspectDeployment(ctx context.Context, actor model.Actor, project, id string) (model.Deployment, error) {
	e.mu.RLock()
	if actor.ID == "" {
		e.mu.RUnlock()
		return model.Deployment{}, ErrForbidden
	}
	if e.closed || e.persistErr != nil {
		e.mu.RUnlock()
		return model.Deployment{}, ErrUnavailable
	}
	if e.projectLocked(project).ID == "" {
		e.mu.RUnlock()
		return model.Deployment{}, ErrNotFound
	}
	d := e.deploymentLocked(project, id)
	if d == nil {
		e.mu.RUnlock()
		return model.Deployment{}, ErrNotFound
	}
	saved := copyDeployment(*d)
	_, err := e.deploymentResourceLocked(project, d.Manifest.ResourceID)
	running := e.deploymentRunning[id] != nil
	e.mu.RUnlock()
	if err != nil {
		return saved, err
	}
	if running {
		return saved, nil
	}
	reply, callErr := e.deployments.Call(ctx, deploymentRequest(saved, "reconcile"))
	e.mu.Lock()
	defer e.mu.Unlock()
	d = e.deploymentLocked(project, id)
	if d == nil {
		return saved, ErrNotFound
	}
	if e.deploymentRunning[id] != nil {
		return copyDeployment(*d), nil
	}
	if callErr != nil || reply.Manifest == nil || !deploymentManifestMatches(saved.Manifest, *reply.Manifest) || reply.Receipt == nil || reply.Receipt.ID != id || reply.Receipt.ResourceID != d.Manifest.ResourceID {
		d.Status, d.Error = "unknown", "无法核对节点当前发布状态"
		if callErr == nil {
			callErr = ErrUnavailable
		}
	} else {
		d.Manifest = *reply.Manifest
		d.Receipt = reply.Receipt
		d.Status, d.Error = reply.Receipt.State, reply.Receipt.Error
		deploymentPreparedStatus(d)
	}
	persistCtx, stop := context.WithTimeout(context.Background(), saveTimeout)
	defer stop()
	err = e.deploymentEventLocked(persistCtx, d, "deployment_observed", "已读取节点实际发布状态", actor.ID)
	if err == nil && callErr != nil {
		err = fmt.Errorf("%w: 当前节点状态未确认", ErrUnavailable)
	}
	return copyDeployment(*d), err
}

func (e *Engine) DeploymentFile(ctx context.Context, actor model.Actor, project, id, path string, offset int64) (*model.DeploymentFileContent, error) {
	e.mu.RLock()
	if actor.ID == "" {
		e.mu.RUnlock()
		return nil, ErrForbidden
	}
	if e.closed || e.persistErr != nil {
		e.mu.RUnlock()
		return nil, ErrUnavailable
	}
	if e.projectLocked(project).ID == "" {
		e.mu.RUnlock()
		return nil, ErrNotFound
	}
	d := e.deploymentLocked(project, id)
	if d == nil {
		e.mu.RUnlock()
		return nil, ErrNotFound
	}
	saved := copyDeployment(*d)
	_, err := e.deploymentResourceLocked(project, d.Manifest.ResourceID)
	e.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	request := deploymentRequest(saved, "read")
	request.Path, request.Offset = path, offset
	reply, err := e.deployments.Call(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("%w: 候选文件读取失败", ErrUnavailable)
	}
	if reply.Manifest == nil || !deploymentManifestMatches(saved.Manifest, *reply.Manifest) || reply.File == nil || reply.File.Path != path || reply.File.Offset != offset {
		return nil, ErrUnavailable
	}
	return reply.File, nil
}

func (e *Engine) sendDeploymentRevocationLocked(ctx context.Context, d *model.Deployment, actor string) error {
	for _, op := range d.Operations {
		if op.Operation == "revoke" && (op.State == "running" || op.State == "succeeded") {
			return nil
		}
	}
	op := model.DeploymentOperation{ID: newID("release-op"), Operation: "revoke", ActorID: actor, State: "running", StartedAt: now()}
	d.Operations = append(d.Operations, op)
	if err := e.deploymentEventLocked(ctx, d, "deployment_revocation_requested", "等待节点确认发布批准撤销", actor); err != nil {
		return err
	}
	request := deploymentRequest(*d, "revoke")
	project, id := d.Manifest.ProjectID, d.ID
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		callCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		reply, err := e.deployments.Call(callCtx, request)
		e.mu.Lock()
		defer e.mu.Unlock()
		d := e.deploymentLocked(project, id)
		if d == nil {
			return
		}
		for i := range d.Operations {
			step := &d.Operations[i]
			if step.ID != op.ID {
				continue
			}
			at := now()
			step.FinishedAt = &at
			if err != nil || reply.Receipt == nil || reply.Receipt.ID != id || reply.Receipt.State != "revocation_recorded" {
				step.State = "unknown"
				step.Error = "节点撤销回执未确认；本地批准已失效，需核对节点"
			} else {
				step.State = "succeeded"
			}
		}
		persistCtx, stop := context.WithTimeout(context.Background(), saveTimeout)
		defer stop()
		_ = e.deploymentEventLocked(persistCtx, d, "deployment_revocation_result", "已记录节点撤销回执状态", actor)
	}()
	return nil
}

func (e *Engine) watchDeploymentTask(ctx context.Context, done <-chan struct{}, saved model.Deployment, cancel context.CancelFunc) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var reason string
		select {
		case <-done:
			return
		case <-ctx.Done():
			select {
			case <-done:
				return
			default:
			}
			reason = "发布控制过程结束，停止继续使用此批准"
		case <-ticker.C:
			queryCtx, stop := context.WithTimeout(ctx, 5*time.Second)
			_, err := e.deploymentTask(queryCtx, saved.Manifest.ProjectID, saved.Manifest.TicketID, saved.Manifest.PlanVersion)
			stop()
			if err == nil {
				continue
			}
			reason = "任务停止、方案变化或当前授权无法核对"
		}
		select {
		case <-done:
			return
		default:
		}
		e.mu.Lock()
		d := e.deploymentLocked(saved.Manifest.ProjectID, saved.ID)
		if d != nil && d.Approval != nil {
			persistCtx, stop := context.WithTimeout(context.Background(), saveTimeout)
			if d.Approval.RevokedAt == nil {
				at := now()
				d.Approval.RevokedAt = &at
				_ = e.deploymentEventLocked(persistCtx, d, "deployment_scope_ended", reason, "relay:execution-scope")
			}
			_ = e.sendDeploymentRevocationLocked(persistCtx, d, "relay:execution-scope")
			stop()
		}
		e.mu.Unlock()
		cancel()
		return
	}
}

func (e *Engine) deploymentEventLocked(ctx context.Context, d *model.Deployment, kind, text, actor string) error {
	d.UpdatedAt = now()
	return e.commitEventLocked(ctx, &model.Event{ID: newID("evt"), ProjectID: d.Manifest.ProjectID, Type: kind, Text: text, CreatedAt: now(), Detail: map[string]any{"deployment_id": d.ID, "ticket_id": d.Manifest.TicketID, "plan_version": d.Manifest.PlanVersion, "resource_id": d.Manifest.ResourceID, "status": d.Status, "actor": actor}})
}

// settleInterruptedDeployments runs once at startup. An operation recorded as
// running belonged to the previous process, so nothing will ever finish it:
// mark it unknown, which is what the node receipt check ("核对") expects, and
// stops it from blocking node-share exit forever.
func (e *Engine) settleInterruptedDeployments(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	const reason = "控制服务在操作进行中重启，节点上的实际结果未确认；请先核对节点回执"
	changed := false
	at := now()
	for i := range e.data.Deployments {
		d := &e.data.Deployments[i]
		for j := range d.Operations {
			if op := &d.Operations[j]; op.FinishedAt == nil {
				op.FinishedAt, op.State, op.Error = &at, "unknown", reason
				changed = true
			}
		}
		if d.Status == "running" {
			d.Status, d.Error = "unknown", reason
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return e.saveLocked(ctx, nil)
}

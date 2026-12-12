package engine

import (
	"context"
	"fmt"
	"os"
	"strings"

	"relay/internal/dingtalkops"
	"relay/internal/model"
)

func (e *Engine) visibleCoordinationInputsLocked(actor model.Actor) []model.CoordinationInput {
	out := []model.CoordinationInput{}
	for _, in := range e.data.CoordinationInputs {
		for _, c := range e.data.Coordinations {
			if c.ID == in.ContextID && (c.ProjectID != "" || c.ActorID == actor.ID) {
				out = append(out, in)
				break
			}
		}
	}
	return out
}

func (e *Engine) groupBindLocked(ctx context.Context, actor model.Actor, raw any) (any, error) {
	if !actor.IsOwner() {
		return nil, ErrForbidden
	}
	var in model.GroupBinding
	if err := decode(raw, &in); err != nil {
		return nil, bad(err)
	}
	if e.projectLocked(in.ProjectID).ID == "" {
		return nil, ErrNotFound
	}
	if in.CorpID == "" || in.AccountID == "" || in.ConversationID == "" {
		return nil, bad(fmt.Errorf("verified organization, account and conversation are required"))
	}
	for _, b := range e.data.GroupBindings {
		if b.ProjectID == in.ProjectID && b.CorpID == in.CorpID && b.AccountID == in.AccountID && b.ConversationID == in.ConversationID {
			return map[string]any{"ok": true}, nil
		}
		if b.ProjectID == in.ProjectID || (b.CorpID == in.CorpID && b.AccountID == in.AccountID && b.ConversationID == in.ConversationID) {
			return nil, ErrConflict
		}
	}
	in.CreatedAt = now()
	e.data.GroupBindings = append(e.data.GroupBindings, in)
	return map[string]any{"ok": true}, e.commitLocked(ctx, "", "", "project_group_bound", "Project group bound", in)
}

type groupAuthorizationKey struct{}

func (e *Engine) provisionProjectGroup(ctx context.Context, actor model.Actor, id string) (any, error) {
	if !actor.IsOwner() {
		return nil, ErrForbidden
	}
	e.mu.Lock()
	if guard, ok := ctx.Value(coordinationGuardKey{}).(coordinationGuard); ok && !e.validCoordinationTurnLocked(guard.Context, guard.Input) {
		e.mu.Unlock()
		return nil, ErrForbidden
	}
	if e.closed || e.persistErr != nil || e.connections == nil {
		e.mu.Unlock()
		return nil, ErrUnavailable
	}
	p := e.projectLocked(id)
	if p.ID == "" {
		e.mu.Unlock()
		return nil, ErrNotFound
	}
	cfg := e.connections.DingTalk()
	profileCorp, profileUser, hasProfile := strings.Cut(cfg.DWSProfile, ":")
	corp := cfg.CorpID
	if corp == "" {
		corp = profileCorp
	}
	bound := ""
	for _, b := range e.data.GroupBindings {
		if b.ProjectID == id && (corp == "" || b.CorpID == corp) && b.AccountID == cfg.ClientID {
			bound = b.ConversationID
		}
	}
	if err := e.saveLocked(ctx, nil); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	e.mu.Unlock()
	origin := actorOriginID(actor)
	user := strings.TrimPrefix(origin, "dingtalk:")
	if user == origin {
		if !hasProfile || profileCorp == "" || profileUser == "" {
			return nil, ErrForbidden
		}
		user = profileUser
	}

	if bound != "" {
		job, loadErr := dingtalkops.LoadJob(e.connections, id)
		if loadErr == nil && ((corp != "" && job.CorpID != corp) || job.AccountID != cfg.ClientID || job.Profile != cfg.DWSProfile || job.UserID != user) {
			return nil, fmt.Errorf("原建群操作不属于当前应用或发起身份，不能接续")
		}
		if os.IsNotExist(loadErr) || loadErr == nil && job.Step == "completed" && job.ConversationID == bound {
			return e.projectGroupResult(ctx, id, bound, "completed", nil)
		}
		if loadErr != nil {
			return nil, loadErr
		}
		if job.ConversationID != "" && job.ConversationID != bound {
			return nil, fmt.Errorf("项目已绑定其他群，请核对原建群操作")
		}
	}
	if ctx.Value(groupAuthorizationKey{}) != cfg.Revision+":"+user {
		if err := dingtalkops.GroupAuthorization(ctx, cfg, user, dingtalkops.Run); err != nil {
			return e.projectGroupResult(ctx, id, bound, "authorization_required", err)
		}
	}
	text := "项目「" + p.Name + "」已绑定此群。需求：" + p.Description
	job, err := dingtalkops.CreateGroup(ctx, e.connections, dingtalkops.Run, p.ID, "Relay · "+p.Name, user, text, func(conversation string) error {
		if e.connections.DingTalk().Revision != cfg.Revision {
			return fmt.Errorf("钉钉配置已变化，请核对原建群操作后继续")
		}
		_, err := e.Execute(ctx, actor, model.Command{Type: "project.group.bind", Payload: model.GroupBinding{ProjectID: p.ID, CorpID: corp, AccountID: cfg.ClientID, ConversationID: conversation}})
		return err
	})
	return e.projectGroupResult(ctx, id, job.ConversationID, job.Step, err)
}

func (e *Engine) groupUnbindLocked(ctx context.Context, actor model.Actor, raw any) (any, error) {
	if !actor.IsOwner() {
		return nil, ErrForbidden
	}
	var in struct {
		ProjectID string `json:"project_id"`
	}
	if err := decode(raw, &in); err != nil {
		return nil, bad(err)
	}
	for i, b := range e.data.GroupBindings {
		if b.ProjectID == in.ProjectID {
			e.data.GroupBindings = append(e.data.GroupBindings[:i], e.data.GroupBindings[i+1:]...)
			return map[string]any{"ok": true}, e.commitLocked(ctx, "", "", "project_group_unbound", "Group entry disabled; project history retained", b)
		}
	}
	return nil, ErrNotFound
}

func (e *Engine) NotifyDingTalkGroup(ctx context.Context, id, conversation, text string) error {
	if e.connections == nil {
		return ErrUnavailable
	}
	return dingtalkops.SendOnce(ctx, e.connections, dingtalkops.Run, id, conversation, text)
}

func (e *Engine) NotifyDingTalkRobot(ctx context.Context, id, conversation, user, text string) error {
	if e.connections == nil {
		return ErrUnavailable
	}
	return dingtalkops.SendRobotOnce(ctx, e.connections, id, conversation, user, text)
}

package engine

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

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

// Only a successful read-back of the group can produce this payload. In
// particular, a JSON object submitted to /api/commands cannot stand in for it.
type verifiedGroupBinding struct {
	model.GroupBinding
	revision string
}

func (e *Engine) ProjectGroupBinding(actor model.Actor, project string) (model.GroupBinding, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !actor.IsOwner() {
		return model.GroupBinding{}, ErrForbidden
	}
	if !e.canAccessProjectLocked(e.canonicalActorLocked(actor), project) {
		return model.GroupBinding{}, ErrNotFound
	}
	if err := e.productReadyLocked(); err != nil || e.connections == nil {
		return model.GroupBinding{}, ErrUnavailable
	}
	for _, b := range e.data.GroupBindings {
		if b.ProjectID == project {
			return b, nil
		}
	}
	return model.GroupBinding{}, nil
}

// BindExistingProjectGroup only reads DWS. Neither opening project settings
// nor binding a known group may create a chat, add members or send a message.
func (e *Engine) BindExistingProjectGroup(ctx context.Context, actor model.Actor, project, conversation string, run dingtalkops.Runner) error {
	current, err := e.ProjectGroupBinding(actor, project)
	if err != nil {
		return err
	}
	conversation = strings.TrimSpace(conversation)
	if conversation == "" || len(conversation) > 512 || strings.HasPrefix(conversation, "-") ||
		strings.IndexFunc(conversation, unicode.IsSpace) >= 0 || strings.IndexFunc(conversation, unicode.IsControl) >= 0 {
		return bad(fmt.Errorf("请填写有效的钉钉群 ID（openConversationId）"))
	}
	cfg := e.connections.DingTalk()
	corp, user, ok := strings.Cut(cfg.DWSProfile, ":")
	if !cfg.Enabled || cfg.ClientID == "" || cfg.ClientSecret == "" {
		return bad(fmt.Errorf("请先在设置 → IM 启用钉钉机器人"))
	}
	if !ok || corp == "" || user == "" || strings.Contains(user, ":") || (cfg.CorpID != "" && cfg.CorpID != corp) {
		return bad(fmt.Errorf("请先在设置 → IM 完成本企业的 DWS 授权"))
	}
	if current.ProjectID != "" {
		if current.CorpID == corp && current.AccountID == cfg.ClientID && current.ConversationID == conversation {
			return nil
		}
		return fmt.Errorf("%w: 此项目已绑定其他群，请刷新后核对", ErrConflict)
	}
	// Do not hold the engine lock across external reads. Execute rechecks
	// project access, uniqueness and the configuration revision at commit.
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := dingtalkops.GroupAuthorization(ctx, cfg, user, run); err != nil {
		return bad(fmt.Errorf("无法确认当前企业的 DWS 授权，请在设置 → IM 检查授权账号和 CLI 版本"))
	}
	if err := dingtalkops.VerifyGroup(ctx, run, cfg, conversation, user, true); err != nil {
		return bad(fmt.Errorf("无法核实群成员，请检查群 ID、成员查询权限，并确保授权账号和机器人都已入群"))
	}
	if ctx.Err() != nil {
		return ErrUnavailable
	}
	_, err = e.Execute(ctx, actor, model.Command{Type: "project.group.bind", Payload: verifiedGroupBinding{
		GroupBinding: model.GroupBinding{ProjectID: project, CorpID: corp, AccountID: cfg.ClientID, ConversationID: conversation},
		revision:     cfg.Revision,
	}})
	return err
}

func (e *Engine) groupBindLocked(ctx context.Context, actor model.Actor, raw any) (any, error) {
	if !actor.IsOwner() {
		return nil, ErrForbidden
	}
	verified, ok := raw.(verifiedGroupBinding)
	if !ok {
		return nil, bad(fmt.Errorf("请在项目设置中核验并绑定已有群"))
	}
	if e.connections == nil || e.connections.DingTalk().Revision != verified.revision {
		return nil, fmt.Errorf("%w: 钉钉配置已变化，请重新核验群成员", ErrConflict)
	}
	in := verified.GroupBinding
	if !e.canAccessProjectLocked(e.canonicalActorLocked(actor), in.ProjectID) {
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
			return nil, fmt.Errorf("%w: 此项目或钉钉群已有绑定，请先核对原绑定", ErrConflict)
		}
	}
	in.CreatedAt = now()
	e.data.GroupBindings = append(e.data.GroupBindings, in)
	return map[string]any{"ok": true}, e.productCommitLocked(ctx, actor, in.ProjectID, "project_group_bound", in.ProjectID)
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
		_, err := e.Execute(ctx, actor, model.Command{Type: "project.group.bind", Payload: verifiedGroupBinding{
			GroupBinding: model.GroupBinding{ProjectID: p.ID, CorpID: corp, AccountID: cfg.ClientID, ConversationID: conversation},
			revision:     cfg.Revision,
		}})
		return err
	})
	return e.projectGroupResult(ctx, id, job.ConversationID, job.Step, err)
}

func (e *Engine) groupUnbindLocked(ctx context.Context, actor model.Actor, raw any) (any, error) {
	if !actor.IsOwner() {
		return nil, ErrForbidden
	}
	var in struct {
		ProjectID      string     `json:"project_id"`
		ConversationID string     `json:"conversation_id"`
		CreatedAt      *time.Time `json:"created_at"`
	}
	if err := decode(raw, &in); err != nil {
		return nil, bad(err)
	}
	if !e.canAccessProjectLocked(e.canonicalActorLocked(actor), in.ProjectID) {
		return nil, ErrNotFound
	}
	for i, b := range e.data.GroupBindings {
		if b.ProjectID == in.ProjectID {
			if b.ConversationID != in.ConversationID || in.CreatedAt == nil || !b.CreatedAt.Equal(*in.CreatedAt) {
				return nil, fmt.Errorf("%w: 群绑定已变化，请刷新后重新确认", ErrConflict)
			}
			e.data.GroupBindings = append(e.data.GroupBindings[:i], e.data.GroupBindings[i+1:]...)
			return map[string]any{"ok": true}, e.productCommitLocked(ctx, actor, b.ProjectID, "project_group_unbound", b.ProjectID)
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

package engine

import (
	"context"
	"fmt"
	"slices"

	"relay/internal/model"
)

func (e *Engine) validateTaskParticipantsLocked(project string, participants []string) error {
	if len(participants) > 200 {
		return ErrBadRequest
	}
	seen := map[string]bool{}
	for _, id := range participants {
		if id == "" || seen[id] || !e.canAccessProjectLocked(e.canonicalActorLocked(model.Actor{ID: id}), project) {
			return fmt.Errorf("%w: 参与人员必须是当前项目成员，且不能重复", ErrBadRequest)
		}
		seen[id] = true
	}
	return nil
}

// Collaboration preferences do not change the frozen execution/approval version.
func (e *Engine) ConfigureTaskCollaboration(ctx context.Context, actor model.Actor, project, task string, version int, participants []string, syncToGroup bool) (model.SuperagentDraft, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if version < 0 {
		return model.SuperagentDraft{}, ErrBadRequest
	}
	if err := e.productReadyLocked(); err != nil {
		return model.SuperagentDraft{}, err
	}
	if !e.canAccessProjectLocked(actor, project) {
		return model.SuperagentDraft{}, ErrNotFound
	}
	d := e.superagentDraftLocked(project, task)
	if d == nil {
		return model.SuperagentDraft{}, ErrNotFound
	}
	if version != d.CollaborationVersion {
		if d.CollaborationVersion == version+1 && slices.Equal(d.Participants, participants) && d.SyncToGroup == syncToGroup {
			return copySuperagentDraft(*d), nil
		}
		return model.SuperagentDraft{}, fmt.Errorf("%w: 协作设置已变化，请刷新后重试", ErrConflict)
	}
	if err := e.validateTaskParticipantsLocked(project, participants); err != nil {
		return model.SuperagentDraft{}, err
	}
	c, _ := e.ensureTaskConversationLocked(*d)
	for i := range e.data.ConversationFollows {
		f := &e.data.ConversationFollows[i]
		if f.ConversationID == c.ID && f.Automatic && slices.Contains(d.Participants, f.ActorID) && !slices.Contains(participants, f.ActorID) {
			f.Following = false
		}
		if f.ConversationID == c.ID && f.Automatic && slices.Contains(participants, f.ActorID) {
			f.Following = true
		}
	}
	d.Participants = append([]string{}, participants...)
	d.SyncToGroup = syncToGroup
	d.CollaborationVersion++
	e.ensureTaskConversationLocked(*d)
	err := e.productCommitLocked(ctx, actor, project, "task_collaboration_changed", task)
	return copySuperagentDraft(*d), err
}

func (e *Engine) ProjectTaskMessageSource(project, task string, after, limit int) (any, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.projectLocked(project).ID == "" {
		return nil, ErrNotFound
	}
	d := e.superagentDraftLocked(project, task)
	if d == nil || d.MessageSource == nil {
		return nil, ErrNotFound
	}
	if after < 0 || limit < 1 || limit > 100 {
		return nil, ErrBadRequest
	}
	start := min(after, len(d.MessageSource.Messages))
	end := min(start+limit, len(d.MessageSource.Messages))
	return map[string]any{"conversationId": d.MessageSource.ConversationID, "messages": cloneProduct(d.MessageSource.Messages[start:end]), "next": end, "hasMore": end < len(d.MessageSource.Messages)}, nil
}

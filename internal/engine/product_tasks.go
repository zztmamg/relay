package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"

	"relay/internal/model"
	"relay/internal/superagent"
)

type ProductTask struct {
	Entry          model.SuperagentDraft `json:"entry"`
	ConversationID string                `json:"conversationId"`
	Runtime        json.RawMessage       `json:"runtime,omitempty"`
	AllowedActions []string              `json:"allowedActions"`
	RuntimeStatus  string                `json:"runtimeStatus"`
}

type taskProjection struct {
	PrimaryTriggerIDs []string `json:"primaryTriggerIds"`
	ID                string   `json:"id"`
	Title             string   `json:"title"`
	ThreadID          string   `json:"threadId"`
	SessionID         string   `json:"sessionId"`
	Mandate           struct {
		Actor struct {
			ID string `json:"id"`
		} `json:"actor"`
	} `json:"mandate"`
	Origin struct {
		TriggerID  string   `json:"triggerId"`
		TriggerIDs []string `json:"triggerIds"`
	} `json:"origin"`
	Ended *struct {
		By string `json:"by"`
	} `json:"ended"`
	ExecutionStop *struct {
		State string `json:"state"`
	} `json:"executionStop"`
}

func (e *Engine) ProductTasks(ctx context.Context, actor model.Actor, project string) ([]ProductTask, error) {
	if err := e.RequireProjectAccess(actor, project); err != nil {
		return nil, err
	}
	var raw struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	runtimeStatus := "unconfigured"
	if e.superagent != nil {
		result, err := e.superagent.Request(ctx, actor, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/tasks", nil)
		if err != nil {
			var missing *superagent.Error
			if errors.As(err, &missing) && missing.Status == http.StatusNotFound {
				runtimeStatus = "unbound"
			} else {
				runtimeStatus = "unavailable"
			}
		} else if err = json.Unmarshal(result, &raw); err != nil {
			return nil, err
		} else {
			runtimeStatus = "available"
		}
	}
	// A hand-off the project assistant declined never becomes a ticket. Ask
	// the runtime what happened to each hand-off still waiting, so the item
	// does not sit at "waiting" forever.
	declined := map[string]string{}
	if runtimeStatus == "available" {
		e.mu.RLock()
		query := url.Values{}
		for _, d := range e.data.SuperagentDrafts {
			if d.ProjectID == project && d.TicketID == "" && d.Start != nil && len(query["id"]) < 100 {
				query.Add("id", d.Start.InputID)
			}
		}
		e.mu.RUnlock()
		if len(query["id"]) > 0 {
			if result, err := e.superagent.Request(ctx, actor, http.MethodGet, "/v1/projects/"+url.PathEscape(project)+"/inputs?"+query.Encode(), nil); err == nil {
				var page struct {
					Receipts []struct {
						InputID  string `json:"inputId"`
						State    string `json:"state"`
						Decision string `json:"decision"`
						Reason   string `json:"reason"`
						TicketID string `json:"ticketId"`
					} `json:"receipts"`
				}
				if json.Unmarshal(result, &page) == nil {
					for _, r := range page.Receipts {
						if r.State == "failed" && r.Decision != "" && r.TicketID == "" {
							declined[r.InputID] = r.Reason
						}
					}
				}
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return nil, err
	}
	if !e.canAccessProjectLocked(actor, project) {
		return nil, ErrNotFound
	}
	changed := false
	for i := range e.data.SuperagentDrafts {
		d := &e.data.SuperagentDrafts[i]
		if d.ProjectID != project || d.TicketID != "" || d.Start == nil {
			continue
		}
		if reason, ok := declined[d.Start.InputID]; ok {
			if reason == "" {
				reason = "项目助手未接手这次交办。"
			}
			d.StartFailure, d.Start = reason, nil
			changed = true
		}
	}
	runtimes := map[string]json.RawMessage{}
	for _, r := range raw.Tasks {
		var t taskProjection
		if json.Unmarshal(r, &t) != nil || t.ID == "" {
			return nil, fmt.Errorf("%w: 无效运行时任务", ErrUnavailable)
		}
		runtimes[t.ID] = r
		var entry *model.SuperagentDraft
		for i := range e.data.SuperagentDrafts {
			d := &e.data.SuperagentDrafts[i]
			if d.ProjectID != project {
				continue
			}
			if d.TicketID == t.ID {
				entry = d
				break
			}
			if d.TicketID == "" && d.Start != nil {
				var receipt struct {
					ID string `json:"id"`
				}
				_ = json.Unmarshal(d.Start.Receipt, &receipt)
				if receipt.ID == "" {
					// The runtime may have accepted the hand-off although Go
					// never stored its receipt (timeout, closed browser). The
					// trigger ID is derived from the input ID, so the ticket
					// can still be matched instead of appearing as a second task.
					receipt.ID = triggerKey(project, d.Start.InputID)
				}
				primary := slices.Contains(t.PrimaryTriggerIDs, receipt.ID)
				if t.PrimaryTriggerIDs == nil { // compatibility with the previously deployed runtime
					primary = t.Origin.TriggerID == receipt.ID || slices.Contains(t.Origin.TriggerIDs, receipt.ID)
				}
				if receipt.ID != "" && primary {
					entry = d
					entry.TicketID = t.ID
					changed = true
					break
				}
			}
		}
		if entry == nil {
			id := newID("task-view")
			e.data.SuperagentDrafts = append(e.data.SuperagentDrafts, model.SuperagentDraft{ID: id, ProjectID: project, OwnerID: t.Mandate.Actor.ID, Version: 1, Title: t.Title, Goal: t.Title, TicketID: t.ID, CreatedAt: now(), UpdatedAt: now()})
			changed = true
		}
	}
	out := []ProductTask{}
	for _, d := range e.data.SuperagentDrafts {
		if d.ProjectID != project {
			continue
		}
		conversation, restored := e.ensureTaskConversationLocked(d)
		changed = changed || restored
		actions := []string{"discuss"}
		if d.TicketID == "" {
			actions = append(actions, "dispatch")
		} else {
			var t taskProjection
			_ = json.Unmarshal(runtimes[d.TicketID], &t)
			if d.Participants == nil {
				changed = e.autoFollowConversationLocked(conversation, t.Mandate.Actor.ID) || changed
			}
			if t.ID != "" && t.Ended == nil {
				actions = append(actions, "pause", "stop")
			}
			// The task ended but nobody confirmed its work really stopped.
			// Offer the check again, or the directory and any node-share
			// exit keep waiting on it.
			if t.Ended != nil && t.ExecutionStop != nil && t.ExecutionStop.State == "unknown" {
				actions = append(actions, "confirm_stop")
			}
			if t.ID != "" && (t.Ended == nil || t.Ended.By != "human") {
				actions = append(actions, "input")
			}
		}
		out = append(out, ProductTask{Entry: copySuperagentDraft(d), ConversationID: conversation.ID, Runtime: slices.Clone(runtimes[d.TicketID]), AllowedActions: actions, RuntimeStatus: runtimeStatus})
	}
	if changed {
		if err := e.productCommitLocked(ctx, actor, project, "task_views_updated", project); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (e *Engine) DiscussionTarget(ctx context.Context, actor model.Actor, c model.Conversation) (string, string, error) {
	if c.Kind != "task" {
		return "", "", nil
	}
	e.mu.RLock()
	d := e.superagentDraftLocked(c.ProjectID, c.TaskID)
	unstarted := d != nil && d.Start == nil && d.TicketID == ""
	e.mu.RUnlock()
	if unstarted {
		return "", "", nil
	}
	tasks, err := e.ProductTasks(ctx, actor, c.ProjectID)
	if err != nil {
		return "", "", err
	}
	for _, t := range tasks {
		if t.Entry.ID != c.TaskID {
			continue
		}
		var rt taskProjection
		if t.Entry.TicketID == "" {
			return "", "", nil
		}
		if json.Unmarshal(t.Runtime, &rt) != nil {
			// The runtime cannot be read right now. Use the ticket and thread
			// Go already recorded, so the comment is saved and shown as
			// waiting for delivery instead of being refused and lost. The
			// runtime re-checks the ticket's state when delivery is retried.
			if t.Entry.Start != nil && t.Entry.Start.ThreadID != "" {
				return t.Entry.TicketID, t.Entry.Start.ThreadID, nil
			}
			return "", "", fmt.Errorf("%w: 任务服务暂时不可用，请稍后重试", ErrUnavailable)
		}
		if rt.Ended != nil && rt.Ended.By == "human" {
			return "", "", fmt.Errorf("%w: 任务已终止，请重新交办", ErrConflict)
		}
		thread := rt.ThreadID
		if thread == "" && t.Entry.Start != nil {
			thread = t.Entry.Start.ThreadID
		}
		if thread == "" {
			return "", "", fmt.Errorf("%w: 任务来源讨论缺失", ErrConflict)
		}
		return rt.ID, thread, nil
	}
	return "", "", ErrNotFound
}

func (e *Engine) DispatchProductTask(ctx context.Context, actor model.Actor, project, id string, version int) (model.SuperagentDraft, error) {
	// Discussion is shared; any current project member may dispatch it. The
	// old drafts endpoint retains its original author-only editing behavior.
	if err := e.RequireProjectAccess(actor, project); err != nil {
		return model.SuperagentDraft{}, err
	}
	err := e.EnsureProductRuntime(ctx, actor, project)
	preflight := err != nil
	if !preflight {
		var sent model.SuperagentDraft
		sent, err = e.startSuperagentDraft(ctx, actor, project, id, version, true)
		if err == nil {
			return sent, nil
		}
	}

	// Access, the version and the start receipt may all have changed during
	// the socket call. Never replace a frozen input on an uncertain delivery.
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if readyErr := e.productReadyLocked(); readyErr != nil {
		return model.SuperagentDraft{}, readyErr
	}
	d := e.superagentDraftLocked(project, id)
	if d == nil || !e.canAccessProjectLocked(actor, project) {
		return model.SuperagentDraft{}, ErrNotFound
	}
	if d.Version != version {
		return model.SuperagentDraft{}, ErrConflict
	}
	if d.TicketID != "" || d.Start != nil && d.Start.AcceptedAt != nil {
		return copySuperagentDraft(*d), nil
	}
	var remote *superagent.Error
	withdrawing := errors.As(err, &remote) && remote.Status == http.StatusConflict && remote.Code == "node_share_withdrawing"
	if preflight && d.Start == nil || withdrawing {
		message := "项目助手暂时无法接手，请检查运行服务后在本任务重新交办。"
		if withdrawing {
			message = "节点共享正在退出，无法接手新工作。请确认共享状态后在原任务重试。"
		} else if !filepath.IsAbs(e.projectLocked(project).Path) {
			message = "项目缺少有效工作目录，请在项目设置中补齐后重新交办。"
		} else if remote != nil && remote.Code == "node_unconfigured" {
			message = "项目节点尚未接入执行环境，请完成接入后重新交办。"
		}
		if d.StartFailure != message {
			d.StartFailure, d.UpdatedAt = message, now()
			if saveErr := e.productCommitLocked(ctx, actor, project, "task_dispatch_failed", id); saveErr != nil {
				return model.SuperagentDraft{}, saveErr
			}
		}
	}
	return copySuperagentDraft(*d), err
}

func (e *Engine) DiscussionDispatchAnchor(actor model.Actor, project, task string) (string, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !e.canAccessProjectLocked(e.canonicalActorLocked(actor), project) {
		return "", ErrNotFound
	}
	d := e.superagentDraftLocked(project, task)
	if d == nil || d.Start == nil {
		return "", ErrConflict
	}
	return d.Start.InputID, nil
}

// triggerKey mirrors the runtime's key('relay', project, inputId): the first
// 32 hex digits of SHA-256 over the JSON array of the three strings.
func triggerKey(project, inputID string) string {
	raw, _ := json.Marshal([]string{"relay", project, inputID})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:32]
}

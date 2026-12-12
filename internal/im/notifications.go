package im

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type notification struct {
	AssistantID     string    `json:"assistant_id,omitempty"`
	SettleInputs    []string  `json:"settle_inputs,omitempty"`
	Quote           string    `json:"quote,omitempty"`
	Purpose         string    `json:"purpose,omitempty"`
	SourceMessageID string    `json:"source_message_id,omitempty"`
	ThreadID        string    `json:"thread_id,omitempty"`
	UpdateOnly      bool      `json:"update_only,omitempty"`
	Success         bool      `json:"success,omitempty"`
	ProjectID       string    `json:"project_id,omitempty"`
	TicketID        string    `json:"ticket_id,omitempty"`
	ID              string    `json:"id"`
	ConversationID  string    `json:"conversation_id"`
	SenderID        string    `json:"sender_id"`
	ActorID         string    `json:"actor_id,omitempty"`
	Watch           string    `json:"watch"`
	Fingerprint     string    `json:"fingerprint"`
	Response        Response  `json:"response"`
	Attempts        int       `json:"attempts"`
	NextAttempt     time.Time `json:"next_attempt"`
	Sent            bool      `json:"sent"`
	Cancelled       bool      `json:"cancelled,omitempty"`
	LastError       string    `json:"last_error,omitempty"`
}

func (r *Router) conversations(ctx context.Context) ([]conversation, error) {
	if r.DB == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
	}
	if r.DB == nil {
		out := []conversation{}
		for _, c := range r.mem().Conversations {
			raw, _ := json.Marshal(c)
			var copy conversation
			_ = json.Unmarshal(raw, &copy)
			out = append(out, copy)
		}
		return out, nil
	}
	rows, err := r.DB.QueryContext(ctx, `SELECT data FROM relay_im_conversations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []conversation{}
	for rows.Next() {
		var data []byte
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		var c conversation
		if err = json.Unmarshal(data, &c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CaptureNotifications compares business state, not generated prose. Progress
// coalesces by watched object; a failed send never invokes Execute again.
func (r *Router) CaptureNotifications(ctx context.Context) error {
	if r.Superagent == nil {
		return nil
	}
	conversations, err := r.conversations(ctx)
	if err != nil {
		return err
	}
	for _, original := range conversations {
		if err := func() error {
			unlock := r.conversationsMu.Lock(original.Key)
			defer unlock()
			c, err := r.loadConversation(ctx, original.Key, original.SenderID)
			if err != nil {
				return err
			}
			if !r.ownsConversation(c.Key) {
				return nil
			}
			actor, ok := r.actor(conversationCorp(c.Key), c.SenderID)
			if !ok {
				return nil
			}
			s, err := r.Snapshot(actor)
			if err != nil {
				return err
			}
			if err := r.captureSuperagent(ctx, &c, s); err != nil {
				return err
			}
			return nil
		}(); err != nil {
			return err
		}
	}
	return nil
}

func (r *Router) saveNotification(ctx context.Context, c conversation, n notification) error {
	if r.DB == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
	}
	if r.DB == nil {
		r.mem().Outbox[n.ID] = n
		r.mem().Conversations[c.Key] = cloneIM(c)
		return nil
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	data, err := json.Marshal(n)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO relay_im_outbox(id,conversation_id,data) VALUES($1,$2,$3) ON CONFLICT(id) DO UPDATE SET data=$3,status='pending',attempts=0,next_attempt_at=now()`, n.ID, c.Key, data); err != nil {
		return err
	}
	data, err = json.Marshal(c)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE relay_im_conversations SET data=$2,updated_at=now() WHERE id=$1`, c.Key, data); err != nil {
		return err
	}
	return tx.Commit()
}
func (r *Router) pendingNotifications(ctx context.Context, now time.Time) ([]notification, error) {
	if r.DB == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
	}
	if r.DB == nil {
		out := []notification{}
		for _, n := range r.mem().Outbox {
			if !n.Sent && !n.Cancelled && !n.NextAttempt.After(now) {
				out = append(out, n)
			}
		}
		return out, nil
	}
	rows, err := r.DB.QueryContext(ctx, `SELECT data,attempts FROM relay_im_outbox WHERE status='pending' AND next_attempt_at<=$1 AND ($2='' OR conversation_id::jsonb->>0=$2) AND ($3='' OR conversation_id::jsonb->>2=$3) ORDER BY created_at LIMIT 20`, now, r.CorpID, r.AccountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []notification{}
	for rows.Next() {
		var data []byte
		var attempts int
		if err = rows.Scan(&data, &attempts); err != nil {
			return nil, err
		}
		var n notification
		if err = json.Unmarshal(data, &n); err != nil {
			return nil, err
		}
		n.Attempts = attempts
		out = append(out, n)
	}
	return out, rows.Err()
}
func (r *Router) recordDelivery(ctx context.Context, n notification, err error, now time.Time) error {
	if r.DB == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
	}
	n.Attempts++
	if err == nil {
		n.Sent = true
		n.LastError = ""
	} else {
		// Transport errors may contain URLs or response details. Persist only a
		// safe summary; the operation ledger keeps any required reconciliation.
		n.LastError = "通知投递失败，请检查机器人权限、网络或投递核对记录"
		shift := n.Attempts
		if shift > 6 {
			shift = 6
		}
		n.NextAttempt = now.Add(time.Duration(1<<shift) * time.Second)
	}
	if r.DB == nil {
		if latest, ok := r.mem().Outbox[n.ID]; ok && latest.Fingerprint == n.Fingerprint {
			r.mem().Outbox[n.ID] = n
		}
		return nil
	}
	if err == nil {
		_, err = r.DB.ExecContext(ctx, `UPDATE relay_im_outbox SET status='sent',attempts=$2,data=data-'last_error' WHERE id=$1 AND data->>'fingerprint'=$3`, n.ID, n.Attempts, n.Fingerprint)
	} else {
		_, err = r.DB.ExecContext(ctx, `UPDATE relay_im_outbox SET attempts=$2,next_attempt_at=$3,data=jsonb_set(data,'{last_error}',to_jsonb($5::text)) WHERE id=$1 AND data->>'fingerprint'=$4`, n.ID, n.Attempts, n.NextAttempt, n.Fingerprint, n.LastError)
	}
	return err
}

// FlushNotifications uses configured cards or authenticated, unexpired Stream
// session webhooks, with native app-token proactive messages when configured.
// The transport ledger holds ambiguous outcomes and resumes confirmed parts.
// Delivery retries never repeat the underlying business action.
func (r *Router) FlushNotifications(ctx context.Context, send func(context.Context, string, string) error, now time.Time) error {
	deliveryFailed := false
	pending, err := r.pendingNotifications(ctx, now)
	if err != nil {
		return err
	}
	for _, n := range pending {
		// Old task-state projections must not race the restored Router replies.
		// Preserve the record as cancelled rather than claiming it was sent.
		if r.Superagent != nil && (strings.HasPrefix(n.Watch, "sa:task:") || strings.HasPrefix(n.Watch, "sa:project:")) {
			n.Cancelled = true
			n.LastError = "任务回复已交由 Super-agent Router；旧状态通知取消"
			if r.DB == nil {
				r.mu.Lock()
				r.mem().Outbox[n.ID] = n
				r.mu.Unlock()
			} else {
				data, marshalErr := json.Marshal(n)
				if marshalErr != nil {
					return marshalErr
				}
				_, err = r.DB.ExecContext(ctx, `UPDATE relay_im_outbox SET status='cancelled',data=$2 WHERE id=$1`, n.ID, data)
			}
			if err != nil {
				return err
			}
			continue
		}
		if !r.ownsConversation(n.ConversationID) {
			continue
		}
		boundActor, bound := r.actor(conversationCorp(n.ConversationID), n.SenderID)
		c, err := r.loadConversation(ctx, n.ConversationID, n.SenderID)
		c.SenderID = n.SenderID
		if err != nil {
			return err
		}
		if bound {
			// A notice addressed to one person is dropped when the sender of
			// this conversation is no longer that person.
			state, stateErr := r.Snapshot(boundActor)
			if stateErr != nil {
				return stateErr
			}
			allowed := n.ActorID == "" || n.ActorID == state.Actor.ID
			if n.ProjectID != "" {
				projectAllowed := false
				for _, project := range state.Projects {
					projectAllowed = projectAllowed || project.ID == n.ProjectID
				}
				allowed = allowed && projectAllowed
				if c.ConversationType == "2" {
					allowed = allowed && r.saGroupProject(c, state) == n.ProjectID
				}
			}
			if !allowed {
				err = r.recordDelivery(ctx, n, nil, now)
				if err != nil {
					return err
				}
				continue
			}
		}

		if !bound || (!validTarget(c, now) && r.DeliverNotification == nil) {
			deliveryFailed = true
			err = r.recordDelivery(ctx, n, fmt.Errorf("notification target unavailable"), now)
			if err != nil {
				return err
			}
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var deliveryErr error
		if r.DeliverNotification != nil {
			deliveryErr = r.DeliverNotification(ctx, c, n)
		} else {
			deliveryErr = send(ctx, c.Webhook, n.Response.Text())
		}
		if deliveryErr != nil {
			deliveryFailed = true
		}
		err = r.recordDelivery(ctx, n, deliveryErr, now)
		if err != nil {
			return err
		}
	}
	if deliveryFailed {
		return fmt.Errorf("通知投递失败，待处理记录已保留")
	}
	return nil
}

func (r *Router) runNotifications(ctx context.Context, revisions <-chan int64, send func(context.Context, string, string) error, report func(error)) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	dirty := true
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-revisions:
			if !ok {
				return
			}
			dirty = true
		case <-tick.C:
			if dirty || r.Superagent != nil { // task state lives in the runtime, which publishes no revisions here
				if err := r.CaptureNotifications(ctx); err != nil {
					report(fmt.Errorf("通知状态保存失败"))
					continue
				}
				dirty = false
			}
			if err := r.FlushNotifications(ctx, send, time.Now()); err != nil {
				report(fmt.Errorf("通知投递或队列处理失败，请检查机器人权限、网络或投递核对记录"))
			}
		}
	}
}

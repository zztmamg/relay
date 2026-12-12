package im

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Keys include the application, organization, conversation and actual bound
// sender. A person's choice in a group never changes another person's target.
func (r *Router) conversationKey(m Message) string {
	channel := m.Channel
	if channel == "" {
		channel = "dingtalk"
	}
	account := m.AccountID
	if account == "" {
		account = r.AccountID
	}
	sender := m.SenderID
	// One record per group: members share the group's conversation.
	if m.ConversationType == "2" {
		sender = "project-group"
	}
	raw, _ := json.Marshal([]string{m.CorpID, channel, account, m.ConversationID, sender})
	return string(raw)
}

type conversation struct {
	References        map[string]replyReference   `json:"references,omitempty"`
	SuperagentActor   string                      `json:"superagent_actor,omitempty"`
	SuperagentTargets map[string]superagentTarget `json:"superagent_targets,omitempty"`
	SuperagentInputs  map[string][]string         `json:"superagent_inputs,omitempty"`
	// InputActors remembers who sent each request (input ID -> person ID), so
	// a plan or reply can be addressed to the person who asked.
	InputSenders  map[string]string `json:"input_senders,omitempty"`
	InputTickets  map[string]string `json:"input_tickets,omitempty"`
	InputTexts    map[string]string `json:"input_texts,omitempty"`
	InputMessages map[string]string `json:"input_messages,omitempty"`
	InputActors   map[string]string `json:"input_actors,omitempty"`
	// AssistantID is the personal assistant of the workspace this private
	// chat talks to; empty means the person's first workspace.
	AssistantID      string            `json:"assistant_id,omitempty"`
	ChoiceOwner      string            `json:"choice_owner,omitempty"`
	Key              string            `json:"key"`
	ConversationType string            `json:"conversation_type,omitempty"`
	SenderID         string            `json:"sender_id"`
	ProjectID        string            `json:"project_id,omitempty"`
	TaskID           string            `json:"task_id,omitempty"`
	SessionID        string            `json:"session_id,omitempty"`
	Mode             string            `json:"mode,omitempty"`
	Runtime          string            `json:"runtime,omitempty"`
	Model            string            `json:"model,omitempty"`
	Pending          string            `json:"pending,omitempty"`
	Choices          []Choice          `json:"choices,omitempty"`
	Generation       int64             `json:"generation"`
	Webhook          string            `json:"webhook,omitempty"`
	WebhookExpires   int64             `json:"webhook_expires,omitempty"`
	Watches          map[string]string `json:"watches,omitempty"`
	QuestionID       string            `json:"question_id,omitempty"`
	Answers          map[string]string `json:"answers,omitempty"`
}
type receipt struct {
	Status   string
	Response Response
}
type memoryStorage struct {
	Conversations map[string]conversation
	Receipts      map[string]receipt
	Outbox        map[string]notification
}

func (r *Router) mem() *memoryStorage {
	if r.memory == nil {
		r.memory = &memoryStorage{Conversations: map[string]conversation{}, Receipts: map[string]receipt{}, Outbox: map[string]notification{}}
	}
	return r.memory
}
func (r *Router) initStorage(ctx context.Context) error {
	for _, query := range []string{
		// Preserve the original receipt table to suppress pre-upgrade retries whose
		// actor/conversation identity was not recorded and cannot be reconstructed.
		`CREATE TABLE IF NOT EXISTS relay_im_receipts (id TEXT PRIMARY KEY, status TEXT NOT NULL, response TEXT NOT NULL DEFAULT '', created_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
		`CREATE TABLE IF NOT EXISTS relay_im_conversations (id TEXT PRIMARY KEY, data JSONB NOT NULL, updated_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
		`CREATE TABLE IF NOT EXISTS relay_im_message_receipts (id TEXT PRIMARY KEY, status TEXT NOT NULL, response JSONB, created_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
		`CREATE TABLE IF NOT EXISTS relay_im_cards (id TEXT PRIMARY KEY, source_key TEXT UNIQUE NOT NULL, data JSONB NOT NULL, updated_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
		`CREATE TABLE IF NOT EXISTS relay_im_outbox (id TEXT PRIMARY KEY, conversation_id TEXT NOT NULL, data JSONB NOT NULL, status TEXT NOT NULL DEFAULT 'pending', attempts INTEGER NOT NULL DEFAULT 0, next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(), created_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
	} {
		if _, err := r.DB.ExecContext(ctx, query); err != nil {
			return err
		}
	}
	return nil
}
func (r *Router) loadConversation(ctx context.Context, key, sender string) (conversation, error) {
	if r.DB == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
	}
	c := conversation{Key: key, SenderID: sender, Mode: "task", Watches: map[string]string{}}
	if r.DB == nil {
		if v, ok := r.mem().Conversations[key]; ok {
			raw, _ := json.Marshal(v)
			_ = json.Unmarshal(raw, &c)
		}
		return c, nil
	}
	var data []byte
	err := r.DB.QueryRowContext(ctx, `SELECT data FROM relay_im_conversations WHERE id=$1`, key).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	err = json.Unmarshal(data, &c)
	if c.Watches == nil {
		c.Watches = map[string]string{}
	}
	return c, err
}
func (r *Router) claimReceipt(ctx context.Context, key string) (bool, receipt, error) {
	if r.DB == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
	}
	if r.DB == nil {
		old, ok := r.mem().Receipts[key]
		if !ok {
			r.mem().Receipts[key] = receipt{Status: "processing"}
		}
		return !ok, old, nil
	}
	result, err := r.DB.ExecContext(ctx, `INSERT INTO relay_im_message_receipts(id,status) VALUES($1,'processing') ON CONFLICT DO NOTHING`, key)
	if err != nil {
		return false, receipt{}, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, receipt{}, err
	}
	if n > 0 {
		return true, receipt{}, nil
	}
	var rec receipt
	var data []byte
	err = r.DB.QueryRowContext(ctx, `SELECT status,response FROM relay_im_message_receipts WHERE id=$1`, key).Scan(&rec.Status, &data)
	if err == nil && len(data) > 0 {
		err = json.Unmarshal(data, &rec.Response)
	}
	return false, rec, err
}
func (r *Router) finishReceipt(ctx context.Context, key string, c conversation, response Response) error {
	if r.DB == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
	}
	if r.DB == nil {
		r.mem().Conversations[c.Key] = cloneIM(c)
		r.mem().Receipts[key] = receipt{Status: "done", Response: response}
		return nil
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO relay_im_conversations(id,data) VALUES($1,$2) ON CONFLICT(id) DO UPDATE SET data=$2,updated_at=now()`, c.Key, data); err != nil {
		return err
	}
	data, err = json.Marshal(response)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE relay_im_message_receipts SET status='done',response=$2 WHERE id=$1`, key, data); err != nil {
		return err
	}
	return tx.Commit()
}
func receiptKey(key, id string) string { raw, _ := json.Marshal([]string{key, id}); return string(raw) }
func validTarget(c conversation, now time.Time) bool {
	return validWebhook(c.Webhook) && c.WebhookExpires > now.UnixMilli()
}

func conversationCorp(key string) string {
	var parts []string
	if json.Unmarshal([]byte(key), &parts) == nil && len(parts) == 5 {
		return parts[0]
	}
	return ""
}

func (r *Router) ownsConversation(key string) bool {
	var parts []string
	if json.Unmarshal([]byte(key), &parts) != nil || len(parts) != 5 || parts[1] != "dingtalk" {
		return false
	}
	return (r.CorpID == "" || parts[0] == r.CorpID) && (r.AccountID == "" || parts[2] == r.AccountID)
}

func (r *Router) legacyReceipt(ctx context.Context, m Message) (bool, error) {
	if r.DB == nil {
		return false, nil
	}
	var exists bool
	err := r.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM relay_im_receipts WHERE id=$1)`, m.CorpID+":"+m.ID).Scan(&exists)
	return exists, err
}

func cloneIM[T any](value T) T {
	raw, _ := json.Marshal(value)
	var copy T
	_ = json.Unmarshal(raw, &copy)
	return copy
}

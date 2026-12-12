package dingtalkops

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"relay/internal/localconfig"
)

// Job is a recoverable external operation. Unknown is never silently retried.
type Job struct {
	NextPart         int        `json:"next_part,omitempty"`
	PartCount        int        `json:"part_count,omitempty"`
	UpdatedAt        *time.Time `json:"updated_at,omitempty"`
	Transport        string     `json:"transport,omitempty"`
	RecipientID      string     `json:"recipient_id,omitempty"`
	CorpID           string     `json:"corp_id"`
	AccountID        string     `json:"account_id"`
	Profile          string     `json:"profile"`
	Text             string     `json:"text,omitempty"`
	ConfirmedByOwner bool       `json:"confirmed_by_owner,omitempty"`
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	UserID           string     `json:"user_id"`
	ConversationID   string     `json:"conversation_id,omitempty"`
	Step             string     `json:"step"`
	Error            string     `json:"error,omitempty"`
	Revision         string     `json:"revision"`
}

var groupMu sync.Mutex
var safeJob = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)

func jobPath(store *localconfig.Store, id string) string {
	return filepath.Join(store.PrivateDir(), "dingtalk-groups", id+".json")
}
func LoadJob(store *localconfig.Store, id string) (Job, error) {
	var j Job
	if !safeJob.MatchString(id) {
		return j, errors.New("invalid group operation ID")
	}
	b, err := os.ReadFile(jobPath(store, id))
	if err != nil {
		return j, err
	}
	err = json.Unmarshal(b, &j)
	return j, err
}
func saveJob(store *localconfig.Store, j Job) error {
	now := time.Now().UTC()
	j.UpdatedAt = &now
	return localconfig.WritePrivate(jobPath(store, j.ID), j)
}
func nestedString(v any, key string) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	if s, ok := m[key].(string); ok && s != "" {
		return s
	}
	for _, wrapper := range []string{"result", "data", "conversation", "chat"} {
		if s := nestedString(m[wrapper], key); s != "" {
			return s
		}
	}
	return ""
}

// CreateGroup uses the explicitly configured user's authorization. The request
// initiator becomes group owner; never substitute another person's identity.
func CreateGroup(ctx context.Context, store *localconfig.Store, run Runner, id, name, user, text string, beforeNotify ...func(string) error) (Job, error) {
	groupMu.Lock()
	defer groupMu.Unlock()
	c := store.DingTalk()
	profileCorp, profileUser, hasProfile := strings.Cut(c.DWSProfile, ":")
	if !hasProfile || profileCorp == "" || profileUser != user || (c.CorpID != "" && profileCorp != c.CorpID) {
		return Job{}, errors.New("发起用户需要在当前组织授权 DWS；不会借用其他用户身份建群")
	}
	corp := c.CorpID
	if corp == "" {
		corp = profileCorp
	}
	if !safeJob.MatchString(id) {
		return Job{}, errors.New("invalid group operation ID")
	}
	j, err := LoadJob(store, id)
	if os.IsNotExist(err) {
		j = Job{ID: id, Name: name, UserID: user, Step: "pending", Revision: c.Revision, Text: text, CorpID: corp, AccountID: c.ClientID, Profile: c.DWSProfile}
		err = saveJob(store, j)
	}
	if err != nil {
		return j, err
	}
	if j.Transport == "app" || (corp != "" && j.CorpID != corp) || j.AccountID != c.ClientID || j.Profile != c.DWSProfile {
		return j, errors.New("group operation belongs to another application or authorized identity")
	}
	if j.Revision != c.Revision {
		j.Revision = c.Revision
		if err := saveJob(store, j); err != nil {
			return j, err
		}
	}
	if j.UserID != user || j.Name != name {
		return j, errors.New("group operation belongs to another configuration or request")
	}
	if j.Step == "add_bot_unknown" {
		// An acknowledged add may have lost its response. Reconcile by reading
		// the existing group, never by adding the bot a second time.
		if err := VerifyGroup(ctx, run, c, j.ConversationID, user, true); err != nil {
			return j, err
		}
		j.Step, j.Error = "verified", ""
		if err := saveJob(store, j); err != nil {
			return j, err
		}
	}
	if strings.HasSuffix(j.Step, "_unknown") {
		return j, errors.New("外部操作结果未知，请核对已有群与消息；不会自动重复创建或发送")
	}
	fail := func(err error) (Job, error) { j.Error = err.Error(); _ = saveJob(store, j); return j, err }
	step := func(unknown string, args ...string) (map[string]any, error) {
		j.Step = unknown
		j.Error = ""
		if err := saveJob(store, j); err != nil {
			return nil, err
		}
		return Call(ctx, run, c.DWSProfile, append(args, "--yes")...)
	}
	if j.Step == "pending" {
		out, err := step("create_unknown", "chat", "+chat-create", "--name", name, "--users", user, "--type", "INTERNAL")
		if err != nil {
			return fail(err)
		}
		j.ConversationID = nestedString(out, "openConversationId")
		if j.ConversationID == "" {
			return fail(errors.New("建群回执缺少 openConversationId，需核对；不会重新创建"))
		}
		j.Step = "created"
		if err = saveJob(store, j); err != nil {
			return j, err
		}
	}
	if j.Step == "created" {
		_, err := step("add_bot_unknown", "chat", "+chat-add-bot", "--id", j.ConversationID, "--robot-code", c.ClientID)
		if err != nil {
			return fail(err)
		}
		j.Step = "bot_added"
		if err = saveJob(store, j); err != nil {
			return j, err
		}
	}
	if j.Step == "bot_added" {
		if err := VerifyGroup(ctx, run, c, j.ConversationID, user, true); err != nil {
			return fail(err)
		}

		j.Step = "verified"
		if err = saveJob(store, j); err != nil {
			return j, err
		}
	}
	if j.Step == "verified" {
		j.Text = text // Refresh only before the first send; unknown deliveries retain their original text.
		for _, bind := range beforeNotify {
			if err := bind(j.ConversationID); err != nil {
				return fail(err)
			}
		}
		_, err := step("notify_unknown", "chat", "+messages-send", "--as", "bot", "--robot-code", c.ClientID, "--group", j.ConversationID, "--at-user-ids", user, "--text", j.Text)
		if err != nil {
			return fail(err)
		}
		j.Step = "completed"
		if err = saveJob(store, j); err != nil {
			return j, err
		}
	}
	return j, nil
}
func containsValue(v any, key, value string) bool {
	switch x := v.(type) {
	case map[string]any:
		if x[key] == value {
			return true
		}
		for _, c := range x {
			if containsValue(c, key, value) {
				return true
			}
		}
	case []any:
		for _, c := range x {
			if containsValue(c, key, value) {
				return true
			}
		}
	}
	return false
}
func CheckedDoctor(ctx context.Context, store *localconfig.Store, run Runner) Report {
	r := Doctor(ctx, store.DingTalk(), run)
	// Current permission probes are authoritative. Historical delivery receipts
	// belong to operation records and cannot prove a permission is still granted.
	r.Ready = len(r.Checks) > 0
	for _, check := range r.Checks {
		if !check.Optional && check.Status != "passed" {
			r.Ready = false
		}
	}

	return r
}

// SendOnce records the attempt before sending. Unknown delivery is held rather
// than replayed, because bot messages have no provider idempotency key.
func SendOnce(ctx context.Context, store *localconfig.Store, run Runner, id, conversation, text string) error {
	groupMu.Lock()
	defer groupMu.Unlock()
	if !safeJob.MatchString(id) {
		return errors.New("invalid notification ID")
	}
	c := store.DingTalk()
	j, err := LoadJob(store, id)
	if err == nil {
		if j.Step == "completed" {
			return nil
		}
		if j.Step != "retry_requested" {
			return errors.New("消息投递结果未知，请核对；不会重复发送")
		}
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	j = Job{ID: id, ConversationID: conversation, Revision: c.Revision, Step: "notify_unknown", Text: text, CorpID: c.CorpID, AccountID: c.ClientID, Profile: c.DWSProfile}
	if err = saveJob(store, j); err != nil {
		return err
	}
	_, err = Call(ctx, run, c.DWSProfile, "chat", "+messages-send", "--as", "bot", "--robot-code", c.ClientID, "--group", conversation, "--text", text, "--yes")
	if err != nil {
		j.Error = err.Error()
		_ = saveJob(store, j)
		return err
	}
	j.Step = "completed"
	return saveJob(store, j)
}

func ListJobs(store *localconfig.Store) ([]Job, error) {
	entries, err := os.ReadDir(filepath.Join(store.PrivateDir(), "dingtalk-groups"))
	if os.IsNotExist(err) {
		return []Job{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Job{}
	c := store.DingTalk()
	profileCorp, _, _ := strings.Cut(c.DWSProfile, ":")
	corp := c.CorpID
	if corp == "" {
		corp = profileCorp
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		j, err := LoadJob(store, id)
		if err != nil {
			return nil, err
		}
		if (corp == "" || j.CorpID == "" || j.CorpID == corp) && j.AccountID == c.ClientID && (j.Transport == "app" || j.Profile == c.DWSProfile) {
			out = append(out, j)
		}
	}
	return out, nil
}

// Reconciliation only advances using an existing, explicitly supplied group
// whose membership was read back, or an owner's explicit delivery confirmation.
func ReconcileGroup(ctx context.Context, store *localconfig.Store, run Runner, id, conversation string, received, notCompleted bool) (Job, error) {
	unlock := robotJobs.Lock(store.PrivateDir() + ":" + id)
	defer unlock()
	groupMu.Lock()
	defer groupMu.Unlock()
	j, err := LoadJob(store, id)
	if err != nil {
		return j, err
	}
	c := store.DingTalk()
	profileCorp, _, _ := strings.Cut(c.DWSProfile, ":")
	corp := c.CorpID
	if corp == "" {
		corp = profileCorp
	}
	if (corp != "" && j.CorpID != "" && j.CorpID != corp) || j.AccountID != c.ClientID || (j.Transport != "app" && j.Profile != c.DWSProfile) {
		return j, errors.New("operation belongs to another application or authorized identity")
	}
	j.Revision = c.Revision
	if received && notCompleted {
		return j, errors.New("conflicting delivery confirmations")
	}
	if notCompleted {
		switch j.Step {
		case "create_unknown":
			j.Step = "pending"
		case "add_bot_unknown":
			j.Step = "created"
		case "notify_unknown", "rejected":
			if j.UserID == "" {
				j.Step = "retry_requested"
			} else {
				j.Step = "verified"
			}
		default:
			return j, errors.New("operation does not require an explicit retry decision")
		}
		j.ConfirmedByOwner = true
		j.Error = ""
		return j, saveJob(store, j)
	}
	switch j.Step {
	case "create_unknown":
		if conversation == "" {
			return j, errors.New("请填写实际已创建群的 ID；不按群名推断")
		}
		if err := VerifyGroup(ctx, run, c, conversation, j.UserID, false); err != nil {
			return j, err
		}

		j.ConversationID = conversation
		j.Step = "created"
	case "add_bot_unknown":
		if err := VerifyGroup(ctx, run, c, j.ConversationID, j.UserID, true); err != nil {
			return j, err
		}

		j.Step = "bot_added"
	case "notify_unknown":
		if !received {
			return j, errors.New("请先在钉钉确认消息是否实际送达；不会重发")
		}
		j.Step = "completed"
		if j.Transport == "app" {
			j.NextPart++
			if j.NextPart < j.PartCount {
				j.Step = "retry_requested"
			}
		}
		j.ConfirmedByOwner = true
	default:
		return j, errors.New("该操作不需要未知结果核对")
	}
	j.Error = ""
	return j, saveJob(store, j)
}

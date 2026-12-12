// Package im connects DingTalk's official Stream transport to the same application
// commands used by the Web. It does not own native sessions or execute agents.
package im

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"relay/internal/dingtalkops"
	"relay/internal/keylock"
	"relay/internal/model"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

type Message struct {
	QuotedID, QuotedText                       string
	Pictures                                   []string
	Attachments                                []string
	Notice                                     string
	ID, SenderID, CorpID, ConversationID, Text string
	Channel, AccountID                         string
	Webhook                                    string
	WebhookExpires                             int64
	ActionRef, Action                          string
	CardID                                     string
	ConversationType                           string
}
type Handler func(context.Context, Message) (string, error)
type Config struct {
	WebURL, ClientID, ClientSecret, CorpID, DWSProfile string
	SendText                                           func(context.Context, string, string, string, string) error
	OnRouter                                           func(*Router)
	Workspaces                                         func(context.Context, model.Actor) ([]model.PersonalWorkspace, error)
	Assistant                                          func(ctx context.Context, actor model.Actor, assistantID, method, suffix string, body any) (json.RawMessage, error)
}
type Status struct {
	Inbound       model.IMInboundHealth `json:"inbound"`
	LastReplyAt   string                `json:"last_reply_at,omitempty"`
	DeliveryError string                `json:"delivery_error,omitempty"`
	Configured    bool                  `json:"configured"`
	Connected     bool                  `json:"connected"`
	Started       bool                  `json:"started"`
	Error         string                `json:"error,omitempty"`
	LastMessageAt string                `json:"last_message_at,omitempty"`
}
type Bridge struct {
	config           Config
	handler          Handler
	router           *Router
	cardMu           sync.Mutex
	cardToken        string
	cardTokenExpires time.Time
	mu               sync.Mutex
	status           Status
	http             *http.Client
	// Serialize callbacks so identical native messages cannot concurrently mutate state.
	lastObserved time.Time
	callbackMu   keylock.Map
	replies      map[string]string
}

func New(cfg Config, handler Handler) *Bridge {
	return &Bridge{config: cfg, handler: handler, status: Status{Configured: cfg.ClientID != "" && cfg.ClientSecret != "", Inbound: model.IMInboundHealth{StartedAt: time.Now().UTC().Format(time.RFC3339)}}, replies: map[string]string{}, http: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect not allowed") }}}
}
func (b *Bridge) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.status
	if s.Connected && (b.lastObserved.IsZero() || time.Since(b.lastObserved) > 3*time.Minute) {
		s.Connected = false
		s.Error = "连接心跳已过期，等待重新确认"
	}
	return s
}
func (b *Bridge) Run(ctx context.Context) error {
	if !b.Status().Configured {
		return nil
	}
	if b.handler == nil {
		return errors.New("IM command handler is missing")
	}
	return b.runStream(ctx)
}
func (b *Bridge) receive(ctx context.Context, data *chatbot.BotCallbackDataModel) ([]byte, error) {
	b.observeRobotCallback(data)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if data == nil || data.MsgId == "" {
		return nil, errors.New("missing message identity")
	}
	if data.SenderCorpId == "" || (b.config.CorpID != "" && data.SenderCorpId != b.config.CorpID) {
		b.inboundOutcome("rejected", "企业身份不匹配", "")
		return nil, errors.New("untrusted corporation")
	}
	sender := data.SenderStaffId
	if sender == "" {
		sender = data.SenderId
	}
	if sender == "" {
		return nil, errors.New("missing sender")
	}
	unlock := b.callbackMu.Lock(data.ConversationId + ":" + sender)
	defer unlock()
	m := Message{ID: data.MsgId, SenderID: sender, CorpID: data.SenderCorpId, AccountID: b.config.ClientID, ConversationID: data.ConversationId, ConversationType: data.ConversationType, Channel: "dingtalk", Webhook: data.SessionWebhook, WebhookExpires: data.SessionWebhookExpiredTime}
	m.Text, m.Notice = inboundText(data)
	enrichIncoming(ctx, data, &m)
	if m.Text == "" && len(m.Pictures) > 0 {
		m.Text = "请查看这条消息中的图片。"
		m.Notice = ""
	}
	if b.config.SendText == nil && !validWebhook(m.Webhook) {
		b.mu.Lock()
		b.status.DeliveryError = "回复地址未通过校验"
		b.mu.Unlock()
		return nil, errors.New("invalid reply endpoint")
	}
	b.mu.Lock()
	b.status.LastMessageAt = time.Now().UTC().Format(time.RFC3339)
	b.mu.Unlock()
	b.observed()
	if m.Text == "" {
		if b.router != nil {
			if _, ok := b.router.actor(m.CorpID, sender); !ok {
				return []byte(""), nil
			}
		}
		if m.Notice == "" {
			m.Notice = "请发送需要处理的内容。"
		}
		return []byte(""), b.sendText(ctx, m, "unsupported:"+m.ID, m.Notice)
	}
	b.inboundOutcome("parsed", "", "")
	var response Response
	var err error
	if b.router != nil {
		response, err = b.router.HandleResponse(ctx, m)
	} else {
		key := receiptKey(m.CorpID+":"+m.ConversationID+":"+m.SenderID, m.ID)
		b.mu.Lock()
		prior, seen := b.replies[key]
		b.mu.Unlock()
		if seen {
			response.Summary = prior
		} else {
			response.Summary, err = b.handler(ctx, m)
			if err == nil {
				b.mu.Lock()
				b.replies[key] = response.Summary
				b.mu.Unlock()
			}
		}
	}
	if err != nil {
		b.inboundOutcome("route_failed", "消息未可靠入队", "")
		return nil, err
	}
	b.recordInboundResponse(response)
	if response.InputID != "" && !response.Repeated {
		_ = b.react(ctx, m, "收到", false)
	}
	if response.Empty() {
		return []byte(""), nil
	}
	err = b.sendText(ctx, m, "input:"+m.ID, response.Text())
	if err == nil {
		b.recordReply("")
	} else {
		b.mu.Lock()
		b.status.DeliveryError = "已收到消息，但回复投递失败或结果未知"
		b.mu.Unlock()
	}
	return []byte(""), err
}

func (b *Bridge) sendText(ctx context.Context, m Message, id, text string) error {
	if b.config.SendText != nil {
		user := ""
		if m.ConversationType == "1" {
			user = m.SenderID
		}
		return b.config.SendText(ctx, saID(m.CorpID, b.config.ClientID, m.ConversationID, id), m.ConversationID, user, text)
	}
	return b.reply(ctx, m.Webhook, text)
}

func validWebhook(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.Host != "oapi.dingtalk.com" || u.User != nil || u.Fragment != "" {
		return false
	}
	// Stream session replies use sendBySession, not the custom robot webhook.
	return (u.Path == "/robot/send" && u.Query().Get("access_token") != "") ||
		(u.Path == "/robot/sendBySession" && u.Query().Get("session") != "")
}
func (b *Bridge) reply(ctx context.Context, endpoint, text string) error {
	if !validWebhook(endpoint) {
		return errors.New("invalid reply endpoint")
	}
	for _, part := range dingtalkops.MarkdownParts(text, 12000) {
		if err := b.replyPart(ctx, endpoint, part.Content); err != nil {
			return err
		}
	}
	return nil
}
func (b *Bridge) replyPart(ctx context.Context, endpoint, text string) error {
	payload, _ := json.Marshal(map[string]any{"msgtype": "text", "text": map[string]string{"content": text}})
	req, e := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(payload))
	if e != nil {
		return errors.New("invalid reply request")
	}
	req.Header.Set("Content-Type", "application/json")
	res, e := b.http.Do(req)
	if e != nil {
		return dingtalkops.UnknownDelivery("钉钉回复结果未知，不自动重发")
	}
	defer res.Body.Close()
	var body struct {
		ErrCode int `json:"errcode"`
	}
	if e = json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&body); e != nil || res.StatusCode >= 500 {
		return dingtalkops.UnknownDelivery("钉钉回复结果未知")
	}
	if res.StatusCode != 200 || body.ErrCode != 0 {
		return dingtalkops.RejectedDelivery(fmt.Sprintf("钉钉回复被拒绝（HTTP %d）", res.StatusCode), res.StatusCode == 429)
	}
	return nil
}

// notify shares the verified session reply transport with interactive replies.
func (b *Bridge) notify(ctx context.Context, endpoint, text string) error {
	err := b.reply(ctx, endpoint, text)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.status.DeliveryError = err.Error()
	} else {
		b.status.LastReplyAt = time.Now().UTC().Format(time.RFC3339)
		b.status.DeliveryError = ""
	}
	return err
}

func (b *Bridge) appAPI(ctx context.Context, method, path string, body any, token string) (map[string]any, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.dingtalk.com"+path, bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("invalid DingTalk request")
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("x-acs-dingtalk-access-token", token)
	}
	res, err := b.http.Do(req)
	if err != nil {
		return nil, dingtalkops.UnknownDelivery("钉钉请求结果未知")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if res.StatusCode >= 500 {
			return nil, dingtalkops.UnknownDelivery("钉钉响应结果未知")
		}
		return nil, dingtalkops.RejectedDelivery(fmt.Sprintf("钉钉请求被拒绝（HTTP %d）", res.StatusCode), res.StatusCode == 429)
	}
	var result map[string]any
	if err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&result); err != nil {
		return nil, dingtalkops.UnknownDelivery("钉钉响应无法核对")
	}
	if result["success"] == false {
		return nil, dingtalkops.RejectedDelivery("钉钉请求被拒绝", false)
	}
	if code, ok := result["code"].(string); ok && code != "" && code != "0" {
		return nil, dingtalkops.RejectedDelivery("钉钉请求被拒绝", false)
	}
	return result, nil
}

func (b *Bridge) appAccessToken(ctx context.Context) (string, error) {
	b.cardMu.Lock()
	if b.cardToken != "" && time.Now().Add(time.Minute).Before(b.cardTokenExpires) {
		token := b.cardToken
		b.cardMu.Unlock()
		return token, nil
	}
	b.cardMu.Unlock()
	result, err := b.appAPI(ctx, http.MethodPost, "/v1.0/oauth2/accessToken", map[string]string{"appKey": b.config.ClientID, "appSecret": b.config.ClientSecret}, "")
	if err != nil {
		return "", err
	}
	token, _ := result["accessToken"].(string)
	expires, _ := result["expireIn"].(float64)
	if token == "" || expires <= 0 {
		return "", errors.New("钉钉应用授权暂不可用")
	}
	b.cardMu.Lock()
	defer b.cardMu.Unlock()
	b.cardToken = token
	b.cardTokenExpires = time.Now().Add(time.Duration(expires) * time.Second)
	return token, nil
}

func (b *Bridge) recordReply(deliveryError string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.status.LastReplyAt = time.Now().UTC().Format(time.RFC3339)
	b.status.DeliveryError = deliveryError
}

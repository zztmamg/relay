package im

import (
	"context"
	"fmt"
	"strings"

	"relay/internal/model"
)

// Response is channel-independent; DingTalk renders a configured card template
// or its text fallback. Opaque action references never become business authority.
type Response struct {
	FullTextOmitted bool     `json:"full_text_omitted,omitempty"`
	NoticeID        string   `json:"notice_id,omitempty"`
	Repeated        bool     `json:"-"`
	DetailURL       string   `json:"detail_url,omitempty"`
	InputID         string   `json:"input_id,omitempty"`
	Watch           string   `json:"watch,omitempty"`
	Summary         string   `json:"summary"`
	Status          string   `json:"status,omitempty"`
	Detail          string   `json:"detail,omitempty"`
	Choices         []Choice `json:"choices,omitempty"`
	Action          *Choice  `json:"action,omitempty"`
}
type Choice struct {
	ProjectID string `json:"project_id,omitempty"`
	Label     string `json:"label"`
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Reference string `json:"reference"`
	Version   int    `json:"version,omitempty"`
	Epoch     int64  `json:"epoch,omitempty"`
	RunID     string `json:"run_id,omitempty"`
	OwnerOnly bool   `json:"owner_only,omitempty"`
	Candidate string `json:"candidate,omitempty"`
	Used      bool   `json:"used,omitempty"`
}

func (r Response) Text() string {
	lines := []string{r.Summary}
	if r.Status != "" {
		lines = append(lines, r.Status)
	}
	if r.Detail != "" {
		lines = append(lines, r.Detail)
	}
	for i, c := range r.Choices {
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, c.Label))
	}
	if r.DetailURL != "" {
		lines = append(lines, "查看完整对话与过程："+r.DetailURL)
	}
	return strings.Join(lines, "\n")
}
func say(text string) Response { return Response{Summary: text} }

// Empty reports a response with nothing to show. Relay stays quiet when a
// message was only passed on: the answer comes from whoever handles it.
func (r Response) Empty() bool {
	return r.Summary == "" && r.Status == "" && r.Detail == "" && len(r.Choices) == 0 && r.Action == nil
}
func (r *Router) HandleResponse(ctx context.Context, m Message) (Response, error) {
	unlock := r.conversationsMu.Lock(r.conversationKey(m))
	defer unlock()
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	actor, ok := r.actor(m.CorpID, m.SenderID)
	if !ok {
		return say(r.unlinkedReply(ctx, m)), nil
	}

	if r.CorpID != "" && m.CorpID != r.CorpID {
		return say("企业身份不匹配，操作未执行。"), nil
	}
	if r.AccountID != "" && m.AccountID != "" && m.AccountID != r.AccountID {
		return say("应用身份不匹配，操作未执行。"), nil
	}
	if m.ID == "" {
		return say("消息标识缺失，操作未执行。"), nil
	}
	legacy, err := r.legacyReceipt(ctx, m)
	if err != nil {
		return say("历史回执核对失败，请在 Web 核对，不自动重复执行。"), nil
	}
	if legacy {
		return say("此消息在升级前已受理。请在 Web 核对执行结果，不自动重复执行。"), nil
	}
	key := r.conversationKey(m)
	rk := receiptKey(key, m.ID)
	claimed, rec, err := r.claimReceipt(ctx, rk)
	if err != nil {
		return Response{}, err
	}
	if !claimed {
		if rec.Status == "done" {
			response := rec.Response
			response.Repeated = true
			return response, nil
		}
		return say("此消息已受理，执行结果尚未核对；请在 Web 查看，不自动重复执行。"), nil
	}
	c, err := r.loadConversation(ctx, key, m.SenderID)
	if err != nil {
		return Response{}, err
	}
	c.ConversationType = m.ConversationType
	if validWebhook(m.Webhook) {
		c.Webhook = m.Webhook
		c.WebhookExpires = m.WebhookExpires
		c.ConversationType = m.ConversationType
	}
	if len(m.Pictures) > 0 && r.PrepareMedia != nil {
		if err := r.PrepareMedia(ctx, actor, &m); err != nil {
			return Response{}, err
		}
	}
	menuGeneration := c.Generation
	var response Response
	if strings.HasPrefix(strings.TrimSpace(m.Text), "绑定 ") && m.ConversationType == "1" {
		_, err = r.Execute(ctx, actor, model.Command{Type: "identity.link.confirm", Payload: map[string]any{"code": strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m.Text), "绑定 "))}})
		response = say("已绑定 Web 身份。之后使用同一条 WSS 主对话；原 IM 历史保留且未合并。")
	} else if m.ActionRef != "" {
		response, err = r.callback(ctx, actor, &c, m)
	} else {
		response, err = r.superagentConversation(ctx, actor, &c, m)
	}
	if err != nil {
		response = say("操作未执行或未获确认：" + err.Error() + "。请在 Web 核对。")
	}
	if c.Generation != menuGeneration {
		c.ChoiceOwner = m.SenderID
	}
	if err = r.finishReceipt(ctx, rk, c, response); err != nil {
		return Response{}, err
	}
	return response, nil
}
func projectName(s model.State, id string) string {
	for _, p := range s.Projects {
		if p.ID == id {
			return p.Name
		}
	}
	return "当前项目"
}

// unlinkedReply tells a sender who has no Relay account linked how to link
// one. The link is sent only in a private chat: in a group anyone could open
// it and attach this DingTalk identity to their own account.
func (r *Router) unlinkedReply(ctx context.Context, m Message) string {
	if r.CorpID != "" && m.CorpID != r.CorpID {
		return "企业身份不匹配，操作未执行。"
	}
	if m.ConversationType != "1" {
		return "你的钉钉账号还没有关联 Relay 账号。请先私聊我，我会发给你关联链接。"
	}
	if r.MintBinding == nil || !usableNotificationURL(r.WebURL) {
		return "你的钉钉账号还没有关联 Relay 账号，而且管理员尚未通过外部访问地址保存过钉钉配置，暂时无法生成关联链接。请联系所有者在外部访问地址下保存一次设置。"
	}
	token, err := r.MintBinding(ctx, m.CorpID, m.SenderID)
	if err != nil {
		return "暂时无法生成关联链接，请稍后再发一条消息重试。"
	}
	return "你的钉钉账号还没有关联 Relay 账号。请在 15 分钟内打开下面的链接并登录，即可完成关联：\n" + strings.TrimRight(r.WebURL, "/") + "/?bind=" + token + "\n还没有 Relay 账号的话，请先向所有者要一个邀请链接。"
}

package im

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"
)

func (b *Bridge) observeMalformedFrame() {
	b.mu.Lock()
	i := &b.status.Inbound
	i.MalformedFrameCount++
	i.LastMalformedFrameAt = time.Now().UTC().Format(time.RFC3339)
	i.LastTopic, i.MessageID, i.ConversationID, i.MessageType, i.Mention = "", "", "", "", "unknown"
	b.mu.Unlock()
	b.inboundOutcome("decode_failed", "Stream 数据帧格式无效", "")
}

// Observe before SDK decoding and business validation. Never retain raw data.
func (b *Bridge) observeInboundFrame(frame *payload.DataFrame) {
	mention := "unknown"
	if frame.GetTopic() == payload.BotMessageCallbackTopic {
		var metadata struct {
			IsInAtList *bool `json:"isInAtList"`
		}
		if json.Unmarshal([]byte(frame.Data), &metadata) == nil && metadata.IsInAtList != nil {
			mention = strconv.FormatBool(*metadata.IsInAtList)
		}
	}
	b.mu.Lock()
	i := &b.status.Inbound
	i.FrameCount++
	i.LastFrameAt = time.Now().UTC().Format(time.RFC3339)
	i.LastTopic = boundedMetadata(frame.GetTopic())
	i.Stage, i.Reason, i.InputID = "frame_received", "", ""
	i.MessageID, i.ConversationID, i.MessageType, i.Mention = "", "", "", mention
	b.mu.Unlock()
	slog.Info("dingtalk inbound frame", "topic", boundedMetadata(frame.GetTopic()), "type", boundedMetadata(frame.Type), "is_in_at_list", mention)
}

func boundedMetadata(s string) string {
	if len(s) > 200 {
		return "[oversized metadata]"
	}
	return s
}

func (b *Bridge) observeRobotCallback(data *chatbot.BotCallbackDataModel) {
	b.mu.Lock()
	i := &b.status.Inbound
	i.CallbackCount++
	i.LastCallbackAt = time.Now().UTC().Format(time.RFC3339)
	i.Stage, i.Reason, i.InputID = "received", "", ""
	i.MessageID, i.ConversationID, i.MessageType = "", "", ""
	// Preserve the raw optional flag observed before SDK decoding. The SDK bool
	// defaults to false when absent, which cannot prove a message was not @.
	if data != nil {
		i.MessageID = boundedMetadata(data.MsgId)
		i.ConversationID = boundedMetadata(data.ConversationId)
		i.MessageType = boundedMetadata(data.Msgtype)
	}
	snapshot := *i
	b.mu.Unlock()
	slog.Info("dingtalk robot callback", "message_id", snapshot.MessageID, "conversation_id", snapshot.ConversationID, "message_type", snapshot.MessageType, "is_in_at_list", snapshot.Mention)
}

func (b *Bridge) inboundOutcome(stage, reason, inputID string) {
	b.mu.Lock()
	i := &b.status.Inbound
	i.Stage, i.Reason, i.InputID = stage, reason, inputID
	id := i.MessageID
	b.mu.Unlock()
	slog.Info("dingtalk inbound outcome", "message_id", id, "stage", stage, "reason", reason, "input_id", inputID)
}

func (b *Bridge) recordInboundResponse(response Response) {
	if response.InputID != "" {
		b.inboundOutcome("queued", "已保存主管输入", response.InputID)
	} else {
		b.inboundOutcome("handled", "已生成处理结果或提示，未取得主管输入编号", "")
	}
}

// Preserve the ingestion outcome when only the outgoing reply failed.
func (b *Bridge) replyInbound(ctx context.Context, endpoint, text string) error {
	err := b.reply(ctx, endpoint, text)
	if err != nil {
		b.mu.Lock()
		b.status.DeliveryError = "已收到消息，但回复发送失败；请查看接收阶段及项目处理记录"
		i := b.status.Inbound
		b.mu.Unlock()
		slog.Warn("dingtalk inbound reply failed", "message_id", i.MessageID, "stage", i.Stage, "input_id", i.InputID)
	}
	return err
}

// Known text-bearing shapes only. Filenames and download codes are not user
// instructions. References: Hermes extract_text, OpenClaw extractMessageContent,
// DWS extractCallbackText (versions recorded in implementation documentation).
func inboundText(data *chatbot.BotCallbackDataModel) (text, notice string) {
	if data == nil {
		return "", "消息格式无效，请重新发送文字。"
	}
	if data.Msgtype == "text" || data.Msgtype == "markdown" {
		if text = strings.TrimSpace(data.Text.Content); text != "" {
			return text, ""
		}
	}
	content := data.Content
	if s, ok := content.(string); ok {
		var decoded map[string]any
		if json.Unmarshal([]byte(s), &decoded) == nil && decoded != nil {
			content = decoded
		} else if data.Msgtype == "text" || data.Msgtype == "markdown" {
			return strings.TrimSpace(s), ""
		}
	}
	object, _ := content.(map[string]any)
	field := func(key string) string { s, _ := object[key].(string); return strings.TrimSpace(s) }
	switch data.Msgtype {
	case "text", "markdown":
		for _, key := range []string{"text", "content", "markdown"} {
			if text = field(key); text != "" {
				return text, ""
			}
		}
	case "richText":
		items, _ := object["richText"].([]any)
		var parts []string
		omitted := false
		for _, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				omitted = true
				continue
			}
			kind, _ := m["type"].(string)
			if (kind != "" && kind != "text") || m["skillData"] != nil || m["pictureUrl"] != nil || m["downloadCode"] != nil || m["download_code"] != nil {
				omitted = true
				continue
			}
			s, isText := m["text"].(string)
			if !isText {
				s, isText = m["content"].(string)
			}
			if isText {
				parts = append(parts, s)
			} else {
				omitted = true
			}
		}
		text = strings.TrimSpace(strings.Join(parts, ""))
		if text != "" && omitted {
			return text, "图片将作为附件读取；其他不支持的组件未读取。"
		}
		if text != "" {
			return text, ""
		}
	case "audio":
		if text = field("recognition"); text != "" {
			return text, ""
		}
	}
	return "", "已收到消息，但暂时无法提取可处理的文字。请发送文字内容；图片、文件或语音未识别时不会自动执行任务。"
}

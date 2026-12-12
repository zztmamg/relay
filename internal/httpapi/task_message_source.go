package httpapi

import (
	"fmt"
	"net/http"
	"sort"
	"time"

	"relay/internal/engine"
	"relay/internal/model"
)

// Resolve IDs on the server. The browser cannot invent authors or quote text
// from a private/foreign conversation into a shared project task.
func (s *Server) taskMessageSource(r *http.Request, actor model.Actor, project string, selection model.TaskMessageSelection) (*model.TaskMessageSource, error) {
	c, err := s.e.Conversation(actor, selection.ConversationID)
	if err != nil {
		return nil, err
	}
	if c.Kind != "project_group" || c.ProjectID != project {
		return nil, engine.ErrNotFound
	}
	count := len(selection.MessageIDs) + len(selection.ReplyIDs)
	if count == 0 || count > 100 {
		return nil, fmt.Errorf("%w: 请选择 1～100 条群消息", engine.ErrBadRequest)
	}
	seen := map[string]bool{}
	for _, id := range selection.MessageIDs {
		if seen["message:"+id] {
			return nil, engine.ErrBadRequest
		}
		seen["message:"+id] = true
	}
	for _, id := range selection.ReplyIDs {
		if seen["reply:"+id] {
			return nil, engine.ErrBadRequest
		}
		seen["reply:"+id] = true
	}
	messages, err := s.e.DiscussionMessageUpdates(actor, c.ID, selection.MessageIDs)
	if err != nil {
		return nil, err
	}
	if len(messages) != len(selection.MessageIDs) {
		return nil, fmt.Errorf("%w: 部分所选消息已不可读取", engine.ErrNotFound)
	}
	source := &model.TaskMessageSource{ConversationID: c.ID, Messages: []model.TaskSourceMessage{}}
	for _, message := range messages {
		source.Messages = append(source.Messages, model.TaskSourceMessage{ID: message.ID, Kind: "message", ActorID: message.ActorID, Text: message.Text, CreatedAt: message.CreatedAt.Format(time.RFC3339Nano)})
	}
	if len(selection.ReplyIDs) > 0 {
		replies, status := s.discussionReplies(r, actor, c)
		if status != "available" {
			return nil, fmt.Errorf("%w: AI 群消息暂不可读取，请重试", engine.ErrUnavailable)
		}
		for _, reply := range replies {
			if seen["reply:"+reply.ID] {
				source.Messages = append(source.Messages, model.TaskSourceMessage{ID: reply.ID, Kind: "reply", TicketID: reply.TicketID, Text: reply.Text, CreatedAt: reply.CreatedAt})
			}
		}
	}
	if len(source.Messages) != count {
		return nil, fmt.Errorf("%w: 部分所选消息已不可读取", engine.ErrNotFound)
	}
	size := 0
	for _, message := range source.Messages {
		size += len(message.Text)
	}
	if size > 80000 {
		return nil, fmt.Errorf("%w: 所选消息正文超过 80 KB，请减少选择", engine.ErrBadRequest)
	}
	sort.SliceStable(source.Messages, func(i, j int) bool {
		a, _ := time.Parse(time.RFC3339Nano, source.Messages[i].CreatedAt)
		b, _ := time.Parse(time.RFC3339Nano, source.Messages[j].CreatedAt)
		return a.Before(b)
	})
	return source, nil
}

package httpapi

import (
	"encoding/json"
	"errors"
	"net/url"

	"net/http"
	"relay/internal/model"
	"relay/internal/superagent"
)

type discussionReply struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	Kind      string `json:"kind"`
	TicketID  string `json:"ticketId,omitempty"`
	CreatedAt string `json:"createdAt"`
	InputID   string `json:"inputId,omitempty"`
}

// RelayChannel already persists successful web deliveries. Project groups
// read only their own source thread, never the Router's full Session.
func (s *Server) discussionReplies(r *http.Request, actor model.Actor, c model.Conversation) ([]discussionReply, string) {
	out := []discussionReply{}
	if s.cfg.Superagent == nil {
		return out, "unconfigured"
	}
	raw, err := s.cfg.Superagent.Request(r.Context(), actor, http.MethodGet, "/v1/projects/"+url.PathEscape(c.ProjectID)+"/tasks", nil)
	if err != nil {
		var missing *superagent.Error
		if errors.As(err, &missing) && missing.Status == http.StatusNotFound {
			return out, "unbound"
		}
		return out, "unavailable"
	}
	var page struct {
		Messages []struct {
			ID          string `json:"id"`
			Text        string `json:"text"`
			Kind        string `json:"kind"`
			TicketID    string `json:"ticketId"`
			DeliveredAt string `json:"deliveredAt"`
			Channel     struct {
				Source  string            `json:"source"`
				Thread  string            `json:"thread"`
				Address map[string]string `json:"address"`
			} `json:"channel"`
		} `json:"messages"`
	}
	if json.Unmarshal(raw, &page) != nil {
		return out, "unavailable"
	}
	asked := s.e.GroupAskInputs(actor, c.ID)
	for _, message := range page.Messages {
		// A reply belongs to this group when it answers one of the group's own
		// "ask AI" messages. Requests sent before each ask had its own thread
		// used the group's ID as the thread.
		input := message.Channel.Address["inputId"]
		own := message.Channel.Thread == c.ID || (asked[input] && (message.Channel.Thread == "group-ask-"+input || message.Channel.Thread == "assistant-ask-"+input))
		if message.Channel.Source != "relay" || !own || message.Channel.Address["entry"] != "web" {
			continue
		}
		out = append(out, discussionReply{ID: message.ID, Text: message.Text, Kind: message.Kind, TicketID: message.TicketID, CreatedAt: message.DeliveredAt, InputID: message.Channel.Address["inputId"]})
	}
	return out, "available"
}

// Read-only DSH facts enrich the saved message. An unavailable runtime never
// hides the human discussion, and reading cannot retry or wake an input.
func (s *Server) discussionReceipts(r *http.Request, actor model.Actor, c model.Conversation, messages []model.DiscussionMessage) []model.DiscussionMessage {
	for start := 0; start < len(messages); start += 100 {
		end := min(start+100, len(messages))
		query := url.Values{}
		ids := map[string]int{}
		for i := start; i < end; i++ {
			m := &messages[i]
			if m.Effect == "discussion_only" {
				continue
			}
			id := m.InputID
			if c.Kind == "assistant" || c.Kind == "chat" {
				id = m.ID
			}
			query.Add("id", id)
			ids[id] = i
			m.RuntimeDelivery = json.RawMessage(`{"state":"unavailable"}`)
		}
		if len(ids) == 0 || s.cfg.Superagent == nil {
			continue
		}
		path := "/v1/projects/" + url.PathEscape(c.ProjectID) + "/inputs?" + query.Encode()
		if c.Kind == "assistant" || c.Kind == "chat" {
			path = "/v1/conversations/" + url.PathEscape(c.ID) + "/inputs?" + query.Encode()
		}
		raw, err := s.cfg.Superagent.Request(r.Context(), actor, http.MethodGet, path, nil)
		if err != nil {
			continue
		}
		var page struct {
			Receipts []json.RawMessage `json:"receipts"`
		}
		if json.Unmarshal(raw, &page) != nil {
			continue
		}
		for _, receipt := range page.Receipts {
			var ref struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(receipt, &ref) != nil {
				continue
			}
			for id, i := range ids {
				// Project trigger IDs use opaque upstream keys, so the
				// runtime also returns the caller's stable inputId for correlation.
				var v struct {
					InputID string `json:"inputId"`
				}
				_ = json.Unmarshal(receipt, &v)
				if ref.ID == id || v.InputID == id {
					messages[i].RuntimeDelivery = receipt
					break
				}
			}
		}
	}
	return messages
}

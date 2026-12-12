package model

import (
	"encoding/json"
	"time"
)

// Product records reference DSH sessions and Super-agent tickets; they never
// own an execution loop or a second task lifecycle.
type PersonalWorkspace struct {
	ID          string    `json:"id"`
	OwnerID     string    `json:"ownerId"`
	Name        string    `json:"name"`
	Version     int       `json:"version"`
	AssistantID string    `json:"assistantId"`
	CreatedAt   time.Time `json:"createdAt"`
}

type ProjectAssociation struct {
	WorkspaceID string `json:"workspaceId"`
	ProjectID   string `json:"projectId"`
	Pinned      bool   `json:"pinned"`
}

type ChatContext struct {
	ProjectID string `json:"projectId,omitempty"`
	NodeID    string `json:"nodeId,omitempty"`
	Directory string `json:"directory,omitempty"`
}

type ProjectResource struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // repository, directory, reference
	Name   string `json:"name"`
	NodeID string `json:"nodeId,omitempty"`
	Path   string `json:"path,omitempty"`
	URL    string `json:"url,omitempty"`
}

type Conversation struct {
	ID          string      `json:"id"`
	Kind        string      `json:"kind"` // assistant, chat, project_group, project_assistant, task
	OwnerID     string      `json:"ownerId,omitempty"`
	WorkspaceID string      `json:"workspaceId,omitempty"`
	ProjectID   string      `json:"projectId,omitempty"` // shared scope, not a private Chat's context
	TaskID      string      `json:"taskId,omitempty"`
	Title       string      `json:"title"`
	SessionID   string      `json:"sessionId,omitempty"`
	Context     ChatContext `json:"context"`
	Version     int         `json:"version"`
	CreatedAt   time.Time   `json:"createdAt"`
	// ArchivedAt hides a private chat from the list; its history is kept.
	ArchivedAt *time.Time `json:"archivedAt,omitempty"`
}

type DiscussionInput struct {
	Attachments []string            `json:"attachments,omitempty"`
	Mode        string              `json:"mode,omitempty"`
	ID          string              `json:"id"`
	Text        string              `json:"text"`
	ReplyTo     string              `json:"replyTo,omitempty"`
	ReplyEvent  *DiscussionEventRef `json:"replyEvent,omitempty"`
	Mentions    []string            `json:"mentions,omitempty"`
	MentionAll  bool                `json:"mentionAll,omitempty"`
	Delivery    string              `json:"delivery"` // auto, discussion_only, ai
}

type DiscussionEventRef struct {
	SessionID string `json:"sessionId"`
	Sequence  int    `json:"sequence"`
}

type DiscussionMessage struct {
	InputID string `json:"inputId"`
	DiscussionInput
	ConversationID  string          `json:"conversationId"`
	Sequence        int             `json:"sequence"`
	ActorID         string          `json:"actorId"`
	Source          string          `json:"source"`
	CreatedAt       time.Time       `json:"createdAt"`
	Effect          string          `json:"effect"`        // discussion_only, worker, assistant, chat, router
	DeliveryState   string          `json:"deliveryState"` // saved, pending, accepted, failed
	TicketID        string          `json:"ticketId,omitempty"`
	ThreadID        string          `json:"threadId,omitempty"`
	Receipt         json.RawMessage `json:"receipt,omitempty"`
	Error           string          `json:"error,omitempty"`
	RuntimeDelivery json.RawMessage `json:"runtimeDelivery,omitempty"` // read-only projection of original DSH/Super-agent facts
}

type ConversationFollow struct {
	ConversationID string `json:"conversationId"`
	ActorID        string `json:"actorId"`
	Following      bool   `json:"following"`
	ReadSequence   int    `json:"readSequence"`
	// Automatic distinguishes participation/read metadata from an explicit
	// follow choice. Legacy rows omit it, so existing opt-outs stay respected.
	Automatic bool `json:"automatic,omitempty"`
}

type NotificationRead struct {
	ID      string `json:"id"`
	ActorID string `json:"actorId"`
}

// A version-bound product mutation receipt, never an execution queue.
type ProductMutationReceipt struct {
	Resource string          `json:"resource"`
	Version  int             `json:"version"`
	ActorID  string          `json:"actor_id"`
	Input    json.RawMessage `json:"input"`
	Result   json.RawMessage `json:"result"`
}

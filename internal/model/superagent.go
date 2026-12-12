package model

import (
	"encoding/json"
	"time"
)

// A backlog item is a product document, never a copy of a runtime Ticket.
type SuperagentDraft struct {
	TicketID            string                `json:"ticketId,omitempty"`
	LegacyTaskID        string                `json:"legacyTaskId,omitempty"`
	LegacyTaskUpdatedAt time.Time             `json:"legacyTaskUpdatedAt,omitempty"`
	ID                  string                `json:"id"`
	ProjectID           string                `json:"projectId"`
	OwnerID             string                `json:"ownerId"`
	Version             int                   `json:"version"`
	Title               string                `json:"title"`
	Goal                string                `json:"goal"`
	Acceptance          string                `json:"acceptance"`
	Delivery            string                `json:"delivery"`
	Constraints         string                `json:"constraints"`
	CreatedAt           time.Time             `json:"createdAt"`
	UpdatedAt           time.Time             `json:"updatedAt"`
	Start               *SuperagentDraftStart `json:"start,omitempty"`
	// StartFailure explains why the last hand-off produced no task (the
	// project assistant declined it or was unavailable). The item is then an
	// ordinary draft again and can be edited and handed off once more.
	StartFailure         string             `json:"startFailure,omitempty"`
	MessageSource        *TaskMessageSource `json:"messageSource,omitempty"`
	Participants         []string           `json:"participants"`
	SyncToGroup          bool               `json:"syncToGroup"`
	CollaborationVersion int                `json:"collaborationVersion"`
}

// A task's selected group messages are frozen as attributed source material,
// not replayed as new comments or interpreted as approval to execute.
type TaskMessageSelection struct {
	ConversationID string   `json:"conversationId"`
	MessageIDs     []string `json:"messageIds"`
	ReplyIDs       []string `json:"replyIds,omitempty"`
}

type TaskSourceMessage struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	ActorID   string `json:"actorId,omitempty"`
	TicketID  string `json:"ticketId,omitempty"`
	Text      string `json:"text"`
	CreatedAt string `json:"createdAt"`
}

type TaskMessageSource struct {
	ConversationID string              `json:"conversationId"`
	Messages       []TaskSourceMessage `json:"messages"`
}

// Freeze the source before sending. An absent receipt requires an explicit
// retry of this exact input, not an automatic startup replay or a new input ID.
type SuperagentDraftStart struct {
	DiscussionThrough int             `json:"discussionThrough,omitempty"`
	InputID           string          `json:"inputId"`
	ThreadID          string          `json:"threadId"`
	ActorID           string          `json:"actorId"`
	Source            string          `json:"source"`
	RequestedAt       time.Time       `json:"requestedAt"`
	AcceptedAt        *time.Time      `json:"acceptedAt,omitempty"`
	Receipt           json.RawMessage `json:"receipt,omitempty"`
}

// Read-only projection from the authoritative runtime; never creates a Go Task.
type SuperagentCode struct {
	TaskID          string `json:"taskId"`
	ProjectID       string `json:"projectId"`
	NodeID          string `json:"nodeId"`
	Directory       string `json:"directory"`
	BaseCommit      string `json:"baseCommit"`
	CandidateCommit string `json:"candidateCommit"`
	PlanVersion     int64  `json:"planVersion"`
}

// Human decisions are platform facts, not another copy of the runtime Ticket.
type SuperagentApproval struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	TicketID  string    `json:"ticket_id"`
	Version   int       `json:"version"`
	ActorID   string    `json:"actor_id"`
	Decision  string    `json:"decision"`
	CreatedAt time.Time `json:"created_at"`
}

package model

import (
	"encoding/json"
	"time"
)

// A workspace has one logical supervisor and multiple isolated conversations.
// Project conversations survive changes to their external group binding.
type Coordination struct {
	ToolVersion   int                     `json:"tool_version,omitempty"`
	Generation    int64                   `json:"generation"`
	Checkpoint    *CoordinationCheckpoint `json:"checkpoint,omitempty"`
	ContextBytes  int                     `json:"context_bytes,omitempty"`
	ContextError  string                  `json:"context_error,omitempty"`
	Rebuild       bool                    `json:"rebuild,omitempty"`
	CompactStatus string                  `json:"compact_status,omitempty"`
	ID            string                  `json:"id"`
	WorkspaceID   string                  `json:"workspace_id"`
	SupervisorID  string                  `json:"supervisor_id"`
	ProjectID     string                  `json:"project_id,omitempty"`
	ActorID       string                  `json:"actor_id,omitempty"`
	AgentID       string                  `json:"agent_id"`
	CreatedAt     time.Time               `json:"created_at"`
}
type CoordinationInput struct {
	Progress     string    `json:"progress,omitempty"`
	Kind         string    `json:"kind,omitempty"`
	DelegationID string    `json:"delegation_id,omitempty"`
	CauseID      string    `json:"cause_id,omitempty"`
	AuthorityID  string    `json:"authority_id,omitempty"`
	Generation   int64     `json:"generation,omitempty"`
	Delivery     string    `json:"delivery,omitempty"`
	CorpID       string    `json:"corp_id,omitempty"`
	AccountID    string    `json:"account_id,omitempty"`
	ID           string    `json:"id"`
	ContextID    string    `json:"context_id"`
	AgentID      string    `json:"agent_id,omitempty"`
	Runtime      string    `json:"runtime,omitempty"`
	Model        string    `json:"model,omitempty"`
	Actor        Actor     `json:"actor"`
	Text         string    `json:"text"`
	SourceID     string    `json:"source_id,omitempty"`
	Status       string    `json:"status"`
	Reply        string    `json:"reply,omitempty"`
	Error        string    `json:"error,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}
type GroupBinding struct {
	ProjectID      string    `json:"project_id"`
	CorpID         string    `json:"corp_id"`
	AccountID      string    `json:"account_id"`
	ConversationID string    `json:"conversation_id"`
	CreatedAt      time.Time `json:"created_at"`
}

// Tool receipts prevent replay of model calls from repeating platform mutations.
type CoordinationReceipt struct {
	Key    string          `json:"key"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

type ProjectInitialization struct {
	WorkspaceOnly bool     `json:"workspace_only,omitempty"`
	SourceInputID string   `json:"source_input_id,omitempty"`
	References    []string `json:"references,omitempty"`
	GroupStatus   string   `json:"group_status,omitempty"`
	GroupError    string   `json:"group_error,omitempty"`
	Import        bool     `json:"import,omitempty"`
	ID            string   `json:"id"`
	ActorID       string   `json:"actor_id"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	NodeID        string   `json:"node_id"`
	Path          string   `json:"path"`
	ProjectID     string   `json:"project_id,omitempty"`
	Status        string   `json:"status"`
	Error         string   `json:"error,omitempty"`
}

// Business state lives in the ledger, not in a model-generated summary.
type CoordinationCheckpoint struct {
	Summary   string    `json:"summary"`
	Sources   []string  `json:"sources"`
	Cursor    int       `json:"cursor"`
	Offset    int       `json:"offset,omitempty"`
	Revision  int64     `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
}
type Delegation struct {
	ID               string    `json:"id"`
	ContextID        string    `json:"context_id"`
	ProjectContextID string    `json:"project_context_id"`
	ProjectID        string    `json:"project_id"`
	Actor            Actor     `json:"actor"`
	AuthorityID      string    `json:"authority_id"`
	Goal             string    `json:"goal"`
	Constraints      string    `json:"constraints,omitempty"`
	TaskIDs          []string  `json:"task_ids"`
	Status           string    `json:"status"`
	Summary          string    `json:"summary,omitempty"`
	Revision         int64     `json:"revision"`
	InputID          string    `json:"input_id"`
	CreatedAt        time.Time `json:"created_at"`
}
type DelegationAction struct {
	Key          string `json:"key"`
	Payload      string `json:"payload"`
	DelegationID string `json:"delegation_id"`
	InputID      string `json:"input_id"`
}
type CoordinationReport struct {
	WakePending  bool      `json:"wake_pending,omitempty"`
	ID           string    `json:"id"`
	DelegationID string    `json:"delegation_id,omitempty"`
	ProjectID    string    `json:"project_id"`
	TaskID       string    `json:"task_id,omitempty"`
	SourceID     string    `json:"source_id"`
	ContextID    string    `json:"context_id,omitempty"`
	Revision     int64     `json:"revision"`
	Status       string    `json:"status"`
	Summary      string    `json:"summary"`
	Detail       string    `json:"detail,omitempty"`
	Evidence     []string  `json:"evidence,omitempty"`
	Escalate     bool      `json:"escalate,omitempty"`
	ConsumedBy   string    `json:"consumed_by,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

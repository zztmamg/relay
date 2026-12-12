package model

import "time"

// ExecutionSlice is one platform Runner invocation, not a native turn or a
// scheduling owner. Native follow-ups may be consumed within the same slice.
type ExecutionSlice struct {
	ID                   string    `json:"id"`
	ProjectID            string    `json:"project_id,omitempty"`
	TaskID               string    `json:"task_id,omitempty"`
	SubtaskID            string    `json:"subtask_id,omitempty"`
	AgentID              string    `json:"agent_id"`
	RunID                string    `json:"run_id,omitempty"`
	Epoch                int64     `json:"epoch,omitempty"`
	Role                 string    `json:"role"`
	Purpose              string    `json:"purpose"`
	TriggerKind          string    `json:"trigger_kind"`
	TriggerIDs           []string  `json:"trigger_ids,omitempty"`
	SupplementalInputIDs []string  `json:"supplemental_input_ids,omitempty"`
	InputText            string    `json:"input_text,omitempty"`
	Status               string    `json:"status"`
	ResultMessageID      string    `json:"result_message_id,omitempty"`
	ResultText           string    `json:"result_text,omitempty"`
	ResultTruncated      bool      `json:"result_truncated,omitempty"`
	Error                string    `json:"error,omitempty"`
	ThreadID             string    `json:"thread_id,omitempty"`
	TurnID               string    `json:"turn_id,omitempty"`
	StartedAt            time.Time `json:"started_at"`
	FinishedAt           time.Time `json:"finished_at,omitzero"`
	StartRevision        int64     `json:"start_revision"`
	EndRevision          int64     `json:"end_revision,omitempty"`
}

type ActivityQuery struct {
	AgentID  string
	SliceID  string
	Before   int64
	After    int64
	Snapshot int64
	Limit    int
}
type ActivityPage struct {
	Events           []Event `json:"events"`
	NextCursor       string  `json:"next_cursor,omitempty"`
	SnapshotRevision int64   `json:"snapshot_revision"`
	HasMore          bool    `json:"has_more"`
}
type ExecutionPage struct {
	Slices           []ExecutionSlice `json:"slices"`
	SnapshotRevision int64            `json:"snapshot_revision"`
	NextCursor       string           `json:"next_cursor,omitempty"`
	HasMore          bool             `json:"has_more"`
}

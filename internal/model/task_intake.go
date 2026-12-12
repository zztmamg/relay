package model

import "time"

// TaskIntake binds the project Supervisor's decision to one saved task draft.
// It is an intake receipt, not approval of a plan or permission to write code.
type TaskIntake struct {
	ID                string    `json:"id"`
	TaskID            string    `json:"task_id"`
	ProjectID         string    `json:"project_id"`
	DraftUpdatedAt    time.Time `json:"draft_updated_at"`
	Actor             Actor     `json:"actor"`
	ContextID         string    `json:"context_id"`
	InputID           string    `json:"input_id"`
	DelegationID      string    `json:"delegation_id,omitempty"`
	Status            string    `json:"status"`
	Brief             string    `json:"brief,omitempty"`
	Reason            string    `json:"reason,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	PlanningStartedAt time.Time `json:"planning_started_at,omitempty"`
	TaskEpoch         int64     `json:"task_epoch,omitempty"`
}

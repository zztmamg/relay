package model

import "time"

const EngineLegacy = "legacy"
const EngineDSH = "dsh"

// Orchestration selects the entry for NEW work. Existing Tasks always retain
// their engine; DSH Tickets live exclusively in the upstream runtime store.
type Orchestration struct {
	LegacyRetired bool      `json:"legacy_retired,omitempty"`
	NewTasks      string    `json:"new_tasks"`
	ActivatedBy   string    `json:"activated_by,omitempty"`
	ActivatedAt   time.Time `json:"activated_at,omitempty"`
}

type OrchestrationItem struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	ProjectID string `json:"project_id,omitempty"`
	State     string `json:"state"`
	Engine    string `json:"engine"`
}

type OrchestrationPreview struct {
	Revision int64               `json:"revision"`
	Routing  Orchestration       `json:"routing"`
	Items    []OrchestrationItem `json:"items"`
	Blockers []OrchestrationItem `json:"blockers"`
}

package model

import "time"

// KnowledgeConfig is where a project's Wiki lived before it became a plain
// git directory (see WikiConfig). It is read once to carry the location over.
type KnowledgeConfig struct {
	ProjectID     string    `json:"project_id"`
	Enabled       bool      `json:"enabled"`
	NodeID        string    `json:"node_id"`
	Root          string    `json:"root"`
	GeneratedPath string    `json:"generated_path"`
	SourcePaths   []string  `json:"source_paths"`
	Runtime       string    `json:"runtime"`
	Model         string    `json:"model"`
	DailyJobs     int       `json:"daily_jobs"`
	BudgetDay     string    `json:"budget_day,omitempty"`
	DailyCalls    int       `json:"daily_calls"`
	LastScanAt    time.Time `json:"last_scan_at,omitempty"`
	ScanError     string    `json:"scan_error,omitempty"`
	ScanOffset    int       `json:"scan_offset,omitempty"`
	Revision      int64     `json:"revision"`
	UpdatedAt     time.Time `json:"updated_at"`
}

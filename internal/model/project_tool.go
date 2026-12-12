package model

import (
	"encoding/json"
	"time"
)

// Product-side MCP receipts do not advance a Ticket. Unknown external actions
// remain unknown across control-process restarts and cannot be blindly replayed.
type ProjectToolCall struct {
	ID          string          `json:"id"`
	ProjectID   string          `json:"project_id"`
	TicketID    string          `json:"ticket_id"`
	PlanVersion int             `json:"plan_version"`
	ServerID    string          `json:"server_id"`
	Revision    int64           `json:"revision"`
	Name        string          `json:"name"`
	Arguments   json.RawMessage `json:"arguments"`
	Status      string          `json:"status"`
	Result      json.RawMessage `json:"result,omitempty"`
	Error       string          `json:"error,omitempty"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

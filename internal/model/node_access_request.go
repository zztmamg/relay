package model

import "time"

// A decision about a single request. No connection information or key material
// belongs in this record. Approval is not evidence of an open SSH session.
type NodeAccessRequest struct {
	ID           string     `json:"id"`
	ProjectID    string     `json:"projectId"`
	TicketID     string     `json:"ticketId"`
	TriggerID    string     `json:"triggerId"`
	RequesterID  string     `json:"requesterId"`
	NodeID       string     `json:"nodeId"`
	ShareVersion int        `json:"shareVersion"`
	PlanVersion  int        `json:"planVersion"`
	Minutes      int        `json:"minutes"`
	Reason       string     `json:"reason"`
	State        string     `json:"state"`
	Version      int        `json:"version"`
	CreatedAt    time.Time  `json:"createdAt"`
	SentAt       *time.Time `json:"sentAt,omitempty"`
	DecidedBy    string     `json:"decidedBy,omitempty"`
	DecidedAt    *time.Time `json:"decidedAt,omitempty"`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty"`
}

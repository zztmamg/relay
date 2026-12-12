package model

import "time"

// Withdrawal is a resource admission intent, not a task cancellation.
type NodeShare struct {
	RequireApproval bool       `json:"requireApproval,omitempty"`
	NodeID          string     `json:"nodeId"`
	ProjectID       string     `json:"projectId"`
	OwnerID         string     `json:"ownerId"`
	State           string     `json:"state"` // active, draining, withdrawn
	Version         int        `json:"version"`
	RequestID       string     `json:"requestId,omitempty"`
	Reason          string     `json:"reason,omitempty"`
	RequestedAt     time.Time  `json:"requestedAt,omitempty"`
	SettledAt       *time.Time `json:"settledAt,omitempty"`
}

package model

import (
	"encoding/json"
	"time"
)

// DeploymentResource is the public binding. Node access credentials, database
// DSNs and application secrets belong to private deployment configuration.
type DeploymentResource struct {
	ID          string   `json:"id"`
	ProjectID   string   `json:"project_id"`
	NodeID      string   `json:"node_id"`
	Name        string   `json:"name"`
	Environment string   `json:"environment"`
	Kind        string   `json:"kind"`
	Revision    int64    `json:"revision"`
	Enabled     bool     `json:"enabled"`
	Approvers   []string `json:"approvers,omitempty"`
}

type DeploymentFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Mode uint32 `json:"mode"`
}

type DeploymentMigration struct {
	Path           string `json:"path"`
	Version        uint   `json:"version"`
	SQL            string `json:"sql"`
	AlreadyApplied bool   `json:"already_applied,omitempty"`
}

// A manifest identifies a node-owned immutable candidate, not a mutable branch
// or a directory that the development identity can keep editing after approval.
type DeploymentManifest struct {
	ID                 string                `json:"id"`
	ResourceID         string                `json:"resource_id"`
	ResourceRevision   int64                 `json:"resource_revision"`
	ProjectID          string                `json:"project_id"`
	NodeID             string                `json:"node_id"`
	TicketID           string                `json:"ticket_id"`
	PlanVersion        int                   `json:"plan_version"`
	PipelineVersion    string                `json:"pipeline_version"`
	SourceRevision     string                `json:"source_revision"`
	SourceDirectory    string                `json:"source_directory"`
	PreviousRelease    string                `json:"previous_release,omitempty"`
	ServicePlan        json.RawMessage       `json:"service_plan,omitempty"`
	Files              []DeploymentFile      `json:"files"`
	Migrations         []DeploymentMigration `json:"migrations,omitempty"`
	MigrationDirectory string                `json:"migration_directory,omitempty"`
	MigrationFrom      int                   `json:"migration_from"`
	MigrationTo        uint                  `json:"migration_to"`
	CreatedAt          time.Time             `json:"created_at"`
}

type DeploymentApproval struct {
	ID            string     `json:"id"`
	ActorID       string     `json:"actor_id"`
	Decision      string     `json:"decision"`
	AllowRollback bool       `json:"allow_rollback"`
	ExpiresAt     time.Time  `json:"expires_at"`
	CreatedAt     time.Time  `json:"created_at"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
}

type DeploymentServiceStatus struct {
	Active       bool      `json:"active"`
	State        string    `json:"state"`
	InvocationID string    `json:"invocation_id,omitempty"`
	MainPID      int       `json:"main_pid,omitempty"`
	Health       string    `json:"health"`
	ObservedAt   time.Time `json:"observed_at"`
}

type DeploymentReceipt struct {
	ID               string                  `json:"id"`
	ResourceID       string                  `json:"resource_id"`
	ApprovalID       string                  `json:"approval_id,omitempty"`
	Phase            string                  `json:"phase"`
	State            string                  `json:"state"`
	CurrentRelease   string                  `json:"current_release,omitempty"`
	MigrationVersion int                     `json:"migration_version"`
	MigrationDirty   bool                    `json:"migration_dirty"`
	Service          DeploymentServiceStatus `json:"service"`
	Error            string                  `json:"error,omitempty"`
	UpdatedAt        time.Time               `json:"updated_at"`
	Steps            []DeploymentStep        `json:"steps,omitempty"`
}

type DeploymentStep struct {
	Operation string    `json:"operation"`
	State     string    `json:"state"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at,omitempty"`
	Error     string    `json:"error,omitempty"`
}

type Deployment struct {
	ID         string                `json:"id"`
	Manifest   DeploymentManifest    `json:"manifest"`
	Approval   *DeploymentApproval   `json:"approval,omitempty"`
	Receipt    *DeploymentReceipt    `json:"receipt,omitempty"`
	Status     string                `json:"status"`
	Error      string                `json:"error,omitempty"`
	CreatedBy  string                `json:"created_by"`
	UpdatedAt  time.Time             `json:"updated_at"`
	Operations []DeploymentOperation `json:"operations,omitempty"`
}

type DeploymentOperation struct {
	ID         string     `json:"id"`
	Operation  string     `json:"operation"`
	ActorID    string     `json:"actor_id"`
	State      string     `json:"state"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// Signed requests use the standard Ed25519 API. The private key never goes to
// the development node/session. Each action has a bounded authorization life.
type DeploymentEnvelope struct {
	Payload   json.RawMessage `json:"payload"`
	Signature []byte          `json:"signature"`
}

type DeploymentRequest struct {
	Operation          string    `json:"operation"`
	ResourceID         string    `json:"resource_id"`
	ResourceRevision   int64     `json:"resource_revision"`
	DeploymentID       string    `json:"deployment_id"`
	ApprovalID         string    `json:"approval_id,omitempty"`
	PlanVersion        int       `json:"plan_version,omitempty"`
	TicketID           string    `json:"ticket_id,omitempty"`
	SourceDirectory    string    `json:"source_directory,omitempty"`
	SourceRevision     string    `json:"source_revision,omitempty"`
	PipelineVersion    string    `json:"pipeline_version,omitempty"`
	MigrationDirectory string    `json:"migration_directory,omitempty"`
	Path               string    `json:"path,omitempty"`
	Offset             int64     `json:"offset,omitempty"`
	AllowRollback      bool      `json:"allow_rollback,omitempty"`
	IssuedAt           time.Time `json:"issued_at"`
	ExpiresAt          time.Time `json:"expires_at"`
}

type DeploymentReply struct {
	Manifest *DeploymentManifest    `json:"manifest,omitempty"`
	Receipt  *DeploymentReceipt     `json:"receipt,omitempty"`
	Error    string                 `json:"error,omitempty"`
	File     *DeploymentFileContent `json:"file,omitempty"`
}

type DeploymentFileContent struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	Offset     int64  `json:"offset"`
	Data       []byte `json:"data"`
	NextOffset *int64 `json:"next_offset,omitempty"`
}

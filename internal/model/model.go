// Package model contains the small, JSON-safe domain model shared by the
// control plane, the HTTP API and the IM adapters.
package model

import (
	"encoding/json"
	"time"
)

type Role string

const (
	RoleOwner  Role = "owner"
	RoleMember Role = "member"
)

type Actor struct {
	OriginID  string `json:"origin_id,omitempty"`
	Channel   string `json:"channel,omitempty"`
	CorpID    string `json:"corp_id,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      Role   `json:"role"`
}

func (a Actor) IsOwner() bool { return a.Role == RoleOwner }

type Project struct {
	OwnerID       string            `json:"ownerId,omitempty"`
	Members       []string          `json:"members,omitempty"`
	Admins        []string          `json:"admins,omitempty"`
	Resources     []ProjectResource `json:"resources,omitempty"`
	AccessVersion int               `json:"accessVersion,omitempty"`
	WorkspaceOnly bool              `json:"workspace_only,omitempty"`
	Brief         *ProjectBrief     `json:"brief,omitempty"`
	ID            string            `json:"id"`
	NodeID        string            `json:"node_id,omitempty"`
	Name          string            `json:"name"`
	Path          string            `json:"path"`
	Branch        string            `json:"branch"`
	Description   string            `json:"description"`
	CreatedAt     time.Time         `json:"created_at"`
}

// A project receives an explicit brief, not its creator's private chat history.
type ProjectBrief struct {
	SourceInputID string   `json:"source_input_id"`
	Request       string   `json:"request"`
	Constraints   string   `json:"constraints"`
	References    []string `json:"references,omitempty"`
	DelegationID  string   `json:"delegation_id,omitempty"`
}

type PlanStep struct {
	DependsOn    []int    `json:"depends_on"`
	WriteScopes  []string `json:"write_scopes"`
	Title        string   `json:"title"`
	Instruction  string   `json:"instruction"`
	Acceptance   []string `json:"acceptance,omitempty"`
	Verification []string `json:"verification,omitempty"`
}

// Subtask is an independently accepted assignment. Turns and review fixes do
// not create another Worker; a replacement must be recorded explicitly.
type Subtask struct {
	DependsOn       []string `json:"depends_on,omitempty"`
	WriteScopes     []string `json:"write_scopes,omitempty"`
	ID              string   `json:"id"`
	TaskID          string   `json:"task_id"`
	PlanVersion     int      `json:"plan_version"`
	Title           string   `json:"title"`
	Instruction     string   `json:"instruction"`
	Acceptance      []string `json:"acceptance"`
	Verification    []string `json:"verification,omitempty"`
	Independent     bool     `json:"independent,omitempty"`
	BaseCommit      string   `json:"base_commit,omitempty"`
	ReviewRound     int      `json:"review_round,omitempty"`
	WorkerID        string   `json:"worker_id,omitempty"`
	ReviewerID      string   `json:"reviewer_id,omitempty"`
	State           string   `json:"state"`
	CandidateCommit string   `json:"candidate_commit,omitempty"`
	Review          *Review  `json:"review,omitempty"`
	Error           string   `json:"error,omitempty"`
}

type Plan struct {
	Summary     string     `json:"summary"`
	Scope       []string   `json:"scope,omitempty"`
	Assumptions []string   `json:"assumptions,omitempty"`
	Acceptance  []string   `json:"acceptance"`
	Steps       []PlanStep `json:"steps"`
	// Verification lists the commands Relay reruns on the final candidate.
	// They are part of the approved plan, so delivery is judged against
	// checks a person saw before execution started.
	Verification []string `json:"verification,omitempty"`
}

type Question struct {
	ID      string   `json:"id"`
	Prompt  string   `json:"prompt"`
	Context string   `json:"context,omitempty"`
	Options []string `json:"options,omitempty"`
}

type Clarification struct {
	ID        string            `json:"id"`
	Summary   string            `json:"summary"`
	Questions []Question        `json:"questions"`
	Answers   map[string]string `json:"answers,omitempty"`
}

type Review struct {
	Verdict         string   `json:"verdict"`
	Summary         string   `json:"summary"`
	Findings        []string `json:"findings"`
	CandidateCommit string   `json:"candidate_commit"`
	Epoch           int64    `json:"epoch"`
}

type Task struct {
	Engine               string         `json:"engine"`
	TransferredDraftID   string         `json:"transferred_draft_id,omitempty"`
	OwnerID              string         `json:"owner_id"`
	Acceptance           string         `json:"acceptance,omitempty"`
	Delivery             string         `json:"delivery,omitempty"`
	Constraints          string         `json:"constraints,omitempty"`
	SupervisorRuntime    string         `json:"supervisor_runtime,omitempty"`
	WorkerRuntime        string         `json:"worker_runtime,omitempty"`
	ReviewerRuntime      string         `json:"reviewer_runtime,omitempty"`
	ID                   string         `json:"id"`
	NodeID               string         `json:"node_id,omitempty"`
	ProjectID            string         `json:"project_id"`
	Title                string         `json:"title"`
	Goal                 string         `json:"goal"`
	Mode                 string         `json:"mode"`
	State                string         `json:"state"`
	Phase                string         `json:"phase"`
	Epoch                int64          `json:"epoch"`
	RunID                string         `json:"run_id"`
	PlanVersion          int            `json:"plan_version"`
	Plan                 *Plan          `json:"plan,omitempty"`
	Clarification        *Clarification `json:"clarification,omitempty"`
	ClarificationContext string         `json:"clarification_context,omitempty"`
	WorkDir              string         `json:"work_dir"`
	Branch               string         `json:"branch"`
	BaseCommit           string         `json:"base_commit"`
	CandidateCommit      string         `json:"candidate_commit"`
	Review               *Review        `json:"review,omitempty"`
	// Hold says why an active task in PhaseAwaitingInput waits for a person;
	// Error carries the detail.
	Hold        string    `json:"hold,omitempty"`
	Error       string    `json:"error,omitempty"`
	ReviewRound int       `json:"review_round,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Agent struct {
	KnowledgeTools bool      `json:"knowledge_tools,omitempty"`
	LastTurnKind   string    `json:"last_turn_kind,omitempty"`
	SupervisorID   string    `json:"supervisor_id,omitempty"`
	Runtime        string    `json:"runtime,omitempty"`
	SessionMode    string    `json:"session_mode,omitempty"`
	ProjectID      string    `json:"project_id,omitempty"`
	Cwd            string    `json:"cwd,omitempty"`
	SubtaskID      string    `json:"subtask_id,omitempty"`
	Lifecycle      string    `json:"lifecycle,omitempty"`
	ID             string    `json:"id"`
	NodeID         string    `json:"node_id,omitempty"`
	Purpose        string    `json:"purpose,omitempty"`
	TaskID         string    `json:"task_id"`
	Role           string    `json:"role"`
	Name           string    `json:"name"`
	Status         string    `json:"status"`
	ThreadID       string    `json:"thread_id"`
	TurnID         string    `json:"turn_id"`
	Model          string    `json:"model"`
	Instruction    string    `json:"instruction"`
	Summary        string    `json:"summary"`
	Error          string    `json:"error,omitempty"`
	StartedAt      time.Time `json:"started_at,omitempty"`
	FinishedAt     time.Time `json:"finished_at,omitempty"`
	// The managed process identity is kept on the agent because the activity
	// window may trim the events that carried it; after a restart it proves
	// whether the native process is gone.
	PID              int       `json:"pid,omitempty"`
	ProcessStartedAt time.Time `json:"process_started_at,omitempty"`
	ProcessStoppedAt time.Time `json:"process_stopped_at,omitempty"`
}

type Approval struct {
	ID      string `json:"id"`
	TaskID  string `json:"task_id"`
	AgentID string `json:"agent_id"`
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
	Detail  string `json:"detail"`
	Status  string `json:"status"`
	Version int    `json:"version"`
	// Epoch and RunID bind a plan approval to the exact run it was created
	// for; a stop, resume or replan supersedes it.
	Epoch     int64     `json:"epoch,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
	OwnerOnly bool      `json:"owner_only"`
	CreatedAt time.Time `json:"created_at"`
}

const (
	ApprovalPending    = "pending"
	ApprovalApproved   = "approved"
	ApprovalRejected   = "rejected"
	ApprovalSuperseded = "superseded"
)

type Event struct {
	Revision  int64     `json:"revision"`
	ProjectID string    `json:"project_id,omitempty"`
	SliceID   string    `json:"slice_id,omitempty"`
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id,omitempty"`
	AgentID   string    `json:"agent_id,omitempty"`
	Type      string    `json:"type"`
	Text      string    `json:"text"`
	Detail    any       `json:"detail,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Message is the platform record for an input sent to a task or one of its
// agents.  Native acceptance is asynchronous, so callers must use Status (and
// the corresponding events) rather than treating Execute's response as proof
// that the runtime received the input.
type Message struct {
	SliceID   string    `json:"slice_id,omitempty"`
	Actor     Actor     `json:"actor"`
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id"`
	AgentID   string    `json:"agent_id,omitempty"`
	Epoch     int64     `json:"epoch"`
	Text      string    `json:"text"`
	Intent    string    `json:"intent"`
	Status    string    `json:"status"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const (
	MessageSubmitted = "submitted"
	MessageHeld      = "held"
	MessageDelivered = "delivered"
	MessageFailed    = "failed"
)

// CommandEvidence is extracted only from a completed native command item.
// ExitCode is intentionally explicit: prose such as "tests passed" is never
// sufficient delivery evidence.
type CommandEvidence struct {
	AgentID         string    `json:"agent_id"`
	RunID           string    `json:"run_id"`
	Epoch           int64     `json:"epoch"`
	Command         string    `json:"command"`
	ExitCode        int       `json:"exit_code"`
	Status          string    `json:"status"`
	CandidateCommit string    `json:"candidate_commit,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

type Settings struct {
	DefaultNode        string `json:"default_node,omitempty"`
	LocalProjectRoot   string `json:"local_project_root,omitempty"`
	SupervisorRuntime  string `json:"supervisor_runtime,omitempty"`
	WorkerRuntime      string `json:"worker_runtime,omitempty"`
	ReviewerRuntime    string `json:"reviewer_runtime,omitempty"`
	ManagerModel       string `json:"manager_model"`
	WorkerModel        string `json:"worker_model"`
	ReviewerModel      string `json:"reviewer_model"`
	MaxParallel        int    `json:"max_parallel"`
	MaxReviewRounds    int    `json:"max_review_rounds"`
	TurnTimeoutSeconds int    `json:"turn_timeout_seconds"`
}

func DefaultSettings() Settings {
	return Settings{
		SupervisorRuntime: "pi", WorkerRuntime: "pi", ReviewerRuntime: "pi",
		MaxParallel:        2,
		MaxReviewRounds:    2,
		TurnTimeoutSeconds: 900,
	}
}

type HealthCodex struct {
	Available bool   `json:"available"`
	Version   string `json:"version"`
	Error     string `json:"error,omitempty"`
}

type IMHealth struct {
	Inbound       IMInboundHealth `json:"inbound"`
	Started       bool            `json:"started"`
	LastMessageAt string          `json:"last_message_at,omitempty"`
	LastReplyAt   string          `json:"last_reply_at,omitempty"`
	DeliveryError string          `json:"delivery_error,omitempty"`
	Configured    bool            `json:"configured"`
	Connected     bool            `json:"connected"`
	Error         string          `json:"error,omitempty"`
}

type Health struct {
	Runtime  string      `json:"runtime"`
	Codex    HealthCodex `json:"codex"`
	IM       IMHealth    `json:"im"`
	Database string      `json:"database"`
}

// Routing metadata only; no bodies, credentials, webhooks or download codes.
type IMInboundHealth struct {
	StartedAt            string `json:"started_at,omitempty"`
	FrameCount           int64  `json:"frame_count"`
	LastFrameAt          string `json:"last_frame_at,omitempty"`
	MalformedFrameCount  int64  `json:"malformed_frame_count"`
	LastMalformedFrameAt string `json:"last_malformed_frame_at,omitempty"`
	LastTopic            string `json:"last_topic,omitempty"`
	CallbackCount        int64  `json:"callback_count"`
	LastCallbackAt       string `json:"last_callback_at,omitempty"`
	MessageID            string `json:"message_id,omitempty"`
	ConversationID       string `json:"conversation_id,omitempty"`
	MessageType          string `json:"message_type,omitempty"`
	Mention              string `json:"mention,omitempty"`
	Stage                string `json:"stage,omitempty"`
	Reason               string `json:"reason,omitempty"`
	InputID              string `json:"input_id,omitempty"`
}

type Capabilities struct {
	Deployment bool   `json:"deployment"`
	Mobile     bool   `json:"mobile"`
	Isolation  string `json:"isolation"`
}

type State struct {
	Orchestration       Orchestration        `json:"orchestration"`
	ExecutionSlices     []ExecutionSlice     `json:"execution_slices"`
	TaskIntakes         []TaskIntake         `json:"task_intakes,omitempty"`
	IdentityLinks       []IdentityLink       `json:"identity_links"`
	Delegations         []Delegation         `json:"delegations"`
	CoordinationReports []CoordinationReport `json:"coordination_reports"`

	ProjectInitializations []ProjectInitialization `json:"project_initializations"`
	Coordinations          []Coordination          `json:"coordinations"`
	CoordinationInputs     []CoordinationInput     `json:"coordination_inputs"`
	GroupBindings          []GroupBinding          `json:"group_bindings"`
	Subtasks               []Subtask               `json:"subtasks"`
	Revision               int64                   `json:"revision"`
	Actor                  Actor                   `json:"actor"`
	Projects               []Project               `json:"projects"`
	Tasks                  []Task                  `json:"tasks"`
	Agents                 []Agent                 `json:"agents"`
	Approvals              []Approval              `json:"approvals"`
	Messages               []Message               `json:"messages"`
	Events                 []Event                 `json:"events"`
	Settings               Settings                `json:"settings"`
	Health                 Health                  `json:"health"`
	Capabilities           Capabilities            `json:"capabilities"`
}

// Data is the persisted, actor-independent aggregate. Actor and health are
// deliberately derived at the API boundary so credentials never enter it.
type Data struct {
	RecordChanges           []StoredRecord           `json:"-"`
	NodeShares              []NodeShare              `json:"node_shares,omitempty"`
	NodeAccessRequests      []NodeAccessRequest      `json:"node_access_requests,omitempty"`
	PersonalWorkspaces      []PersonalWorkspace      `json:"personal_workspaces,omitempty"`
	ProjectAssociations     []ProjectAssociation     `json:"project_associations,omitempty"`
	Conversations           []Conversation           `json:"conversations,omitempty"`
	DiscussionMessages      []DiscussionMessage      `json:"discussion_messages,omitempty"`
	ConversationFollows     []ConversationFollow     `json:"conversation_follows,omitempty"`
	ProductMutationReceipts []ProductMutationReceipt `json:"product_mutation_receipts,omitempty"`
	NotificationReads       []NotificationRead       `json:"notification_reads,omitempty"`
	Orchestration           Orchestration            `json:"orchestration"`
	SuperagentDrafts        []SuperagentDraft        `json:"superagent_drafts,omitempty"`
	SuperagentApprovals     []SuperagentApproval     `json:"superagent_approvals,omitempty"`
	Deployments             []Deployment             `json:"deployments,omitempty"`
	ProjectToolCalls        []ProjectToolCall        `json:"project_tool_calls,omitempty"`
	KnowledgeConfigs        []KnowledgeConfig        `json:"knowledge_configs,omitempty"`
	// Records of the Wiki pipeline that was replaced on 2026-11-17. Nothing
	// reads them; they are kept byte for byte so no saved material is lost.
	LegacyKnowledgeContextReceipts json.RawMessage      `json:"knowledge_context_receipts,omitempty"`
	LegacyKnowledgeSources         json.RawMessage      `json:"knowledge_sources,omitempty"`
	LegacyKnowledgeRecords         json.RawMessage      `json:"knowledge_records,omitempty"`
	LegacyKnowledgeJobs            json.RawMessage      `json:"knowledge_jobs,omitempty"`
	LegacyKnowledgeProposals       json.RawMessage      `json:"knowledge_proposals,omitempty"`
	LegacyKnowledgeReceipts        json.RawMessage      `json:"knowledge_receipts,omitempty"`
	ExecutionSlices                []ExecutionSlice     `json:"execution_slices"`
	TaskIntakes                    []TaskIntake         `json:"task_intakes,omitempty"`
	IdentityLinks                  []IdentityLink       `json:"identity_links,omitempty"`
	IdentityChallenges             []IdentityChallenge  `json:"identity_challenges,omitempty"`
	WikiConfigs                    []WikiConfig         `json:"wiki_configs,omitempty"`
	Accounts                       []Account            `json:"accounts,omitempty"`
	AccountInvites                 []AccountInvite      `json:"account_invites,omitempty"`
	WebSessions                    []WebSession         `json:"web_sessions,omitempty"`
	BindingTokens                  []BindingToken       `json:"binding_tokens,omitempty"`
	ChangeComments                 []ChangeComment      `json:"change_comments,omitempty"`
	Delegations                    []Delegation         `json:"delegations"`
	CoordinationReports            []CoordinationReport `json:"coordination_reports"`
	DelegationActions              []DelegationAction   `json:"delegation_actions,omitempty"`
	CoordinationFactsInitialized   bool                 `json:"coordination_facts_initialized,omitempty"`

	ProjectInitializations []ProjectInitialization      `json:"project_initializations,omitempty"`
	CoordinationReceipts   []CoordinationReceipt        `json:"coordination_receipts,omitempty"`
	Coordinations          []Coordination               `json:"coordinations,omitempty"`
	CoordinationInputs     []CoordinationInput          `json:"coordination_inputs,omitempty"`
	GroupBindings          []GroupBinding               `json:"group_bindings,omitempty"`
	Subtasks               []Subtask                    `json:"subtasks,omitempty"`
	Revision               int64                        `json:"revision"`
	Projects               []Project                    `json:"projects"`
	Tasks                  []Task                       `json:"tasks"`
	Agents                 []Agent                      `json:"agents"`
	Approvals              []Approval                   `json:"approvals"`
	Messages               []Message                    `json:"messages,omitempty"`
	Events                 []Event                      `json:"events"`
	Settings               Settings                     `json:"settings"`
	Evidence               map[string][]CommandEvidence `json:"evidence,omitempty"`
}

type Command struct {
	Type    string `json:"type"`
	Payload any    `json:"payload"`
}

const (
	TaskDraft     = "draft"
	TaskActive    = "active"
	TaskStopping  = "stopping"
	TaskStopped   = "stopped"
	TaskFailed    = "failed"
	TaskCompleted = "completed"
	TaskCancelled = "cancelled"
	TaskUnknown   = "unknown"

	PhaseDraft         = "draft"
	PhasePlanning      = "planning"
	PhaseAwaitingPlan  = "awaiting_plan"
	PhaseExecuting     = "executing"
	PhaseReviewing     = "reviewing"
	PhaseAwaitingInput = "awaiting_input"
	PhaseDelivered     = "delivered"

	HoldPlanRejected = "plan_rejected" // the user rejected the plan
	HoldAcceptance   = "acceptance"    // review and verification passed; delivery awaits acceptance
	HoldEvidence     = "evidence"      // review passed but required verification is missing or failing
	HoldReview       = "review"        // the reviewer blocked, or the fix-round cap was reached
	HoldAgent        = "agent"         // a native agent was interrupted, timed out or failed
	HoldManager      = "manager"       // the manager held the task or returned an invalid decision
	HoldPlatform     = "platform"      // a platform step such as a checkout or verification could not run
	HoldQuestion     = "question"
)

// ChangeSet is a versioned read-only projection shared by Web and IM adapters.
type ChangeFile struct {
	PreviousPath string `json:"previous_path,omitempty"`
	Path         string `json:"path"`
	Status       string `json:"status"`
	Diff         string `json:"diff"`
	Binary       bool   `json:"binary"`
	Truncated    bool   `json:"truncated"`
	Error        string `json:"error,omitempty"`
}
type ChangeSet struct {
	Directory       string          `json:"directory"`
	NodeID          string          `json:"node_id"`
	ObservedAt      time.Time       `json:"observed_at"`
	TaskID          string          `json:"task_id"`
	Epoch           int64           `json:"epoch"`
	Scope           string          `json:"scope"`
	Version         string          `json:"version"`
	BaseCommit      string          `json:"base_commit"`
	CandidateCommit string          `json:"candidate_commit"`
	Files           []ChangeFile    `json:"files"`
	Truncated       bool            `json:"truncated"`
	Comments        []ChangeComment `json:"comments"`
}
type ChangeComment struct {
	Engine    string    `json:"engine,omitempty"`
	ProjectID string    `json:"project_id,omitempty"`
	Directory string    `json:"directory,omitempty"`
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id"`
	Epoch     int64     `json:"epoch"`
	Scope     string    `json:"scope"`
	Version   string    `json:"version"`
	Path      string    `json:"path"`
	Side      string    `json:"side"`
	Line      int       `json:"line"`
	Text      string    `json:"text"`
	Actor     Actor     `json:"actor"`
	CreatedAt time.Time `json:"created_at"`
}

type IdentityLink struct {
	ID        string    `json:"id"`
	OriginID  string    `json:"origin_id"`
	PersonID  string    `json:"person_id"`
	Channel   string    `json:"channel"`
	CorpID    string    `json:"corp_id"`
	AccountID string    `json:"account_id"`
	CreatedAt time.Time `json:"created_at"`
}
type IdentityChallenge struct {
	Code      string    `json:"code"`
	PersonID  string    `json:"person_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Account is one person's web login. Only hashes are stored: the password as
// an argon2id encoding, invite and session secrets as SHA-256 digests.
type Account struct {
	ID           string `json:"id"`
	Username     string `json:"username"`
	Name         string `json:"name"`
	Role         Role   `json:"role"`
	PasswordHash string `json:"password_hash"`
	// WorkNode is where this person's assistant does work; empty means the
	// platform default (the control host for the owner).
	WorkNode   string     `json:"work_node,omitempty"`
	DisabledAt *time.Time `json:"disabled_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// AccountInvite is a one-time link. With AccountID empty it creates a new
// account; otherwise it lets that existing account choose a new password.
type AccountInvite struct {
	ID        string     `json:"id"`
	CodeHash  string     `json:"code_hash"`
	AccountID string     `json:"account_id,omitempty"`
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
}

type WebSession struct {
	TokenHash string    `json:"token_hash"`
	AccountID string    `json:"account_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// BindingToken lets an IM sender who is not linked yet attach that IM identity
// to whichever web account opens the link.
type BindingToken struct {
	TokenHash string    `json:"token_hash"`
	OriginID  string    `json:"origin_id"`
	Channel   string    `json:"channel"`
	CorpID    string    `json:"corp_id"`
	AccountID string    `json:"account_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// WikiConfig says where a project's Wiki lives: a git directory of Markdown
// files on one node. Nothing about its content is stored here.
type WikiConfig struct {
	ProjectID string    `json:"project_id"`
	Enabled   bool      `json:"enabled"`
	NodeID    string    `json:"node_id"`
	Root      string    `json:"root"`
	UpdatedAt time.Time `json:"updated_at"`
	// LegacyNotesImported: messages people saved under the previous Wiki
	// implementation have been written to inbox/.
	LegacyNotesImported bool `json:"legacy_notes_imported,omitempty"`
}

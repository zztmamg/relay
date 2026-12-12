// Package engine is Relay's single control-plane state machine. Web, IM and
// workflow code all enter through Execute; native sessions are an implementation
// detail behind native.Runner.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"relay/internal/deployment"
	"relay/internal/execnode"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/native"
	"relay/internal/store"
	"relay/internal/superagent"
)

var (
	ErrBadRequest  = errors.New("bad request")
	ErrForbidden   = errors.New("forbidden")
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("conflict")
	ErrUnavailable = errors.New("unavailable")
)

// saveTimeout bounds one aggregate save; a save that cannot finish in time is
// treated as a database failure.
const saveTimeout = 30 * time.Second

type Config struct {
	NewTaskEngine         string // Applies only to an empty, uninitialized store.
	Superagent            *superagent.Client
	SuperagentOwner       string
	OwnerID               string // person ID of the platform owner; "owner" when empty
	Deployments           deployment.Caller
	Connections           *localconfig.Store
	ProjectToolsProtected bool
	Nodes                 *execnode.Registry
	Store                 store.Store
	DBDSN                 string
	Runner                native.Runner
	Runtime               string
	VerifyCommand         func(context.Context, string, string, string) (native.CommandResult, error)
	Settings              model.Settings
	IM                    model.IMHealth
	MaxEvents             int
}

type runControl struct {
	ctx    context.Context
	taskID string
	epoch  int64
	// managerInput is supplied when a user message explicitly reopens a task
	// that is waiting for input. It is consumed by the next manager planning
	// turn and is never sent to a worker as an implicit instruction.
	managerInput      string
	managerMessageIDs []string
	// previousPlan and previousOutcome tell a replanning manager which plan it
	// replaces and why the last round stopped.
	previousPlan    *model.Plan
	previousOutcome string
	cancel          context.CancelFunc
	mu              sync.Mutex
	agents          map[string]string // agent id -> native thread id
	pipeline        bool
}

type queuedMessage struct {
	message  model.Message
	threadID string
	epoch    int64
	ctx      context.Context
}

type messageQueue struct {
	pending []queuedMessage
	running bool
}

type waiter struct {
	approvalID string
	ch         chan string
	method     string
	params     json.RawMessage
}

type Engine struct {
	deployments           deployment.Caller
	deploymentRunning     map[string]context.CancelFunc
	superagent            *superagent.Client
	superagentOwner       string
	nativeSlots           map[string]bool
	nativeCancels         map[string]context.CancelFunc
	connections           *localconfig.Store
	projectToolsProtected bool
	nodes                 *execnode.Registry
	mu                    sync.RWMutex
	data                  model.Data
	st                    store.Store
	runner                native.Runner
	closed                bool
	closeCtx              context.Context
	close                 context.CancelFunc
	settings              model.Settings
	im                    model.IMHealth
	maxEvents             int
	persistErr            error
	ownerID               string
	failed                chan struct{}
	runtimeName           string
	verifyCommand         func(context.Context, string, string, string) (native.CommandResult, error)
	running               map[string]*runControl
	direct                map[string]*runControl
	messageQueues         map[string]*messageQueue
	waiters               map[string]waiter
	subs                  map[int]chan int64
	nextSub               int
	wg                    sync.WaitGroup
}

func New(ctx context.Context, cfg Config) (*Engine, error) {
	st := cfg.Store
	if st == nil {
		var err error
		if cfg.DBDSN != "" {
			st, err = store.NewPostgres(ctx, cfg.DBDSN)
		} else {
			st = store.NewMemory(nil)
		}
		if err != nil {
			return nil, err
		}
	}
	d, err := workingSet(ctx, st)
	if err != nil {
		st.Close()
		return nil, err
	}
	if cfg.NewTaskEngine != "" && cfg.NewTaskEngine != model.EngineLegacy && cfg.NewTaskEngine != model.EngineDSH {
		st.Close()
		return nil, fmt.Errorf("unsupported new task engine %q", cfg.NewTaskEngine)
	}
	ownershipChanged := d.Orchestration.NewTasks == ""
	if d.Orchestration.NewTasks == "" {
		d.Orchestration.NewTasks = model.EngineLegacy
		if cfg.NewTaskEngine == model.EngineDSH && d.Revision == 0 && len(d.Projects) == 0 && len(d.Tasks) == 0 && len(d.Agents) == 0 && len(d.Events) == 0 && len(d.CoordinationInputs) == 0 {
			d.Orchestration = model.Orchestration{NewTasks: model.EngineDSH, ActivatedBy: "installation", ActivatedAt: now()}
		}
	}
	if d.Orchestration.NewTasks != model.EngineLegacy && d.Orchestration.NewTasks != model.EngineDSH {
		st.Close()
		return nil, errors.New("stored task engine is unsupported")
	}
	for i := range d.Tasks {
		if d.Tasks[i].Engine == "" {
			d.Tasks[i].Engine = model.EngineLegacy
			ownershipChanged = true
		}
		if d.Tasks[i].Engine != model.EngineLegacy {
			st.Close()
			return nil, errors.New("Go Task cannot own a DSH Ticket; inspect stored engine ownership")
		}
	}
	// Persist ownership before restart reconciliation loads the aggregate again.
	if ownershipChanged {
		d.Revision++
		if err := st.Save(ctx, d, nil); err != nil {
			st.Close()
			return nil, err
		}
	}
	if cfg.Settings.MaxParallel > 0 {
		d.Settings = cfg.Settings
	}
	if d.Settings.MaxParallel == 0 {
		d.Settings = model.DefaultSettings()
	}
	// An unfinished process cannot be safely resubmitted after a restart. The
	// store records this before the first State call, leaving resume explicit.
	_, err = st.MarkUnfinishedUnknown(ctx)
	if err == nil {
		d, err = workingSet(ctx, st)
	}
	if err != nil {
		st.Close()
		return nil, err
	}
	// Older aggregates predate runtime selection; expose the same Pi default
	// the dispatcher uses, so an upgrade does not leave the Web picker blank.
	for i := range d.Agents {
		if d.Agents[i].Role == "manager" || d.Agents[i].Role == "supervisor" {
			d.Agents[i].SupervisorID = "workspace-supervisor"
		}
	}
	d.Settings.SupervisorRuntime = firstRuntime(d.Settings.SupervisorRuntime)
	d.Settings.WorkerRuntime = firstRuntime(d.Settings.WorkerRuntime)
	d.Settings.ReviewerRuntime = firstRuntime(d.Settings.ReviewerRuntime)
	cctx, cancel := context.WithCancel(context.Background())
	maxEvents := cfg.MaxEvents
	if maxEvents <= 0 {
		maxEvents = 500
	}
	runtimeName := cfg.Runtime
	if runtimeName == "" {
		runtimeName = "native"
	}
	verify := cfg.VerifyCommand
	if verify == nil {
		verify = workspaceVerify
	}
	e := &Engine{connections: cfg.Connections, projectToolsProtected: cfg.ProjectToolsProtected, nodes: cfg.Nodes, data: d, st: st, runner: cfg.Runner, settings: d.Settings, im: cfg.IM, maxEvents: maxEvents, runtimeName: runtimeName, verifyCommand: verify, running: map[string]*runControl{}, direct: map[string]*runControl{}, messageQueues: map[string]*messageQueue{}, waiters: map[string]waiter{}, subs: map[int]chan int64{}, closeCtx: cctx, close: cancel, failed: make(chan struct{})}
	e.superagent, e.superagentOwner = cfg.Superagent, cfg.SuperagentOwner
	e.ownerID = cfg.OwnerID
	if e.ownerID == "" {
		e.ownerID = "owner"
	}
	e.deployments, e.deploymentRunning = cfg.Deployments, map[string]context.CancelFunc{}
	if err := e.settleInterruptedDeployments(ctx); err != nil {
		e.Close()
		return nil, err
	}
	e.mu.Lock()
	calls, readErr := e.toolCallsLocked("", "")
	if readErr != nil {
		e.mu.Unlock()
		e.Close()
		return nil, readErr
	}
	for _, call := range calls {
		if call.Status == "running" {
			call.Status, call.Error = "unknown", "Control process restarted during MCP call; external result must be checked"
			e.stageTool(call)
		}
	}
	// Recovery above may have rewritten tool calls; persist it now so a second restart sees the same result instead of redoing it.
	err = e.saveLocked(ctx, nil)
	e.mu.Unlock()
	if err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	e.close()
	for _, r := range e.running {
		r.cancel()
	}
	e.running = map[string]*runControl{}
	e.mu.Unlock()
	if e.runner != nil {
		_ = e.runner.Close()
	}
	e.wg.Wait()
	e.mu.Lock()
	for _, ch := range e.subs {
		close(ch)
	}
	e.subs = map[int]chan int64{}
	e.mu.Unlock()
	e.st.Close()
	return nil
}

// State returns the complete frontend snapshot. Actor is included for UI
// affordances only; it never changes the persisted aggregate.
func (e *Engine) State(actor model.Actor) (model.State, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.stateLocked(e.canonicalActorLocked(actor)), nil
}

// Changes returns a bounded diff for a registered task. The path is resolved
// from the stored project and task worktree; callers cannot supply an
// arbitrary filesystem root or Git revision.
// Changes preserves the legacy API shape for embedded consumers.
func (e *Engine) Changes(ctx context.Context, actor model.Actor, taskID string) (map[string]any, error) {
	out, err := e.TaskChanges(ctx, actor, taskID, "working")
	if err != nil {
		return nil, err
	}
	files := []string{}
	var diff strings.Builder
	for _, f := range out.Files {
		files = append(files, f.Path)
		diff.WriteString(f.Diff)
	}
	return map[string]any{"base_commit": out.BaseCommit, "candidate_commit": out.CandidateCommit, "scope": out.Scope, "version": out.Version, "files": files, "diff": diff.String()}, nil
}

func (e *Engine) stateLocked(actor model.Actor) (state model.State) {
	defer func() {
		if actor.ID != "" {
			state.Projects = e.visibleProjectsLocked(actor)
			state.Tasks = slices.DeleteFunc(state.Tasks, func(v model.Task) bool { return !e.canAccessProjectLocked(actor, v.ProjectID) })
			state.Subtasks = slices.DeleteFunc(state.Subtasks, func(v model.Subtask) bool {
				t := e.task(v.TaskID)
				return t == nil || !e.canAccessProjectLocked(actor, t.ProjectID)
			})
			state.TaskIntakes = slices.DeleteFunc(state.TaskIntakes, func(v model.TaskIntake) bool { return !e.canAccessProjectLocked(actor, v.ProjectID) })
			state.ProjectInitializations = slices.DeleteFunc(state.ProjectInitializations, func(v model.ProjectInitialization) bool {
				return v.ProjectID != "" && !e.canAccessProjectLocked(actor, v.ProjectID) || v.ProjectID == "" && v.ActorID != actor.ID
			})
			state.Coordinations = slices.DeleteFunc(state.Coordinations, func(v model.Coordination) bool {
				return v.ProjectID != "" && !e.canAccessProjectLocked(actor, v.ProjectID)
			})
			state.Delegations = slices.DeleteFunc(state.Delegations, func(v model.Delegation) bool { return !e.canAccessProjectLocked(actor, v.ProjectID) })
			state.CoordinationReports = slices.DeleteFunc(state.CoordinationReports, func(v model.CoordinationReport) bool {
				return v.ProjectID != "" && !e.canAccessProjectLocked(actor, v.ProjectID)
			})
			state.CoordinationInputs = slices.DeleteFunc(state.CoordinationInputs, func(v model.CoordinationInput) bool {
				c := e.coordinationLocked(v.ContextID)
				return c == nil || c.ProjectID != "" && !e.canAccessProjectLocked(actor, c.ProjectID)
			})
		}
		state.GroupBindings = slices.DeleteFunc(state.GroupBindings, func(v model.GroupBinding) bool { return !e.canAccessProjectLocked(actor, v.ProjectID) })
		state.Orchestration = e.data.Orchestration
		if e.data.Orchestration.NewTasks == model.EngineDSH {
			state.Health.Runtime = "dsh"
			state.Capabilities.Isolation = "trusted root execution; product approval gates; no OS isolation guarantee"
		}
	}()
	health := model.Health{Runtime: e.runtimeName, Database: "connected", IM: e.im}
	if !e.st.Persistent() {
		health.Database = "memory"
	}
	if e.persistErr != nil {
		health.Database = "error"
	}
	if e.runner != nil {
		h := e.runner.Health()
		health.Codex = model.HealthCodex{Available: h.Available, Version: h.Version, Error: h.Error}
	} else {
		health.Codex = model.HealthCodex{Available: false, Error: "native runner is not configured"}
	}
	agents, messages, events, approvals := e.visibleExecutionStateLocked(actor)
	return model.State{ExecutionSlices: e.visibleExecutionsLocked(actor), TaskIntakes: append([]model.TaskIntake(nil), e.data.TaskIntakes...), IdentityLinks: e.visibleIdentitiesLocked(actor), ProjectInitializations: e.visibleProjectInitializationsLocked(), Coordinations: e.visibleCoordinationsLocked(actor), Delegations: e.visibleDelegationsLocked(actor), CoordinationReports: e.visibleReportsLocked(actor), CoordinationInputs: e.visibleCoordinationInputsLocked(actor), GroupBindings: append([]model.GroupBinding{}, e.data.GroupBindings...), Subtasks: cloneSubtasks(e.data.Subtasks), Revision: e.data.Revision, Actor: actor, Projects: cloneProjects(e.data.Projects), Tasks: cloneTasks(e.data.Tasks), Agents: agents, Approvals: approvals, Messages: messages, Events: events, Settings: e.data.Settings, Health: health, Capabilities: model.Capabilities{Deployment: false, Mobile: false, Isolation: "native sandbox; worker worktrees; network disabled"}}
}

func (e *Engine) SetIMStatus(status model.IMHealth) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.im == status {
		return
	}
	e.im = status
	// Health is ephemeral, but its changes must still refresh connected clients.
	for _, ch := range e.subs {
		select {
		case ch <- e.data.Revision:
		default:
		}
	}
}

// Subscribe emits only revisions. Clients must re-read State; native event
// payloads are intentionally not streamed through a second, divergent schema.
func (e *Engine) Subscribe() (<-chan int64, func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.nextSub++
	id := e.nextSub
	ch := make(chan int64, 8)
	e.subs[id] = ch
	return ch, func() {
		e.mu.Lock()
		if c, ok := e.subs[id]; ok {
			delete(e.subs, id)
			close(c)
		}
		e.mu.Unlock()
	}
}

// Execute is the one command entry point shared by Web and IM.
func (e *Engine) Execute(ctx context.Context, actor model.Actor, cmd model.Command) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	e.mu.RLock()
	entryErr := e.legacyCommandLocked(cmd)
	if entryErr == nil {
		entryErr = e.commandProjectAccessLocked(e.canonicalActorLocked(actor), cmd)
	}
	e.mu.RUnlock()
	if entryErr != nil {
		return nil, entryErr
	}
	if cmd.Type == "project.group.provision" {
		var in struct {
			ProjectID string `json:"project_id"`
		}
		if err := decode(cmd.Payload, &in); err != nil {
			return nil, bad(err)
		}
		return e.provisionProjectGroup(ctx, actor, in.ProjectID)
	}
	if cmd.Type == "change.comment" {
		return e.changeComment(ctx, actor, cmd.Payload)
	}
	if cmd.Type == "project.delete" {
		return e.projectDelete(ctx, actor, cmd.Payload)
	}
	var err error
	ctx, err = e.prepareCommandEnvironment(ctx, cmd)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, ErrUnavailable
	}
	if e.persistErr != nil {
		return nil, fmt.Errorf("%w: state persistence failed; restart Relay before issuing more commands: %v", ErrUnavailable, e.persistErr)
	}
	if cmd.Type == "" {
		return nil, fmt.Errorf("%w: command type is required", ErrBadRequest)
	}
	return e.executeLocked(ctx, e.canonicalActorLocked(actor), cmd)
}

func (e *Engine) executeLocked(ctx context.Context, actor model.Actor, cmd model.Command) (any, error) {
	if err := e.legacyCommandLocked(cmd); err != nil {
		return nil, err
	}
	if err := e.commandProjectAccessLocked(actor, cmd); err != nil {
		return nil, err
	}
	switch cmd.Type {
	case "identity.link.request", "identity.link.confirm", "identity.unlink":
		return e.identityCommandLocked(ctx, actor, cmd)
	case "project.group.unbind":
		return e.groupUnbindLocked(ctx, actor, cmd.Payload)
	case "project.group.bind":
		return e.groupBindLocked(ctx, actor, cmd.Payload)
	case "project.create":
		return e.projectCreateLocked(ctx, actor, cmd.Payload)
	case "project.purge_deleted":
		return e.purgeDeletedProjectLocked(ctx, actor, cmd.Payload)
	case "settings.update":
		return e.settingsUpdateLocked(ctx, actor, cmd.Payload)
	default:
		return nil, fmt.Errorf("%w: unknown command %q", ErrBadRequest, cmd.Type)
	}
}

type projectCreate struct {
	NodeID      string `json:"node_id"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	Description string `json:"description"`
}

func (e *Engine) projectCreateLocked(ctx context.Context, actor model.Actor, raw any) (any, error) {
	if !actor.IsOwner() {
		return nil, ErrForbidden
	}
	var in projectCreate
	if err := decode(raw, &in); err != nil {
		return nil, bad(err)
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Path = strings.TrimSpace(in.Path)
	if in.Name == "" || in.Path == "" {
		return nil, fmt.Errorf("%w: name and path are required", ErrBadRequest)
	}
	if err := e.requireCommandEnvironment(ctx, in.NodeID, taskSelections(model.Task{}, e.settings)...); err != nil {
		return nil, err
	}
	ctx, nodeErr := e.nodeContext(ctx, in.NodeID)
	if nodeErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRequest, nodeErr)
	}
	root, branch, commit, err := inspectGit(ctx, in.Path)
	if err != nil {
		return nil, fmt.Errorf("%w: project must be a clean git checkout: %v", ErrBadRequest, err)
	}
	for _, p := range e.data.Projects {
		if p.Path == root && (p.NodeID == in.NodeID || ((p.NodeID == "" || p.NodeID == "local") && (in.NodeID == "" || in.NodeID == "local"))) {
			return nil, fmt.Errorf("%w: project already registered", ErrConflict)
		}
	}
	p := model.Project{ID: newID("prj"), NodeID: in.NodeID, Name: in.Name, Path: root, Branch: branch, Description: in.Description, CreatedAt: now()}
	e.data.Projects = append(e.data.Projects, p)
	if err := e.commitLocked(ctx, "", "", "project_created", "Project "+p.Name+" registered at "+root, map[string]any{"base_commit": commit}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "id": p.ID}, nil
}

type settingsUpdate struct {
	DefaultNode        string `json:"default_node"`
	LocalProjectRoot   string `json:"local_project_root"`
	SupervisorRuntime  string `json:"supervisor_runtime"`
	WorkerRuntime      string `json:"worker_runtime"`
	ReviewerRuntime    string `json:"reviewer_runtime"`
	ManagerModel       string `json:"manager_model"`
	WorkerModel        string `json:"worker_model"`
	ReviewerModel      string `json:"reviewer_model"`
	MaxParallel        int    `json:"max_parallel"`
	MaxReviewRounds    int    `json:"max_review_rounds"`
	TurnTimeoutSeconds int    `json:"turn_timeout_seconds"`
}

func (e *Engine) settingsUpdateLocked(ctx context.Context, actor model.Actor, raw any) (any, error) {
	if !actor.IsOwner() {
		return nil, ErrForbidden
	}
	var in settingsUpdate
	if err := decode(raw, &in); err != nil {
		return nil, bad(err)
	}
	if in.LocalProjectRoot != "" && !filepath.IsAbs(in.LocalProjectRoot) {
		return nil, bad(errors.New("local_project_root must be absolute"))
	}
	if in.DefaultNode != "" {
		if _, err := e.nodeContext(ctx, in.DefaultNode); err != nil {
			return nil, bad(err)
		}
		e.data.Settings.DefaultNode = in.DefaultNode
	}
	if in.LocalProjectRoot != "" {
		e.data.Settings.LocalProjectRoot = in.LocalProjectRoot
	}
	for _, name := range []string{in.SupervisorRuntime, in.WorkerRuntime, in.ReviewerRuntime} {
		if name != "" && name != "pi" && name != "codex" {
			return nil, bad(errors.New("unsupported runtime"))
		}
	}
	if in.SupervisorRuntime != "" {
		e.data.Settings.SupervisorRuntime = in.SupervisorRuntime
	}
	if in.WorkerRuntime != "" {
		e.data.Settings.WorkerRuntime = in.WorkerRuntime
	}
	if in.ReviewerRuntime != "" {
		e.data.Settings.ReviewerRuntime = in.ReviewerRuntime
	}
	if in.ManagerModel != "" {
		e.data.Settings.ManagerModel = in.ManagerModel
	}
	if in.WorkerModel != "" {
		e.data.Settings.WorkerModel = in.WorkerModel
	}
	if in.ReviewerModel != "" {
		e.data.Settings.ReviewerModel = in.ReviewerModel
	}
	if in.MaxParallel != 0 {
		if in.MaxParallel < 1 || in.MaxParallel > 16 {
			return nil, fmt.Errorf("%w: max_parallel must be 1..16", ErrBadRequest)
		}
		e.data.Settings.MaxParallel = in.MaxParallel
	}
	if in.MaxReviewRounds != 0 {
		if in.MaxReviewRounds < 0 || in.MaxReviewRounds > 8 {
			return nil, fmt.Errorf("%w: max_review_rounds must be 0..8", ErrBadRequest)
		}
		e.data.Settings.MaxReviewRounds = in.MaxReviewRounds
	}
	if in.TurnTimeoutSeconds != 0 {
		if in.TurnTimeoutSeconds < 10 || in.TurnTimeoutSeconds > 7200 {
			return nil, fmt.Errorf("%w: turn_timeout_seconds must be 10..7200", ErrBadRequest)
		}
		e.data.Settings.TurnTimeoutSeconds = in.TurnTimeoutSeconds
	}
	e.settings = e.data.Settings
	if err := e.commitLocked(ctx, "", "", "settings_updated", "Settings updated", nil); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (e *Engine) nativeEvent(taskID, agentID, sliceID string, ev native.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.data.Coordinations {
		c := &e.data.Coordinations[i]
		if c.AgentID == agentID {
			if strings.HasPrefix(ev.Type, "context.compaction_") {
				c.CompactStatus = ev.Type
				if ev.Type == "context.compaction_completed" {
					c.ContextBytes = 0
				}
			}
			if ev.Type == "tool_completed" || ev.Type == "tool_result" {
				c.ContextBytes += len(ev.Raw)
			}
		}
	}

	if i := e.agentIndex(agentID); i >= 0 {
		if ev.ThreadID != "" {
			e.data.Agents[i].ThreadID = ev.ThreadID
		}
		if ev.TurnID != "" {
			e.data.Agents[i].TurnID = ev.TurnID
		}
		if ev.Type != "process.stopped" {
			e.data.Agents[i].Status = "running"
		}
	}
	detail := map[string]any{"native_type": ev.Type, "thread_id": ev.ThreadID, "turn_id": ev.TurnID}
	projectActivityIdentity(ev.Raw, detail)
	projectActivityDetail(ev, detail)
	if hiddenNativeActivity(ev) {
		return
	}
	text, truncated := boundedDisplay(ev.Text, 32000)
	if truncated {
		detail["truncated"] = true
	}
	if slice := e.executionLocked(sliceID); slice != nil {
		if ev.ThreadID != "" {
			slice.ThreadID = ev.ThreadID
		}
		if ev.TurnID != "" {
			slice.TurnID = ev.TurnID
		}
	}
	if ev.Type == "process.started" || ev.Type == "process.stopped" {
		if process, ok := nativeProcessDetail(ev.Raw); ok {
			detail["process"] = process
			if i := e.agentIndex(agentID); i >= 0 {
				recordAgentProcess(&e.data.Agents[i], ev.Type, process)
			}
		}
	}
	if evidence, ok := completedCommandEvidence(ev); ok {
		if i := e.agentIndex(agentID); i >= 0 && e.data.Agents[i].Role == "worker" && e.data.Agents[i].LastTurnKind != "discussion" {
			runID := ""
			var epoch int64
			if taskIndex := e.taskIndex(taskID); taskIndex >= 0 {
				runID = e.data.Tasks[taskIndex].RunID
				epoch = e.data.Tasks[taskIndex].Epoch
			}
			if e.data.Evidence == nil {
				e.data.Evidence = map[string][]model.CommandEvidence{}
			}
			e.data.Evidence[taskID] = append(e.data.Evidence[taskID], model.CommandEvidence{AgentID: agentID, RunID: runID, Epoch: epoch, Command: evidence.Command, ExitCode: evidence.ExitCode, Status: evidence.Status, CreatedAt: now()})
			detail["command_evidence"] = evidence
		}
	}
	// Raw protocol payloads may contain command output, environment values,
	// or provider data. Keep the structured event and typed command evidence;
	// never put the unredacted native payload into the API/event aggregate.
	_ = e.commitEventLocked(context.Background(), &model.Event{ID: newID("evt"), TaskID: taskID, AgentID: agentID, SliceID: sliceID, Type: "native_" + ev.Type, Text: text, Detail: detail, CreatedAt: now()})
}

type completedCommand struct {
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
	Status   string `json:"status"`
}

// completedCommandEvidence accepts the structured item emitted by the native
// adapter. It deliberately rejects prose and output deltas. Non-zero exits
// are recorded too: a failing test command stays in the required verification
// set until Relay's own rerun of it passes on the candidate.
func completedCommandEvidence(ev native.Event) (completedCommand, bool) {
	if ev.Type != "tool_completed" && ev.Type != "tool_result" {
		return completedCommand{}, false
	}
	var root map[string]any
	if len(ev.Raw) == 0 || json.Unmarshal(ev.Raw, &root) != nil {
		return completedCommand{}, false
	}
	item, _ := root["item"].(map[string]any)
	if item == nil {
		if params, ok := root["params"].(map[string]any); ok {
			item, _ = params["item"].(map[string]any)
		}
	}
	if item == nil {
		return completedCommand{}, false
	}
	typ, _ := item["type"].(string)
	if typ != "commandExecution" && typ != "command_execution" && typ != "command" {
		return completedCommand{}, false
	}
	command, _ := item["command"].(string)
	if strings.TrimSpace(command) == "" {
		return completedCommand{}, false
	}
	value, ok := item["exitCode"]
	if !ok {
		value, ok = item["exit_code"]
	}
	if !ok {
		return completedCommand{}, false
	}
	var exit int
	switch n := value.(type) {
	case float64:
		exit = int(n)
	case int:
		exit = n
	case json.Number:
		v, err := n.Int64()
		if err != nil {
			return completedCommand{}, false
		}
		exit = int(v)
	default:
		return completedCommand{}, false
	}
	status, _ := item["status"].(string)
	if s := strings.ToLower(status); s != "completed" && s != "failed" {
		return completedCommand{}, false
	}
	return completedCommand{Command: command, ExitCode: exit, Status: status}, true
}

// recordAgentProcess keeps the managed process identity on the agent. After a
// restart it is the evidence that the native process is gone.
func recordAgentProcess(a *model.Agent, kind string, process map[string]any) {
	if kind == "process.started" {
		a.ProcessStoppedAt = time.Time{}
		a.FinishedAt = time.Time{}
		if pid, ok := process["pid"].(float64); ok && pid > 0 {
			a.PID = int(pid)
		}
		if at, ok := process["started_at"].(string); ok {
			if started, err := time.Parse(time.RFC3339Nano, at); err == nil {
				a.ProcessStartedAt = started
			}
		}
		return
	}
	a.ProcessStoppedAt = now()
	if at, ok := process["stopped_at"].(string); ok {
		if stopped, err := time.Parse(time.RFC3339Nano, at); err == nil {
			a.ProcessStoppedAt = stopped
		}
	}
}

func nativeProcessDetail(raw json.RawMessage) (map[string]any, bool) {
	var root map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &root) != nil {
		return nil, false
	}
	if p, ok := root["params"].(map[string]any); ok {
		root = p
	}
	pid, ok := root["pid"]
	if !ok {
		return nil, false
	}
	return map[string]any{"pid": pid, "started_at": root["started_at"], "stopped_at": root["stopped_at"]}, true
}

func (e *Engine) taskIndex(id string) int {
	for i := range e.data.Tasks {
		if e.data.Tasks[i].ID == id {
			return i
		}
	}
	return -1
}
func (e *Engine) task(id string) *model.Task {
	i := e.taskIndex(id)
	if i < 0 {
		return nil
	}
	return &e.data.Tasks[i]
}
func (e *Engine) projectLocked(id string) model.Project {
	for _, p := range e.data.Projects {
		if p.ID == id {
			return p
		}
	}
	return model.Project{}
}
func (e *Engine) agent(id string) *model.Agent {
	for i := range e.data.Agents {
		if e.data.Agents[i].ID == id {
			return &e.data.Agents[i]
		}
	}
	return nil
}
func (e *Engine) agentIndex(id string) int {
	for i := range e.data.Agents {
		if e.data.Agents[i].ID == id {
			return i
		}
	}
	return -1
}

func (e *Engine) commitLocked(ctx context.Context, taskID, agentID, typ, text string, detail any) error {
	return e.commitEventLocked(ctx, &model.Event{ID: newID("evt"), TaskID: taskID, AgentID: agentID, Type: typ, Text: text, Detail: detail, CreatedAt: now()})
}
func (e *Engine) commitEventLocked(ctx context.Context, ev *model.Event) error {
	ev.Revision = e.data.Revision + 1
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = now()
	}
	e.data.Events = append(e.data.Events, *ev)
	e.data.Events = trimActivityEvents(e.data.Events, e.maxEvents)
	return e.saveLocked(ctx, ev)
}

// Failed is closed after the first failed save. Memory then holds changes the
// database never accepted, so the process must exit and reload from storage
// rather than keep serving that state.
func (e *Engine) Failed() <-chan struct{} { return e.failed }

// PersistError reports the save failure that halted the engine, if any.
func (e *Engine) PersistError() error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.persistErr
}

// saveLocked persists the aggregate, journaling ev when it is not nil.
func (e *Engine) saveLocked(ctx context.Context, ev *model.Event) error {
	e.data.Revision++
	if ctx == nil {
		ctx = context.Background()
	}
	// A failed save halts the engine, so the save must not inherit the
	// caller's cancellation: an HTTP client that disconnects or a run being
	// stopped is not a database failure.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	err := e.st.Save(saveCtx, e.data, ev)
	cancel()
	if err != nil {
		if e.persistErr == nil {
			close(e.failed)
		}
		e.persistErr = err
		for _, r := range e.running {
			r.cancel()
		}
		return err
	}
	e.data.RecordChanges = nil
	for _, ch := range e.subs {
		select {
		case ch <- e.data.Revision:
		default:
		}
	}
	return nil
}

func decode(raw any, out any) error {
	if raw == nil {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	return d.Decode(out)
}

// extractStructuredJSON accepts either an entire JSON object or one uniquely
// fenced JSON object surrounded by explanatory prose. It deliberately avoids
// searching for arbitrary braces in prose: multiple candidate objects or
// malformed fence structure must fail closed rather than selecting a guess.
func extractStructuredJSON(text string) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", errors.New("structured JSON is empty")
	}
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		if !json.Valid([]byte(trimmed)) {
			return "", errors.New("structured JSON is not one valid object")
		}
		return trimmed, nil
	}
	if strings.Count(trimmed, "```") != 2 {
		return "", errors.New("expected one complete fenced JSON object")
	}
	start := strings.Index(trimmed, "```")
	rest := trimmed[start+3:]
	lineEnd := strings.IndexByte(rest, '\n')
	if lineEnd < 0 {
		return "", errors.New("fenced JSON language line is missing")
	}
	language := strings.TrimSpace(strings.TrimSuffix(rest[:lineEnd], "\r"))
	if !strings.EqualFold(language, "json") {
		return "", errors.New("fenced structured output must use a json code fence")
	}
	body := rest[lineEnd+1:]
	end := strings.Index(body, "```")
	if end < 0 {
		return "", errors.New("fenced JSON object is incomplete")
	}
	value := strings.TrimSpace(body[:end])
	if !strings.HasPrefix(value, "{") || !strings.HasSuffix(value, "}") {
		return "", errors.New("fenced structured output must contain one JSON object")
	}
	if !json.Valid([]byte(value)) {
		return "", errors.New("fenced structured JSON is not one valid object")
	}
	return value, nil
}
func bad(err error) error { return fmt.Errorf("%w: %v", ErrBadRequest, err) }
func now() time.Time      { return time.Now().UTC() }
func newID(prefix string) string {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func nativeSucceeded(s string) bool {
	switch strings.ToLower(s) {
	case "completed":
		return true
	}
	return false
}
func nativeError(r native.Result) string {
	if r.Error != "" {
		return r.Error
	}
	if r.Status != "" {
		return "native run ended with status " + r.Status
	}
	return "native run did not complete successfully"
}

func inspectGit(ctx context.Context, path string) (string, string, string, error) {
	if c := execnode.FromContext(ctx); c != nil {
		r, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "inspect", Path: path})
		return r.Path, r.Branch, r.Commit, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", "", "", err
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return "", "", "", errors.New("path is not a directory")
	}
	root, err := gitOutput(ctx, real, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", "", err
	}
	branch, err := gitOutput(ctx, real, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || strings.TrimSpace(branch) == "" {
		return "", "", "", errors.New("checkout must have a branch")
	}
	status, err := gitOutput(ctx, real, "status", "--porcelain")
	if err != nil || strings.TrimSpace(status) != "" {
		return "", "", "", errors.New("checkout has uncommitted changes")
	}
	if filters, filterErr := gitOutput(ctx, real, "config", "--local", "--get-regexp", `^filter\..*\.(clean|smudge|process)$`); filterErr == nil && strings.TrimSpace(filters) != "" {
		return "", "", "", errors.New("checkout uses custom Git filters, which Relay does not permit")
	}
	commit, err := gitOutput(ctx, real, "rev-parse", "HEAD")
	return strings.TrimSpace(root), strings.TrimSpace(branch), strings.TrimSpace(commit), err
}
func createWorktree(ctx context.Context, p model.Project, taskID string) (string, string, string, error) {
	if c := execnode.FromContext(ctx); c != nil {
		r, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "create_worktree", Project: p, Key: taskID})
		return r.Path, r.Branch, r.Commit, err
	}
	base, err := gitOutput(ctx, p.Path, "rev-parse", "HEAD")
	if err != nil {
		return "", "", "", err
	}
	branch := "relay/task/" + taskID
	dir := filepath.Join(filepath.Dir(p.Path), "."+filepath.Base(p.Path)+"-relay-"+taskID)
	if _, err := os.Stat(dir); err == nil {
		return "", "", "", errors.New("task worktree path already exists")
	}
	if err := runGit(ctx, p.Path, "worktree", "add", "-b", branch, dir, strings.TrimSpace(base)); err != nil {
		return "", "", "", err
	}
	return dir, branch, strings.TrimSpace(base), nil
}

// prepareTaskWorktree reuses only the exact worktree recorded for a resumed
// task. It never resets, cleans, checks out, or otherwise discards the
// interrupted worktree. A missing or mismatched worktree is an explicit
// reconciliation failure, because silently creating a replacement could hide
// uncommitted user-visible changes.
func prepareTaskWorktree(ctx context.Context, p model.Project, t model.Task, freshKey string) (string, string, string, bool, error) {
	if c := execnode.FromContext(ctx); c != nil {
		r, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "prepare_worktree", Project: p, Task: t, Key: freshKey})
		return r.Path, r.Branch, r.Commit, r.Reused, err
	}
	if strings.TrimSpace(t.WorkDir) == "" {
		workdir, branch, base, err := createWorktree(ctx, p, freshKey)
		return workdir, branch, base, false, err
	}
	workdir, err := filepath.Abs(t.WorkDir)
	if err != nil {
		return "", "", "", false, err
	}
	root, err := gitOutput(ctx, workdir, "rev-parse", "--show-toplevel")
	if err != nil || filepath.Clean(strings.TrimSpace(root)) != filepath.Clean(workdir) {
		return "", "", "", false, errors.New("recorded task worktree is unavailable or points at a different checkout")
	}
	branch, err := gitOutput(ctx, workdir, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || strings.TrimSpace(branch) == "" || strings.TrimSpace(t.Branch) == "" || strings.TrimSpace(branch) != strings.TrimSpace(t.Branch) {
		return "", "", "", false, errors.New("recorded task worktree branch does not match reconciliation")
	}
	if !registeredWorktree(ctx, p.Path, workdir, strings.TrimSpace(branch), "") {
		return "", "", "", false, errors.New("recorded task worktree is not registered by the project checkout")
	}
	base := strings.TrimSpace(t.BaseCommit)
	if base == "" {
		return "", "", "", false, errors.New("recorded task worktree has no base commit")
	}
	if _, err := gitOutput(ctx, workdir, "rev-parse", "--verify", base+"^{commit}"); err != nil {
		return "", "", "", false, errors.New("recorded task base commit is not present in its worktree")
	}
	return workdir, strings.TrimSpace(branch), base, true, nil
}

func createReviewWorktree(ctx context.Context, p model.Project, taskID string, round int, candidate string) (string, error) {
	if c := execnode.FromContext(ctx); c != nil {
		r, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "review_worktree", Project: p, Key: taskID, Round: round, Candidate: candidate})
		return r.Path, err
	}
	dir := filepath.Join(filepath.Dir(p.Path), "."+filepath.Base(p.Path)+"-relay-review-"+taskID+"-"+strconv.Itoa(round)+"-"+candidate[:min(8, len(candidate))])
	if _, err := os.Stat(dir); err == nil {
		// A retry after a stopped reviewer may find the immutable checkout still
		// registered. Reuse it only after proving it is exactly the requested
		// detached candidate and has no local changes.
		got, revErr := gitOutput(ctx, dir, "rev-parse", "HEAD")
		status, statusErr := gitOutput(ctx, dir, "status", "--porcelain")
		branch, branchErr := gitOutput(ctx, dir, "symbolic-ref", "--short", "-q", "HEAD")
		if revErr == nil && statusErr == nil && branchErr != nil && strings.TrimSpace(branch) == "" && strings.TrimSpace(got) == strings.TrimSpace(candidate) && strings.TrimSpace(status) == "" && registeredWorktree(ctx, p.Path, dir, "", strings.TrimSpace(candidate)) {
			return dir, nil
		}
		return "", errors.New("review checkout path exists but is not the recorded immutable candidate")
	}
	if err := runGit(ctx, p.Path, "worktree", "add", "--detach", dir, candidate); err != nil {
		return "", err
	}
	return dir, nil
}

func registeredWorktree(ctx context.Context, repo, dir, branch, head string) bool {
	wantDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	out, err := gitOutput(ctx, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	for _, block := range strings.Split(strings.TrimSpace(out), "\n\n") {
		var gotDir, gotBranch, gotHead string
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "worktree "):
				gotDir = strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
			case strings.HasPrefix(line, "branch "):
				gotBranch = strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			case strings.HasPrefix(line, "HEAD "):
				gotHead = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
			}
		}
		absGot, _ := filepath.Abs(gotDir)
		if filepath.Clean(absGot) != filepath.Clean(wantDir) {
			continue
		}
		if branch != "" && gotBranch != "refs/heads/"+branch {
			return false
		}
		if head != "" && gotHead != head {
			return false
		}
		return true
	}
	return false
}
func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	if c := execnode.FromContext(ctx); c != nil {
		r, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "git", Path: dir, Args: args})
		return r.Output, err
	}
	cmd := relayGitCommand(ctx, dir, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func relayGitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	// Relay invokes Git on directories that native workers can modify. Disable
	// hooks and fsmonitor, and isolate global/system configuration so a user's
	// Git installation cannot cause platform-side commands to execute arbitrary
	// helpers. Local filter configuration is rejected during onboarding.
	gitArgs := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "diff.external=",
		"-c", "commit.gpgsign=false",
		"-C", dir,
	}
	gitArgs = append(gitArgs, args...)
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	return cmd
}
func runGit(ctx context.Context, dir string, args ...string) error {
	_, err := gitOutput(ctx, dir, args...)
	return err
}

// commitDirtyWorktree is the platform-owned capture step. Native workers are
// sandboxed away from the repository metadata, so Relay stages only its
// isolated sibling worktree and creates a local commit with a fixed identity.
// No reset, stash, checkout, or cleanup is performed on the user's checkout.
func commitDirtyWorktree(ctx context.Context, dir, taskID string, step int) error {
	if c := execnode.FromContext(ctx); c != nil {
		_, err := c.Do(ctx, execnode.WorkspaceCall{Operation: "commit", Path: dir, Key: taskID, Step: step})
		return err
	}
	status, err := gitOutput(ctx, dir, "status", "--porcelain")
	if err != nil {
		return err
	}
	if strings.TrimSpace(status) == "" {
		return nil
	}
	if err := runGit(ctx, dir, "add", "-A"); err != nil {
		return err
	}
	cmd := relayGitCommand(ctx, dir, "-c", "user.name=Relay", "-c", "user.email=relay@localhost", "commit", "-m", fmt.Sprintf("Relay candidate %s step %d", taskID, step))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git commit: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func cloneProjects(v []model.Project) []model.Project { return append([]model.Project(nil), v...) }
func cloneTasks(v []model.Task) []model.Task {
	out := append([]model.Task(nil), v...)
	for i := range out {
		if v[i].Plan != nil {
			x := *v[i].Plan
			x.Acceptance = append([]string(nil), v[i].Plan.Acceptance...)
			x.Steps = append([]model.PlanStep(nil), v[i].Plan.Steps...)
			for j := range x.Steps {
				if x.Steps[j].DependsOn != nil {
					x.Steps[j].DependsOn = append([]int{}, x.Steps[j].DependsOn...)
				}
				x.Steps[j].WriteScopes = append([]string(nil), x.Steps[j].WriteScopes...)
				x.Steps[j].Acceptance = append([]string(nil), x.Steps[j].Acceptance...)
				x.Steps[j].Verification = append([]string(nil), x.Steps[j].Verification...)
			}
			x.Verification = append([]string(nil), v[i].Plan.Verification...)
			x.Scope = append([]string(nil), v[i].Plan.Scope...)
			x.Assumptions = append([]string(nil), v[i].Plan.Assumptions...)
			out[i].Plan = &x
		}
		if v[i].Clarification != nil {
			b, _ := json.Marshal(v[i].Clarification)
			var c model.Clarification
			_ = json.Unmarshal(b, &c)
			out[i].Clarification = &c
		}
		if v[i].Review != nil {
			x := *v[i].Review
			x.Findings = append([]string(nil), v[i].Review.Findings...)
			out[i].Review = &x
		}
	}
	return out
}
func cloneAgents(v []model.Agent) []model.Agent          { return append([]model.Agent(nil), v...) }
func cloneApprovals(v []model.Approval) []model.Approval { return append([]model.Approval(nil), v...) }
func cloneMessages(v []model.Message) []model.Message {
	if v == nil {
		return []model.Message{}
	}
	return append([]model.Message(nil), v...)
}
func cloneEvents(v []model.Event) []model.Event { return append([]model.Event(nil), v...) }

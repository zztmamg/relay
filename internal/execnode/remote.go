// Package execnode carries authenticated node operations over the operator's
// existing SSH configuration. The control plane retains all task state.
package execnode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/native"
	"relay/internal/wikifs"
)

type WorkspaceCall struct {
	Operation string        `json:"operation"`
	Path      string        `json:"path,omitempty"`
	Args      []string      `json:"args,omitempty"`
	Project   model.Project `json:"project,omitempty"`
	Task      model.Task    `json:"task,omitempty"`
	Key       string        `json:"key,omitempty"`
	Candidate string        `json:"candidate,omitempty"`
	Round     int           `json:"round,omitempty"`
	Step      int           `json:"step,omitempty"`
	Command   string        `json:"command,omitempty"`
	Role      string        `json:"role,omitempty"`
	PID       int           `json:"pid,omitempty"`
	StartedAt time.Time     `json:"started_at,omitempty"`
	Terminate bool          `json:"terminate,omitempty"`
}

type WorkspaceResult struct {
	Changes      *model.ChangeSet    `json:"changes,omitempty"`
	Path         string              `json:"path,omitempty"`
	Branch       string              `json:"branch,omitempty"`
	Commit       string              `json:"commit,omitempty"`
	Output       string              `json:"output,omitempty"`
	Reused       bool                `json:"reused,omitempty"`
	ExitCode     int                 `json:"exit_code,omitempty"`
	ProcessState native.ProcessState `json:"process_state,omitempty"`
	Terminated   bool                `json:"terminated,omitempty"`
}

// ComponentVersion is the release number of the relay-node program built
// alongside the control plane. Increment it for node changes only. Zero
// denotes a legacy binary which did not report a version.
const ComponentVersion = 1

type Info struct {
	WikiProtocol     int `json:"wiki_protocol"`
	ComponentVersion int `json:"component_version"`
	// The control host owns the offered version and the upgrade decision.
	AvailableComponentVersion int                                `json:"available_component_version,omitempty"`
	ComponentOutdated         bool                               `json:"component_outdated"`
	WriteScopes               bool                               `json:"write_scopes"`
	ID                        string                             `json:"id"`
	Name                      string                             `json:"name"`
	Hostname                  string                             `json:"hostname"`
	OS                        string                             `json:"os"`
	Arch                      string                             `json:"arch"`
	Status                    string                             `json:"status"`
	Error                     string                             `json:"error,omitempty"`
	User                      string                             `json:"user"`
	Pi                        native.Health                      `json:"pi"`
	Runtimes                  map[string]native.CapabilityReport `json:"runtimes,omitempty"`
	Sandbox                   bool                               `json:"sandbox"`
	Git                       bool                               `json:"git"`
	CPUs                      int                                `json:"cpus"`
	ObservedAt                time.Time                          `json:"observed_at"`
}

type Packet struct {
	ErrorCode  string           `json:"error_code,omitempty"`
	Wiki       *wikifs.Call     `json:"wiki,omitempty"`
	WikiResult *wikifs.Result   `json:"wiki_result,omitempty"`
	Kind       string           `json:"kind"`
	Request    *native.Request  `json:"request,omitempty"`
	Models     map[string]any   `json:"models,omitempty"`
	Workspace  *WorkspaceCall   `json:"workspace,omitempty"`
	Value      *WorkspaceResult `json:"value,omitempty"`
	Info       *Info            `json:"info,omitempty"`
	Event      *native.Event    `json:"event,omitempty"`
	Result     *native.Result   `json:"result,omitempty"`
	Approval   *native.Approval `json:"approval,omitempty"`
	ApprovalID string           `json:"approval_id,omitempty"`
	ToolCall   *native.ToolCall `json:"tool_call,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolResult json.RawMessage  `json:"tool_result,omitempty"`
	Text       string           `json:"text,omitempty"`
	ThreadID   string           `json:"thread_id,omitempty"`
	Error      string           `json:"error,omitempty"`
}

type Client struct{ Node localconfig.Node }

var ErrNodeUnavailable = errors.New("node RPC unavailable")

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

// command runs the node's RPC entry, or the given remote shell command.
func (c Client) command(ctx context.Context, remote string) *exec.Cmd {
	args := []string{"-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=12", "-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=2"}
	if c.Node.Port > 0 {
		args = append(args, "-p", strconv.Itoa(c.Node.Port))
	}
	if c.Node.IdentityFile != "" {
		args = append(args, "-i", c.Node.IdentityFile)
	}
	if remote == "" {
		remote = quote(c.Node.Binary) + " rpc"
	}
	args = append(args, c.Node.SSHHost, remote)
	cmd := exec.CommandContext(ctx, "ssh", args...)
	// SSH errors may contain local configuration paths. User-visible errors
	// identify the host and operation, never raw stdout/stderr or credentials.
	cmd.Stderr = io.Discard
	return cmd
}

func (c Client) exchange(ctx context.Context, p Packet) (Packet, error) {
	cmd := c.command(ctx, "")
	in, err := cmd.StdinPipe()
	if err != nil {
		return Packet{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return Packet{}, err
	}
	if err := cmd.Start(); err != nil {
		return Packet{}, fmt.Errorf("%w: cannot start SSH connection", ErrNodeUnavailable)
	}
	if err := json.NewEncoder(in).Encode(p); err != nil {
		in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		// A failed SSH process can close stdin before the first write. Classify
		// pipe failures like an early EOF, but preserve local encoding errors.
		var pathErr *os.PathError
		if errors.As(err, &pathErr) || errors.Is(err, io.ErrClosedPipe) {
			return Packet{}, fmt.Errorf("%w: unable to send request to %s", ErrNodeUnavailable, c.Node.Name)
		}
		return Packet{}, err
	}
	// Keep input open until the reply; EOF is a cancellation signal on nodes.
	var reply Packet
	err = json.NewDecoder(io.LimitReader(out, 16<<20)).Decode(&reply)
	in.Close()
	waitErr := cmd.Wait()
	if err != nil || waitErr != nil {
		return Packet{}, fmt.Errorf("%w: host %s is unreachable or Relay node is not installed", ErrNodeUnavailable, c.Node.Name)
	}
	if reply.Error != "" {
		if reply.ErrorCode == "filesystem_not_found" {
			return Packet{}, fmt.Errorf("%w: %s", fs.ErrNotExist, reply.Error)
		}
		return Packet{}, errors.New(reply.Error)
	}
	return reply, nil
}
func (c Client) Do(ctx context.Context, call WorkspaceCall) (WorkspaceResult, error) {
	p, err := c.exchange(ctx, Packet{Kind: "workspace", Workspace: &call})
	if err != nil {
		return WorkspaceResult{}, err
	}
	if p.Value == nil {
		return WorkspaceResult{}, errors.New("node returned no workspace result")
	}
	return *p.Value, nil
}
func (c Client) Inspect(ctx context.Context) Info {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	p, err := c.exchange(ctx, Packet{Kind: "info"})
	if err != nil || p.Info == nil {
		return Info{ID: c.Node.ID, Name: c.Node.DisplayName(), Hostname: c.Node.Hostname, Status: "offline", Error: "SSH 连接失败或节点未安装，请检查主机、密钥和节点路径", ObservedAt: time.Now().UTC()}
	}
	i := *p.Info
	node := c.Node
	node.Hostname = i.Hostname
	i.ID, i.Name = node.ID, node.DisplayName()
	i.AvailableComponentVersion = ComponentVersion
	i.ComponentOutdated = i.Status == "online" && i.ComponentVersion < ComponentVersion
	return i
}

type contextKey struct{}

func Context(ctx context.Context, c *Client) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, c)
}
func FromContext(ctx context.Context) *Client { c, _ := ctx.Value(contextKey{}).(*Client); return c }

type session struct {
	mu     sync.Mutex
	in     io.WriteCloser
	cmd    *exec.Cmd
	done   chan struct{}
	nodeID string
}

func (s *session) send(p Packet) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return json.NewEncoder(s.in).Encode(p)
}

type Registry struct {
	Config   *localconfig.Store
	Local    native.Runner
	mu       sync.Mutex
	sessions map[string]*session
}

func New(config *localconfig.Store, local native.Runner) *Registry {
	return &Registry{Config: config, Local: local, sessions: map[string]*session{}}
}
func (r *Registry) Client(id string) (*Client, error) {
	if id == "" || id == "local" {
		return nil, nil
	}
	n, err := r.Config.Node(id)
	if err != nil {
		return nil, err
	}
	return &Client{Node: n}, nil
}
func (r *Registry) Context(ctx context.Context, id string) (context.Context, error) {
	c, err := r.Client(id)
	if err != nil {
		return nil, err
	}
	return Context(ctx, c), nil
}
func prefix(node, id string) string {
	if id == "" {
		return ""
	}
	return node + ":" + id
}
func (r *Registry) Run(ctx context.Context, req native.Request, emit func(native.Event)) (native.Result, error) {
	c, err := r.Client(req.NodeID)
	if err != nil {
		return native.Result{Status: "failed", Error: err.Error()}, err
	}
	if c == nil {
		return r.Local.Run(ctx, req, emit)
	}
	if len(req.WriteScopes) > 0 || req.ConversationOnly {
		info := c.Inspect(ctx)
		if !info.WriteScopes {
			err := errors.New("execution node must be upgraded before using approved write scopes or read-only Worker discussions")
			return native.Result{Status: "failed", Error: err.Error()}, err
		}
	}
	var models map[string]any
	if req.Runtime == "" || req.Runtime == "pi" || req.Runtime == "codex" {
		models, err = r.Config.ModelConfig(req.Model)
		if err != nil {
			return native.Result{Status: "failed", Error: err.Error()}, err
		}
	}
	// Cancellation asks the remote runner to stop first. Killing SSH before
	// receiving acknowledgement must leave an unknown outcome.
	transportCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	cmd := c.command(transportCtx, "")
	in, err := cmd.StdinPipe()
	if err != nil {
		return native.Result{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return native.Result{}, err
	}
	if err := cmd.Start(); err != nil {
		return native.Result{Status: "failed", Error: "SSH could not start"}, err
	}
	s := &session{in: in, cmd: cmd, done: make(chan struct{}), nodeID: req.NodeID}
	defer func() {
		close(s.done)
		in.Close()
		cancel()
		_ = cmd.Wait()
		r.mu.Lock()
		for k, v := range r.sessions {
			if v == s {
				delete(r.sessions, k)
			}
		}
		r.mu.Unlock()
	}()
	r.mu.Lock()
	if r.sessions[req.ID] != nil {
		r.mu.Unlock()
		return native.Result{Status: "failed", Error: "remote request is already active"}, errors.New("remote request is already active")
	}
	r.sessions[req.ID] = s
	r.mu.Unlock()
	wire := req
	wire.ThreadID = strings.TrimPrefix(req.ThreadID, req.NodeID+":")
	if err := s.send(Packet{Kind: "run", Request: &wire, Models: models}); err != nil {
		return native.Result{Status: "unknown", Error: "remote dispatch was not acknowledged"}, nil
	}
	go func() {
		select {
		case <-ctx.Done():
			_ = s.send(Packet{Kind: "interrupt"})
			select {
			case <-s.done:
			case <-time.After(15 * time.Second):
				cancel()
			}
		case <-s.done:
		}
	}()
	dec := json.NewDecoder(out)
	for {
		var p Packet
		if err := dec.Decode(&p); err != nil {
			return native.Result{Status: "unknown", Error: "远程主机连接中断，尚未确认执行是否结束；请核对主机后恢复"}, nil
		}
		if p.Event != nil {
			ev := *p.Event
			ev.ThreadID = prefix(req.NodeID, ev.ThreadID)
			if ev.ThreadID != "" {
				r.mu.Lock()
				r.sessions[ev.ThreadID] = s
				r.mu.Unlock()
			}
			if emit != nil {
				emit(ev)
			}
		}
		if p.Approval != nil {
			decision := "decline"
			if req.OnApproval != nil {
				value, e := req.OnApproval(ctx, *p.Approval)
				if e == nil {
					decision = value
				}
			}
			_ = s.send(Packet{Kind: "approval", ApprovalID: p.Approval.ID, Text: decision})
		}
		if p.ToolCall != nil {
			reply := Packet{Kind: "tool_result", ToolCallID: p.ToolCall.ID}
			if req.OnTool == nil {
				reply.Error = "platform tool callback is unavailable"
			} else {
				value, err := req.OnTool(ctx, *p.ToolCall)
				if err != nil {
					reply.Error = err.Error()
				} else if !json.Valid(value) {
					reply.Error = "invalid platform tool result"
				} else {
					reply.ToolResult = value
				}
			}
			if err := s.send(reply); err != nil {
				return native.Result{Status: "unknown", Error: "platform tool response transport failed"}, nil
			}
			continue
		}
		if p.Result != nil {
			result := *p.Result
			result.ThreadID = prefix(req.NodeID, result.ThreadID)
			return result, nil
		}
		if p.Error != "" {
			return native.Result{Status: "failed", Error: p.Error}, nil
		}
	}
}
func (r *Registry) find(id string) *session { r.mu.Lock(); defer r.mu.Unlock(); return r.sessions[id] }
func (r *Registry) Steer(ctx context.Context, id, text string) error {
	if s := r.find(id); s != nil {
		return s.send(Packet{Kind: "steer", ThreadID: strings.TrimPrefix(id, s.nodeID+":"), Text: text})
	}
	if strings.Contains(id, ":") {
		return errors.New("remote session is no longer active")
	}
	return r.Local.Steer(ctx, id, text)
}
func (r *Registry) FollowUp(ctx context.Context, id, text string) error {
	if s := r.find(id); s != nil {
		return s.send(Packet{Kind: "follow_up", ThreadID: strings.TrimPrefix(id, s.nodeID+":"), Text: text})
	}
	if strings.Contains(id, ":") {
		return errors.New("remote session is no longer active")
	}
	if f, ok := r.Local.(interface {
		FollowUp(context.Context, string, string) error
	}); ok {
		return f.FollowUp(ctx, id, text)
	}
	return r.Local.Steer(ctx, id, text)
}
func (r *Registry) Interrupt(ctx context.Context, id string) error {
	if s := r.find(id); s != nil {
		return s.send(Packet{Kind: "interrupt", ThreadID: strings.TrimPrefix(id, s.nodeID+":")})
	}
	if strings.Contains(id, ":") {
		return errors.New("remote process state requires reconciliation")
	}
	return r.Local.Interrupt(ctx, id)
}
func (r *Registry) Active(id string) bool {
	if r.find(id) != nil {
		return true
	}
	if strings.Contains(id, ":") {
		return false
	}
	return r.Local.Active(id)
}
func (r *Registry) Health() native.Health { return r.Local.Health() }
func (r *Registry) Close() error {
	r.mu.Lock()
	unique := map[*session]bool{}
	for _, s := range r.sessions {
		unique[s] = true
	}
	r.mu.Unlock()
	for s := range unique {
		_ = s.send(Packet{Kind: "interrupt"})
	}
	return r.Local.Close()
}

func (r *Registry) Capabilities() native.CapabilityReport { return r.CapabilitiesFor("") }
func (r *Registry) CapabilitiesFor(name string) native.CapabilityReport {
	if q, ok := r.Local.(interface {
		CapabilitiesFor(string) native.CapabilityReport
	}); ok {
		return q.CapabilitiesFor(name)
	}
	if q, ok := r.Local.(native.CapabilityQuerier); ok {
		value := q.Capabilities()
		if name == "" || name == value.Runtime {
			return value
		}
	}
	return native.CapabilityReport{Runtime: name, Version: "unknown", Error: "runtime capability query is unavailable"}
}
func (r *Registry) RuntimeCapabilities() map[string]native.CapabilityReport {
	if q, ok := r.Local.(interface {
		RuntimeCapabilities() map[string]native.CapabilityReport
	}); ok {
		return q.RuntimeCapabilities()
	}
	c := r.Capabilities()
	return map[string]native.CapabilityReport{c.Runtime: c}
}

func (r *Registry) History(ctx context.Context, req native.HistoryRequest) (native.HistoryPage, error) {
	if req.NodeID != "" && req.NodeID != "local" {
		return native.HistoryPage{Status: "unavailable", Messages: []native.HistoryMessage{}, Reason: "Remote history paging is unsupported"}, nil
	}
	if reader, ok := r.Local.(native.HistoryReader); ok {
		return reader.History(ctx, req)
	}
	return native.HistoryPage{Status: "unavailable", Messages: []native.HistoryMessage{}, Reason: "Local runtime history is unsupported"}, nil
}

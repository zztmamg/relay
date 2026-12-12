// Package mcpbridge calls remote MCP servers from the control plane. It exposes
// native tool schemas and a callback, never credentials or transport config.
package mcpbridge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"relay/internal/localconfig"
	"relay/internal/native"
)

type Scope struct {
	SessionID  string
	ProjectIDs []string
	Role       string
	Timeout    time.Duration
	// Set only after the caller establishes that the native execution cannot
	// read control-plane secret files/environment. File mode alone is not proof.
	SecretsProtected bool
	// The operator explicitly trusts the execution environment with host access.
	// This permits managed authentication without claiming OS secret isolation.
	TrustedExecution bool
}
type Authorizer func(projectID, serverID string, revision int64, role string) bool
type ServerReport struct {
	ProjectID string `json:"project_id"`
	ServerID  string `json:"server_id"`
	Revision  int64  `json:"revision"`
	Status    string `json:"status"`
	ToolCount int    `json:"tool_count"`
	Error     string `json:"error,omitempty"`
}
type BoundTool struct {
	native.ToolDefinition
	ServerID string `json:"server_id"`
	Revision int64  `json:"revision"`
}
type CallError struct {
	Status  string
	Message string
}

func (e *CallError) Error() string { return e.Status + ": " + e.Message }

var ErrUnknownTool = errors.New("MCP tool is not in the session snapshot")

type binding struct {
	config localconfig.MCPServer
	remote *mcp.ClientSession
	name   string
	schema native.ToolDefinition
}
type callReceipt struct {
	done      chan struct{}
	result    json.RawMessage
	err       error
	tool      string
	arguments string
}
type Session struct {
	mu          sync.Mutex
	scope       Scope
	ctx         context.Context
	cancel      context.CancelFunc
	authorize   Authorizer
	tools       map[string]binding
	definitions []native.ToolDefinition
	reports     []ServerReport
	clients     []*mcp.ClientSession
	transports  []*http.Transport
	calls       map[string]*callReceipt
	secrets     []string
	closed      bool
}

const maxTools = 128
const maxJSON = 1 << 20

// Open connects only explicitly enabled, bound project/role snapshots. Server
// failures appear in Reports; independent servers remain usable. No stdio host
// processes, sampling, roots, elicitation or prompt/resource access are enabled.
func Open(parent context.Context, scope Scope, configs []localconfig.MCPServer, authorize Authorizer) (*Session, error) {
	if strings.TrimSpace(scope.SessionID) == "" || authorize == nil {
		return nil, errors.New("MCP requires a session identity and live authorization check")
	}
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	scope.Role = localconfig.NormalizeMCPRole(scope.Role)
	if scope.Role != "worker" && scope.Role != "supervisor" && scope.Role != "reviewer" {
		return nil, errors.New("unsupported MCP execution role")
	}
	if scope.Timeout <= 0 {
		scope.Timeout = 30 * time.Second
	}
	scope.ProjectIDs = append([]string(nil), scope.ProjectIDs...)
	ctx, cancel := context.WithCancel(parent)
	s := &Session{scope: scope, ctx: ctx, cancel: cancel, authorize: authorize, tools: map[string]binding{}, definitions: []native.ToolDefinition{}, reports: []ServerReport{}, calls: map[string]*callReceipt{}}
	bound := map[string]bool{}
	for _, id := range scope.ProjectIDs {
		bound[id] = true
	}
	// Copy the snapshot so later config edits cannot change headers in flight.
	raw, _ := json.Marshal(configs)
	var snapshot []localconfig.MCPServer
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		cancel()
		return nil, errors.New("invalid MCP configuration snapshot")
	}
	sort.Slice(snapshot, func(i, j int) bool {
		if snapshot[i].ProjectID == snapshot[j].ProjectID {
			return snapshot[i].ID < snapshot[j].ID
		}
		return snapshot[i].ProjectID < snapshot[j].ProjectID
	})
	for _, config := range snapshot {
		for _, value := range config.SecretHeaders {
			if value != "" {
				s.secrets = append(s.secrets, value)
				if _, rest, ok := strings.Cut(value, " "); ok && rest != "" {
					s.secrets = append(s.secrets, rest)
				}
			}
		}
	}
	sort.Slice(s.secrets, func(i, j int) bool { return len(s.secrets[i]) > len(s.secrets[j]) })
	seen := map[string]bool{}
	for _, config := range snapshot {
		if !bound[config.ProjectID] {
			continue
		}
		key := config.ProjectID + "\x00" + config.ID
		if seen[key] {
			s.cancel()
			s.Close()
			return nil, errors.New("duplicate MCP server in session snapshot")
		}
		seen[key] = true
		report := ServerReport{ProjectID: config.ProjectID, ServerID: config.ID, Revision: config.Revision}
		if !config.Enabled {
			report.Status = "disabled"
			s.reports = append(s.reports, report)
			continue
		}
		if !allowedRole(config, scope.Role) || !authorize(config.ProjectID, config.ID, config.Revision, scope.Role) {
			report.Status = "forbidden"
			report.Error = "server is not authorized for this project, role and configuration version"
			s.reports = append(s.reports, report)
			continue
		}
		if config.Transport != "streamable_http" || len(config.SecretHeaders) > 0 && !scope.SecretsProtected && !scope.TrustedExecution {
			report.Status = "unsupported"
			report.Error = "Streamable HTTP and protected or explicitly trusted authentication are required"
			s.reports = append(s.reports, report)
			continue
		}
		if err := localconfig.ValidateMCPServer(config); err != nil {
			report.Status = "failed"
			report.Error = "invalid MCP server configuration"
			s.reports = append(s.reports, report)
			continue
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "relay-managed-tools", Version: "1"}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true}})
		endpointTransport := http.DefaultTransport.(*http.Transport).Clone()
		endpointTransport.Proxy = nil
		s.transports = append(s.transports, endpointTransport)
		endpointClient := &http.Client{Transport: &authenticatedTransport{base: endpointTransport, endpoint: config.URL, headers: config.SecretHeaders}, Timeout: scope.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("MCP redirects are disabled") }}
		transport := &mcp.StreamableClientTransport{Endpoint: config.URL, HTTPClient: endpointClient, MaxRetries: -1, DisableStandaloneSSE: true, MaxEventSize: maxJSON}
		connectCtx, connectCancel := context.WithTimeout(ctx, scope.Timeout)
		remote, err := client.Connect(connectCtx, transport, nil)
		if err != nil {
			connectCancel()
			report.Status = "failed"
			report.Error = "MCP initialize failed; authentication, protocol or connection unavailable"
			s.reports = append(s.reports, report)
			continue
		}
		// SDK sessions are explicitly closed with this scope. Connect's context only
		// bounds the handshake; it is not a configuration hot-reload trigger.
		listed, err := listTools(connectCtx, remote)
		connectCancel()
		if err != nil {
			_ = remote.Close()
			report.Status = "failed"
			report.Error = "MCP tools/list failed; server is unavailable"
			s.reports = append(s.reports, report)
			continue
		}
		if len(s.definitions)+len(listed) > maxTools {
			_ = remote.Close()
			report.Status = "failed"
			report.Error = "MCP tool limit exceeded"
			s.reports = append(s.reports, report)
			continue
		}
		definitions := []native.ToolDefinition{}
		names := map[string]bool{}
		for _, tool := range listed {
			if tool == nil || strings.TrimSpace(tool.Name) == "" || names[tool.Name] {
				err = errors.New("invalid tool name")
				break
			}
			names[tool.Name] = true
			schema, e := s.safeJSON(tool.InputSchema)
			if e != nil || len(schema) > maxJSON {
				err = errors.New("invalid tool schema")
				break
			}
			var obj map[string]any
			if json.Unmarshal(schema, &obj) != nil || obj == nil || obj["type"] != "object" {
				err = errors.New("invalid tool schema")
				break
			}
			// Stable tool identity across native resumes and server list ordering.
			// This digest identifies a protocol tool; it never reads a file.
			identity := sha256.Sum256([]byte(config.ProjectID + "\x00" + config.ID + "\x00" + tool.Name))
			name := fmt.Sprintf("mcp_%x", identity[:16])
			definitions = append(definitions, native.ToolDefinition{Name: name, Description: s.scrub(config.Name + " / " + tool.Name + ": " + tool.Description), InputSchema: schema})
		}
		if err != nil {
			_ = remote.Close()
			report.Status = "failed"
			report.Error = "MCP tool definitions were invalid"
			s.reports = append(s.reports, report)
			continue
		}
		for i, definition := range definitions {
			s.tools[definition.Name] = binding{config: config, remote: remote, name: listed[i].Name, schema: definition}
		}
		s.definitions = append(s.definitions, definitions...)
		s.clients = append(s.clients, remote)
		report.Status = "ready"
		report.ToolCount = len(definitions)
		s.reports = append(s.reports, report)
	}
	go func() { <-ctx.Done(); _ = s.Close() }()
	return s, nil
}
func allowedRole(config localconfig.MCPServer, role string) bool {
	for _, v := range config.Roles {
		if v == role {
			return true
		}
	}
	return false
}
func listTools(ctx context.Context, remote *mcp.ClientSession) ([]*mcp.Tool, error) {
	out := []*mcp.Tool{}
	cursor := ""
	seen := map[string]bool{}
	for {
		page, err := remote.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		out = append(out, page.Tools...)
		if len(out) > maxTools {
			return nil, errors.New("too many MCP tools")
		}
		cursor = page.NextCursor
		if cursor == "" {
			return out, nil
		}
		if seen[cursor] {
			return nil, errors.New("MCP pagination repeated cursor")
		}
		seen[cursor] = true
	}
}
func (s *Session) Definitions() []native.ToolDefinition {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]native.ToolDefinition(nil), s.definitions...)
	for i := range out {
		out[i].InputSchema = append(json.RawMessage(nil), out[i].InputSchema...)
	}
	return out
}
func (s *Session) BoundTools() []BoundTool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []BoundTool{}
	for _, definition := range s.definitions {
		b := s.tools[definition.Name]
		definition.InputSchema = append(json.RawMessage(nil), definition.InputSchema...)
		out = append(out, BoundTool{ToolDefinition: definition, ServerID: b.config.ID, Revision: b.config.Revision})
	}
	return out
}
func (s *Session) Reports() []ServerReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ServerReport(nil), s.reports...)
}
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.cancel()
	clients := append([]*mcp.ClientSession(nil), s.clients...)
	s.mu.Unlock()
	for _, client := range clients {
		_ = client.Close()
	}
	for _, transport := range s.transports {
		transport.CloseIdleConnections()
	}
	return nil
}
func (s *Session) Attach(req *native.Request) error {
	if req == nil || req.ID != s.scope.SessionID {
		return errors.New("MCP snapshot belongs to another session")
	}
	definitions := s.Definitions()
	existing := map[string]bool{}
	for _, d := range req.ToolDefinitions {
		existing[d.Name] = true
	}
	for _, d := range definitions {
		if existing[d.Name] {
			return errors.New("MCP tool name conflicts with an existing native tool")
		}
	}
	previous := req.OnTool
	req.ToolDefinitions = append(req.ToolDefinitions, definitions...)
	req.OnTool = func(ctx context.Context, call native.ToolCall) (json.RawMessage, error) {
		s.mu.Lock()
		_, known := s.tools[call.Name]
		s.mu.Unlock()
		if known {
			return s.Call(ctx, call)
		}
		if previous != nil {
			return previous(ctx, call)
		}
		return nil, ErrUnknownTool
	}
	return nil
}
func (s *Session) Call(ctx context.Context, call native.ToolCall) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, &CallError{Status: "cancelled", Message: "MCP call was cancelled before dispatch"}
	}
	if call.ID == "" || len(call.ID) > 256 {
		return nil, &CallError{Status: "failed", Message: "MCP call requires a bounded call identity"}
	}
	if len(call.Arguments) > maxJSON {
		return nil, &CallError{Status: "failed", Message: "MCP arguments exceed the size limit"}
	}
	var args map[string]any
	if json.Unmarshal(call.Arguments, &args) != nil || args == nil {
		return nil, &CallError{Status: "failed", Message: "MCP arguments must be a JSON object"}
	}
	canonical, _ := json.Marshal(args)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, &CallError{Status: "cancelled", Message: "MCP session is closed"}
	}
	b, known := s.tools[call.Name]
	if !known {
		s.mu.Unlock()
		return nil, ErrUnknownTool
	}
	if !s.authorize(b.config.ProjectID, b.config.ID, b.config.Revision, s.scope.Role) {
		s.mu.Unlock()
		return nil, &CallError{Status: "forbidden", Message: "MCP project, role or configuration authorization was revoked"}
	}
	if old, exists := s.calls[call.ID]; exists {
		s.mu.Unlock()
		if old.tool != call.Name || old.arguments != string(canonical) {
			return nil, &CallError{Status: "failed", Message: "MCP call identity was reused with different input"}
		}
		select {
		case <-old.done:
			return append(json.RawMessage(nil), old.result...), old.err
		case <-ctx.Done():
			return nil, &CallError{Status: "unknown", Message: "MCP result is still pending; call was not repeated"}
		}
	}
	receipt := &callReceipt{done: make(chan struct{}), tool: call.Name, arguments: string(canonical)}
	s.calls[call.ID] = receipt
	s.mu.Unlock()
	callCtx, cancel := context.WithTimeout(s.ctx, s.scope.Timeout)
	stop := context.AfterFunc(ctx, cancel)
	defer func() { stop(); cancel() }()
	result, err := b.remote.CallTool(callCtx, &mcp.CallToolParams{Name: b.name, Arguments: args})
	var output json.RawMessage
	if err != nil {
		err = &CallError{Status: "unknown", Message: "MCP call did not return a verified result; external effects may have occurred, do not retry blindly"}
	} else if result == nil {
		err = &CallError{Status: "unknown", Message: "MCP returned no result; call was not repeated"}
	} else {
		output, err = s.safeJSON(map[string]any{"status": func() string {
			if result.IsError {
				return "failed"
			}
			return "completed"
		}(), "content": result.Content, "structured_content": result.StructuredContent, "is_error": result.IsError})
		if err != nil || len(output) > maxJSON {
			output = nil
			err = &CallError{Status: "unknown", Message: "MCP returned an unusable or oversized result; call was not repeated"}
		}
	}
	s.mu.Lock()
	receipt.result = append(json.RawMessage(nil), output...)
	receipt.err = err
	close(receipt.done)
	s.mu.Unlock()
	return output, err
}
func (s *Session) scrub(text string) string {
	for _, secret := range s.secrets {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	return text
}
func (s *Session) safeJSON(value any) (json.RawMessage, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var decoded any
	if err = json.Unmarshal(raw, &decoded); err != nil {
		return nil, err
	}
	return json.Marshal(s.scrubValue(decoded))
}
func (s *Session) scrubValue(value any) any {
	switch v := value.(type) {
	case string:
		return s.scrub(v)
	case []any:
		for i := range v {
			v[i] = s.scrubValue(v[i])
		}
		return v
	case map[string]any:
		out := map[string]any{}
		for k, x := range v {
			out[s.scrub(k)] = s.scrubValue(x)
		}
		return out
	}
	return value
}

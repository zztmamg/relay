package native

import (
	"context"
	"encoding/json"
)

type Request struct {
	// Startup declarations may include tools used by later turns. Execution
	// still accepts only the current ToolDefinitions and callback authority.
	SessionToolDefinitions []ToolDefinition `json:",omitempty"`

	// Platform provenance; never serialized to a native process.
	Purpose          string   `json:"-"`
	TriggerKind      string   `json:"-"`
	TriggerIDs       []string `json:"-"`
	InputText        string   `json:"-"`
	ConversationOnly bool     `json:",omitempty"`
	WriteScopes      []string `json:",omitempty"`
	SummaryOnly      bool     `json:",omitempty"`
	AutoCompact      bool     `json:",omitempty"`
	ID               string
	NodeID           string
	ThreadID         string
	Cwd              string
	Prompt           string
	Instructions     string
	Model            string
	Role             string
	Runtime          string                                                   `json:",omitempty"`
	OutputSchema     json.RawMessage                                          `json:",omitempty"`
	ToolDefinitions  []ToolDefinition                                         `json:",omitempty"`
	OnApproval       func(context.Context, Approval) (string, error)          `json:"-"`
	OnTool           func(context.Context, ToolCall) (json.RawMessage, error) `json:"-"`
}

// ToolDefinition exposes a control-plane operation to the native agent.
// Implementations remain in Relay; neither schema nor native tool arguments
// grant access to additional processes, files or credentials.
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (r Request) MarshalJSON() ([]byte, error) {
	type wireRequest Request
	wire := wireRequest(r)
	if !hasOutputSchema(wire.OutputSchema) {
		wire.OutputSchema = nil
	}
	return json.Marshal(wire)
}

type Approval struct {
	ID     string
	Method string
	Params json.RawMessage
}
type Event struct {
	MessageID string `json:",omitempty"`
	Type      string
	ThreadID  string
	TurnID    string
	Text      string
	Raw       json.RawMessage
}
type Result struct {
	MessageID string `json:",omitempty"`
	ThreadID  string
	TurnID    string
	Status    string
	Text      string
	Error     string
}
type Health struct {
	Available bool   `json:"available"`
	Version   string `json:"version"`
	Error     string `json:"error,omitempty"`
}
type Runner interface {
	Run(context.Context, Request, func(Event)) (Result, error)
	Steer(context.Context, string, string) error
	Interrupt(context.Context, string) error
	Active(string) bool
	Close() error
	Health() Health
}

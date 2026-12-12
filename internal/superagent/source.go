package superagent

// SourceReply is the upstream OutboundMessage transport shape. It carries no
// task-state command or authority to create work.
type SourceReply struct {
	Summary  string `json:"summary,omitempty"`
	Purpose  string `json:"purpose,omitempty"`
	ID       string `json:"id"`
	Text     string `json:"text"`
	Kind     string `json:"kind"`
	TicketID string `json:"ticketId,omitempty"`
	Channel  struct {
		Source  string            `json:"source"`
		Thread  string            `json:"thread"`
		Address map[string]string `json:"address"`
	} `json:"channel"`
}

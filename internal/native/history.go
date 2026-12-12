package native

import (
	"context"
)

type HistoryRequest struct {
	Runtime  string
	NodeID   string
	ThreadID string
	Cwd      string
	Role     string
	Cursor   string
	Limit    int
}
type HistoryMessage struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	Timestamp string `json:"timestamp,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}
type HistoryPage struct {
	Status     string           `json:"status"`
	Messages   []HistoryMessage `json:"messages"`
	NextCursor string           `json:"next_cursor,omitempty"`
	Reason     string           `json:"reason,omitempty"`
}
type HistoryReader interface {
	History(context.Context, HistoryRequest) (HistoryPage, error)
}

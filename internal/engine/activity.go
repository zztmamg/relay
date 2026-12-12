package engine

import (
	"strings"

	"relay/internal/model"
)

// Streaming fragments must not evict the durable messages and tool results
// that explain a task. PostgreSQL still retains the complete event journal.
func trimActivityEvents(events []model.Event, limit int) []model.Event {
	if len(events) <= limit {
		return events
	}
	transientLimit := max(1, limit/5)
	transient, durable := 0, 0
	kept := make([]model.Event, 0, limit+transientLimit)
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		isTransient := strings.HasSuffix(ev.Type, "_delta")
		if isTransient {
			if transient >= transientLimit {
				continue
			}
			transient++
		} else {
			if durable >= limit {
				continue
			}
			durable++
		}
		kept = append(kept, ev)
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept
}

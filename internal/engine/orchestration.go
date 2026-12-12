package engine

import (
	"fmt"
	"strings"

	"relay/internal/model"
)

// The same guard is used before environment probes and inside the mutation
// lock. Internal coordinator tools also pass through executeLocked.
func (e *Engine) legacyCommandLocked(cmd model.Command) error {
	// The Go task engine is gone; every task runs in DSH. These command
	// families only ever addressed it.
	for _, prefix := range []string{"task.", "agent.", "session.", "supervisor.", "worker.", "subtask.", "approval.", "orchestration.", "project.initialize"} {
		if strings.HasPrefix(cmd.Type, prefix) {
			return fmt.Errorf("%w: 此操作属于已移除的旧任务体系，请使用项目工作台", ErrConflict)
		}
	}
	return nil
}

func (e *Engine) LegacyRetired() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.data.Orchestration.LegacyRetired
}

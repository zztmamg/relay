package engine

func (e *Engine) invalidateTaskIntakesLocked(taskID, reason string) {
	for i := range e.data.TaskIntakes {
		in := &e.data.TaskIntakes[i]
		if in.TaskID != taskID || in.Status == "invalidated" {
			continue
		}
		in.Status, in.Reason, in.UpdatedAt = "invalidated", reason, now()
		if input := e.coordinationInputLocked(in.InputID); input != nil && input.Kind == "task_intake" && (input.Status == "queued" || input.Status == "running") {
			input.Status, input.Error, input.Progress = "cancelled", reason, ""
		}
	}
}

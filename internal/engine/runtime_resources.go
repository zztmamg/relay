package engine

// RuntimeProject validates a refresh hint from the private runtime socket.
// Ticket and Session facts stay in DSH and the hint itself is never persisted:
// it only tells connected browsers to re-read, so writing the whole aggregate
// for each one would turn every agent step into a full database write.
func (e *Engine) RuntimeProject(project, changeID string) error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !draftIDPattern.MatchString(changeID) || e.projectLocked(project).ID == "" {
		return ErrNotFound
	}
	return e.productReadyLocked()
}

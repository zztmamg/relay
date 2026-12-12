package native

import "time"

// ProcessState is the result of checking a managed process that Relay started
// before a restart.
type ProcessState string

const (
	// ProcessGone means no process with the recorded identity exists.
	ProcessGone ProcessState = "gone"
	// ProcessRunning means the recorded process is still alive.
	ProcessRunning ProcessState = "running"
	// ProcessUnverified means Relay cannot tell, for example because the PID or
	// start time was never recorded or the platform cannot report it.
	ProcessUnverified ProcessState = "unverified"
)

// A process that still holds the recorded PID must have started within this
// window of the recorded start time; otherwise the PID was reused. ps reports
// start times truncated to whole seconds.
const processStartTolerance = 2 * time.Second

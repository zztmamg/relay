//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris)

package native

import (
	"os"
	"os/exec"
	"time"
)

func configureProcessGroup(cmd *exec.Cmd) {}

func terminateProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

func interruptProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return os.ErrProcessDone
	}
	return cmd.Process.Signal(os.Interrupt)
}

// ProbeProcess cannot verify process identity on this platform; restart
// reconciliation then needs an explicit human confirmation.
func ProbeProcess(int, time.Time) ProcessState { return ProcessUnverified }

func TerminateRecordedProcess(int, time.Time) bool { return false }

//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package native

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminateProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		if err := syscall.Kill(-pid, syscall.SIGKILL); err == nil {
			return
		}
	}
	_ = cmd.Process.Kill()
}

// ProbeProcess reports whether the managed process recorded as pid, started
// at startedAt, is still running. The start time guards against PID reuse: a
// live process that started at a different time is not Relay's process.
func ProbeProcess(pid int, startedAt time.Time) ProcessState {
	if pid <= 0 || startedAt.IsZero() {
		return ProcessUnverified
	}
	err := syscall.Kill(pid, 0)
	switch {
	case errors.Is(err, syscall.ESRCH):
		return ProcessGone
	case errors.Is(err, syscall.EPERM):
		// Another user's process now holds the PID, so Relay's child is gone.
		return ProcessGone
	case err != nil:
		return ProcessUnverified
	}
	started, ok := processStartTime(pid)
	if !ok {
		return ProcessUnverified
	}
	if d := started.Sub(startedAt); d > processStartTolerance || d < -processStartTolerance {
		return ProcessGone
	}
	return ProcessRunning
}

// TerminateRecordedProcess kills a leftover managed process group and reports
// whether the recorded process is gone afterwards. Managed processes lead
// their own process group (configureProcessGroup), so the group kill also
// reaches the sandboxed tool commands they started.
func TerminateRecordedProcess(pid int, startedAt time.Time) bool {
	switch ProbeProcess(pid, startedAt) {
	case ProcessGone:
		return true
	case ProcessUnverified:
		return false
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ProbeProcess(pid, startedAt) == ProcessGone {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

func processStartTime(pid int) (time.Time, bool) {
	cmd := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	// ps localizes lstart (for example under zh_CN); the C locale gives the
	// stable "Thu Sep 24 18:31:43 2026" layout.
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return time.Time{}, false
	}
	started, err := time.ParseInLocation("Mon Jan _2 15:04:05 2006", strings.TrimSpace(string(out)), time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return started, true
}

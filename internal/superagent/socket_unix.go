//go:build !windows

package superagent

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"time"
)

// PreparePrivateSocket removes only a dead socket owned by this service user.
// A live service, symlink, regular file or ambiguous error must stay intact.
func PreparePrivateSocket(path string) error {
	previous, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	stat, ok := previous.Sys().(*syscall.Stat_t)
	if previous.Mode()&os.ModeSocket == 0 || !ok || int(stat.Uid) != os.Getuid() {
		return fmt.Errorf("refusing to replace a non-owned Unix socket")
	}
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err == nil {
		_ = conn.Close()
		return fmt.Errorf("configured Unix socket already has a live listener")
	}
	if !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	current, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.Mode()&os.ModeSocket == 0 || !os.SameFile(previous, current) {
		return fmt.Errorf("Unix socket changed during startup")
	}
	return os.Remove(path)
}

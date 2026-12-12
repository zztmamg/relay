//go:build !windows

package superagent

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestPreparePrivateSocketPreservesLiveAndRecoversDead(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-socket-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "platform.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	listener.SetUnlinkOnClose(false)
	if err := PreparePrivateSocket(path); err == nil {
		t.Fatal("live listener replaced")
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("live socket removed", err)
	}
	_ = listener.Close()
	if err := PreparePrivateSocket(path); err != nil {
		t.Fatal("dead socket not recovered", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("dead socket remains")
	}
	if err := os.WriteFile(path, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := PreparePrivateSocket(path); err == nil {
		t.Fatal("regular file removed")
	}
	link := filepath.Join(dir, "link.sock")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := PreparePrivateSocket(link); err == nil {
		t.Fatal("symlink removed")
	}
	if body, _ := os.ReadFile(path); string(body) != "preserve" {
		t.Fatal("file changed")
	}
}

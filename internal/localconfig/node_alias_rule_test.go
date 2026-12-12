package localconfig

import (
	"crypto/ed25519"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// A node name is written as an SSH Host alias on the control host. A dotted
// name could shadow a real domain there, so enrollment must refuse it.
func TestJoinDeviceRejectsDottedHostname(t *testing.T) {
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sshPublic, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	key := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPublic)))
	for name, ok := range map[string]bool{"build-box": true, "node_1": true, "github.com": false, "host.local": false, "-lead": false, "": false} {
		device := NodeJoinDevice{DeviceID: "device-1", Hostname: name, Address: "100.64.0.9", HostKey: key}
		err := validateJoinDevice(&device)
		if ok && err != nil {
			t.Fatalf("%q should be an acceptable node name: %v", name, err)
		}
		if !ok && (err == nil || !strings.Contains(err.Error(), "节点名称")) {
			t.Fatalf("%q must be rejected as a node name, got %v", name, err)
		}
	}
}

// Why a join failed stays on the node, so the node page can still say it
// after the join dialog is closed; a later attempt clears it.
func TestJoinFailureReasonStaysOnTheNode(t *testing.T) {
	dir := t.TempDir()
	code := "join-code-for-test"
	if err := WritePrivate(filepath.Join(dir, "connections.json"), Data{
		Providers: map[string]map[string]any{},
		Nodes:     []Node{{ID: "node-1", Name: "box", SSHHost: "root@node-1", Binary: "/opt/relay/node/bin/relay-node", SetupState: "installing"}},
		NodeJoins: []NodeJoin{{ID: "join-1", NodeID: "node-1", Digest: joinDigest(code), ExpiresAt: time.Now().Add(time.Hour), State: "installing"}},
	}); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNodeJoinState(code, "failed", "无法连接 Tailscale：tailscale 未运行"); err != nil {
		t.Fatal(err)
	}
	if node, _ := s.Node("node-1"); node.SetupState != "failed" || !strings.Contains(node.SetupError, "tailscale 未运行") {
		t.Fatal("reason not kept on the node", node)
	}
	if err := s.SetNodeJoinState(code, "installing", ""); err != nil {
		t.Fatal(err)
	}
	if node, _ := s.Node("node-1"); node.SetupError != "" {
		t.Fatal("stale reason kept after a new attempt", node)
	}
}

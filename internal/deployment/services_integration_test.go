//go:build linux || darwin

package deployment

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"relay/internal/model"
)

// Real registered services use unique names/ports and publishing directories.
// The helper exits after every request; it never owns the application's life.
func TestProtectedSystemdReleaseAndInterruptedHelper(t *testing.T) {
	if os.Getenv("RELAY_RELEASE_SERVICE_TEST") != "1" || os.Geteuid() != 0 {
		t.Skip("requires isolated root systemd validation")
	}
	fixture := newServiceFixture(t, "systemd")
	// Current DSH deployment uses trusted root development. Application
	// identity and the signed/versioned publishing contract remain unchanged.
	fixture.resource.DeveloperUID = 0
	fixture.uid, fixture.gid = 0, 0
	unit := fmt.Sprintf("relay-release-validation-%d.service", os.Getpid())
	fixture.resource.SystemdUnit = unit
	unitPath := filepath.Join("/run/systemd/system", unit)
	body := fmt.Sprintf("[Unit]\nDescription=Relay isolated release validation\n[Service]\nUser=www-data\nGroup=www-data\nNoNewPrivileges=yes\nWorkingDirectory=%s/current\nExecStartPre=/usr/bin/sleep 2\nExecStart=/usr/bin/python3 -m http.server %d --bind 127.0.0.1\nStandardOutput=null\nStandardError=null\n", fixture.resource.ReleaseRoot, fixture.port)
	if err := os.WriteFile(unitPath, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := serviceCommand(ctx, "/usr/bin/systemctl", "daemon-reload"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = serviceCommand(ctx, "/usr/bin/systemctl", "stop", "--", unit)
		_ = os.Remove(unitPath)
		_, _ = serviceCommand(ctx, "/usr/bin/systemctl", "daemon-reload")
	})
	fixture.saveConfig(t)
	largeFile := filepath.Join(fixture.resource.SourceRoot, "large.txt")
	large := bytes.Repeat([]byte("candidate"), 17000)
	if err := os.WriteFile(largeFile, large, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(largeFile, fixture.uid, fixture.gid); err != nil {
		t.Fatal(err)
	}
	fixture.stage(t, "one", "relay-release-check one")
	readCandidate := func(path string, offset int64) (model.DeploymentReply, error) {
		at := time.Now().UTC()
		request := model.DeploymentRequest{Operation: "read", ResourceID: "web", ResourceRevision: 1, DeploymentID: "one", Path: path, Offset: offset, IssuedAt: at, ExpiresAt: at.Add(time.Minute)}
		envelope, _ := Sign(fixture.private, request)
		body, _ := json.Marshal(envelope)
		command := exec.Command(fixture.binary, "--config", fixture.path)
		command.Stdin = bytes.NewReader(body)
		output, err := command.Output()
		var reply model.DeploymentReply
		if decodeErr := json.Unmarshal(output, &reply); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		return reply, err
	}
	var downloaded []byte
	var offset int64
	for {
		reply, err := readCandidate("large.txt", offset)
		if err != nil || reply.File == nil || reply.File.Offset != offset || len(reply.File.Data) > 65536 {
			t.Fatal("candidate page", reply, err)
		}
		downloaded = append(downloaded, reply.File.Data...)
		if reply.File.NextOffset == nil {
			break
		}
		offset = *reply.File.NextOffset
	}
	if !bytes.Equal(downloaded, large) {
		t.Fatal("candidate file pagination lost content")
	}
	for _, path := range []string{"../node.json", "/etc/passwd", ".relay-deployment-compose.json", "absent"} {
		if _, err := readCandidate(path, 0); err == nil {
			t.Fatal("unlisted candidate file was readable", path)
		}
	}
	if receipt := fixture.call(t, "one", "switch", false).Receipt; receipt.State != "switched" {
		t.Fatal(receipt)
	}
	if receipt := fixture.call(t, "one", "health", false).Receipt; receipt.State != "succeeded" || !receipt.Service.Active {
		t.Fatal(receipt)
	}
	fixture.assertBody(t, "one")
	before := fixture.call(t, "one", "inspect", false).Receipt.Service.InvocationID
	fixture.call(t, "one", "switch", false)
	if after := fixture.call(t, "one", "inspect", false).Receipt.Service.InvocationID; after != before {
		t.Fatal("duplicate switch restarted systemd")
	}
	fixture.stage(t, "two", "relay-release-check two")
	command := fixture.command(t, "two", "switch", false)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(fixture.config.StateDir, "web", "two.receipt.json")
	deadline := time.Now().Add(10 * time.Second)
	for {
		var receipt model.DeploymentReceipt
		if readRecord(receiptPath, &receipt) == nil && receipt.State == "running" {
			current, _ := currentRelease(fixture.resource)
			if current == "two" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("helper did not persist in-flight switch")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = command.Wait()
	// The service manager completes its registered job even though the helper
	// disappeared. No new switch is sent during reconciliation.
	deadline = time.Now().Add(10 * time.Second)
	for {
		reply := fixture.call(t, "two", "reconcile", false)
		if reply.Receipt.State == "succeeded" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("interrupted switch could not be reconciled", reply.Receipt)
		}
		time.Sleep(100 * time.Millisecond)
	}
	fixture.assertBody(t, "two")
	fixture.stage(t, "bad", "unhealthy version")
	fixture.call(t, "bad", "switch", false)
	if receipt := fixture.call(t, "bad", "health", false).Receipt; receipt.State != "failed" {
		t.Fatal(receipt)
	}
	if _, err := fixture.run(t, "bad", "rollback", false); err == nil {
		t.Fatal("unapproved rollback accepted")
	}
	if receipt := fixture.call(t, "bad", "rollback", true).Receipt; receipt.State != "rolled_back" {
		t.Fatal(receipt)
	}
	fixture.assertBody(t, "two")
	fixture.stage(t, "changed", "relay-release-check changed")
	if err := os.WriteFile(unitPath, []byte(body+"TimeoutStartSec=25\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.run(t, "changed", "switch", false); err == nil {
		t.Fatal("unit changed after staging without new approval")
	}
	fixture.assertBody(t, "two")
}

func TestProtectedComposeRelease(t *testing.T) {
	if os.Getenv("RELAY_RELEASE_SERVICE_TEST") != "1" || os.Getenv("RELAY_RELEASE_COMPOSE_IMAGE") == "" || os.Geteuid() != 0 {
		t.Skip("requires isolated root Compose validation and preinstalled pinned image")
	}
	fixture := newServiceFixture(t, "compose")
	fixture.resource.ComposeProject = fmt.Sprintf("relay-release-validation-%d", os.Getpid())
	fixture.resource.ComposeFile = "compose.json"
	fixture.saveConfig(t)
	t.Cleanup(func() {
		current, _ := currentRelease(fixture.resource)
		if current != "" {
			candidate := filepath.Join(fixture.resource.ReleaseRoot, current)
			_, _ = serviceCommand(context.Background(), "/usr/bin/docker", append(composeArguments(fixture.resource, candidate, filepath.Join(candidate, ".relay-deployment-compose.json")), "down", "--volumes")...)
		}
	})
	fixture.stage(t, "one", "relay-release-check compose one")
	if receipt := fixture.call(t, "one", "switch", false).Receipt; receipt.State != "switched" {
		t.Fatal(receipt)
	}
	if receipt := fixture.call(t, "one", "health", false).Receipt; receipt.State != "succeeded" {
		t.Fatal(receipt)
	}
	fixture.assertBody(t, "one")
	fixture.stage(t, "two", "relay-release-check compose two")
	fixture.call(t, "two", "switch", false)
	if receipt := fixture.call(t, "two", "health", false).Receipt; receipt.State != "succeeded" {
		t.Fatal(receipt)
	}
	fixture.assertBody(t, "two")
	fixture.stage(t, "revoked", "relay-release-check revoked")
	fixture.call(t, "revoked", "revoke", false)
	if _, err := fixture.run(t, "revoked", "switch", false); err == nil {
		t.Fatal("revoked release executed")
	}
	fixture.assertBody(t, "two")
	// Native Compose parsing must not turn root-only includes into public
	// manifests. No container action is attempted for this candidate.
	privateInclude := filepath.Join(filepath.Dir(fixture.path), "private-compose.yml")
	if err := os.WriteFile(privateInclude, []byte("services:\n  private:\n    image: private-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	malicious, _ := json.Marshal(map[string]any{"include": []string{privateInclude}})
	if err := os.WriteFile(filepath.Join(fixture.resource.SourceRoot, "compose.json"), malicious, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.run(t, "private-include", "stage", false); err == nil {
		t.Fatal("Compose parser read a publisher-private include")
	}
}

type serviceFixture struct {
	config         NodeConfig
	resource       NodeResource
	private        ed25519.PrivateKey
	path, binary   string
	uid, gid, port int
}

func newServiceFixture(t *testing.T, kind string) *serviceFixture {
	t.Helper()
	binary := os.Getenv("RELAY_RELEASE_HELPER_BINARY")
	if binary == "" {
		t.Fatal("requires actual relay-release helper binary")
	}
	dir, err := os.MkdirTemp("/tmp", "relay-release-service-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() && os.Getenv("RELAY_RELEASE_KEEP_TEST") == "1" {
			t.Log("retained isolated fixture:", dir)
			return
		}
		_ = os.RemoveAll(dir)
	})
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"source", "state", "releases"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(dir, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	developer, err := user.Lookup("nobody")
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := strconv.Atoi(developer.Uid)
	gid, _ := strconv.Atoi(developer.Gid)
	if err := os.Chown(filepath.Join(dir, "source"), uid, gid); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	resource := NodeResource{Binding: model.DeploymentResource{ID: "web", ProjectID: "alpha", NodeID: "node", Revision: 1, Enabled: true, Kind: kind}, SourceRoot: filepath.Join(dir, "source"), ReleaseRoot: filepath.Join(dir, "releases"), DeveloperUID: uid, ApplicationUser: "www-data", HealthURL: fmt.Sprintf("http://127.0.0.1:%d/", port), HealthText: "relay-release-check"}
	return &serviceFixture{config: NodeConfig{NodeID: "node", PublicKey: public, StateDir: filepath.Join(dir, "state")}, resource: resource, private: private, path: filepath.Join(dir, "node.json"), binary: binary, uid: uid, gid: gid, port: port}
}

func (f *serviceFixture) saveConfig(t *testing.T) {
	t.Helper()
	f.config.Resources = []NodeResource{f.resource}
	if err := durableWrite(f.path, f.config); err != nil {
		t.Fatal(err)
	}
}

func (f *serviceFixture) stage(t *testing.T, id, body string) {
	t.Helper()
	file := filepath.Join(f.resource.SourceRoot, "index.html")
	if err := os.WriteFile(file, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(file, f.uid, f.gid); err != nil {
		t.Fatal(err)
	}
	if f.resource.Binding.Kind == "compose" {
		application, err := user.Lookup(f.resource.ApplicationUser)
		if err != nil {
			t.Fatal(err)
		}
		config := map[string]any{"services": map[string]any{"web": map[string]any{"image": os.Getenv("RELAY_RELEASE_COMPOSE_IMAGE"), "user": application.Uid + ":" + application.Gid, "cap_drop": []string{"ALL"}, "security_opt": []string{"no-new-privileges:true"}, "read_only": true, "working_dir": "/site", "command": []string{"python3", "-m", "http.server", "8080", "--bind", "0.0.0.0"}, "volumes": []string{"./:/site:ro"}, "ports": []string{fmt.Sprintf("127.0.0.1:%d:8080", f.port)}}}}
		content, _ := json.Marshal(config)
		file := filepath.Join(f.resource.SourceRoot, "compose.json")
		if err := os.WriteFile(file, content, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(file, f.uid, f.gid); err != nil {
			t.Fatal(err)
		}
	}
	if reply := f.call(t, id, "stage", false); reply.Manifest == nil || reply.Manifest.ID != id {
		t.Fatal(reply)
	}
}

func (f *serviceFixture) command(t *testing.T, id, operation string, rollback bool) *exec.Cmd {
	t.Helper()
	now := time.Now().UTC()
	request := model.DeploymentRequest{Operation: operation, ResourceID: "web", ResourceRevision: 1, DeploymentID: id, ApprovalID: "approval-" + id, TicketID: "ticket", PlanVersion: 1, SourceDirectory: f.resource.SourceRoot, SourceRevision: id, PipelineVersion: "pipeline-one", AllowRollback: rollback, IssuedAt: now, ExpiresAt: now.Add(2 * time.Minute)}
	envelope, err := Sign(f.private, request)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(envelope)
	command := exec.Command(f.binary, "--config", f.path)
	command.Stdin = bytes.NewReader(body)
	return command
}

func (f *serviceFixture) run(t *testing.T, id, operation string, rollback bool) (model.DeploymentReply, error) {
	t.Helper()
	body, err := f.command(t, id, operation, rollback).Output()
	var reply model.DeploymentReply
	if decodeErr := json.Unmarshal(body, &reply); decodeErr != nil {
		t.Fatalf("invalid helper response: %s (%v)", body, decodeErr)
	}
	return reply, err
}

func (f *serviceFixture) call(t *testing.T, id, operation string, rollback bool) model.DeploymentReply {
	t.Helper()
	reply, err := f.run(t, id, operation, rollback)
	if err != nil {
		t.Fatalf("%s %s: %s (%v)", id, operation, reply.Error, err)
	}
	return reply
}

func (f *serviceFixture) assertBody(t *testing.T, version string) {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get(f.resource.HealthURL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || !strings.Contains(string(body), version) {
		t.Fatal("wrong running version", string(body), err)
	}
}

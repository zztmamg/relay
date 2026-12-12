//go:build linux || darwin

package deployment

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"relay/internal/model"
)

type fixtureServices struct {
	switches int
	fail     bool
	health   string
	changed  bool
}

func (*fixtureServices) prepare(context.Context, NodeResource, string) (json.RawMessage, json.RawMessage, error) {
	return json.RawMessage(`{}`), json.RawMessage(`{}`), nil
}
func (s *fixtureServices) check(context.Context, NodeResource, string, json.RawMessage) error {
	if s.changed {
		return errors.New("changed service")
	}
	return nil
}
func (s *fixtureServices) switchTo(context.Context, NodeResource, string, json.RawMessage) error {
	s.switches++
	if s.fail {
		return errors.New("reply lost")
	}
	return nil
}
func (s *fixtureServices) observe(context.Context, NodeResource, string, json.RawMessage) (model.DeploymentServiceStatus, error) {
	health := s.health
	if health == "" {
		health = "healthy"
	}
	return model.DeploymentServiceStatus{Active: true, Health: health, State: "fixture", ObservedAt: time.Now().UTC()}, nil
}

// This fixture deliberately bypasses privileged configuration validation. The
// actual Linux identity, systemd and Compose behavior have separate opt-in tests.
func TestDeploymentReceiptsPreventReplayAndKeepEnvironmentOwnership(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("protected path/receipt fixture requires isolated root test process")
	}
	dir := t.TempDir()
	state, releases := filepath.Join(dir, "state"), filepath.Join(dir, "releases")
	for _, path := range []string{state, releases} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	resource := NodeResource{Binding: model.DeploymentResource{ID: "web", ProjectID: "alpha", NodeID: "node", Revision: 1, Kind: "systemd", Enabled: true}, ReleaseRoot: releases}
	services := &fixtureServices{}
	node := &Node{config: NodeConfig{NodeID: "node", StateDir: state, PublicKey: public, Resources: []NodeResource{resource}}, services: services}
	resourceDir := filepath.Join(state, "web")
	if err := os.Mkdir(resourceDir, 0700); err != nil {
		t.Fatal(err)
	}
	prepare := func(id, previous string) {
		t.Helper()
		if err := os.Mkdir(filepath.Join(releases, id), 0555); err != nil {
			t.Fatal(err)
		}
		manifest := model.DeploymentManifest{ID: id, ResourceID: "web", ResourceRevision: 1, ProjectID: "alpha", NodeID: "node", PreviousRelease: previous, MigrationFrom: -1}
		if err := durableWrite(filepath.Join(resourceDir, id+".manifest.json"), manifest); err != nil {
			t.Fatal(err)
		}
		if err := durableWrite(filepath.Join(resourceDir, id+".service.json"), json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	call := func(id, operation string, rollback bool) (model.DeploymentReply, error) {
		t.Helper()
		now := time.Now().UTC()
		request := model.DeploymentRequest{Operation: operation, ResourceID: "web", ResourceRevision: 1, DeploymentID: id, ApprovalID: "approval-" + id, AllowRollback: rollback, IssuedAt: now, ExpiresAt: now.Add(time.Minute)}
		envelope, _ := Sign(private, request)
		return node.Execute(context.Background(), envelope)
	}
	prepare("one", "")
	services.changed = true
	if _, err := call("one", "switch", false); err == nil || services.switches != 0 {
		t.Fatal("changed definition ran", err)
	}
	services.changed = false
	first, err := call("one", "switch", false)
	if err != nil || first.Receipt.State != "switched" {
		t.Fatal(first, err)
	}
	if _, err := call("one", "switch", false); err != nil || services.switches != 1 {
		t.Fatal("switch replayed", err, services.switches)
	}
	prepare("two", "one")
	if _, err := call("two", "switch", false); err == nil {
		t.Fatal("environment released before health result")
	}
	if reply, err := call("one", "health", false); err != nil || reply.Receipt.State != "succeeded" {
		t.Fatal(reply, err)
	}
	services.fail = true
	if reply, err := call("two", "switch", false); err != nil || reply.Receipt.State != "unknown" {
		t.Fatal(reply, err)
	}
	services.fail = false
	if _, err := call("two", "switch", false); err != nil || services.switches != 2 {
		t.Fatal("unknown command replayed", err)
	}
	if reply, err := call("two", "reconcile", false); err != nil || reply.Receipt.State != "succeeded" || services.switches != 2 {
		t.Fatal("read-only reconciliation", reply, err)
	}
	prepare("three", "two")
	services.health = "unhealthy"
	if _, err := call("three", "switch", false); err != nil {
		t.Fatal(err)
	}
	if reply, err := call("three", "health", false); err != nil || reply.Receipt.State != "failed" {
		t.Fatal(reply, err)
	}
	if _, err := call("three", "rollback", false); err == nil {
		t.Fatal("unapproved rollback accepted")
	}
	services.health = "healthy"
	if reply, err := call("three", "rollback", true); err != nil || reply.Receipt.State != "rolled_back" || reply.Receipt.CurrentRelease != "two" {
		t.Fatal(reply, err)
	}
	prepare("four", "two")
	if _, err := call("four", "revoke", false); err != nil {
		t.Fatal(err)
	}
	if _, err := call("four", "switch", false); err == nil {
		t.Fatal("revoked approval executed")
	}
	if services.switches != 4 {
		t.Fatal("unexpected service side effect count", services.switches)
	}
}

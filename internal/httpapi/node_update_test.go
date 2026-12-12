package httpapi

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"relay/internal/localconfig"
)

// Moving a program to a node takes longer than the gateway in front of Relay
// waits for a reply (it answered 524 after about 100 seconds). The update
// therefore runs in the background: the request returns at once, progress can
// be read, and a second click while it runs does not start a second one.
func TestNodeUpdateRunsInTheBackgroundAndReportsProgress(t *testing.T) {
	dir := t.TempDir()
	artifacts := filepath.Join(dir, "artifacts")
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		t.Fatal(err)
	}
	// A node that cannot be reached: ssh exits at once, so the job ends as failed.
	shim := filepath.Join(dir, "bin")
	if err := os.MkdirAll(shim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shim, "ssh"), []byte("#!/bin/sh\nsleep 1\nexit 255\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	var updates nodeUpdates
	node := localconfig.Node{ID: "n1", Name: "n1", SSHHost: "x", Binary: "/opt/relay/node/bin/relay-node"}

	began := time.Now()
	job, started := updates.start(node, artifacts, "https://relay.invalid")
	if !started || job.State != "running" || time.Since(began) > 500*time.Millisecond {
		t.Fatal("start must return at once with a running job", job, started)
	}
	if again, started := updates.start(node, artifacts, "https://relay.invalid"); started || again.State != "running" {
		t.Fatal("a second update started while one was running", again, started)
	}
	if _, found := updates.get("other"); found {
		t.Fatal("progress of an update nobody started")
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		current, _ := updates.get("n1")
		if current.State == "failed" {
			if current.Error == "" || current.Ended.IsZero() {
				t.Fatal("a failed update has no reason", current)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the update never finished", current)
		}
		time.Sleep(200 * time.Millisecond)
	}
	// After it has finished, clicking again starts a new attempt.
	if _, started := updates.start(node, artifacts, "https://relay.invalid"); !started {
		t.Fatal("could not retry after a failed update")
	}
}

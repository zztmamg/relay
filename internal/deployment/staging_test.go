//go:build linux || darwin

package deployment

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"relay/internal/model"
)

func TestCandidateRejectsLinksAndTraversal(t *testing.T) {
	for _, header := range []*tar.Header{{Name: "../outside", Typeflag: tar.TypeReg}, {Name: "outside", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, {Name: "alias", Typeflag: tar.TypeLink, Linkname: "data"}} {
		var data bytes.Buffer
		writer := tar.NewWriter(&data)
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		writer.Close()
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := extractCandidate(&data, root); err == nil {
			t.Fatal("unsafe candidate accepted", header.Name)
		}
		root.Close()
	}
}

// Opt in only on an isolated Linux node. No service or database is changed;
// temporary files verify real OS identities, immutable staging and retries.
func TestProtectedCandidateStaging(t *testing.T) {
	if os.Getenv("RELAY_RELEASE_STAGE_TEST") != "1" || os.Geteuid() != 0 {
		t.Skip("requires explicit isolated privileged staging validation")
	}
	developer, err := user.Lookup("nobody")
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := strconv.Atoi(developer.Uid)
	gid, _ := strconv.Atoi(developer.Gid)
	dir, err := os.MkdirTemp("/tmp", "relay-stage-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	source, state, releases := filepath.Join(dir, "source"), filepath.Join(dir, "state"), filepath.Join(dir, "releases")
	for _, path := range []string{source, state, releases} {
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	os.Chmod(state, 0700)
	os.Chown(source, uid, gid)
	file := filepath.Join(source, "app.txt")
	os.WriteFile(file, []byte("candidate one"), 0600)
	os.Chown(file, uid, gid)
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	config := NodeConfig{NodeID: "test-node", StateDir: state, PublicKey: public, Resources: []NodeResource{{Binding: model.DeploymentResource{ID: "web", ProjectID: "alpha", NodeID: "test-node", Kind: "systemd", Revision: 1, Enabled: true}, SourceRoot: source, ReleaseRoot: releases, DeveloperUID: uid, ApplicationUser: "www-data", SystemdUnit: "relay-stage-validation.service"}}}
	node, err := NewNode(config)
	if err != nil {
		t.Fatal(err)
	}
	node.services = &fixtureServices{}
	now := time.Now().UTC()
	request := model.DeploymentRequest{Operation: "stage", ResourceID: "web", ResourceRevision: 1, DeploymentID: "candidate-one", TicketID: "ticket-one", PlanVersion: 1, SourceDirectory: source, SourceRevision: "snapshot-one", PipelineVersion: "pipeline-one", IssuedAt: now, ExpiresAt: now.Add(time.Minute)}
	envelope, _ := Sign(private, request)
	manifest, err := node.Stage(context.Background(), envelope)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Files) != 1 || manifest.Files[0].Path != "app.txt" {
		t.Fatal(manifest)
	}
	target := filepath.Join(releases, request.DeploymentID, "app.txt")
	probe := exec.Command("/usr/bin/touch", target)
	probe.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
	if err := probe.Run(); err == nil {
		t.Fatal("development identity modified the staged candidate")
	}
	os.WriteFile(file, []byte("candidate changed"), 0600)
	if _, err := node.Stage(context.Background(), envelope); err != nil {
		t.Fatal("same staging request did not reuse its immutable candidate", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "candidate one" {
		t.Fatal("retry silently replaced candidate", err)
	}
	changed := request
	changed.SourceRevision = "different"
	signed, _ := Sign(private, changed)
	if _, err := node.Stage(context.Background(), signed); err == nil {
		t.Fatal("same ID accepted a different version")
	}
	// Replace the development root with a link to a root-only directory. The
	// tar subprocess retains development credentials and cannot copy secrets.
	secretDir := filepath.Join(dir, "private")
	os.Mkdir(secretDir, 0700)
	os.WriteFile(filepath.Join(secretDir, "secret.txt"), []byte("must-not-be-staged"), 0600)
	os.Rename(source, source+".original")
	os.Symlink(secretDir, source)
	changed = request
	changed.DeploymentID = "candidate-secret"
	signed, _ = Sign(private, changed)
	if _, err := node.Stage(context.Background(), signed); err == nil {
		t.Fatal("privileged source read through a replaced directory")
	}
	if _, err := os.Stat(filepath.Join(releases, changed.DeploymentID, "secret.txt")); !os.IsNotExist(err) {
		t.Fatal("private material copied", err)
	}
}

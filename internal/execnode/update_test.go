package execnode

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/localconfig"
)

const (
	oldReply = `{"kind":"info","info":{"knowledge_protocol":1,"os":"linux","arch":"amd64","status":"online"}}` + "\n"
	newReply = `{"kind":"info","info":{"wiki_protocol":1,"os":"linux","arch":"amd64","status":"online"}}` + "\n"
	// A "program" that answers like a current node component.
	newScript = "#!/bin/sh\nread request\ncat <<'X'\n" + newReply + "X\n"
)

// fakeNode is a node directory on this machine reached through a fake ssh
// that runs the remote command in a local shell. Asked to answer ("rpc"), it
// runs the installed program: a file of plain JSON stands for an old
// component, a script for a new one. site serves the release files the node
// downloads, as the Relay site does.
func fakeNode(t *testing.T) (client Client, node, artifacts string, site *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	node, artifacts = filepath.Join(dir, "node"), filepath.Join(dir, "artifacts")
	for _, d := range []string{node, artifacts, filepath.Join(dir, "bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ssh := "#!/bin/sh\nfor last; do :; done\ncase \"$last\" in\n*' rpc') read request; p=" + node + "/relay-node-bin; if head -c 2 \"$p\" | grep -q '#!'; then printf '%s\\n' \"$request\" | sh \"$p\"; else cat \"$p\"; fi ;;\n*) exec sh -c \"$last\" ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "bin", "ssh"), []byte(ssh), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	site = httptest.NewServer(http.StripPrefix("/api/node-artifacts/", http.FileServer(http.Dir(artifacts))))
	t.Cleanup(site.Close)
	return Client{Node: localconfig.Node{ID: "n", SSHHost: "fixture", Name: "fixture", Binary: node + "/relay-node"}}, node, artifacts, site
}

// release publishes a program and its compressed copy, as the deploy script does.
func release(t *testing.T, artifacts, program string) {
	t.Helper()
	path := filepath.Join(artifacts, "relay-node-linux-amd64")
	if err := os.WriteFile(path, []byte(program), 0o755); err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	w := gzip.NewWriter(&compressed)
	_, _ = w.Write([]byte(program))
	_ = w.Close()
	if err := os.WriteFile(path+".gz", compressed.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func installed(t *testing.T, node, program string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(node, "relay-node-bin"), []byte(program), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateComponentReplacesAnOutdatedProgram(t *testing.T) {
	client, node, artifacts, site := fakeNode(t)
	installed(t, node, oldReply)
	if info := client.Inspect(context.Background()); info.Status != "online" || !info.ComponentOutdated {
		t.Fatal("an old component is not reported as outdated", info)
	}
	// Nothing to install for this platform: the node is left alone.
	if _, err := client.UpdateComponent(context.Background(), artifacts, site.URL); err == nil || !strings.Contains(err.Error(), "linux/amd64") {
		t.Fatal(err)
	}
	release(t, artifacts, newScript)
	var steps []string
	info, err := client.UpdateComponent(context.Background(), artifacts, site.URL, func(s string) { steps = append(steps, s) })
	if err != nil || info.ComponentOutdated || info.Status != "online" {
		t.Fatal(err, info)
	}
	if kept, _ := os.ReadFile(filepath.Join(node, "relay-node-bin.previous")); string(kept) != oldReply {
		t.Fatal("the previous program was not kept")
	}
	if _, err := os.Stat(filepath.Join(node, "relay-node-bin.new")); err == nil {
		t.Fatal("the staged file was left behind")
	}
	if len(steps) < 3 {
		t.Fatal("progress was not reported", steps)
	}
}

// A program that fails its check on the node never replaces the working one,
// so the node stays reachable (the first version replaced the program first
// and lost a real node that way).
func TestUpdateComponentKeepsTheWorkingProgramWhenTheNewOneFails(t *testing.T) {
	for name, program := range map[string]string{
		"does not answer":          "#!/bin/sh\nexit 1\n",
		"answers without the Wiki": "#!/bin/sh\ncat <<'X'\n" + oldReply + "X\n",
	} {
		t.Run(name, func(t *testing.T) {
			client, node, artifacts, site := fakeNode(t)
			installed(t, node, oldReply)
			release(t, artifacts, program)
			info, err := client.UpdateComponent(context.Background(), artifacts, site.URL)
			if err == nil || !strings.Contains(err.Error(), "原来的程序没有改动") {
				t.Fatal(err)
			}
			if now, _ := os.ReadFile(filepath.Join(node, "relay-node-bin")); string(now) != oldReply || info.Status != "online" {
				t.Fatal("the node was left without its working program", string(now), info)
			}
			if _, err := os.Stat(filepath.Join(node, "relay-node-bin.new")); err == nil {
				t.Fatal("the staged file was left behind")
			}
		})
	}
}

// A download that differs from the file this control host serves (cut short,
// or replaced on the way) is caught by the checksum.
func TestUpdateComponentCatchesADifferentDownload(t *testing.T) {
	client, node, artifacts, site := fakeNode(t)
	installed(t, node, oldReply)
	release(t, artifacts, newScript)
	// The compressed copy no longer matches the program the checksum is taken from.
	var compressed bytes.Buffer
	w := gzip.NewWriter(&compressed)
	_, _ = w.Write([]byte(newScript[:20]))
	_ = w.Close()
	if err := os.WriteFile(filepath.Join(artifacts, "relay-node-linux-amd64.gz"), compressed.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := client.UpdateComponent(context.Background(), artifacts, site.URL); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(filepath.Join(node, "relay-node-bin")); string(now) != oldReply {
		t.Fatal("a mismatched download replaced the working program")
	}
}

// When the node cannot reach the site, nothing changes and the reason says so.
func TestUpdateComponentReportsADownloadFailure(t *testing.T) {
	client, node, artifacts, site := fakeNode(t)
	installed(t, node, oldReply)
	release(t, artifacts, newScript)
	site.Close()
	if _, err := client.UpdateComponent(context.Background(), artifacts, site.URL); err == nil || !strings.Contains(err.Error(), "下载新程序失败") {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(filepath.Join(node, "relay-node-bin")); string(now) != oldReply {
		t.Fatal("a failed download changed the node")
	}
}

func TestUpdateComponentLeavesAnUnreachableNodeAlone(t *testing.T) {
	client, _, artifacts, site := fakeNode(t)
	if _, err := client.UpdateComponent(context.Background(), artifacts, site.URL); err == nil {
		t.Fatal("updated a node that does not answer")
	}
}

// The page replaces "needs update" with the fresh answer only if the answer
// says so; an omitted field left the old state on screen.
func TestInfoAlwaysSaysWhetherTheComponentIsOutdated(t *testing.T) {
	raw, err := json.Marshal(Info{Status: "online"})
	if err != nil || !strings.Contains(string(raw), `"component_outdated":false`) {
		t.Fatal(string(raw), err)
	}
}

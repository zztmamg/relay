package execnode

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/localconfig"
)

var (
	// Both generations speak Wiki v1. Only the newer one reports its own release.
	oldReply = `{"kind":"info","info":{"wiki_protocol":1,"os":"linux","arch":"amd64","status":"online"}}` + "\n"
	newReply = versionReply(ComponentVersion)
	// A "program" that answers like a current node component.
	newScript = "#!/bin/sh\nread request\ncat <<'X'\n" + newReply + "X\n"
)

func versionReply(version int) string {
	return fmt.Sprintf(`{"kind":"info","info":{"wiki_protocol":1,"component_version":%d,"os":"linux","arch":"amd64","status":"online"}}`, version) + "\n"
}

func TestInspectUsesComponentVersionIndependentlyOfWiki(t *testing.T) {
	client, node, _, _ := fakeNode(t)
	for _, tc := range []struct {
		name, reply string
		version     int
		outdated    bool
	}{
		{"old Linux", oldReply, 0, true},
		{"old Mac", strings.Replace(oldReply, "linux", "darwin", 1), 0, true},
		{"missing Wiki", strings.Replace(newReply, `"wiki_protocol":1,`, "", 1), ComponentVersion, false},
		{"other Wiki", strings.Replace(newReply, `"wiki_protocol":1`, `"wiki_protocol":99`, 1), ComponentVersion, false},
		{"older", versionReply(ComponentVersion - 1), ComponentVersion - 1, true},
		{"current", newReply, ComponentVersion, false},
		{"newer", versionReply(ComponentVersion + 1), ComponentVersion + 1, false},
		{"ignores node decision", strings.Replace(oldReply, `"info":{`, `"info":{"component_outdated":false,"available_component_version":99,`, 1), 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installed(t, node, tc.reply)
			info := client.Inspect(context.Background())
			if info.Status != "online" || info.ComponentVersion != tc.version || info.AvailableComponentVersion != ComponentVersion || info.ComponentOutdated != tc.outdated {
				t.Fatalf("unexpected version decision: %+v", info)
			}
		})
	}
}

func TestUpdateComponentDoesNotReinstallOrDowngrade(t *testing.T) {
	client, node, artifacts, site := fakeNode(t)
	for _, version := range []int{ComponentVersion, ComponentVersion + 1} {
		installed(t, node, versionReply(version))
		info, err := client.UpdateComponent(context.Background(), artifacts, site.URL)
		if info.ComponentOutdated || info.ComponentVersion != version || (version == ComponentVersion && err != nil) ||
			(version > ComponentVersion && (err == nil || !strings.Contains(err.Error(), "保留当前版本"))) {
			t.Fatal(info, err)
		}
	}
}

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
	ssh := `#!/bin/sh
for last; do :; done
case "$last" in
  *' rpc')
    read request
    p=` + quote(filepath.Join(node, "relay-node-bin")) + `
    if [ "$(head -c 1 "$p")" = '{' ]; then cat "$p"
    else printf '%s\n' "$request" | "$p" rpc
    fi ;;
  *) exec sh -c "$last" ;;
esac
`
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
		"does not answer":       "#!/bin/sh\nexit 1\n",
		"legacy with same Wiki": "#!/bin/sh\ncat <<'X'\n" + oldReply + "X\n",
		"version prefix":        "#!/bin/sh\ncat <<'X'\n" + versionReply(ComponentVersion*10) + "X\n",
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

func TestUpdateComponentRestoresPreviousOnUnexpectedInstalledVersion(t *testing.T) {
	client, node, artifacts, site := fakeNode(t)
	installed(t, node, oldReply)
	// The candidate identifies itself correctly at staging, but the installed
	// entrypoint returns a different version. Even a higher version fails.
	release(t, artifacts, `#!/bin/sh
read request
case "$0" in
  *.new) printf '%s\n' `+quote(newReply)+` ;;
  *) printf '%s\n' `+quote(versionReply(ComponentVersion+1))+` ;;
esac
`)
	info, err := client.UpdateComponent(context.Background(), artifacts, site.URL)
	if err == nil || !strings.Contains(err.Error(), "已恢复") || !info.ComponentOutdated {
		t.Fatal("unexpected version did not trigger recovery", info, err)
	}
	if current, err := os.ReadFile(filepath.Join(node, "relay-node-bin")); err != nil || string(current) != oldReply {
		t.Fatal("previous component was not restored", err)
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
	if info, err := client.UpdateComponent(context.Background(), artifacts, site.URL); err == nil || info.ComponentOutdated {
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

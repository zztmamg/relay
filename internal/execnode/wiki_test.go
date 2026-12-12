package execnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"relay/internal/localconfig"
	"relay/internal/wikifs"
)

// A node joined before the Wiki existed still runs the old component. Its
// answer must reach the person as "this node needs updating", and an
// unreachable node must stay distinguishable from that.
func TestWikiOnNodesOfDifferentAges(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	client := Client{Node: localconfig.Node{SSHHost: "fixture", Name: "fixture", Binary: "/relay-node"}}
	for _, tc := range []struct {
		name, script string
		want         error
	}{
		{"component from before the Wiki", "read request\nprintf '%s\\n' '{\"error\":\"unsupported node request\"}'\n", ErrWikiUnsupported},
		{"reply without a Wiki result", "read request\nprintf '%s\\n' '{\"kind\":\"wiki\"}'\n", ErrWikiUnsupported},
		{"another Wiki protocol", "read request\nprintf '%s\\n' '{\"kind\":\"wiki\",\"wiki_result\":{\"protocol\":99}}'\n", ErrWikiUnsupported},
		{"unreachable", "exit 255\n", ErrNodeUnavailable},
		{"current component", "read request\nprintf '%s\\n' '{\"kind\":\"wiki\",\"wiki_result\":{\"protocol\":1,\"path\":\"index.md\",\"body\":\"hello\"}}'\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+tc.script), 0700); err != nil {
				t.Fatal(err)
			}
			result, err := client.Wiki(context.Background(), wikifs.Call{Operation: "read", Root: "/wiki", Path: "index.md"})
			if !errors.Is(err, tc.want) || (tc.want == nil && (err != nil || result.Body != "hello")) {
				t.Fatalf("got %v %+v, want %v", err, result, tc.want)
			}
		})
	}
}

// Emulate a node that implements the first Wiki RPC, including its old Git
// behavior. Only read-only calls may use that entry point.
func TestWikiOldNodeRefusesOperationsThatMightCommit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	script := `#!/bin/sh
read request
case "$request" in
  *'"kind":"wiki"'*) echo '{"kind":"wiki","wiki_result":{"protocol":1}}';;
  *'"kind":"wiki-markdown"'*) echo '{"error":"unsupported node request"}';;
  *) exit 1;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	client := Client{Node: localconfig.Node{SSHHost: "fixture", Name: "fixture", Binary: "/relay-node"}}
	for _, operation := range []string{"tree", "history", "init", "revert", "note", "preview"} {
		if _, err := client.Wiki(t.Context(), wikifs.Call{Operation: operation, Root: "/wiki"}); !errors.Is(err, ErrWikiUnsupported) {
			t.Fatalf("%s sent to an old node: %v", operation, err)
		}
	}
	for _, operation := range []string{"read", "search", "show"} {
		if _, err := client.Wiki(t.Context(), wikifs.Call{Operation: operation, Root: "/wiki"}); err != nil {
			t.Fatalf("%s: %v", operation, err)
		}
	}
}

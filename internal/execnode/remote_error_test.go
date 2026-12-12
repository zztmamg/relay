package execnode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/localconfig"
)

func TestNodeRPCPreservesDefiniteMissingAndConnectionFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	client := Client{Node: localconfig.Node{SSHHost: "fixture", Name: "fixture", Binary: "/relay-node"}}
	for _, tc := range []struct {
		name, script string
		want         error
	}{
		{"missing", "read request\nprintf '%s\\n' '{\"error\":\"source absent\",\"error_code\":\"filesystem_not_found\"}'\n", fs.ErrNotExist},
		{"offline", "exit 255\n", ErrNodeUnavailable},
		{"old-node", "read request\nprintf '%s\\n' '{\"error\":\"unknown remote failure\"}'\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+tc.script), 0700); err != nil {
				t.Fatal(err)
			}
			packet := Packet{Kind: "knowledge"}
			if tc.name == "offline" {
				// Larger than the pipe buffer, so the write sees the disconnect.
				packet.Text = strings.Repeat("x", 2<<20)
			}
			_, err := client.exchange(context.Background(), packet)
			if err == nil {
				t.Fatal("RPC error lost")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.want == nil && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNodeUnavailable)) {
				t.Fatal("untyped old reply invented a definite status", err)
			}
		})
	}
}

// relay-node is invoked over SSH using the configured account (root by default). It
// opens no listening port and owns no task queue or control-plane database.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"relay/internal/engine"
	"relay/internal/execnode"
	"relay/internal/wikifs"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "rpc" {
		fmt.Fprintln(os.Stderr, "usage: relay-node rpc")
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	var outputMu sync.Mutex
	write := func(p execnode.Packet) {
		outputMu.Lock()
		defer outputMu.Unlock()
		if enc.Encode(p) != nil {
			cancel()
		}
	}
	var first execnode.Packet
	if err := dec.Decode(&first); err != nil {
		return
	}
	controls := make(chan execnode.Packet, 16)
	go func() {
		defer close(controls)
		for {
			var p execnode.Packet
			if dec.Decode(&p) != nil {
				cancel()
				return
			}
			select {
			case controls <- p:
			case <-ctx.Done():
				return
			}
		}
	}()
	switch first.Kind {
	case "info":
		host, _ := os.Hostname()
		u, _ := user.Current()
		name := "unknown"
		if u != nil {
			name = u.Username
		}
		_, gitErr := exec.LookPath("git")
		_, sandboxErr := exec.LookPath("bwrap")
		i := execnode.Info{ComponentVersion: execnode.ComponentVersion, WikiProtocol: wikifs.Protocol, WriteScopes: true,
			Hostname: host, OS: runtime.GOOS, Arch: runtime.GOARCH, Status: "online", User: name, CPUs: runtime.NumCPU(),
			Git: gitErr == nil, Sandbox: sandboxErr == nil, ObservedAt: time.Now().UTC()}
		write(execnode.Packet{Kind: "info", Info: &i})
	case "wiki", execnode.WikiMarkdownRPC:
		if first.Wiki == nil {
			write(execnode.Packet{Error: "missing wiki operation"})
			return
		}
		v, err := wikifs.Execute(ctx, *first.Wiki)
		if err != nil {
			code := ""
			if errors.Is(err, wikifs.ErrNotFound) {
				code = "filesystem_not_found"
			}
			write(execnode.Packet{Error: err.Error(), ErrorCode: code})
			return
		}
		write(execnode.Packet{Kind: "wiki", WikiResult: &v})
	case "workspace":
		if first.Workspace == nil {
			write(execnode.Packet{Error: "missing workspace operation"})
			return
		}
		home, _ := os.UserHomeDir()
		verifyCtx := engine.WithVerificationProtection(ctx, filepath.Join(home, ".local", "share", "relay"))
		v, err := engine.WorkspaceRPC(verifyCtx, *first.Workspace)
		if err != nil {
			write(execnode.Packet{Error: err.Error()})
			return
		}
		write(execnode.Packet{Kind: "workspace", Value: &v})
	default:
		write(execnode.Packet{Error: "unsupported node request"})
	}
}

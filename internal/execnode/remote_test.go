package execnode

import (
	"context"
	"os"
	"path/filepath"
	"relay/internal/localconfig"
	"relay/internal/native"
	"testing"
)

type forbiddenLocal struct{ t *testing.T }

func (f forbiddenLocal) Run(context.Context, native.Request, func(native.Event)) (native.Result, error) {
	f.t.Fatal("remote work fell back to local machine")
	return native.Result{}, nil
}
func (f forbiddenLocal) Steer(context.Context, string, string) error { return nil }
func (f forbiddenLocal) Interrupt(context.Context, string) error     { return nil }
func (f forbiddenLocal) Active(string) bool                          { return false }
func (f forbiddenLocal) Close() error                                { return nil }
func (f forbiddenLocal) Health() native.Health                       { return native.Health{} }

func TestLostRemoteTransportIsUnknownAndNeverRunsLocally(t *testing.T) {
	dir := t.TempDir()
	configDir := filepath.Join(dir, "config")
	_ = localconfig.WritePrivate(filepath.Join(configDir, "connections.json"), localconfig.Data{Providers: map[string]map[string]any{"fixture": {"api": "openai-completions", "baseUrl": "https://example.com/v1", "apiKey": "private-fixture", "models": []any{map[string]any{"id": "model"}}}}, Nodes: []localconfig.Node{{ID: "remote", Name: "test", SSHHost: "test-host", Binary: "/node"}}})
	c, err := localconfig.Open(configDir)
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nread request\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	r := New(c, forbiddenLocal{t})
	result, err := r.Run(context.Background(), native.Request{NodeID: "remote", Model: "fixture/model"}, nil)
	if err != nil || result.Status != "unknown" {
		t.Fatalf("lost transport: %+v %v", result, err)
	}
	result, err = r.Run(context.Background(), native.Request{NodeID: "not-registered", Model: "fixture/model"}, nil)
	if err == nil || result.Status != "failed" {
		t.Fatal("unregistered host dispatched")
	}
}

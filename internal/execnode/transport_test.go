package execnode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/localconfig"
	"relay/internal/native"
)

func TestRequestRoundTripOmitsNullSchemaAndCallbacks(t *testing.T) {
	p := Packet{Kind: "run", Request: &native.Request{Runtime: "pi", OutputSchema: json.RawMessage(`null`), ToolDefinitions: []native.ToolDefinition{{Name: "relay_tasks", InputSchema: json.RawMessage(`{"type":"object"}`)}}, OnTool: func(context.Context, native.ToolCall) (json.RawMessage, error) { return nil, nil }}}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "OutputSchema") || strings.Contains(string(b), "OnTool") {
		t.Fatalf("invalid wire representation: %s", b)
	}
	var wire Packet
	if err = json.Unmarshal(b, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Request.Runtime != "pi" || wire.Request.OutputSchema != nil || len(wire.Request.ToolDefinitions) != 1 {
		t.Fatalf("roundtrip lost request: %+v", wire)
	}
}

func TestRemotePlatformToolRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "config")
	err := localconfig.WritePrivate(filepath.Join(cfgDir, "connections.json"), localconfig.Data{Providers: map[string]map[string]any{"fixture": {"api": "openai-completions", "baseUrl": "https://example.com/v1", "apiKey": "private-fixture", "models": []any{map[string]any{"id": "model"}}}}, Nodes: []localconfig.Node{{ID: "remote", Name: "test", SSHHost: "test-host", Binary: "/node"}}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := localconfig.Open(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
read request
printf '%s\n' '{"kind":"tool_call","tool_call":{"id":"call-1","name":"relay_tasks","arguments":{}}}'
read reply
case "$reply" in
 *'"tool_call_id":"call-1"'*'"tool_result":{"tasks":["approved"]}'*) printf '%s\n' '{"kind":"result","result":{"Status":"completed","ThreadID":"native-id","Text":"tool result received"}}' ;;
 *) printf '%s\n' '{"kind":"result","result":{"Status":"failed","Error":"tool response missing"}}' ;;
esac
`
	if err = os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	runner := New(cfg, forbiddenLocal{t})
	calls := 0
	result, err := runner.Run(context.Background(), native.Request{NodeID: "remote", Model: "fixture/model", Runtime: "pi", Role: "manager", ToolDefinitions: []native.ToolDefinition{{Name: "relay_tasks", InputSchema: json.RawMessage(`{"type":"object"}`)}}, OnTool: func(_ context.Context, call native.ToolCall) (json.RawMessage, error) {
		calls++
		if call.ID != "call-1" {
			t.Errorf("lost tool ID: %+v", call)
		}
		return json.RawMessage(`{"tasks":["approved"]}`), nil
	}}, nil)
	if err != nil || result.Status != "completed" || result.ThreadID != "remote:native-id" || calls != 1 {
		t.Fatalf("remote tool roundtrip: %+v err=%v calls=%d", result, err, calls)
	}
}

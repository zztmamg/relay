package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"relay/internal/model"
)

func TestStreamingDoesNotEvictTaskEvidence(t *testing.T) {
	events := []model.Event{{ID: "approval", Type: "approval_resolved"}, {ID: "test", Type: "native_tool_completed", Text: "tests passed"}}
	for i := 0; i < 1000; i++ {
		events = trimActivityEvents(append(events, model.Event{ID: fmt.Sprint(i), Type: "native_text_delta", Text: "a"}), 20)
	}
	if len(events) > 24 || events[0].ID != "approval" || events[1].ID != "test" || events[len(events)-1].ID != "999" {
		t.Fatalf("stream evicted evidence or reordered activity: %+v", events)
	}
	for i := 0; i < 30; i++ {
		events = trimActivityEvents(append(events, model.Event{ID: fmt.Sprint(i), Type: "task_event"}), 20)
	}
	if len(events) > 24 || events[len(events)-1].ID != "29" {
		t.Fatalf("durable activity not bounded: %+v", events)
	}
}

func TestActivityIdentityKeepsToolStatusWithoutRawPayload(t *testing.T) {
	for _, raw := range []string{
		`{"item":{"type":"tool"},"native":{"type":"tool_execution_end","toolCallId":"call-1","toolName":"read","isError":true,"result":{"secret":"hidden"}}}`,
		`{"item":{"id":"call-1","toolName":"read","status":"failed"},"native":{"secret":"hidden"}}`,
		`{"params":{"toolCallId":"call-1","toolName":"read","status":"failed","args":{"path":"main.go","secret":"hidden"}}}`,
	} {
		detail := map[string]any{}
		projectActivityIdentity(json.RawMessage(raw), detail)
		if detail["call_id"] != "call-1" || detail["tool_name"] != "read" || detail["status"] != "failed" {
			t.Fatalf("missing tool identity: %#v", detail)
		}
		if _, ok := detail["raw"]; ok {
			t.Fatal("raw payload exposed")
		}
		if _, ok := detail["native"]; ok {
			t.Fatal("native payload exposed")
		}
		encoded, _ := json.Marshal(detail)
		if strings.Contains(string(encoded), "hidden") {
			t.Fatal("tool arguments leaked")
		}
	}
}

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"relay/internal/model"
	"relay/internal/native"
	"relay/internal/store"
)

type fakeRunner struct {
	mu              sync.Mutex
	seq             int
	active          map[string]bool
	workerStarted   chan struct{}
	workerRelease   chan struct{}
	workerStartOnce sync.Once
	decisionPrompt  chan string
	decisionCwds    []string
}

func (f *fakeRunner) Run(ctx context.Context, req native.Request, emit func(native.Event)) (native.Result, error) {
	if result, handled, err := acceptFixtureIntake(ctx, req); handled {
		return result, err
	}
	f.mu.Lock()
	f.seq++
	f.active[req.ID] = true
	f.mu.Unlock()
	defer func() { f.mu.Lock(); delete(f.active, req.ID); f.mu.Unlock() }()
	if req.Role == "worker" && f.workerStarted != nil {
		f.workerStartOnce.Do(func() { close(f.workerStarted) })
		select {
		case <-f.workerRelease:
		case <-ctx.Done():
			return native.Result{Status: "interrupted", Error: ctx.Err().Error()}, nil
		}
	}
	select {
	case <-ctx.Done():
		return native.Result{Status: "interrupted", Error: ctx.Err().Error()}, nil
	default:
	}
	if req.Role == "worker" {
		if err := os.WriteFile(filepath.Join(req.Cwd, "relay_change.txt"), []byte("candidate\n"), 0o644); err != nil {
			return native.Result{Status: "failed", Error: err.Error()}, nil
		}
		emit(native.Event{Type: "tool_completed", ThreadID: req.ID + "-thread", TurnID: "turn-worker", Text: "go test ./...", Raw: json.RawMessage(`{"item":{"type":"commandExecution","command":"go test ./...","exitCode":0,"status":"completed"}}`)})
		return native.Result{ThreadID: req.ID + "-thread", TurnID: "turn-worker", Status: "completed", Text: "worker complete"}, nil
	}
	if req.Role == "reviewer" {
		return native.Result{ThreadID: req.ID + "-thread", TurnID: "turn-review", Status: "completed", Text: fakeReview(req.Prompt)}, nil
	}
	if req.OutputSchema != nil {
		var schema map[string]any
		_ = json.Unmarshal(req.OutputSchema, &schema)
		b, _ := json.Marshal(schema["properties"])
		if strings.Contains(string(b), "action") {
			f.mu.Lock()
			f.decisionCwds = append(f.decisionCwds, req.Cwd)
			f.mu.Unlock()
			if f.decisionPrompt != nil && strings.Contains(req.Prompt, "Held user messages") {
				select {
				case f.decisionPrompt <- req.Prompt:
				default:
				}
			}
			action := "request_review"
			if strings.Contains(req.Prompt, "review_complete") {
				action = "advance_delivery"
			}
			return native.Result{ThreadID: req.ID + "-thread", TurnID: "turn-manager", Status: "completed", Text: `{"action":"` + action + `","summary":"bounded next stage","findings":[]}`}, nil
		}
	}
	return native.Result{ThreadID: req.ID + "-thread", TurnID: "turn-manager", Status: "completed", Text: `{"summary":"Implement the change","acceptance":["go test exits zero"],"steps":[{"title":"Implement","instruction":"make the requested change and run tests"}]}`}, nil
}
func fakeReview(prompt string) string {
	// The engine verifies the commit identity returned by the reviewer; the
	// fake extracts it from the same structured prompt production reviewers see.
	idx := strings.Index(prompt, "Candidate commit: ")
	if idx < 0 {
		return `{"verdict":"blocked","summary":"candidate missing","findings":[],"candidate_commit":""}`
	}
	rest := prompt[idx+len("Candidate commit: "):]
	candidate := strings.Fields(rest)[0]
	b, _ := json.Marshal(model.Review{Verdict: "pass", Summary: "candidate satisfies the plan", Findings: []string{}, CandidateCommit: candidate})
	return string(b)
}
func (f *fakeRunner) Steer(context.Context, string, string) error { return nil }
func (f *fakeRunner) Interrupt(_ context.Context, id string) error {
	f.mu.Lock()
	delete(f.active, id)
	f.mu.Unlock()
	return nil
}
func (f *fakeRunner) Active(id string) bool { f.mu.Lock(); defer f.mu.Unlock(); return f.active[id] }
func (f *fakeRunner) Close() error          { return nil }
func (f *fakeRunner) Health() native.Health { return native.Health{Available: true, Version: "fake"} }

func TestTaskAcceptRequiresActiveCurrentCandidateReview(t *testing.T) {
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	base := model.Data{
		Tasks:    []model.Task{{ID: "task-1", RunID: "run-4", State: model.TaskActive, Phase: model.PhaseAwaitingInput, Epoch: 4, CandidateCommit: "candidate-1"}},
		Evidence: map[string][]model.CommandEvidence{"task-1": {{AgentID: "worker-1", RunID: "run-4", Epoch: 4, Command: "go test ./...", ExitCode: 0, Status: "completed", CandidateCommit: "candidate-1"}, {AgentID: "platform:reviewer", RunID: "run-4", Epoch: 4, Command: "go test ./...", ExitCode: 0, Status: "completed", CandidateCommit: "candidate-1"}}},
		Settings: model.DefaultSettings(),
	}
	base.Tasks[0].Review = &model.Review{Verdict: "pass", Summary: "pass", Findings: []string{}, CandidateCommit: "candidate-1", Epoch: 4}

	assertRejected := func(t *testing.T, mutate func(*model.Task)) {
		t.Helper()
		data := store.NewMemory(&base)
		e, err := New(context.Background(), Config{Store: data})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		e.mu.Lock()
		mutate(&e.data.Tasks[0])
		e.mu.Unlock()
		if _, err := e.Execute(context.Background(), owner, model.Command{Type: "task.accept", Payload: map[string]any{"id": "task-1"}}); !errors.Is(err, ErrConflict) {
			t.Fatalf("task.accept error = %v, want conflict", err)
		}
	}

	assertRejected(t, func(task *model.Task) { task.State = model.TaskStopped })
	assertRejected(t, func(task *model.Task) { task.State = model.TaskUnknown })
	assertRejected(t, func(task *model.Task) { task.CandidateCommit = "" })
	assertRejected(t, func(task *model.Task) { task.Review.CandidateCommit = "candidate-old" })
	assertRejected(t, func(task *model.Task) { task.Review.Epoch = 3 })
}

// acceptFixtureIntake keeps old assignment test models compatible with the
// explicit intake tool contract; returning a plan as plain text never accepts.
func acceptFixtureIntake(ctx context.Context, req native.Request) (native.Result, bool, error) {
	for _, tool := range req.ToolDefinitions {
		if tool.Name != "relay_task_intake_decide" {
			continue
		}
		if _, err := req.OnTool(ctx, native.ToolCall{ID: "fixture-intake-read", Name: "relay_task_intake_read", Arguments: json.RawMessage(`{}`)}); err != nil {
			return native.Result{}, true, err
		}
		_, err := req.OnTool(ctx, native.ToolCall{ID: "fixture-intake-decide", Name: tool.Name, Arguments: json.RawMessage(`{"decision":"accepted","brief":"Preserve the saved goal, scope, acceptance and constraints; prepare a plan for human approval."}`)})
		return native.Result{Status: "completed", ThreadID: req.ID + "-thread", Text: "Intake accepted; plan approval still required."}, true, err
	}
	return native.Result{}, false, nil
}

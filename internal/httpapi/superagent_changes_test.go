package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestSuperagentVersionedChanges(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-code-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Relay fixture", "-c", "user.email=fixture@localhost"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("Git fixture: %s %v", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("file.txt", "old\n")
	write("image.bin", "\x00old")
	git("add", ".")
	git("commit", "-qm", "base")
	base := git("rev-parse", "HEAD")
	write("file.txt", "new\n")
	write("image.bin", "\x00new")
	git("commit", "-qam", "candidate")
	write("untracked [note].txt", "untracked\n")
	write("large.txt", strings.Repeat("long line\n", 50000))
	code := model.SuperagentCode{ProjectID: "project-one", TaskID: "ticket-one", NodeID: "local", Directory: dir,
		BaseCommit: base, CandidateCommit: git("rev-parse", "HEAD"), PlanVersion: 1}
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("X-Relay-Actor") != "member" || r.URL.Path != "/v1/projects/project-one/tasks/ticket-one/code" || r.URL.Query().Get("path") != "worktree" {
			writeError(w, 404, "unexpected metadata request")
			return
		}
		writeJSON(w, 200, code)
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "project-one", Name: "Code", Path: dir}}})
	e, err := engine.New(context.Background(), engine.Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.Close() }()
	server := New(e, Config{MemberToken: "member-token", Superagent: superagent.New(socket)})
	endpoint := "/api/superagent/projects/project-one/tasks/ticket-one/changes?directory=worktree"
	call := func(method, path string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(payload)
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer member-token")
		r.Header.Set("X-Relay-Actor", "forged-owner")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		return w
	}
	read := func(scope string) model.ChangeSet {
		t.Helper()
		w := call("GET", endpoint+"&scope="+scope, nil)
		if w.Code != 200 {
			t.Fatalf("changes: %d %s", w.Code, w.Body.String())
		}
		var changes model.ChangeSet
		if err := json.Unmarshal(w.Body.Bytes(), &changes); err != nil {
			t.Fatal(err)
		}
		return changes
	}
	working := read("working")
	files := map[string]model.ChangeFile{}
	for _, file := range working.Files {
		files[file.Path] = file
	}
	if !strings.Contains(files["file.txt"].Diff, "+new") || !files["image.bin"].Binary || !files["large.txt"].Truncated || files["untracked [note].txt"].Status != "?" {
		t.Fatalf("missing diff facts: %#v", files)
	}
	for _, file := range read("candidate").Files {
		if file.Status == "?" {
			t.Fatal("fixed commit included an untracked file")
		}
	}
	comment := model.ChangeComment{TaskID: "forged-task", ProjectID: "forged-project", Directory: "/private", Engine: "legacy", Actor: model.Actor{ID: "owner"},
		Scope: "working", Version: working.Version, Path: "file.txt", Side: "additions", Line: 1, Text: "保留此版本的评论"}
	w := call("POST", endpoint, comment)
	if w.Code != 200 {
		t.Fatalf("comment: %d %s", w.Code, w.Body.String())
	}
	var saved model.ChangeComment
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Actor.ID != "member" || saved.TaskID != code.TaskID || saved.ProjectID != code.ProjectID || saved.Directory != dir || saved.Engine != "superagent" {
		t.Fatalf("forged comment ownership: %#v", saved)
	}
	write("file.txt", "changed again\n")
	if w := call("POST", endpoint, comment); w.Code != 409 {
		t.Fatalf("stale comment: %d %s", w.Code, w.Body.String())
	}
	current := read("working")
	if len(current.Comments) != 1 || current.Comments[0].Version == current.Version {
		t.Fatal("historical comment was silently moved")
	}
	if w := call("GET", strings.Replace(endpoint, "project-one", "unknown", 1), nil); w.Code != 404 {
		t.Fatalf("unknown project: %d", w.Code)
	}
	state, err := st.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Tasks) != 0 || len(state.Messages) != 0 || len(state.SuperagentApprovals) != 0 || len(state.ChangeComments) != 1 {
		t.Fatal("comment created work or approval")
	}
	e.Close()
	e, err = engine.New(context.Background(), engine.Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	server = New(e, Config{MemberToken: "member-token", Superagent: superagent.New(socket)})
	if len(read("working").Comments) != 1 {
		t.Fatal("comment was not restored")
	}
}

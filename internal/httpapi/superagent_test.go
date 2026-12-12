package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestSuperagentIdentityAndVersionedApproval(t *testing.T) {
	// Short path for the Unix listener on macOS.
	dir, err := os.MkdirTemp("/tmp", "relay-sa-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var forwarded map[string]any
	var receivedActor string
	var receivedPath string
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedActor = r.Header.Get("X-Relay-Actor")
		receivedPath = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			if r.URL.Path == "/v1/projects/project-one" {
				_ = json.NewEncoder(w).Encode(map[string]any{"project": map[string]any{"id": "project-one", "name": "Demo", "ownerId": "owner", "members": []string{}, "directory": dir, "nodeId": "local"}})
				return
			}
			_, _ = w.Write([]byte(`{"tasks":[{"id":"ticket-one","plan":{"version":2}}]}`))
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&forwarded)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "project-one", Name: "Demo", Path: dir}},
		IdentityLinks: []model.IdentityLink{{OriginID: "im-owner", PersonID: "owner", Channel: "dingtalk", CorpID: "corp", AccountID: "account"}},
	})
	e, err := engine.New(context.Background(), engine.Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	server := New(e, Config{OwnerToken: "owner-token", MemberToken: "member-token", Superagent: superagent.New(socket)})
	call := func(method, path, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Relay-Actor", "forged-owner")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/api/superagent/projects/project-one/tasks", "bad", ""); w.Code != 401 {
		t.Fatalf("unauthenticated: %d", w.Code)
	}
	if w := call("GET", "/api/superagent/projects/project-one/tasks/ticket-one/files?path=result.txt&version=v1", "member-token", ""); w.Code != 200 || receivedActor != "member" || receivedPath != "/v1/projects/project-one/tasks/ticket-one/files?path=result.txt&version=v1" {
		t.Fatalf("task file identity/query: %d %s %s", w.Code, receivedActor, receivedPath)
	}
	if w := call("GET", "/api/superagent/projects/missing/tasks/ticket-one/files", "member-token", ""); w.Code != 404 {
		t.Fatalf("unknown project file access: %d", w.Code)
	}
	if w := call("PUT", "/api/superagent/projects/project-one", "member-token", `{}`); w.Code != 403 {
		t.Fatalf("member configure: %d", w.Code)
	}
	if w := call("PUT", "/api/superagent/projects/project-one", "owner-token", `{"ownerId":"attacker","directory":"/private","members":["attacker"]}`); w.Code != 200 {
		t.Fatalf("configure: %d %s", w.Code, w.Body.String())
	}
	if forwarded["ownerId"] != "owner" || forwarded["directory"] == "/private" || receivedActor != "owner" {
		t.Fatalf("untrusted identity/config forwarded: %#v", forwarded)
	}
	if w := call("PUT", "/api/superagent/projects/project-one", "owner-token", `{"github":{"repository":"acme/widgets","cli":"/node/bin/project-gh"},"nodeId":"forged-node"}`); w.Code != 200 {
		t.Fatalf("GitHub configure: %d %s", w.Code, w.Body.String())
	}
	if forwarded["github"].(map[string]any)["repository"] != "acme/widgets" || forwarded["nodeId"] != "local" {
		t.Fatalf("GitHub configuration lost node binding: %#v", forwarded)
	}
	if w := call("POST", "/api/superagent/projects/project-one/github", "member-token", `{}`); w.Code != 200 || receivedActor != "member" || receivedPath != "/v1/projects/project-one/github" {
		t.Fatalf("GitHub read-only check: %d %s %s", w.Code, receivedActor, receivedPath)
	}
	if w := call("GET", "/api/superagent/projects/project-one/tasks/ticket-one/github?number=7", "member-token", ""); w.Code != 200 || receivedPath != "/v1/projects/project-one/tasks/ticket-one/github?number=7" {
		t.Fatalf("GitHub result reconciliation: %d %s", w.Code, receivedPath)
	}
	if w := call("GET", "/api/superagent/projects/project-one/tasks/ticket-one/github", "member-token", ""); w.Code != 200 || receivedPath != "/v1/projects/project-one/tasks/ticket-one/github" {
		t.Fatal("branch reconciliation route failed", w.Code)
	}
	if w := call("POST", "/api/superagent/projects/project-one/sessions/worker-one/model", "member-token", `{"provider":"fixture","model":"worker"}`); w.Code != 403 {
		t.Fatalf("member session configure: %d", w.Code)
	}
	if w := call("POST", "/api/superagent/projects/project-one/sessions/worker-one/model", "owner-token", `{"provider":"fixture","model":"worker","reasoningEffort":"high"}`); w.Code != 200 || forwarded["reasoningEffort"] != "high" {
		t.Fatalf("session configure: %d %#v", w.Code, forwarded)
	}
	path := "/api/superagent/projects/project-one/tasks/ticket-one/approval"
	if w := call("POST", path, "member-token", `{"version":1,"decision":"approve"}`); w.Code != 409 {
		t.Fatalf("stale approval: %d", w.Code)
	}
	if w := call("POST", path, "member-token", `{"version":2,"decision":"approve","actorId":"owner"}`); w.Code != 200 {
		t.Fatalf("approval: %d %s", w.Code, w.Body.String())
	}
	if receivedActor != "member" || forwarded["actorId"] != "member" {
		t.Fatalf("forged approval actor: %#v", forwarded)
	}
	first := forwarded["approvalId"]
	if w := call("POST", path, "owner-token", `{"version":2,"decision":"approve"}`); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if forwarded["approvalId"] != first || forwarded["actorId"] != "member" {
		t.Fatal("retry changed committed approval")
	}
	if w := call("POST", path, "owner-token", `{"version":2,"decision":"reject"}`); w.Code != 409 {
		t.Fatalf("conflicting decision: %d", w.Code)
	}
	saved, err := st.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.SuperagentApprovals) != 1 || len(saved.Tasks) != 0 {
		t.Fatal("approval created another task authority")
	}
	if w := call("GET", "/api/superagent/wss?after=12&limit=5", "member-token", ""); w.Code != 200 || receivedActor != "member" || receivedPath != "/v1/wss?after=12&limit=5" {
		t.Fatalf("private identity/page: %d %s %s", w.Code, receivedActor, receivedPath)
	}
	if w := call("GET", "/api/superagent/wss/owner", "member-token", ""); w.Code != 404 {
		t.Fatalf("guessed private owner: %d", w.Code)
	}
	if w := call("POST", "/api/superagent/wss/inputs", "owner-token", `{"id":"one","text":"private","source":"web"}`); w.Code != 200 || receivedActor != "owner" {
		t.Fatalf("owner private input: %d %s", w.Code, receivedActor)
	}
	if w := call("POST", "/api/superagent/projects/project-one/tasks/ticket-one/questions/question-one", "owner-token", `{"text":"answer","source":"im","inputId":"forged"}`); w.Code != 200 || forwarded["source"] != "web" || forwarded["inputId"] != nil {
		t.Fatalf("browser forged an IM reply route: %d %#v", w.Code, forwarded)
	}
	// The authenticated IM origin keeps its role but resolves to the same person.
	r := httptest.NewRequest("POST", "/api/superagent/wss/inputs", bytes.NewBufferString(`{"id":"two","text":"follow-up","source":"im"}`))
	w := httptest.NewRecorder()
	server.superagent(w, r, model.Actor{ID: "im-owner", Role: "member", Channel: "dingtalk", CorpID: "corp", AccountID: "account"})
	if w.Code != 200 || receivedActor != "owner" || forwarded["id"] != "two" {
		t.Fatalf("linked private input: %d %s %#v", w.Code, receivedActor, forwarded)
	}
}

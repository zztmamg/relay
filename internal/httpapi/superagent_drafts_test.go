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
	"sync"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestSuperagentDraftPersistenceAndLostReceipt(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "relay-draft-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "r.sock")
	bridge := superagent.New(socket)
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "alpha"}, {ID: "beta"}}, IdentityLinks: []model.IdentityLink{{OriginID: "im-member", PersonID: "member", Channel: "dingtalk"}}})
	var e *engine.Engine
	var server *Server
	open := func(withRuntime bool) {
		var runtime *superagent.Client
		if withRuntime {
			runtime = bridge
		}
		e, err = engine.New(ctx, engine.Config{Store: st, Superagent: runtime})
		if err != nil {
			t.Fatal(err)
		}
		server = New(e, Config{OwnerToken: "owner", MemberToken: "member", Superagent: runtime})
	}
	open(false)
	defer func() { e.Close() }()
	call := func(method, project, suffix, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/superagent/projects/"+project+"/drafts"+suffix, bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Relay-Actor", "forged")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		return w
	}
	parse := func(w *httptest.ResponseRecorder, code int) model.SuperagentDraft {
		t.Helper()
		if w.Code != code {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var d model.SuperagentDraft
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	body := `{"id":"draft-one","expectedVersion":0,"title":"保存后显式启动","goal":"目标","acceptance":"证据","delivery":"报告","constraints":"仅所选项目"}`
	d := parse(call("POST", "alpha", "", "member", body), 200)
	if d.OwnerID != "member" || d.Version != 1 || d.Start != nil {
		t.Fatal("draft authority", d)
	}
	parse(call("POST", "alpha", "", "member", body), 200)
	if w := call("GET", "alpha", "", "invalid", ""); w.Code != 401 {
		t.Fatal("unauthenticated", w.Code)
	}
	if w := call("GET", "missing", "", "member", ""); w.Code != 404 {
		t.Fatal("missing project", w.Code)
	}
	if w := call("POST", "alpha", "", "member", `{"id":"fake","title":"x","goal":"x","ownerId":"owner"}`); w.Code != 400 {
		t.Fatal("forged owner", w.Code)
	}
	if w := call("POST", "beta", "/draft-one/start", "member", `{"version":1}`); w.Code != 404 {
		t.Fatal("cross-project", w.Code)
	}
	if w := call("POST", "alpha", "/draft-one/start", "member", `{"version":1}`); w.Code != 503 {
		t.Fatal("offline start", w.Code)
	}
	_, err = e.SaveSuperagentDraft(ctx, model.Actor{ID: "another", Role: model.RoleMember}, "alpha", engine.SuperagentDraftInput{ID: "draft-one", ExpectedVersion: 1, Title: "x", Goal: "x"})
	if err != engine.ErrForbidden {
		t.Fatal("another member edited a draft", err)
	}
	d, err = e.SaveSuperagentDraft(ctx, model.Actor{ID: "im-member", Role: model.RoleMember, Channel: "dingtalk"}, "alpha", engine.SuperagentDraftInput{ID: "draft-one", ExpectedVersion: 1, Title: d.Title, Goal: "更新目标", Acceptance: d.Acceptance, Delivery: d.Delivery, Constraints: d.Constraints})
	if err != nil || d.Version != 2 || d.OwnerID != "member" {
		t.Fatal("canonical saved version", d, err)
	}
	if w := call("POST", "alpha", "", "member", body); w.Code != 409 {
		t.Fatal("stale save", w.Code)
	}
	data, _ := st.Load(ctx)
	if len(data.SuperagentDrafts) != 1 || len(data.Tasks)+len(data.Agents)+len(data.TaskIntakes)+len(data.CoordinationInputs) != 0 {
		t.Fatal("save entered legacy execution")
	}
	e.Close()
	open(true)
	if w := call("GET", "alpha", "", "member", ""); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("更新目标")) {
		t.Fatal("saved draft lost after reopen")
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	calls, unique := 0, map[string]string{}
	var firstBody string
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input map[string]any
		_ = json.NewDecoder(r.Body).Decode(&input)
		encoded, _ := json.Marshal(input)
		mu.Lock()
		defer mu.Unlock()
		calls++
		if r.Header.Get("X-Relay-Actor") != "member" || r.URL.Path != "/v1/projects/alpha/inputs" || input["explicit"] != true {
			t.Error("untrusted routing", input)
		}
		id, _ := input["id"].(string)
		if firstBody == "" {
			firstBody = string(encoded)
		} else if firstBody != string(encoded) {
			t.Error("retry changed input")
		}
		unique[id] = string(encoded)
		if calls == 1 {
			// The input is durable in the runtime but the client never sees its
			// receipt. This is the only boundary the product may safely retry.
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "relay:alpha:" + id, "result": "duplicate"})
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	if w := call("POST", "alpha", "/draft-one/start", "member", `{"version":1}`); w.Code != 409 {
		t.Fatal("stale start", w.Code)
	}
	if w := call("POST", "alpha", "/draft-one/start", "member", `{"version":2}`); w.Code != 503 {
		t.Fatal("lost receipt", w.Code)
	}
	data, _ = st.Load(ctx)
	start := data.SuperagentDrafts[0].Start
	if start == nil || start.AcceptedAt != nil {
		t.Fatal("lost receipt falsely accepted")
	}
	if w := call("POST", "alpha", "", "member", body); w.Code != 409 {
		t.Fatal("ambiguous start allowed edits")
	}
	if w := call("POST", "alpha", "/draft-one/start", "owner", `{"version":2}`); w.Code != 409 {
		t.Fatal("owner impersonated original input")
	}
	e.Close()
	open(true)
	mu.Lock()
	observed := calls
	mu.Unlock()
	if observed != 1 {
		t.Fatal("reopen automatically replayed input")
	}
	d = parse(call("POST", "alpha", "/draft-one/start", "member", `{"version":2}`), 202)
	if d.Start.AcceptedAt == nil || d.Start.InputID != start.InputID {
		t.Fatal("retry receipt mismatch")
	}
	parse(call("POST", "alpha", "/draft-one/start", "member", `{"version":2}`), 202)
	mu.Lock()
	observed, count := calls, len(unique)
	mu.Unlock()
	if observed != 2 || count != 1 {
		t.Fatal("duplicate task submission", observed, count)
	}
	data, _ = st.Load(ctx)
	if len(data.Tasks)+len(data.Agents)+len(data.Approvals)+len(data.TaskIntakes)+len(data.CoordinationInputs) != 0 {
		t.Fatal("start created second task authority or approval")
	}
}

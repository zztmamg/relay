package httpapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"relay/internal/engine"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func recoveryServer(t *testing.T, data model.Data, nodes []localconfig.Node, handler http.HandlerFunc) *Server {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "relay-recovery-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	runtime := &http.Server{Handler: handler}
	go runtime.Serve(listener)
	t.Cleanup(func() { runtime.Close() })
	cfg, err := localconfig.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if err := cfg.SaveNode(n); err != nil {
			t.Fatal(err)
		}
	}
	bridge := superagent.New(socket)
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(&data), Connections: cfg, Superagent: bridge})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	s := New(e, Config{OwnerToken: "fixture-owner", MemberToken: "fixture-member", Connections: cfg, Superagent: bridge})
	t.Cleanup(s.Close)
	return s
}

func recoveryCall(t *testing.T, s *Server, actor, method, path, body string, status int) string {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer fixture-"+actor)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != status || strings.Contains(w.Body.String(), "internal-only") {
		t.Fatalf("%s %s returned %d %s", method, path, w.Code, w.Body)
	}
	return w.Body.String()
}

func TestPlanningFailureKeepsOneDiscussionAndFrozenInput(t *testing.T) {
	var blocked, withdrawing, uncertain atomic.Bool
	var anchor atomic.Value
	blocked.Store(true)
	s := recoveryServer(t, model.Data{Projects: []model.Project{{ID: "p", OwnerID: "owner", AccessVersion: 1, Name: "P", Path: "/work"}}}, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/ensure") && blocked.Load():
			w.WriteHeader(409)
			w.Write([]byte(`{"error":"node_unconfigured","message":"internal-only"}`))
		case strings.HasSuffix(r.URL.Path, "/inputs") && r.Method == "POST":
			var input struct{ ID string }
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			if old := anchor.Swap(input.ID); old != nil && old != input.ID {
				t.Error("changed input on retry")
			}
			if withdrawing.Load() {
				w.WriteHeader(409)
				w.Write([]byte(`{"error":"node_share_withdrawing","message":"internal-only"}`))
				return
			}
			if uncertain.Load() {
				w.WriteHeader(503)
				w.Write([]byte(`{"error":"unknown","message":"internal-only"}`))
				return
			}
			w.Write([]byte(`{"id":"received"}`))
		default:
			w.Write([]byte(`{"tasks":[]}`))
		}
	})
	const path = "/api/projects/p/tasks"
	const input = `{"id":"one","title":"Plan","startMode":"planning"}`
	submit := func(status int) (model.SuperagentDraft, string) {
		t.Helper()
		var result struct {
			Entry                         model.SuperagentDraft
			ConversationID, DispatchError string
		}
		raw := recoveryCall(t, s, "owner", "POST", path, input, status)
		if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Entry.ID != "one" || result.Entry.Version != 1 || result.ConversationID == "" || (status == 202) != (result.DispatchError != "") {
			t.Fatal(raw, err)
		}
		return result.Entry, result.ConversationID
	}
	d, id := submit(202)
	if d.Start != nil || !strings.Contains(d.StartFailure, "节点") || anchor.Load() != nil {
		t.Fatal("failed preparation was sent", d)
	}
	if !strings.Contains(recoveryCall(t, s, "owner", "GET", path, "", 200), d.StartFailure) {
		t.Fatal("failed handoff missing after reload")
	}
	blocked.Store(false)
	withdrawing.Store(true)
	declined, same := submit(202)
	if same != id || declined.Start == nil || !strings.Contains(declined.StartFailure, "共享正在退出") {
		t.Fatal("missing decline", declined)
	}
	withdrawing.Store(false)
	uncertain.Store(true)
	d, again := submit(202)
	if id != again || d.Start == nil || d.StartFailure != "" || d.Start.AcceptedAt != nil || d.Start.InputID != anchor.Load() {
		t.Fatal("uncertain handoff lost its anchor", d)
	}
	uncertain.Store(false)
	recovered, last := submit(200)
	if last != id || recovered.StartFailure != "" || recovered.Start == nil || recovered.Start.AcceptedAt == nil || recovered.Start.InputID != d.Start.InputID {
		t.Fatal("unexpected retry", recovered)
	}
	blocked.Store(true)
	submit(200)
	recoveryCall(t, s, "member", "POST", path, input, 404)
	list := recoveryCall(t, s, "owner", "GET", path, "", 200)
	if strings.Count(list, `"conversationId"`) != 1 {
		t.Fatal(list)
	}
}

func TestColdSettingsOnlyPrepareAMissingAuthorizedProject(t *testing.T) {
	var ensures atomic.Int32
	var unavailable atomic.Bool
	s := recoveryServer(t, model.Data{Projects: []model.Project{{ID: "p", Name: "P", OwnerID: "owner", AccessVersion: 1, Path: "/work"}}}, nil, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/projects/p/ensure" && r.Method == "POST":
			ensures.Add(1)
		case r.Method != "GET" || r.URL.Path != "/v1/projects/p":
			t.Errorf("unwanted call %s", r.URL.Path)
		case unavailable.Load():
			w.WriteHeader(503)
			w.Write([]byte(`{"error":"offline","message":"offline"}`))
			return
		case ensures.Load() == 0:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"project_not_found"}`))
			return
		}
		w.Write([]byte(`{"project":{"id":"p"}}`))
	})
	const path = "/api/superagent/projects/p"
	recoveryCall(t, s, "member", "GET", path, "", 404)
	unavailable.Store(true)
	recoveryCall(t, s, "owner", "GET", path, "", 503)
	if ensures.Load() != 0 {
		t.Fatal("unexpected initialization")
	}
	unavailable.Store(false)
	for range 2 {
		recoveryCall(t, s, "owner", "GET", path, "", 200)
	}
	if ensures.Load() != 1 {
		t.Fatal("unexpected ensure count", ensures.Load())
	}
}

func TestRegisteredNodesRespectPersonalAndProjectScope(t *testing.T) {
	nodes := []localconfig.Node{
		{ID: "shared", OwnerID: "owner", SSHHost: "internal-only.invalid", ProjectRoot: "/internal-only"},
		{ID: "unbound", Name: "unbound", OwnerID: "owner", SSHHost: "other.invalid"},
		{ID: "mine", Name: "mine", OwnerID: "member", SSHHost: "mine.invalid"},
		{ID: "hidden", Name: "hidden", OwnerID: "owner", SSHHost: "hidden.invalid"},
	}
	data := model.Data{Projects: []model.Project{{ID: "p", Name: "P", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1, NodeID: "shared"}},
		Accounts:   []model.Account{{ID: "member", Role: model.RoleMember, WorkNode: "mine"}},
		NodeShares: []model.NodeShare{{ProjectID: "p", NodeID: "unbound", OwnerID: "owner", State: "active"}}}
	var ready atomic.Bool
	s := recoveryServer(t, data, nodes, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/node-readiness" || r.Method != "POST" {
			t.Errorf("unexpected %s", r.URL.Path)
		}
		var expected []map[string]string
		if err := json.NewDecoder(r.Body).Decode(&expected); err != nil || len(expected) != 3 {
			t.Errorf("unexpected registrations %v", expected)
		}
		if ready.Load() {
			w.Write([]byte(`{"registered":["local","shared","mine","unbound"]}`))
			return
		}
		w.Write([]byte(`{"registered":["local","shared","unbound"]}`))
	})
	if err := s.cfg.Connections.RememberNodeHostname("shared", "internal-only"); err != nil {
		t.Fatal(err)
	}
	for _, installed := range []bool{false, true} {
		ready.Store(installed)
		raw := recoveryCall(t, s, "member", "GET", "/api/connections", "", 200)
		var config struct {
			Ready bool   `json:"work_node_ready"`
			Node  string `json:"work_node"`
		}
		if json.Unmarshal([]byte(raw), &config) != nil || config.Ready != installed || config.Node != "mine" || strings.Contains(raw, "hidden") {
			t.Fatal(raw)
		}
		var view struct{ Nodes []projectNodeView }
		raw = recoveryCall(t, s, "member", "GET", "/api/projects/p/nodes", "", 200)
		if json.Unmarshal([]byte(raw), &view) != nil || len(view.Nodes) != 3 {
			t.Fatal(raw)
		}
		for _, n := range view.Nodes {
			if n.ChatAllowed != (n.ID != "unbound") || n.Ready != (n.ID != "mine" || installed) {
				t.Fatal(n)
			}
		}
	}
	if len(s.e.RuntimeNodeShares()) != 1 {
		t.Fatal("GET created a node share")
	}
}

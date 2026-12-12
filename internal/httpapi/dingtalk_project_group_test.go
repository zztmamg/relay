package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/dingtalkops"
	"relay/internal/engine"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
)

func groupServer(t *testing.T) *Server {
	t.Helper()
	connections, err := localconfig.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = connections.SaveDingTalk(localconfig.DingTalk{
		Enabled: true, ClientID: "bot", ClientSecret: "fixture-secret",
		CorpID: "org", DWSProfile: "org:authorized",
	}); err != nil {
		t.Fatal(err)
	}
	data := store.Empty()
	data.Projects = []model.Project{
		{ID: "p", OwnerID: "owner", AccessVersion: 1, Members: []string{"member"}},
		{ID: "other", OwnerID: "owner", AccessVersion: 1},
		{ID: "hidden", OwnerID: "member", AccessVersion: 1},
	}
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(&data), Connections: connections})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return New(e, Config{Connections: connections, OwnerToken: "owner-test", MemberToken: "member-test"})
}

func TestDingTalkExistingGroupBinding(t *testing.T) {
	s := groupServer(t)
	const path = "/api/connections/dingtalk/project-group?project_id="
	const bind = `{"action":"bind","conversation_id":"cid+/="}`
	const members = `{"contractVersion":"im.group-members.v1","conversationId":"cid+/=","users":[{"openDingtalkId":"open-user"}],"bots":[{"robotCode":"bot"}],"buckets":{"users":{"complete":true},"bots":{"complete":true}},"complete":true,"hasMore":false,"partial":false,"failedCount":0,"failures":[]}`
	membersReply := members
	statusReply := `{"authenticated":true,"corp_id":"org","user_id":"authorized"}`
	calls := 0
	changeConfig := false
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		calls++
		switch line := strings.Join(args, " "); line {
		case "--version":
			return []byte("dws version v1.0.59"), nil
		case "auth status --profile org:authorized --format json":
			return []byte(statusReply), nil
		case "profile list --format json":
			return []byte(`{"success":true,"profiles":[{"profile":"org:authorized","corpId":"org","status":"active","expiresAt":"2099-01-01T00:00:00Z"}]}`), nil
		case "chat +chat-members-list --group cid+/= --profile org:authorized --format json":
			return []byte(membersReply), nil
		case "contact user search --query authorized --profile org:authorized --format json":
			if changeConfig {
				if err := s.cfg.Connections.SaveDingTalk(s.cfg.Connections.DingTalk()); err != nil {
					t.Fatal(err)
				}
			}
			return []byte(`{"success":true,"result":[{"userId":"authorized","openDingTalkId":"open-user"}]}`), nil
		default:
			t.Fatalf("unexpected DWS command %q", line)
			return nil, nil
		}
	}
	// Use the full router except where a successful bind requires a stub DWS runner.
	request := func(token, address, body string, status int) string {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, address, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token+"-test")
		w := httptest.NewRecorder()
		if token == "owner" && body == bind {
			s.dingTalkProjectGroup(w, r, model.Actor{ID: "owner", Role: model.RoleOwner}, run)
		} else {
			s.ServeHTTP(w, r)
		}
		if w.Code != status || strings.Contains(w.Body.String(), "fixture-secret") || strings.Contains(w.Body.String(), "org:authorized") {
			t.Fatalf("%s %s got %d want %d: %s", method, address, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	request("member", path+"p", "", 403)
	request("member", path+"p", bind, 403)
	request("owner", path+"hidden", bind, 404)
	request("owner", path+"p", `{"action":"bind","conversation_id":"cid","corp_id":"other"}`, 400)
	request("owner", path+"p", `{"action":"bind","conversation_id":"--help"}`, 400)
	request("owner", "/api/commands", `{"type":"project.group.bind","payload":{"project_id":"p","corp_id":"org","account_id":"bot","conversation_id":"cid"}}`, 400)
	if !strings.Contains(request("owner", path+"p", "", 200), `"bound":false`) || calls != 0 {
		t.Fatal("a read or unauthorized request initiated verification or created a binding")
	}
	statusReply = `{"authenticated":true,"corp_id":"org","user_id":"other-user"}`
	request("owner", path+"p", bind, 400)
	statusReply = `{"authenticated":true,"corp_id":"org","user_id":"authorized"}`
	for _, invalid := range []string{
		strings.Replace(members, "cid+/=", "another", 1),
		strings.Replace(members, `"partial":false`, `"partial":true`, 1),
		strings.Replace(members, `"robotCode":"bot"`, `"metadata":{"robotCode":"bot"}`, 1),
		strings.Replace(members, `"openDingtalkId":"open-user"`, `"inviter":{"openDingtalkId":"open-user"}`, 1),
	} {
		membersReply = invalid
		request("owner", path+"p", bind, 400)
	}
	membersReply, changeConfig = members, true
	request("owner", path+"p", bind, 409)
	if !strings.Contains(request("owner", path+"p", "", 200), `"bound":false`) {
		t.Fatal("unverified or stale membership accepted")
	}
	changeConfig = false
	result := request("owner", path+"p", bind, 200)
	var view struct {
		CreatedAt string `json:"created_at"`
	}
	if json.Unmarshal([]byte(result), &view) != nil || view.CreatedAt == "" || !strings.Contains(result, `"current_application":true`) {
		t.Fatal(result)
	}
	before := calls
	request("owner", path+"p", bind, 200)
	if before != calls {
		t.Fatal("duplicate bind performed external reads")
	}
	request("owner", path+"other", bind, 409)
	state, err := s.e.State(model.Actor{ID: "member", Role: model.RoleMember})
	if err != nil || len(state.GroupBindings) != 1 || state.GroupBindings[0].CorpID != "org" ||
		state.GroupBindings[0].ConversationID != "cid+/=" || state.GroupBindings[0].AccountID != "bot" {
		t.Fatal("verified group not available to project IM routing")
	}
	// Unbinding a current record works even after disabling the application.
	cfg := s.cfg.Connections.DingTalk()
	cfg.Enabled = false
	if err := s.cfg.Connections.SaveDingTalk(cfg); err != nil {
		t.Fatal(err)
	}
	request("owner", path+"p", `{"action":"unbind","conversation_id":"cid+/=","created_at":"2020-01-01T00:00:00Z"}`, 409)
	request("owner", path+"p", `{"action":"unbind","conversation_id":"other","created_at":"`+view.CreatedAt+`"}`, 409)
	unbind := `{"action":"unbind","conversation_id":"cid+/=","created_at":"` + view.CreatedAt + `"}`
	request("member", path+"p", unbind, 403)
	if !strings.Contains(request("owner", path+"p", unbind, 200), `"bound":false`) {
		t.Fatal("current binding was not removed")
	}
}

func TestDWSAuthAvailabilityReflectsBothBrowserHostAndPeer(t *testing.T) {
	s := groupServer(t)
	job := dingtalkops.AuthJob{State: "failed", ID: "job", URL: "https://example.invalid/challenge", Code: "test-code", ExpectedProfile: "private-profile"}
	if err := localconfig.WritePrivate(filepath.Join(s.cfg.Connections.PrivateDir(), "dws-auth.json"), job); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host, peer string
		local      bool
	}{
		{"localhost:8080", "127.0.0.1:3000", true},
		{"[::1]:8080", "[::1]:3000", true},
		{"relay.example.invalid", "127.0.0.1:3000", false},
		{"localhost:8080", "192.0.2.10:3000", false},
	} {
		query := func(method string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, "/api/connections/dingtalk/dws-auth", nil)
			req.Host, req.RemoteAddr = tc.host, tc.peer
			req.Header.Set("Authorization", "Bearer owner-test")
			w := httptest.NewRecorder()
			s.ServeHTTP(w, req)
			return w
		}
		w := query(http.MethodGet)
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, `"can_start":true`) != tc.local ||
			strings.Contains(body, job.URL) != tc.local || strings.Contains(body, job.Code) || strings.Contains(body, job.ExpectedProfile) {
			t.Fatalf("%+v: unexpected status %s", tc, body)
		}
		if !tc.local && query(http.MethodPost).Code != 400 {
			t.Fatalf("%+v: remote authorization start accepted", tc)
		}
	}
}

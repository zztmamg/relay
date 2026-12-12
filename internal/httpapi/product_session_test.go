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
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestStoppedTaskConversationRetainsReadOnlySession(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-session-read-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var reads, writes atomic.Int32
	var endedByWorker atomic.Bool
	var offline atomic.Bool
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
			http.Error(w, "unexpected execution", 500)
			return
		}
		reads.Add(1)
		if offline.Load() {
			http.Error(w, "runtime unavailable", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/projects/p/tasks":
			by := "human"
			if endedByWorker.Load() {
				by = "worker"
			}
			messages := []any{}
			for _, item := range []struct{ id, thread, entry string }{{"group-reply", "group", "web"}, {"private-reply", "private", "wss"}, {"foreign-reply", "other-group", "web"}, {"im-reply", "group", "im"}} {
				messages = append(messages, map[string]any{"id": item.id, "text": item.id, "kind": "reply", "deliveredAt": "2026-11-07T00:00:00Z", "channel": map[string]any{"source": "relay", "thread": item.thread, "address": map[string]string{"entry": item.entry, "inputId": "input"}}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tasks": []any{map[string]any{"id": "ticket", "threadId": "thread", "sessionId": "worker", "ended": map[string]any{"by": by}}}, "messages": messages})
		case "/v1/projects/p/sessions/worker":
			_, _ = w.Write([]byte(`{"sessionId":"worker","events":[{"seq":7,"type":"assistant/message","data":{"content":[{"type":"text","text":"Saved task history"}]}}],"nextAfter":7,"hasMore":false}`))
		case "/v1/projects/p/sessions/worker/events/7":
			_, _ = w.Write([]byte(`{"text":"Saved task history"}`))
		default:
			http.NotFound(w, r)
		}
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	bridge := superagent.New(socket)
	e, err := engine.New(context.Background(), engine.Config{Superagent: bridge, Store: store.NewMemory(&model.Data{
		Projects:         []model.Project{{ID: "p", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1}},
		SuperagentDrafts: []model.SuperagentDraft{{ID: "entry", ProjectID: "p", OwnerID: "owner", TicketID: "ticket", Version: 1}},
		Conversations:    []model.Conversation{{ID: "discussion", Kind: "task", ProjectID: "p", TaskID: "entry", Version: 1}, {ID: "group", Kind: "project_group", ProjectID: "p", Version: 1}, {ID: "private-chat", Kind: "chat", OwnerID: "member", Version: 1, SessionID: "private-session", Context: model.ChatContext{ProjectID: "p"}}},
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "owner-token", MemberToken: "member-token", Superagent: bridge})
	defer s.Close()
	call := func(method, path, body string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer member-token")
		out := httptest.NewRecorder()
		s.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, out.Code, out.Body.String())
		}
		var value map[string]any
		_ = json.Unmarshal(out.Body.Bytes(), &value)
		return value
	}
	if value := call("GET", "/api/conversations/discussion/session?after=0&limit=1", "", 200); value["sessionId"] != "worker" {
		t.Fatal(value)
	}
	call("GET", "/api/conversations/discussion/session/events/7?offset=0&limit=100", "", 200)
	catalog := call("GET", "/api/projects/p/sessions", "", 200)
	if catalog["runtimeStatus"] != "unbound" || len(catalog["chats"].([]any)) != 1 {
		t.Fatal("unbound runtime hid personal project Chat", catalog)
	}
	call("POST", "/api/conversations/group/messages", `{"id":"human","text":"Saved human discussion","delivery":"discussion_only"}`, 200)
	group := call("GET", "/api/conversations/group/messages", "", 200)
	replies := group["replies"].([]any)
	if len(replies) != 1 || replies[0].(map[string]any)["id"] != "group-reply" || group["repliesStatus"] != "available" {
		t.Fatal("group reply leaked or disappeared", group)
	}
	offline.Store(true)
	group = call("GET", "/api/conversations/group/messages", "", 200)
	if len(group["messages"].([]any)) != 1 || group["repliesStatus"] != "unavailable" {
		t.Fatal("runtime failure hid human discussion", group)
	}
	catalog = call("GET", "/api/projects/p/sessions", "", 200)
	if catalog["runtimeStatus"] != "unavailable" || len(catalog["chats"].([]any)) != 1 {
		t.Fatal("runtime outage hid personal project Chat", catalog)
	}
	offline.Store(false)
	call("POST", "/api/conversations/discussion/messages", `{"id":"resume","text":"continue","delivery":"auto"}`, 409)
	call("POST", "/api/conversations/discussion/session/model", `{"provider":"fixture","model":"new"}`, 409)
	for _, completed := range []bool{true, false} {
		endedByWorker.Store(completed)
		view := call("GET", "/api/projects/p/tasks/entry", "", 200)
		actions := view["allowedActions"].([]any)
		if slices.Contains(actions, any("input")) != completed || slices.Contains(actions, any("pause")) || slices.Contains(actions, any("stop")) {
			t.Fatal("terminal actions disagree with human continuation", view)
		}
	}
	if writes.Load() != 0 {
		t.Fatal("reading or rejected continuation sent a runtime mutation")
	}
	if _, err := e.ProjectMember(context.Background(), model.Actor{ID: "owner", Role: model.RoleOwner}, "p", "member", "remove", 1, []string{"owner", "member"}); err != nil {
		t.Fatal(err)
	}
	before := reads.Load()
	call("GET", "/api/conversations/discussion/session", "", 404)
	call("GET", "/api/projects/p/sessions", "", 404)
	if reads.Load() != before {
		t.Fatal("revoked member reached runtime history")
	}
}

func TestGroupMessagesRequireExplicitAI(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-group-admission-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var calls, inputs atomic.Int32
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost {
			http.Error(w, "unexpected runtime read", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/projects/p/ensure":
			_, _ = w.Write([]byte(`{}`))
		case "/v1/projects/p/inputs":
			inputs.Add(1)
			_, _ = w.Write([]byte(`{"result":"accepted"}`))
		default:
			http.NotFound(w, r)
		}
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	bridge := superagent.New(socket)
	e, err := engine.New(context.Background(), engine.Config{Superagent: bridge, Store: store.NewMemory(&model.Data{
		Projects:      []model.Project{{ID: "p", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1}},
		Conversations: []model.Conversation{{ID: "group", Kind: "project_group", ProjectID: "p", Version: 1}},
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "owner-token", MemberToken: "member-token", Superagent: bridge})
	defer s.Close()
	post := func(suffix, body string, status int, effect string) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/conversations/group/messages"+suffix, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer member-token")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != status || out["effect"] != effect {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	// None of these inputs may classify text, ensure a runtime, or enqueue work.
	for _, body := range []string{
		`{"id":"normal","text":"请开发一个页面并部署"}`,
		`{"id":"legacy-auto","text":"普通聊天","delivery":"auto"}`,
		`{"id":"mention","text":"@owner 请看一下","delivery":"auto","mentions":["owner"]}`,
		`{"id":"all","text":"@全体成员 同步进展","mentionAll":true}`,
		`{"id":"reply","text":"按这个继续","replyTo":"normal"}`,
		`{"id":"plain","text":"继续开发","delivery":"discussion_only"}`,
	} {
		post("/preview", body, 200, "discussion_only")
		post("", body, 200, "discussion_only")
		post("", body, 200, "discussion_only")
	}
	if calls.Load() != 0 {
		t.Fatal("ordinary group discussion contacted runtime", calls.Load())
	}
	ai := `{"id":"explicit-ai","text":"请 AI 处理这条","delivery":"ai"}`
	post("/preview", ai, 200, "router")
	if calls.Load() != 0 {
		t.Fatal("preview contacted runtime")
	}
	post("", ai, 202, "router")
	if inputs.Load() != 1 {
		t.Fatal("explicit AI input was not delivered exactly once", inputs.Load())
	}
	afterAI := calls.Load()
	post("", ai, 200, "router")
	post("", `{"id":"after-ai","text":"下一句只是聊天","replyTo":"explicit-ai","delivery":"auto"}`, 200, "discussion_only")
	if calls.Load() != afterAI {
		t.Fatal("AI mode leaked into a retry or later group reply")
	}
}

// The project's shared conversation with its project assistant: every project
// member reaches the same one, and every message goes to the project assistant
// on its own thread, whatever delivery the browser asked for.
func TestProjectAssistantConversationIsSharedAndAlwaysAsks(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-project-assistant-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var threads []string
	var texts []string
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/projects/p/ensure":
			_, _ = w.Write([]byte(`{}`))
		case "/v1/projects/p/inputs":
			var in struct {
				ThreadID string `json:"threadId"`
				Text     string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			threads, texts = append(threads, in.ThreadID), append(texts, in.Text)
			_, _ = w.Write([]byte(`{"result":"accepted"}`))
		default:
			http.NotFound(w, r)
		}
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	bridge := superagent.New(socket)
	e, err := engine.New(context.Background(), engine.Config{Superagent: bridge, Store: store.NewMemory(&model.Data{
		Projects: []model.Project{{ID: "p", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1}, {ID: "other", OwnerID: "owner", AccessVersion: 1}},
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "owner-token", MemberToken: "member-token", Superagent: bridge})
	defer s.Close()
	call := func(token, method, path, body string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	status, owned := call("owner-token", "GET", "/api/projects/p/assistant", "")
	if status != 200 || owned["kind"] != "project_assistant" {
		t.Fatal(status, owned)
	}
	if status, shared := call("member-token", "GET", "/api/projects/p/assistant", ""); status != 200 || shared["id"] != owned["id"] {
		t.Fatal("members must share one conversation", status, shared, owned)
	}
	if status, _ := call("member-token", "GET", "/api/projects/other/assistant", ""); status != 404 {
		t.Fatal("a non-member reached another project's assistant", status)
	}
	id := owned["id"].(string)
	for i, body := range []string{`{"id":"q1","text":"现在有哪些任务？","delivery":"discussion_only"}`, `{"id":"q2","text":"上次部署改了什么"}`} {
		status, m := call("member-token", "POST", "/api/conversations/"+id+"/messages", body)
		if status != 202 || m["effect"] != "router" {
			t.Fatal(i, status, m)
		}
	}
	if len(threads) != 2 || threads[0] == threads[1] || !strings.HasPrefix(threads[0], "assistant-ask-") {
		t.Fatal("each message must reach the project assistant on its own thread", threads)
	}
	if !strings.Contains(texts[0], "orchestrator_reply purpose=answer") {
		t.Fatal("the project assistant was not told it may answer directly", texts[0])
	}
}

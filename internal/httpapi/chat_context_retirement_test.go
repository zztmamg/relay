package httpapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestChatContextRetirement(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "PUT" {
			t.Errorf("unexpected runtime mutation: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chat","sessionId":"session","version":2,"context":{"nodeId":"local","directory":"/actual"}}`))
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	var data model.Data
	if err := json.Unmarshal([]byte(`{"conversations":[{"id":"chat","kind":"chat","ownerId":"owner","sessionId":"session","version":1,"context":{"nodeId":"local","directory":"/old"},"pendingContext":{"expectedVersion":1,"context":{"directory":"/requested"}}}]}`), &data); err != nil {
		t.Fatal(err)
	}
	bridge := superagent.New(socket)
	e, err := engine.New(context.Background(), engine.Config{Superagent: bridge, Store: store.NewMemory(&data)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "token", Superagent: bridge})
	defer s.Close()
	call := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w
	}
	call("PATCH", "/api/chats/chat/context", `{"expectedVersion":1,"cwd":"/new"}`, 404)
	if requests.Load() != 0 {
		t.Fatal("retired route contacted the runtime")
	}
	call("POST", "/api/conversations/chat/messages", `{"id":"discussion","text":"still usable","delivery":"discussion_only"}`, 200)
	actor := model.Actor{ID: "owner", Role: model.RoleOwner}
	c, _ := e.Conversation(actor, "chat")
	r := httptest.NewRequest("GET", "/", nil)
	if _, err := s.personalRuntime(r, actor, c, "PUT", "", nil); err != nil {
		t.Fatal(err)
	}
	c, _ = e.Conversation(actor, "chat")
	if c.Context.Directory != "/actual" || c.SessionID != "session" || c.Version != 2 {
		t.Fatal("did not adopt durable runtime binding", c)
	}
	if _, err := s.personalRuntime(r, actor, c, "PUT", "", nil); err != nil {
		t.Fatal(err)
	}
	view := call("GET", "/api/chats/chat", "", 200)
	if strings.Contains(view.Body.String(), "pendingContext") {
		t.Fatal("retired state leaked into the product response")
	}
}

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
	"strings"
	"sync/atomic"
	"testing"

	"relay/internal/engine"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestProductNodeReferencesDoNotGrantSharingAndPlanningCreationRetries(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-boundary-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var inputs atomic.Int32
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/inputs") && r.Method == "POST" {
			inputs.Add(1)
			_, _ = w.Write([]byte(`{"id":"original-input"}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/tasks") {
			_, _ = w.Write([]byte(`{"tasks":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"ok"}`))
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	bridge := superagent.New(socket)
	e, err := engine.New(context.Background(), engine.Config{Superagent: bridge, Store: store.NewMemory(&model.Data{
		Projects: []model.Project{{ID: "p", Name: "P", OwnerID: "owner", Members: []string{"member"}, Admins: []string{"member"}, AccessVersion: 1}},
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	connections, err := localconfig.Open(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	if err := connections.SaveNode(localconfig.Node{ID: "remote", Name: "Remote", OwnerID: "owner", SSHHost: "fixture.invalid", Binary: "/usr/bin/false"}); err != nil {
		t.Fatal(err)
	}
	s := New(e, Config{OwnerToken: "owner-token", MemberToken: "member-token", Connections: connections, Superagent: bridge})
	defer s.Close()
	call := func(t *testing.T, method, path, actor, body string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+actor+"-token")
		out := httptest.NewRecorder()
		s.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, out.Code, out.Body.String())
		}
		var value map[string]any
		_ = json.Unmarshal(out.Body.Bytes(), &value)
		return value
	}
	t.Run("planning creation reuses its original dispatch", func(t *testing.T) {
		body := `{"id":"plan","title":"Plan","startMode":"planning"}`
		first := call(t, "POST", "/api/projects/p/tasks", "member", body, 200)
		before := inputs.Load()
		second := call(t, "POST", "/api/projects/p/tasks", "member", body, 200)
		if inputs.Load() != before || first["conversationId"] != second["conversationId"] {
			t.Fatal("retry created another dispatch or discussion")
		}
		call(t, "POST", "/api/projects/p/tasks", "member", `{"id":"plan","title":"Changed","startMode":"planning"}`, 409)
	})
	t.Run("resources remain references until the owner shares", func(t *testing.T) {
		call(t, "PUT", "/api/nodes/remote/shares/p", "member", `{"expectedVersion":0}`, 403)
		call(t, "PUT", "/api/projects/p/resources", "member", `{"expectedVersion":1,"resources":[{"id":"r","name":"Remote files","kind":"directory","nodeId":"remote","path":"/work"}]}`, 200)
		body := `{"id":"private","title":"Private","context":{"projectId":"p","nodeId":"remote","directory":"/work"}}`
		call(t, "POST", "/api/chats", "member", body, 409)
		if shares := e.NodeShares(model.Actor{ID: "member", Role: model.RoleMember}, "remote"); len(shares) != 0 {
			t.Fatal("resource reference fabricated node sharing", shares)
		}
		call(t, "PUT", "/api/nodes/remote/shares/p", "owner", `{"expectedVersion":0}`, 200)
		call(t, "POST", "/api/chats", "member", body, 200)
		if _, err := e.ProjectMember(context.Background(), model.Actor{ID: "owner", Role: model.RoleOwner}, "p", "member", "remove", 2, []string{"owner", "member"}); err != nil {
			t.Fatal(err)
		}
		call(t, "GET", "/api/projects/p", "member", "", 404)
		call(t, "GET", "/api/chats/private", "member", "", 200)
		before := inputs.Load()
		message := call(t, "POST", "/api/conversations/private/messages", "member", `{"id":"revoked","text":"new work"}`, 202)
		if inputs.Load() != before || message["deliveryState"] != "failed" {
			t.Fatal("revoked node access accepted new work", message)
		}
	})
}

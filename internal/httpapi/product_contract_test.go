package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/wikifs"
)

// api/contract-test.mjs validates these actual HTTP responses with the OpenAPI
// JSON Schemas. Run through npm test in api/; ordinary Go runs skip the export.
func TestProductOpenAPIContract(t *testing.T) {
	capture := os.Getenv("RELAY_API_CONTRACT_CAPTURE")
	if capture == "" {
		t.Skip("run npm test in api/ for OpenAPI validation")
	}
	wikiRoot := t.TempDir()
	if _, err := wikifs.Execute(context.Background(), wikifs.Call{Operation: "init", Root: wikiRoot}); err != nil {
		t.Fatal(err)
	}
	d := model.Data{Projects: []model.Project{{ID: "project", Name: "Project", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1}},
		WikiConfigs: []model.WikiConfig{{ProjectID: "project", Enabled: true, NodeID: "local", Root: wikiRoot}},
	}
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(&d)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "owner", MemberToken: "member"})
	rows := []map[string]any{}
	call := func(method, path, contract, token, body string, status int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s = %d %s", method, path, w.Code, w.Body.String())
		}
		var request any
		if body != "" {
			if err := json.Unmarshal([]byte(body), &request); err != nil {
				t.Fatal(err)
			}
		}
		var response map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, map[string]any{"method": method, "path": contract, "status": status, "request": request, "response": response})
		return response
	}
	call("GET", "/api/workspaces", "/api/workspaces", "member", "", 200)
	call("POST", "/api/workspaces", "/api/workspaces", "member", `{"id":"space","name":"空间","expectedVersion":0}`, 200)
	call("GET", "/api/workspaces/space", "/api/workspaces/{workspaceId}", "member", "", 200)
	call("GET", "/api/workspaces/space/assistant", "/api/workspaces/{workspaceId}/assistant", "member", "", 200)
	call("PUT", "/api/workspaces/space/projects/project", "/api/workspaces/{workspaceId}/projects/{projectId}", "member", `{"pinned":true}`, 200)
	// The project has no node of its own, so its chats run on the control
	// host, which is for the owner only.
	call("POST", "/api/chats", "/api/chats", "member", `{"id":"refused","title":"私人","workspaceId":"space","context":{"projectId":"project"}}`, 403)
	call("POST", "/api/workspaces", "/api/workspaces", "owner", `{"id":"ownerspace","name":"空间","expectedVersion":0}`, 200)
	call("POST", "/api/chats", "/api/chats", "owner", `{"id":"chat","title":"私人","workspaceId":"ownerspace","context":{"projectId":"project"}}`, 200)
	call("GET", "/api/chats", "/api/chats", "owner", "", 200)
	call("GET", "/api/chats/chat", "/api/chats/{chatId}", "member", "", 404)
	call("PATCH", "/api/chats/chat", "/api/chats/{chatId}", "owner", `{"expectedVersion":1,"title":"改名后"}`, 200)
	call("PATCH", "/api/chats/chat", "/api/chats/{chatId}", "owner", `{"expectedVersion":2,"archived":true}`, 200)
	call("GET", "/api/chats?archived=true", "/api/chats", "owner", "", 200)
	call("GET", "/api/projects", "/api/projects", "member", "", 200)
	call("GET", "/api/projects/project/members", "/api/projects/{projectId}/members", "member", "", 200)
	call("GET", "/api/projects/project/resources", "/api/projects/{projectId}/resources", "member", "", 200)
	call("PATCH", "/api/projects/project", "/api/projects/{projectId}", "owner", `{"expectedVersion":1,"name":"Renamed"}`, 200)
	call("PATCH", "/api/projects/project", "/api/projects/{projectId}", "owner", `{"expectedVersion":1,"name":"Conflicting"}`, 409)
	task := call("POST", "/api/projects/project/tasks", "/api/projects/{projectId}/tasks", "member", `{"id":"task","title":"讨论","goal":"确定来源","startMode":"discussion"}`, 200)
	conversation := task["conversationId"].(string)
	call("POST", "/api/projects/project/tasks", "/api/projects/{projectId}/tasks", "member", `{"id":"plan","title":"核对","startMode":"planning"}`, 202)
	call("GET", "/api/projects/project/tasks", "/api/projects/{projectId}/tasks", "member", "", 200)
	call("GET", "/api/projects/project/tasks/task", "/api/projects/{projectId}/tasks/{taskId}", "member", "", 200)
	base := "/api/conversations/" + conversation
	call("GET", base, "/api/conversations/{conversationId}", "member", "", 200)
	message := `{"id":"comment","text":"请看资料","delivery":"discussion_only","mentions":["owner"]}`
	call("POST", base+"/messages/preview", "/api/conversations/{conversationId}/messages/preview", "member", message, 200)
	call("POST", base+"/messages", "/api/conversations/{conversationId}/messages", "member", message, 200)
	call("GET", base+"/messages", "/api/conversations/{conversationId}/messages", "owner", "", 200)
	call("PUT", base+"/follow", "/api/conversations/{conversationId}/follow", "owner", `{"following":true,"readSequence":0}`, 200)
	inbox := call("GET", "/api/inbox", "/api/inbox", "owner", "", 200)
	ids := []string{}
	for _, n := range inbox["notifications"].([]any) {
		ids = append(ids, n.(map[string]any)["id"].(string))
	}
	read, _ := json.Marshal(map[string]any{"ids": ids})
	call("POST", "/api/inbox/read", "/api/inbox/read", "owner", string(read), 200)
	call("GET", "/api/nodes/local/shares", "/api/nodes/{nodeId}/shares", "owner", "", 200)
	call("PUT", "/api/nodes/local/shares/project", "/api/nodes/{nodeId}/shares/{projectId}", "owner", `{"expectedVersion":0}`, 200)
	call("GET", "/api/projects/project/wiki", "/api/projects/{projectId}/wiki", "owner", "", 200)
	call("GET", "/api/projects/project/wiki/pages", "/api/projects/{projectId}/wiki/pages", "owner", "", 200)
	call("GET", "/api/projects/project/wiki/pages?preview=true", "/api/projects/{projectId}/wiki/pages", "member", "", 200)
	call("GET", "/api/projects/project/wiki/page?path=index.md", "/api/projects/{projectId}/wiki/page", "owner", "", 200)
	call("GET", "/api/projects/project/wiki/search?query=wiki", "/api/projects/{projectId}/wiki/search", "owner", "", 200)
	call("GET", "/api/projects/project/wiki/history", "/api/projects/{projectId}/wiki/history", "owner", "", 200)
	call("GET", "/api/state", "/api/state", "member", "", 200)
	out, _ := json.Marshal(rows)
	if err := os.WriteFile(capture, out, 0600); err != nil {
		t.Fatal(err)
	}
}

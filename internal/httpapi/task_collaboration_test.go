package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestGroupSelectionTaskCollaborationAndOptInCards(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "relay-group-task-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "runtime.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var projection, dispatched atomic.Value
	projection.Store(`{"tasks":[],"messages":[{"id":"ai","text":"Original AI reply","kind":"reply","deliveredAt":"2026-11-12T00:00:03Z","channel":{"source":"relay","thread":"group","address":{"entry":"web"}}},{"id":"foreign-ai","text":"Foreign reply","kind":"reply","deliveredAt":"2026-11-12T00:00:03Z","channel":{"source":"relay","thread":"foreign","address":{"entry":"web"}}}]}`)
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/projects/p/tasks":
			io.WriteString(w, projection.Load().(string))
		case "/v1/projects/p/ensure":
			io.WriteString(w, `{"id":"p"}`)
		case "/v1/projects/p/inputs":
			body, _ := io.ReadAll(r.Body)
			dispatched.Store(string(body))
			io.WriteString(w, `{"id":"trigger"}`)
		default:
			http.NotFound(w, r)
		}
	})}
	go runtime.Serve(listener)
	defer runtime.Close()
	bridge := superagent.New(socket)
	data := &model.Data{
		Projects:      []model.Project{{ID: "p", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1}, {ID: "q", OwnerID: "owner", AccessVersion: 1}},
		Conversations: []model.Conversation{{ID: "group", Kind: "project_group", ProjectID: "p"}, {ID: "foreign", Kind: "project_group", ProjectID: "q"}, {ID: "private", Kind: "chat", OwnerID: "owner"}},
	}
	for i, id := range []string{"one", "two", "unselected"} {
		data.DiscussionMessages = append(data.DiscussionMessages, model.DiscussionMessage{DiscussionInput: model.DiscussionInput{ID: id, Text: "Original " + id, Delivery: "discussion_only"}, ConversationID: "group", ActorID: "member", Sequence: i + 1, Effect: "discussion_only", DeliveryState: "saved", CreatedAt: time.Date(2026, 11, 12, 0, 0, i, 0, time.UTC)})
	}
	st := store.NewMemory(data)
	e, err := engine.New(context.Background(), engine.Config{Store: st, Superagent: bridge})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "owner", MemberToken: "member", Superagent: bridge})
	defer s.Close()
	call := func(method, path, actor, body string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, "/api"+path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+actor)
		res := httptest.NewRecorder()
		s.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, res.Code, res.Body.String())
		}
		var value map[string]any
		json.Unmarshal(res.Body.Bytes(), &value)
		return value
	}
	create := `{"id":"selected","title":"Selected task","goal":"Handle the selected messages","participants":["owner"],"syncToGroup":false,"source":{"conversationId":"group","messageIds":["two","one"],"replyIds":["ai"]}}`
	created := call("POST", "/projects/p/tasks", "owner", create, 200)
	call("POST", "/projects/p/tasks", "owner", create, 200)
	entry := created["entry"].(map[string]any)
	source := entry["messageSource"].(map[string]any)["messages"].([]any)
	if len(source) != 3 || source[0].(map[string]any)["text"] != "Original one" || source[0].(map[string]any)["actorId"] != "member" || source[2].(map[string]any)["text"] != "Original AI reply" {
		t.Fatal(source)
	}
	call("GET", "/projects/p/tasks/selected", "member", "", 200) // A non-participant still has project visibility.
	group := call("GET", "/conversations/group/messages", "member", "", 200)
	if len(group["taskUpdates"].([]any)) != 0 || len(group["messages"].([]any)) != 3 {
		t.Fatal("creation changed the group or synced without opt-in", group)
	}
	for _, invalid := range []string{
		`{"id":"bad","title":"bad","goal":"bad","source":{"conversationId":"private","messageIds":["one"]}}`,
		`{"id":"bad","title":"bad","goal":"bad","source":{"conversationId":"foreign","messageIds":["one"]}}`,
		`{"id":"bad","title":"bad","goal":"bad","source":{"conversationId":"group","messageIds":["missing"]}}`,
		`{"id":"bad","title":"bad","goal":"bad","source":{"conversationId":"group","messageIds":[],"replyIds":["foreign-ai"]}}`,
	} {
		call("POST", "/projects/p/tasks", "owner", invalid, 404)
	}
	call("POST", "/projects/p/tasks", "owner", `{"id":"bad","title":"bad","goal":"bad","participants":["outsider"]}`, 400)
	call("POST", "/projects/p/tasks", "owner", `{"id":"bad","title":"bad","goal":"bad","messageSource":{"conversationId":"group","messages":[]}}`, 400)
	change := `{"version":1,"participants":["member"],"syncToGroup":true}`
	configured := call("PATCH", "/projects/p/tasks/selected/collaboration", "member", change, 200)
	call("PATCH", "/projects/p/tasks/selected/collaboration", "member", change, 200)
	if configured["version"] != float64(1) || configured["collaborationVersion"] != float64(2) {
		t.Fatal("collaboration changed the execution version", configured)
	}
	call("PATCH", "/projects/p/tasks/selected/collaboration", "owner", `{"version":1,"participants":[],"syncToGroup":false}`, 409)
	call("PATCH", "/projects/p/tasks/selected/collaboration", "owner", `{}`, 400)
	group = call("GET", "/conversations/group/messages", "member", "", 200)
	if cards := group["taskUpdates"].([]any); len(cards) != 1 || cards[0].(map[string]any)["status"] != "讨论中" {
		t.Fatal(cards)
	}
	conversation := created["conversationId"].(string)
	observerTask := call("POST", "/projects/p/tasks", "owner", `{"id":"member-only","title":"Member work","goal":"Discuss","participants":["member"]}`, 200)
	observerConversation := observerTask["conversationId"].(string)
	call("POST", "/conversations/"+observerConversation+"/messages", "member", `{"id":"notice","text":"Participant update","delivery":"discussion_only"}`, 200)
	call("GET", "/projects/p/tasks/member-only", "owner", "", 200)
	inbox := call("GET", "/inbox", "owner", "", 200)
	inboxJSON, _ := json.Marshal(inbox)
	if strings.Contains(string(inboxJSON), "Participant update") {
		t.Fatal("viewing or creating a task made an unselected person a follower")
	}
	call("POST", "/conversations/"+conversation+"/messages", "member", `{"id":"comment","text":"TASK COMMENT MUST NOT SYNC","delivery":"discussion_only"}`, 200)
	call("POST", "/projects/p/tasks/selected/dispatch", "member", `{"version":1}`, 200)
	if !strings.Contains(dispatched.Load().(string), "part=source_messages") {
		t.Fatal("selected sources were omitted from Router input", dispatched.Load())
	}
	projection.Store(`{"tasks":[{"id":"ticket","primaryTriggerIds":["trigger"],"ended":{"by":"worker","outcome":"completed"},"executionStop":{"state":"stopped"},"report":{"summary":"Finished result"}}],"messages":[]}`)
	group = call("GET", "/conversations/group/messages", "owner", "", 200)
	card := group["taskUpdates"].([]any)[0].(map[string]any)
	if card["status"] != "已完成" || card["summary"] != "Finished result" {
		t.Fatal(card)
	}
	encoded, _ := json.Marshal(group)
	if strings.Contains(string(encoded), "TASK COMMENT MUST NOT SYNC") {
		t.Fatal("task comments leaked into normal group chat")
	}
	call("PATCH", "/projects/p/tasks/selected/collaboration", "owner", `{"version":2,"participants":["member"],"syncToGroup":false}`, 200)
	group = call("GET", "/conversations/group/messages", "owner", "", 200)
	if len(group["taskUpdates"].([]any)) != 0 {
		t.Fatal("disabled sync left a task card")
	}
	selected, err := e.ProjectTaskMessageSource("p", "selected", 0, 1)
	if err != nil || selected.(map[string]any)["hasMore"] != true {
		t.Fatal(selected, err)
	}
	saved, _ := st.Load(context.Background())
	for _, follow := range saved.ConversationFollows {
		if follow.ConversationID == conversation && follow.ActorID == "owner" && follow.Following {
			t.Fatal("removed automatic participant still receives updates", follow)
		}
	}
}

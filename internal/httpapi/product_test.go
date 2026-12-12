package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
)

func TestProductPersonalSpacesAndHumanDiscussion(t *testing.T) {
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "alpha", Name: "Alpha"}}})
	e, err := engine.New(context.Background(), engine.Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "owner", MemberToken: "member"})
	call := func(method, path, actor, body string, status int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, "/api"+path, bytes.NewBufferString(body))
		r.Header.Set("Authorization", "Bearer "+actor)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s = %d %s", method, path, w.Code, w.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	spaces := call("GET", "/workspaces", "member", "", 200)["workspaces"].([]any)
	space := spaces[0].(map[string]any)
	id := space["id"].(string)
	assistant := space["assistantId"].(string)
	call("GET", "/conversations/"+assistant, "owner", "", 404)
	call("GET", "/workspaces/"+id+"/assistant", "owner", "", 404)
	call("POST", "/workspaces", "member", `{"id":"second","name":"第二空间","expectedVersion":0}`, 200)
	call("POST", "/workspaces", "owner", `{"id":"owner-space","name":"所有者空间","expectedVersion":0}`, 200)
	call("POST", "/chats", "owner", `{"id":"chat-one","title":"小工作","workspaceId":"owner-space","context":{}}`, 200)
	call("GET", "/chats/chat-one", "member", "", 404)
	call("POST", "/chats", "owner", `{"id":"project-context","title":"个人项目小工作","workspaceId":"owner-space","context":{"projectId":"alpha"}}`, 200)
	call("GET", "/chats/project-context", "member", "", 404)
	call("GET", "/conversations/project-context/messages", "member", "", 404)
	call("POST", "/chats", "owner", `{"id":"shared-chat","title":"未授权场景","projectId":"alpha"}`, 400)
	// The control host is the owner's node: a member cannot start a personal chat there, nor reuse the owner's chat ID.
	call("POST", "/chats", "member", `{"id":"chat-one","title":"同名不能盗用","context":{}}`, 403)
	call("POST", "/chats", "member", `{"id":"member-local","title":"控制主机","workspaceId":"second","context":{"nodeId":"local","directory":"/tmp"}}`, 403)
	task := call("POST", "/projects/alpha/tasks", "member", `{"id":"discuss","title":"共同方案","goal":"确定需求"}`, 200)
	conversation := task["conversationId"].(string)
	message := `{"id":"one","text":"先讨论数据来源","delivery":"auto"}`
	saved := call("POST", "/conversations/"+conversation+"/messages", "owner", message, 200)
	if saved["effect"] != "discussion_only" || saved["deliveryState"] != "saved" {
		t.Fatal(saved)
	}
	call("POST", "/conversations/"+conversation+"/messages", "owner", message, 200)
	call("POST", "/conversations/"+conversation+"/messages", "member", message, 409)
	call("POST", "/conversations/"+conversation+"/messages", "member", `{"id":"two","text":"我补充一下","replyTo":"one","mentions":["owner"]}`, 200)
	page := call("GET", "/conversations/"+conversation+"/messages?limit=1", "member", "", 200)
	if page["hasMore"] != true || page["next"] != float64(1) {
		t.Fatal(page)
	}
	updated := call("GET", "/conversations/"+conversation+"/messages?after=2&refresh=one&refresh=two", "member", "", 200)
	if len(updated["messages"].([]any)) != 0 || len(updated["updates"].([]any)) != 2 || updated["next"] != float64(2) {
		t.Fatal("receipt refresh must not replay history or move the new-message cursor", updated)
	}
	call("GET", "/conversations/"+conversation+"/messages?after=2"+strings.Repeat("&refresh=one", 101), "member", "", 400)
	call("GET", "/conversations/project-context/messages?refresh=one", "member", "", 404)
	call("POST", "/conversations/"+conversation+"/messages", "member", `{"id":"three","text":"x","replyTo":"missing"}`, 400)
	call("POST", "/conversations/"+conversation+"/messages/preview", "member", `{"id":"preview","text":"执行","delivery":"ai"}`, 409)
	call("PUT", "/projects/alpha/members", "owner", `{"expectedVersion":0,"members":[]}`, 200)
	call("GET", "/projects/alpha/tasks", "member", "", 404)
	call("GET", "/conversations/"+conversation+"/messages", "member", "", 404)
	call("POST", "/api/invalid", "member", "{}", 404)
	state := call("GET", "/state", "member", "", 200)
	if len(state["projects"].([]any)) != 0 {
		t.Fatal("project leaked after membership removed", state["projects"])
	}
	data, _ := st.Load(context.Background())
	if len(data.Tasks) != 0 || len(data.DiscussionMessages) != 2 {
		t.Fatal("discussion started execution or duplicated messages")
	}
}

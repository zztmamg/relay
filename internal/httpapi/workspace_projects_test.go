package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
)

func TestWorkspaceProjectBridge(t *testing.T) {
	ctx := context.Background()
	e, err := engine.New(ctx, engine.Config{Store: store.NewMemory(&model.Data{
		Projects: []model.Project{{ID: "bad", Name: "未配置", OwnerID: "owner", AccessVersion: 1}, {ID: "other", Name: "不相关", OwnerID: "owner", AccessVersion: 1, Path: "/other"}},
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerID: "owner", MemberID: "member", OwnerToken: "fixture-owner", MemberToken: "fixture-member"})
	defer s.Close()
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	member := model.Actor{ID: "member", Role: model.RoleMember}
	path := func(actor model.Actor, id string) string {
		t.Helper()
		space, err := e.SaveWorkspace(ctx, actor, id, id, 0)
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.Conversation(actor, space.AssistantID)
		if err != nil {
			t.Fatal(err)
		}
		return "/v1/workspace-projects?" + url.Values{"actor": {actor.ID}, "conversation": {c.ID}, "session": {c.SessionID}}.Encode()
	}
	a, b, m := path(owner, "space-a"), path(owner, "space-b"), path(member, "space-m")
	for _, ref := range [][2]string{{"space-a", "bad"}, {"space-b", "other"}} {
		if _, err := e.WorkspaceProjects(ctx, owner, ref[0], ref[1], false, false); err != nil {
			t.Fatal(err)
		}
	}
	call := func(method, path, body string, code int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		s.superagentPlatform(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != code {
			t.Fatalf("got %d expected %d %s", rec.Code, code, rec.Body.String())
		}
		return rec.Body.String()
	}
	data := `{"id":"docs","name":"手册","directory":"/work/docs"}`
	for i := 0; i < 2; i++ {
		call("POST", a, data, 200)
	}
	call("POST", a, `{"id":"other","name":"another"}`, 409)
	call("POST", a, `{"id":"foo","name":"foo","workspaceId":"space-b"}`, 400)
	call("POST", m, data, 403)
	call("GET", strings.Replace(a, "actor=owner", "actor=member", 1), "", 404)
	call("GET", strings.Replace(a, "session=", "session=stale-", 1), "", 404)
	var rows struct {
		Projects []struct {
			ID             string
			NeedsDirectory bool
		}
	}
	if err := json.Unmarshal([]byte(call("GET", a, "", 200)), &rows); err != nil || len(rows.Projects) != 2 || rows.Projects[0].ID != "bad" || !rows.Projects[0].NeedsDirectory || rows.Projects[1].ID != "docs" || rows.Projects[1].NeedsDirectory {
		t.Fatal(rows, err)
	}
	if strings.Contains(call("GET", b, "", 200), "手册") {
		t.Fatal("another workspace saw the project")
	}
	if _, err := e.WorkspaceProjects(ctx, owner, "space-a", "docs", false, true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(call("GET", a, "", 200), "手册") {
		t.Fatal("unlinked project still available")
	}
	r := httptest.NewRequest("POST", a, strings.NewReader(data))
	r.Header.Set("Authorization", "Bearer fixture-owner")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	if rec.Code == http.StatusOK {
		t.Fatal("private endpoint reachable via web")
	}
}

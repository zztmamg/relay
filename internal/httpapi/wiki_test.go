package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
)

// The Wiki over HTTP: an administrator turns it on, members read, search and
// see history; only an administrator undoes a change; outsiders see nothing.
func TestWikiPagesHistoryAndUndo(t *testing.T) {
	root := filepath.Join(t.TempDir(), "wiki")
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(&model.Data{
		Projects: []model.Project{{ID: "p", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1}, {ID: "mine", OwnerID: "member", NodeID: "member-node", AccessVersion: 1}},
		// Left by the previous Wiki implementation.
		KnowledgeConfigs:       []model.KnowledgeConfig{{ProjectID: "p", Enabled: true, NodeID: "local", Root: root}},
		LegacyKnowledgeSources: json.RawMessage(`[{"id":"S1","project_id":"p","kind":"explicit_archive","text":"以前保存的结论","created_at":"2026-11-10T00:00:00Z"},{"id":"S2","project_id":"p","kind":"task_record","text":"自动快照"},{"id":"S3","project_id":"other","kind":"explicit_archive","text":"别的项目"}]`),
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "o", MemberToken: "m", OwnerID: "owner", MemberID: "member"})
	call := func(token, method, path, body string) (int, map[string]any) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	// The earlier location carries over; the directory is not a repository
	// until an administrator saves the settings once.
	if code, out := call("m", "GET", "/api/projects/p/wiki", ""); code != 200 || out["enabled"] != true || out["directory"] != root || out["canManage"] != false {
		t.Fatal(code, out)
	}
	if code, _ := call("m", "GET", "/api/projects/p/wiki/pages", ""); code == 200 {
		t.Fatal("pages listed before the directory was prepared")
	}
	config := `{"enabled":true,"nodeId":"local","directory":"` + root + `"}`
	if code, _ := call("m", "PUT", "/api/projects/p/wiki/config", config); code != 403 {
		t.Fatal("member configured the Wiki", code)
	}
	if code, out := call("o", "PUT", "/api/projects/p/wiki/config", `{"enabled":true,"nodeId":"local","directory":"relative"}`); code == 200 {
		t.Fatal("relative directory accepted", out)
	}
	if code, out := call("o", "PUT", "/api/projects/p/wiki/config", config); code != 200 || out["enabled"] != true {
		t.Fatal(code, out)
	}
	// Only this project's manually saved message was imported, once.
	for i := 0; i < 2; i++ {
		notes, _ := filepath.Glob(filepath.Join(root, "inbox", "*.md"))
		if len(notes) != 1 {
			t.Fatal("imported notes", notes)
		}
		if body, _ := os.ReadFile(notes[0]); !strings.Contains(string(body), "以前保存的结论") {
			t.Fatal(string(body))
		}
		if code, _ := call("o", "PUT", "/api/projects/p/wiki/config", config); code != 200 {
			t.Fatal(code)
		}
	}
	// Someone edits the directory outside Relay, as with Obsidian.
	if err := os.WriteFile(filepath.Join(root, "deploy.md"), []byte("# 部署\n\n生产用 systemd 管理。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := call("m", "GET", "/api/projects/p/wiki/pages?preview=true", ""); code != 200 || len(out["pages"].([]any)) != 3 {
		t.Fatal("preview", code, out)
	}
	if code, _ := call("m", "GET", "/api/projects/other/wiki/pages?preview=true", ""); code != 404 {
		t.Fatal("outsider previewed pages", code)
	}
	code, out := call("m", "GET", "/api/projects/p/wiki/pages", "")
	if code != 200 || len(out["pages"].([]any)) != 3 {
		t.Fatal(code, out)
	}
	if code, out := call("m", "GET", "/api/projects/p/wiki/page?path=deploy.md", ""); code != 200 || !strings.Contains(out["body"].(string), "systemd") {
		t.Fatal(code, out)
	}
	if code, out := call("m", "GET", "/api/projects/p/wiki/page?path=../../etc/passwd", ""); code != 409 || !strings.Contains(out["error"].(string), "相对路径") {
		t.Fatal("read outside the Wiki", code, out)
	}
	if code, _ := call("m", "GET", "/api/projects/p/wiki/page?path=missing.md", ""); code != 404 {
		t.Fatal("missing page", code)
	}
	if code, out := call("m", "GET", "/api/projects/p/wiki/search?query=SYSTEMD", ""); code != 200 || len(out["hits"].([]any)) != 1 {
		t.Fatal(code, out)
	}
	code, out = call("m", "GET", "/api/projects/p/wiki/history", "")
	if code != 200 || len(out["changes"].([]any)) != 3 {
		t.Fatal(code, out)
	}
	commit := out["changes"].([]any)[0].(map[string]any)["commit"].(string)
	if code, out := call("m", "GET", "/api/projects/p/wiki/change?commit="+commit, ""); code != 200 || !strings.Contains(out["body"].(string), "+生产用 systemd 管理。") {
		t.Fatal(code, out)
	}
	if code, _ := call("m", "POST", "/api/projects/p/wiki/revert", `{"commit":"`+commit+`"}`); code != 403 {
		t.Fatal("member undid a change", code)
	}
	if code, out := call("o", "POST", "/api/projects/p/wiki/revert", `{"commit":"`+commit+`"}`); code != 200 {
		t.Fatal(code, out)
	}
	if _, err := os.Stat(filepath.Join(root, "deploy.md")); !os.IsNotExist(err) {
		t.Fatal("undo left the page in place")
	}
	if _, out := call("m", "GET", "/api/projects/p/wiki/history", ""); len(out["changes"].([]any)) != 4 {
		t.Fatal("undo is not a new entry in history", out)
	}
	// Turning the Wiki off keeps the files.
	if code, _ := call("o", "PUT", "/api/projects/p/wiki/config", `{"enabled":false,"nodeId":"","directory":""}`); code != 200 {
		t.Fatal(code)
	}
	if _, err := os.Stat(filepath.Join(root, "index.md")); err != nil {
		t.Fatal("disabling removed files", err)
	}
	// A member who administers their own project still cannot put its Wiki
	// on the control host, nor on a node the project does not use.
	for _, node := range []string{"local", "elsewhere"} {
		body := `{"enabled":true,"nodeId":"` + node + `","directory":"` + filepath.Join(t.TempDir(), "w") + `"}`
		if code, out := call("m", "PUT", "/api/projects/mine/wiki/config", body); code != 403 {
			t.Fatal("member placed a Wiki on", node, code, out)
		}
	}
	// A project the caller cannot see.
	if code, _ := call("m", "GET", "/api/projects/other/wiki", ""); code != 404 {
		t.Fatal(code)
	}
}

package localconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relay/internal/model"
)

func TestMCPConfigSecretsBindingAndVersionRevocation(t *testing.T) {
	dir := t.TempDir()
	if err := WritePrivate(filepath.Join(dir, "connections.json"), Data{}); err != nil {
		t.Fatal(err)
	}
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	owner := model.Actor{Role: model.RoleOwner}
	config := MCPServer{ProjectID: "project", ID: "tool", Name: "Project docs", URL: "https://example.invalid/mcp", Enabled: true, SecretHeaders: map[string]string{"Authorization": "Bearer fixture-secret"}}
	if store.SaveMCP(model.Actor{Role: model.RoleMember}, config) == nil {
		t.Fatal("member configured resource")
	}
	if err := store.SaveMCP(owner, config); err != nil {
		t.Fatal(err)
	}
	view := store.MCPView("project")[0]
	b, _ := json.Marshal(store.Public())
	if strings.Contains(string(b), "fixture-secret") || strings.Contains(string(b), "Authorization") || !view.HasSecret {
		t.Fatal("public configuration leaked authentication")
	}
	if !store.MCPAllowed("project", "tool", view.Revision, "worker") || store.MCPAllowed("project", "tool", view.Revision, "manager") || store.MCPAllowed("other", "tool", view.Revision, "worker") {
		t.Fatal("project/role boundary failed")
	}
	config.SecretHeaders = nil
	if err := store.SaveMCP(owner, config); err != nil {
		t.Fatal(err)
	}
	if store.MCPAllowed("project", "tool", view.Revision, "worker") || !store.MCPView("project")[0].HasSecret {
		t.Fatal("update lost secret or retained old grant")
	}
	config.SecretHeaders = map[string]string{}
	if err := store.SaveMCP(owner, config); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.MCPView("project")[0].HasSecret {
		t.Fatal("explicit secret removal lost after restart")
	}
	st, _ := os.Stat(filepath.Join(dir, "connections.json"))
	if st.Mode().Perm() != 0600 {
		t.Fatal("private config mode")
	}
	if err := reopened.DeleteMCP(owner, "project", "tool"); err != nil {
		t.Fatal(err)
	}
	if len(reopened.MCPSnapshot([]string{"project"})) != 0 {
		t.Fatal("deleted server still bound")
	}
}

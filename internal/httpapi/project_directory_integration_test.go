package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relay/internal/engine"
	"relay/internal/execnode"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
)

func TestProjectDirectoryNodeIntegration(t *testing.T) {
	host, root, binary := os.Getenv("RELAY_DSH_TEST_SSH"), os.Getenv("RELAY_DSH_TEST_REMOTE_ROOT"), os.Getenv("RELAY_WIKI_TEST_BINARY")
	if host == "" {
		t.Skip("requires an isolated SSH node and root")
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(binary) {
		t.Fatal("absolute isolated paths required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	ssh := func(command string) {
		t.Helper()
		out, err := exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=15", host, command).CombinedOutput()
		if err != nil {
			t.Fatalf("SSH: %s %v", out, err)
		}
	}
	configDir := t.TempDir()
	nodeRoot := filepath.Join(root, "directory-"+filepath.Base(configDir))
	ssh("mkdir -p -- " + quote(nodeRoot))
	body, _ := json.Marshal(map[string]any{"nodes": []localconfig.Node{{ID: "directory-node", SSHHost: host, Binary: binary, ProjectRoot: nodeRoot}}, "providers": map[string]any{}})
	if err := os.WriteFile(filepath.Join(configDir, "connections.json"), body, 0600); err != nil {
		t.Fatal(err)
	}
	connections, err := localconfig.Open(configDir)
	if err != nil {
		t.Fatal(err)
	}
	// No DSH or legacy model runner is configured: project registration itself
	// must be usable without invoking an Agent or checking native model setup.
	e, err := engine.New(ctx, engine.Config{Store: store.NewMemory(nil), Connections: connections, Nodes: execnode.New(connections, nil)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{Connections: connections, OwnerToken: "fixture-owner"})
	payload := map[string]any{"request_id": "new-directory", "workspace_only": true, "name": "节点上的无仓库项目", "node_id": "directory-node"}
	call := func() *httptest.ResponseRecorder {
		body, _ := json.Marshal(model.Command{Type: "project.initialize", Payload: payload})
		r := httptest.NewRequest("POST", "/api/commands", bytes.NewReader(body)).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer fixture-owner")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	first := call()
	if first.Code != 200 {
		t.Fatal(first.Code, first.Body.String())
	}
	retry := call()
	if retry.Code != 200 || first.Body.String() != retry.Body.String() {
		t.Fatal("changed retry", retry.Body.String())
	}
	state, _ := e.State(model.Actor{ID: "owner", Role: model.RoleOwner})
	if len(state.Projects) != 1 || !state.Projects[0].WorkspaceOnly || len(state.Tasks)+len(state.Agents) != 0 {
		t.Fatal("project registration created execution")
	}
	project := state.Projects[0]
	ssh("test -d " + quote(project.Path) + " && test ! -e " + quote(filepath.Join(project.Path, ".git")))
	if _, err := os.Stat(project.Path); !os.IsNotExist(err) {
		t.Fatal("remote directory exists on control host", err)
	}
	// Import the existing directory using another stable request. It must reuse
	// the registered project and leave its actual files in place.
	payload["request_id"], payload["existing_path"] = "import-directory", project.Path
	if response := call(); response.Code != 200 {
		t.Fatal("import", response.Body.String())
	}
	state, _ = e.State(model.Actor{ID: "owner", Role: model.RoleOwner})
	if len(state.Projects) != 1 {
		t.Fatal("duplicate project for same directory")
	}
	t.Logf("Verified actual new/imported node directory without Git or Agent: %s %s", host, project.Path)
}

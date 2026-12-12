package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
)

func TestProductProjectDirectories(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	nodes, err := localconfig.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []localconfig.Node{
		{ID: "remote", Name: "remote", SSHHost: "demo.invalid", OwnerID: "owner", ProjectRoot: "/work"},
		{ID: "manual", Name: "manual", SSHHost: "manual.invalid", OwnerID: "owner"},
	} {
		if err = nodes.SaveNode(n); err != nil {
			t.Fatal(err)
		}
	}
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	member := model.Actor{ID: "alice", Role: model.RoleMember}
	data := model.Data{Projects: []model.Project{{ID: "legacy", Name: "Example", OwnerID: "owner", AccessVersion: 1, NodeID: "local", Admins: []string{"alice"}, Members: []string{"alice"}}}}
	e, err := New(ctx, Config{Store: store.NewMemory(&data), Connections: nodes})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	_, err = e.SaveWorkspace(ctx, owner, "a", "工作", 0)
	if err != nil {
		t.Fatal(err)
	}
	create := func(id, node, dir string) (model.Project, error) {
		return e.CreateProductProject(ctx, owner, ProductProjectInput{ID: id, Name: "测试", WorkspaceID: "a", NodeID: node, Directory: dir})
	}
	first, err := create("one", "", "")
	if err != nil || first.Path != filepath.Join(home, ".local/share/relay/projects/one") {
		t.Fatalf("default: %+v %v", first, err)
	}
	again, err := create("one", "", "")
	if err != nil || !again.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("retry: %+v %v", again, err)
	}
	e.data.Settings.LocalProjectRoot = "/local"
	for _, tc := range []struct{ id, node, dir, want string }{
		{"two", "local", "", "/local/two"},
		{"three", "remote", "", "/work/three"},
		{"four", "manual", "/other/work", "/other/work"},
		{"five", "manual", "", ""},
		{"six", "not-configured", "/work", ""},
		{"seven", "local", "relative", ""},
		{"eight", "local", "/", ""},
		{"-bad-id", "local", "/work", ""},
		{"_bad-id", "local", "/work", ""},
	} {
		p, err := create(tc.id, tc.node, tc.dir)
		if p.Path != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("create %s: %+v %v", tc.id, p, err)
		}
	}
	if projects, err := e.WorkspaceProjects(ctx, owner, "a", "", false, false); err != nil || len(projects) != 4 {
		t.Fatal("unexpected associations", projects, err)
	}
	dir := "/already/there"
	patch := ProductProjectUpdate{ExpectedVersion: 1, Directory: &dir}
	if _, err = e.UpdateProductProject(ctx, member, "legacy", patch); !errors.Is(err, ErrForbidden) {
		t.Fatal("admin redirected an execution root", err)
	}
	p, err := e.UpdateProductProject(ctx, owner, "legacy", patch)
	if err != nil || p.Path != dir || p.AccessVersion != 2 {
		t.Fatal("repair", p, err)
	}
	patch.ExpectedVersion = 2
	if _, err = e.UpdateProductProject(ctx, owner, "legacy", patch); !errors.Is(err, ErrConflict) {
		t.Fatal("replaced existing path", err)
	}
}

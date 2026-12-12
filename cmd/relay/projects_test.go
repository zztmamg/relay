package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"relay/internal/engine"
	"strings"
	"testing"
)

func TestProjectCommand(t *testing.T) {
	var out, warnings bytes.Buffer
	var sent []engine.ProductProjectInput
	many := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing identity")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/workspaces":
			if many {
				fmt.Fprint(w, `{"workspaces":[{"id":"one"},{"id":"two"}]}`)
			} else {
				fmt.Fprint(w, `{"workspaces":[{"id":"one"}]}`)
			}
		case "POST /api/projects":
			var in engine.ProductProjectInput
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			sent = append(sent, in)
			if in.Name == "redirect" {
				http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"id": in.ID, "path": "/work/project", "name": in.Name, "node_id": in.NodeID})
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	t.Setenv("RELAY_URL", srv.URL)
	t.Setenv("RELAY_OWNER_TOKEN", "fixture")
	run := func(extra ...string) error {
		out.Reset()
		warnings.Reset()
		return projectCommand(context.Background(), append([]string{"create"}, extra...), &out, &warnings)
	}
	if err := run("--name", "手册", "--id", "docs"); err != nil || len(sent) != 1 || sent[0].WorkspaceID != "one" || sent[0].Directory != "" || !strings.Contains(out.String(), "docs") {
		t.Fatal(err, sent, out.String())
	}
	many = true
	if err := run("--name", "手册"); err == nil || len(sent) != 1 || !strings.Contains(warnings.String(), "two") {
		t.Fatal(err, sent, warnings.String())
	}
	if err := run("--name", "beta", "--workspace", "two", "--node", "other", "--directory", "/existing"); err != nil || len(sent) != 2 || sent[1].ID == "" || sent[1].WorkspaceID != "two" || sent[1].NodeID != "other" || sent[1].Directory != "/existing" {
		t.Fatal(err, sent)
	}
	if err := run("--name", "redirect", "--workspace", "two"); err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatal(err)
	}
	t.Setenv("RELAY_URL", "http://work.example")
	if err := run("--name", "private", "--workspace", "two"); err == nil {
		t.Fatal("accepted insecure non-local URL")
	}
}

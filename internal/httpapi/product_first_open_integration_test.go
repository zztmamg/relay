//go:build linux || darwin

package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"relay/internal/model"
)

// First reads are deliberately not retried. A retry can hide a race between
// Router creation and the first read of its persistent session.
func TestSuperagentProjectFirstOpenIntegration(t *testing.T) {
	f := newRuntimeFixture(t)
	const owner = "fixture-owner"
	const projectCount, batchSize, readers = 20, 4, 4
	type project struct{ id, conversation string }
	projects := make([]project, projectCount)
	for i := range projects {
		id := fmt.Sprintf("first-%02d", i)
		input := map[string]string{"id": id, "name": "First open " + id}
		reply := f.api("POST", "/api/projects", owner, input, 200)
		var p model.Project
		root := filepath.Join(f.dir, "projects", id)
		if err := json.Unmarshal(reply.Body.Bytes(), &p); err != nil || p.ID != id || p.NodeID != "local" || p.Path != root {
			t.Fatalf("%s: default project directory not resolved: %s (%v)", id, reply.Body, err)
		}
		// Open settings first for half the projects. The others go directly
		// to the assistant without any prior runtime binding.
		if i%2 == 0 {
			var settings struct {
				Project struct{ ID, NodeID, SourceDirectory, Directory string }
			}
			reply := f.api("GET", "/api/superagent/projects/"+id, owner, nil, 200)
			if err := json.Unmarshal(reply.Body.Bytes(), &settings); err != nil || settings.Project.ID != id || settings.Project.NodeID != p.NodeID ||
				settings.Project.SourceDirectory != root || settings.Project.Directory != filepath.Join(root, ".relay", "tasks") {
				t.Fatalf("%s: settings failed before opening assistant: %s (%v)", id, reply.Body, err)
			}
		}
		projects[i].id = id
	}
	assertNoPrompts := func() {
		t.Helper()
		if trace, err := os.ReadFile(f.requestTrace); err != nil && !os.IsNotExist(err) || len(trace) != 0 {
			t.Fatal("reading settings or opening an assistant invoked a model", err)
		}
	}
	assertNoPrompts()
	for i, p := range projects {
		reply := f.api("GET", "/api/projects/"+p.id+"/assistant", owner, nil, 200)
		var c model.Conversation
		if err := json.Unmarshal(reply.Body.Bytes(), &c); err != nil || c.ID == "" || c.ProjectID != p.id || c.Kind != "project_assistant" {
			t.Fatalf("%s: missing assistant: %s (%v)", p.id, reply.Body, err)
		}
		projects[i].conversation = c.ID
	}
	open := func(p project) error {
		req := httptest.NewRequest("GET", "/api/conversations/"+p.conversation+"/session?after=-1&limit=100", nil).WithContext(f.ctx)
		req.Header.Set("Authorization", "Bearer "+owner)
		response := httptest.NewRecorder()
		f.server.ServeHTTP(response, req)
		if response.Code != 200 {
			return fmt.Errorf("%s: HTTP %d %s", p.id, response.Code, response.Body)
		}
		var page struct {
			SessionID string
			Events    []json.RawMessage
			NextAfter *int
		}
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || page.SessionID != "relay-router-"+p.id || page.Events == nil || page.NextAfter == nil {
			return fmt.Errorf("%s: unexpected first page %s (%v)", p.id, response.Body, err)
		}
		return nil
	}
	openConcurrently := func(phase string) {
		t.Helper()
		for offset := 0; offset < len(projects); offset += batchSize {
			var group sync.WaitGroup
			start := make(chan struct{})
			for _, p := range projects[offset:min(offset+batchSize, len(projects))] {
				for range readers {
					group.Go(func() {
						<-start
						if err := open(p); err != nil {
							t.Errorf("%s: %v", phase, err)
						}
					})
				}
			}
			close(start)
			group.Wait()
		}
		assertNoPrompts()
	}
	checkCatalog := func(phase string) {
		t.Helper()
		for _, p := range projects {
			var catalog struct {
				RuntimeStatus string
				Runtime       struct {
					Sessions []struct{ Role, SessionID string }
				}
			}
			reply := f.api("GET", "/api/projects/"+p.id+"/sessions", owner, nil, 200)
			if err := json.Unmarshal(reply.Body.Bytes(), &catalog); err != nil || catalog.RuntimeStatus != "available" || len(catalog.Runtime.Sessions) != 1 ||
				catalog.Runtime.Sessions[0].Role != "router" || catalog.Runtime.Sessions[0].SessionID != "relay-router-"+p.id {
				t.Errorf("%s: %s: expected one stable Router: %s (%v)", phase, p.id, reply.Body, err)
			}
		}
	}
	openConcurrently("first open")
	checkCatalog("first open")
	f.stop()
	f.start()
	// Check before opening the assistant can re-create a missing binding.
	checkCatalog("after restart")
	openConcurrently("after restart")
	checkCatalog("after reopening")
	f.stop()
	assertNoPrompts()
}

package httpapi

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
)

func TestRuntimeResourceStreamRechecksMembershipAndDeduplicates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	e, err := engine.New(ctx, engine.Config{Store: store.NewMemory(&model.Data{Projects: []model.Project{
		{ID: "shared", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1},
		{ID: "private", OwnerID: "owner", AccessVersion: 1},
	}})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	api := New(e, Config{OwnerToken: "owner", MemberToken: "member"})
	srv := httptest.NewServer(api)
	defer srv.Close()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer member")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	reader := bufio.NewReader(res.Body)
	read := func() string {
		t.Helper()
		var text strings.Builder
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if line == "\n" {
				return text.String()
			}
			text.WriteString(line)
		}
	}
	read() // initial revision, never model work
	// A hint for a project the member cannot see produces no frame at all, so
	// the first frame after both hints must be the shared project's.
	if err := api.publishRuntimeResources("private", "one"); err != nil {
		t.Fatal(err)
	}
	if err := api.publishRuntimeResources("shared", "two"); err != nil {
		t.Fatal(err)
	}
	if frame := read(); strings.Contains(frame, "private") || !strings.Contains(frame, `"projects":["shared"]`) {
		t.Fatal(frame)
	}
	// Hints are wake-ups, not records: they must not write the aggregate.
	before, _ := e.State(model.Actor{ID: "member"})
	for i := 0; i < 3; i++ {
		if err := api.publishRuntimeResources("shared", "two"); err != nil {
			t.Fatal(err)
		}
		read()
	}
	after, _ := e.State(model.Actor{ID: "member"})
	if before.Revision != after.Revision {
		t.Fatal("a refresh hint wrote the aggregate")
	}
	if err := api.publishRuntimeResources("missing", "x"); err == nil {
		t.Fatal("hint for an unknown project was accepted")
	}
	if _, err := e.ProjectMembers(ctx, model.Actor{ID: "owner", Role: model.RoleOwner}, "shared", 1, nil, []string{"owner", "member"}); err != nil {
		t.Fatal(err)
	}
	read()
	if frame := read(); !strings.Contains(frame, `"topics":["*"]`) {
		t.Fatal("membership removal must invalidate cached resources", frame)
	}
	// After leaving, a hint for the project is dropped; the next frame the
	// member sees is their own workspace change.
	if err := api.publishRuntimeResources("shared", "after-leave"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SaveWorkspace(ctx, model.Actor{ID: "member", Role: model.RoleMember}, "mine", "Mine", 0); err != nil {
		t.Fatal(err)
	}
	if frame := read(); strings.Contains(frame, "shared") {
		t.Fatal(frame)
	}
}

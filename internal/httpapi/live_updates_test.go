package httpapi

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
)

func TestSessionUpdateStreamPrivacyAndIdleHeartbeat(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	e, err := engine.New(ctx, engine.Config{Store: store.NewMemory(&model.Data{})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	owner, err := e.PersonalWorkspaces(ctx, model.Actor{ID: "owner", Role: model.RoleOwner})
	if err != nil {
		t.Fatal(err)
	}
	member, err := e.PersonalWorkspaces(ctx, model.Actor{ID: "member", Role: model.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	s := New(e, Config{OwnerToken: "owner", MemberToken: "member"})
	srv := httptest.NewServer(s)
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
		var frame strings.Builder
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if line == "\n" {
				return frame.String()
			}
			frame.WriteString(line)
		}
	}
	read()
	before, _ := e.State(model.Actor{ID: "member", Role: model.RoleMember})
	s.sessionUpdates.publish([]sessionUpdate{
		{ConversationID: owner[0].AssistantID, SessionID: "secret-owner-session"},
		{ConversationID: member[0].AssistantID, SessionID: "member-session"},
	})
	frame := read()
	if !strings.Contains(frame, "session:member-session") || strings.Contains(frame, "secret-owner-session") || strings.Contains(frame, owner[0].AssistantID) {
		t.Fatal(frame)
	}
	after, _ := e.State(model.Actor{ID: "member", Role: model.RoleMember})
	if before.Revision != after.Revision {
		t.Fatal("ephemeral notification appended a ledger event")
	}
	if frame = read(); frame != "event: heartbeat\ndata: {}\n" {
		t.Fatal("idle heartbeat asked for a state read", frame)
	}
}

func TestChangeTopicsMapsEventsWithoutGlobalStateReload(t *testing.T) {
	ctx := context.Background()
	e, err := engine.New(ctx, engine.Config{Store: store.NewMemory(&model.Data{
		Projects: []model.Project{{ID: "p", Name: "P", OwnerID: "owner", Members: []string{"owner"}, AccessVersion: 1}},
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{})
	actor := model.Actor{ID: "owner", Role: model.RoleOwner}
	cases := []struct {
		name       string
		event      model.Event
		wantTopics []string
		wantState  bool
	}{
		{"draft", model.Event{Revision: 1, Type: "superagent_draft_saved", ProjectID: "p"}, []string{"project:p"}, false},
		{"approval", model.Event{Revision: 2, Type: "superagent_approval_decided", ProjectID: "p"}, []string{"project:p", "inbox"}, false},
		{"deployment", model.Event{Revision: 3, Type: "deployment_operation_started", ProjectID: "p"}, []string{"project:p", "inbox"}, false},
		{"settings", model.Event{Revision: 4, Type: "settings_updated"}, []string{"settings"}, true},
		{"project created", model.Event{Revision: 5, Type: "project_created", ProjectID: "p"}, []string{"projects", "project:p"}, true},
		{"unknown project fact", model.Event{Revision: 6, Type: "future_project_fact", ProjectID: "p"}, []string{"project:p"}, false},
		{"unknown global fact", model.Event{Revision: 7, Type: "future_global_fact"}, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			topics, _, state := s.changeTopics(actor, []model.Event{tc.event}, tc.event.Revision-1)
			for _, want := range tc.wantTopics {
				if !slices.Contains(topics, want) {
					t.Fatalf("topics %v missing %q", topics, want)
				}
			}
			if state != tc.wantState {
				t.Fatalf("state=%v, want %v (topics %v)", state, tc.wantState, topics)
			}
		})
	}
}

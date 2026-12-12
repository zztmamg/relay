package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"relay/internal/model"
)

// Ephemeral wake hints only. Dropped hints and process restarts are repaired by
// the browser's cursor reads; no second copy of native session events is stored.
type sessionUpdate struct {
	ConversationID string `json:"conversationId"`
	SessionID      string `json:"sessionId"`
	// ProjectID marks a project-wide hint (tasks, sessions, inbox) instead of
	// one conversation; it is set only by publishRuntimeResources.
	ProjectID string `json:"-"`
}

// publishRuntimeResources tells connected browsers that a project's tasks or
// sessions changed in the runtime. Nothing is stored: a dropped hint is
// repaired by the 60-second fallback read and by reconnect.
func (s *Server) publishRuntimeResources(project, changeID string) error {
	if err := s.e.RuntimeProject(project, changeID); err != nil {
		return err
	}
	s.sessionUpdates.publish([]sessionUpdate{{ProjectID: project}})
	return nil
}

type sessionUpdates struct {
	mu   sync.Mutex
	subs map[chan []sessionUpdate]struct{}
}

func (u *sessionUpdates) subscribe() (<-chan []sessionUpdate, func()) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.subs == nil {
		u.subs = map[chan []sessionUpdate]struct{}{}
	}
	ch := make(chan []sessionUpdate, 16)
	u.subs[ch] = struct{}{}
	return ch, func() { u.mu.Lock(); delete(u.subs, ch); close(ch); u.mu.Unlock() }
}
func (u *sessionUpdates) publish(updates []sessionUpdate) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for ch := range u.subs {
		select {
		case ch <- updates:
		default:
		}
	}
}
func writeResourceTopics(w http.ResponseWriter, f http.Flusher, topics []string, projects []string) {
	b, _ := json.Marshal(map[string]any{"topics": topics, "projects": projects})
	_, _ = fmt.Fprintf(w, "event: resources\ndata: %s\n\n", b)
	f.Flush()
}

func (s *Server) changeTopics(actor model.Actor, events []model.Event, after int64) ([]string, []string, bool) {
	topics, projects := []string{}, []string{}
	seen := map[string]bool{}
	add := func(topic string) {
		if topic != "" && !seen[topic] {
			seen[topic] = true
			topics = append(topics, topic)
		}
	}
	state := false
	for _, event := range events {
		if event.Revision <= after {
			continue
		}
		detail, _ := event.Detail.(map[string]any)
		id, _ := detail["resource_id"].(string)
		project := event.ProjectID
		addProject := func() {
			if project != "" {
				add("project:" + project)
			}
		}
		switch {
		case strings.HasPrefix(event.Type, "deployment_"):
			// Deployment facts belong to the project page; approval facts also
			// surface in the inbox.
			addProject()
			add("inbox")
		default:
			switch event.Type {
			case "project_members_changed", "project_member_changed", "project_member_left", "project_deleted", "deleted_project_data_purged":
				add("*")
				state = true
			case "project_created":
				add("projects")
				addProject()
				state = true
			case "project_updated":
				add("projects")
				addProject()
				state = true
			case "workspace_created", "workspace_updated":
				add("workspaces")
				add("workspace:" + id)
			case "workspace_projects_changed":
				add("workspace:" + id)
				add("workspaces")
				state = true
			case "node_share_changed":
				add("node:" + id)
				add("projects")
			case "discussion_message_saved", "discussion_delivery_changed", "conversation_created", "chat_context_pending", "chat_context_rejected", "chat_context_changed", "conversation_follow_changed":
				// Private Chats can reference a shared project. Check the actual
				// conversation instead of publishing their IDs to project members.
				if _, err := s.e.Conversation(actor, id); err == nil {
					add("conversation:" + id)
					add("inbox")
					if event.Type == "conversation_created" || strings.HasPrefix(event.Type, "chat_context_") {
						add("chats")
					}
				}
				addProject()
			case "conversation_updated":
				add("chats")
				addProject()
			case "chat_binding_recovered", "assistant_renewed":
				add("chats")
			case "node_access_draft", "node_access_changed":
				addProject()
				add("inbox")
			case "inbox_read":
				add("inbox")
			case "task_views_updated", "task_collaboration_changed", "task_event", "tool_completed":
				addProject()
				add("inbox")
			case "superagent_draft_saved":
				addProject()
			case "superagent_draft_start_requested", "superagent_draft_received":
				addProject()
				add("inbox")
			case "superagent_approval_decided", "approval_resolved":
				addProject()
				add("inbox")
			case "superagent_change_commented", "change_commented":
				addProject()
				add("inbox")
			case "superagent_tool_started", "superagent_tool_finished":
				addProject()
			case "project_group_bound", "project_group_unbound", "project_group_progress", "wiki_configured":
				addProject()
			case "settings_updated":
				// Settings still reach the browser through /api/state, and no
				// component subscribes to a settings topic yet; keep the full
				// refresh for this rare event so other tabs do not create
				// projects or tasks with stale defaults.
				add("settings")
				state = true
			case "account_updated":
				add("settings")
				state = true
			default:
				// Unknown project-scoped facts refresh the project only; unknown
				// global facts keep the conservative full-state fallback.
				if project != "" {
					addProject()
				} else {
					state = true
					add("nodes")
					add("connections")
					add("projects")
				}
			}
		}
	}
	return topics, projects, state
}

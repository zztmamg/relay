package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"relay/internal/model"
	"relay/internal/store"
)

func (e *Engine) canAccessProjectLocked(actor model.Actor, id string) bool {
	p := e.projectLocked(id)
	// Version zero retains the previous deployment's shared project scope.
	return actor.ID != "" && p.ID != "" && (p.AccessVersion == 0 || p.OwnerID == actor.ID || slices.Contains(p.Members, actor.ID))
}

func (e *Engine) RequireProjectAccess(actor model.Actor, id string) error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !e.canAccessProjectLocked(e.canonicalActorLocked(actor), id) {
		return ErrNotFound
	}
	return nil
}

func (e *Engine) ProductProjects(actor model.Actor) []model.Project {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.visibleProjectsLocked(e.canonicalActorLocked(actor))
}

func (e *Engine) visibleProjectsLocked(actor model.Actor) []model.Project {
	out := []model.Project{}
	for _, p := range e.data.Projects {
		if e.canAccessProjectLocked(actor, p.ID) {
			out = append(out, cloneProduct(p))
		}
	}
	return out
}

// legacyMembers is obtained from the server's authenticated identity catalog,
// never from a browser claim. Initializing membership preserves existing users.
func (e *Engine) ProjectMembers(ctx context.Context, actor model.Actor, project string, expected int, members, legacyMembers []string) (model.Project, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.Project{}, err
	}
	if !e.canAccessProjectLocked(actor, project) {
		return model.Project{}, ErrNotFound
	}
	members = slices.Compact(slices.Sorted(slices.Values(members)))
	input := map[string]any{"operation": "members", "members": members}
	var prior model.Project
	if found, err := e.productMutationLocked(actor, "project/"+project, expected, input, &prior); found {
		return prior, err
	}
	for i := range e.data.Projects {
		p := &e.data.Projects[i]
		if p.ID != project {
			continue
		}
		if p.OwnerID != actor.ID && (p.AccessVersion != 0 || !actor.IsOwner()) {
			return model.Project{}, ErrForbidden
		}
		if p.AccessVersion != expected {
			return model.Project{}, ErrConflict
		}
		for _, id := range members {
			if !slices.Contains(legacyMembers, id) {
				return model.Project{}, fmt.Errorf("%w: 成员身份不存在", ErrBadRequest)
			}
		}
		if p.OwnerID == "" {
			p.OwnerID = actor.ID
		}
		for _, prior := range p.Members {
			if !slices.Contains(members, prior) {
				e.drainMemberSharesLocked(project, prior)
			}
		}
		p.Members = slices.Compact(slices.Sorted(slices.Values(members)))
		p.Admins = slices.DeleteFunc(p.Admins, func(id string) bool { return !slices.Contains(p.Members, id) })
		p.AccessVersion++
		e.recordProductMutationLocked(actor, "project/"+project, expected, input, *p)
		err := e.productCommitLocked(ctx, actor, project, "project_members_changed", project)
		out := *p
		out.Members = slices.Clone(p.Members)
		return out, err
	}
	return model.Project{}, ErrNotFound
}

func (e *Engine) productReadyLocked() error {
	if e.closed || e.persistErr != nil {
		return ErrUnavailable
	}
	return nil
}

func (e *Engine) productCommitLocked(ctx context.Context, actor model.Actor, project, kind, id string) error {
	return e.commitEventLocked(ctx, &model.Event{ID: newID("evt"), ProjectID: project, Type: kind, CreatedAt: now(), Detail: map[string]any{"resource_id": id, "actor": actor.ID, "private": project == ""}})
}

func cloneProduct[T any](v T) T {
	b, _ := json.Marshal(v)
	var out T
	_ = json.Unmarshal(b, &out)
	return out
}

func (e *Engine) workspaceLocked(actor model.Actor, id string) *model.PersonalWorkspace {
	for i := range e.data.PersonalWorkspaces {
		w := &e.data.PersonalWorkspaces[i]
		if w.ID == id && w.OwnerID == actor.ID {
			return w
		}
	}
	return nil
}

func (e *Engine) PersonalWorkspaces(ctx context.Context, actor model.Actor) ([]model.PersonalWorkspace, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if actor.ID == "" {
		return nil, ErrForbidden
	}
	if err := e.productReadyLocked(); err != nil {
		return nil, err
	}
	// Assistants created before they could work with files start over in a
	// new session; the old one is left unused.
	renewed := false
	for i := range e.data.Conversations {
		c := &e.data.Conversations[i]
		if c.Kind == "assistant" && c.OwnerID == actor.ID && !strings.HasPrefix(c.SessionID, "relay-assistant-v2-") {
			c.SessionID, c.Version, renewed = "relay-assistant-v2-"+c.WorkspaceID, c.Version+1, true
		}
	}
	if renewed {
		if err := e.productCommitLocked(ctx, actor, "", "assistant_renewed", actor.ID); err != nil {
			return nil, err
		}
	}
	out := []model.PersonalWorkspace{}
	for _, w := range e.data.PersonalWorkspaces {
		if w.OwnerID == actor.ID {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		w := e.newWorkspaceLocked(actor, newID("space"), "个人空间", "")
		if err := e.productCommitLocked(ctx, actor, "", "workspace_created", w.ID); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

func (e *Engine) newWorkspaceLocked(actor model.Actor, id, name, session string) model.PersonalWorkspace {
	w := model.PersonalWorkspace{ID: id, OwnerID: actor.ID, Name: name, Version: 1, AssistantID: newID("conversation"), CreatedAt: now()}
	if session == "" {
		// v2: the assistant works with files and a shell. Sessions from before
		// that are not carried over (decided 2026-11-18).
		session = "relay-assistant-v2-" + id
	}
	e.data.PersonalWorkspaces = append(e.data.PersonalWorkspaces, w)
	e.data.Conversations = append(e.data.Conversations, model.Conversation{ID: w.AssistantID, Kind: "assistant", OwnerID: actor.ID, WorkspaceID: id, Title: name, SessionID: session, Version: 1, CreatedAt: now()})
	return w
}

func (e *Engine) SaveWorkspace(ctx context.Context, actor model.Actor, id, name string, expected int) (model.PersonalWorkspace, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if actor.ID == "" {
		return model.PersonalWorkspace{}, ErrForbidden
	}
	if err := e.productReadyLocked(); err != nil {
		return model.PersonalWorkspace{}, err
	}
	name = strings.TrimSpace(name)
	if !draftIDPattern.MatchString(id) || name == "" || len(name) > 500 || expected < 0 {
		return model.PersonalWorkspace{}, ErrBadRequest
	}
	w := e.workspaceLocked(actor, id)
	if w == nil {
		for _, other := range e.data.PersonalWorkspaces {
			if other.ID == id {
				return model.PersonalWorkspace{}, ErrConflict
			}
		}
		if expected != 0 {
			return model.PersonalWorkspace{}, ErrNotFound
		}
		out := e.newWorkspaceLocked(actor, id, name, "")
		return out, e.productCommitLocked(ctx, actor, "", "workspace_created", id)
	}
	if w.Version != expected {
		if w.Version == expected+1 && w.Name == name {
			return *w, nil
		}
		return model.PersonalWorkspace{}, ErrConflict
	}
	w.Name = name
	w.Version++
	return *w, e.productCommitLocked(ctx, actor, "", "workspace_updated", id)
}

func (e *Engine) WorkspaceProjects(ctx context.Context, actor model.Actor, workspace, project string, pinned, remove bool) ([]model.ProjectAssociation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return nil, err
	}
	if e.workspaceLocked(actor, workspace) == nil {
		return nil, ErrNotFound
	}
	if project != "" {
		if !remove && !e.canAccessProjectLocked(actor, project) {
			return nil, ErrNotFound
		}
		e.data.ProjectAssociations = slices.DeleteFunc(e.data.ProjectAssociations, func(a model.ProjectAssociation) bool { return a.WorkspaceID == workspace && a.ProjectID == project })
		if !remove {
			e.data.ProjectAssociations = append(e.data.ProjectAssociations, model.ProjectAssociation{WorkspaceID: workspace, ProjectID: project, Pinned: pinned})
		}
		if err := e.productCommitLocked(ctx, actor, "", "workspace_projects_changed", workspace); err != nil {
			return nil, err
		}
	}
	out := []model.ProjectAssociation{}
	for _, a := range e.data.ProjectAssociations {
		if a.WorkspaceID == workspace && e.canAccessProjectLocked(actor, a.ProjectID) {
			out = append(out, a)
		}
	}
	return out, nil
}

func (e *Engine) conversationLocked(actor model.Actor, id string) *model.Conversation {
	for i := range e.data.Conversations {
		c := &e.data.Conversations[i]
		if c.ID != id {
			continue
		}
		if c.Kind == "task" || c.Kind == "project_group" || c.Kind == "project_assistant" {
			if e.canAccessProjectLocked(actor, c.ProjectID) {
				return c
			}
		} else if actor.ID != "" && c.OwnerID == actor.ID {
			return c
		}
	}
	return nil
}

func (e *Engine) Conversation(actor model.Actor, id string) (model.Conversation, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	c := e.conversationLocked(e.canonicalActorLocked(actor), id)
	if c == nil {
		return model.Conversation{}, ErrNotFound
	}
	return cloneProduct(*c), nil
}

func (e *Engine) Conversations(actor model.Actor, workspace, project, kind string, archived ...bool) []model.Conversation {
	wantArchived := len(archived) > 0 && archived[0]
	e.mu.RLock()
	defer e.mu.RUnlock()
	actor = e.canonicalActorLocked(actor)
	out := []model.Conversation{}
	for _, c := range e.data.Conversations {
		contextProject := c.ProjectID
		if c.Kind == "chat" {
			contextProject = c.Context.ProjectID
		}
		if (c.ArchivedAt != nil) != wantArchived {
			continue
		}
		if (workspace == "" || c.WorkspaceID == workspace) && (project == "" || contextProject == project) && (kind == "" || c.Kind == kind) && e.conversationLocked(actor, c.ID) != nil {
			out = append(out, cloneProduct(c))
		}
	}
	return out
}

// UpdateChat renames a private chat or moves it in or out of the archive.
// Only its owner can, and only with the version they last saw.
func (e *Engine) UpdateChat(ctx context.Context, actor model.Actor, id string, version int, title *string, archived *bool) (model.Conversation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.Conversation{}, err
	}
	for i := range e.data.Conversations {
		c := &e.data.Conversations[i]
		if c.ID != id || c.Kind != "chat" || c.OwnerID != actor.ID {
			continue
		}
		if c.Version != version {
			return model.Conversation{}, fmt.Errorf("%w: 这个会话刚被修改过，请刷新后重试", ErrConflict)
		}
		if title != nil {
			t := strings.TrimSpace(*title)
			if t == "" || len(t) > 500 {
				return model.Conversation{}, fmt.Errorf("%w: 名称不能为空", ErrBadRequest)
			}
			c.Title = t
		}
		if archived != nil {
			if *archived {
				at := now()
				c.ArchivedAt = &at
			} else {
				c.ArchivedAt = nil
			}
		}
		c.Version++
		out := cloneProduct(*c)
		return out, e.productCommitLocked(ctx, actor, "", "conversation_updated", c.ID)
	}
	return model.Conversation{}, ErrNotFound
}

type CreateChatInput struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	WorkspaceID string            `json:"workspaceId,omitempty"`
	Context     model.ChatContext `json:"context"`
}

func (e *Engine) CreateChat(ctx context.Context, actor model.Actor, in CreateChatInput) (model.Conversation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.Conversation{}, err
	}
	if actor.ID == "" {
		return model.Conversation{}, ErrForbidden
	}
	in.Title = strings.TrimSpace(in.Title)
	if !draftIDPattern.MatchString(in.ID) || in.Title == "" || len(in.Title) > 500 {
		return model.Conversation{}, ErrBadRequest
	}
	if in.WorkspaceID != "" && e.workspaceLocked(actor, in.WorkspaceID) == nil {
		return model.Conversation{}, ErrNotFound
	}
	if in.Context.ProjectID != "" && !e.canAccessProjectLocked(actor, in.Context.ProjectID) {
		return model.Conversation{}, ErrNotFound
	}
	if in.Context.Directory != "" && !filepath.IsAbs(in.Context.Directory) {
		return model.Conversation{}, ErrBadRequest
	}
	c := model.Conversation{ID: in.ID, Kind: "chat", OwnerID: actor.ID, WorkspaceID: in.WorkspaceID, Context: in.Context, Title: in.Title, SessionID: "relay-chat-" + in.ID, Version: 1, CreatedAt: now()}
	for _, prior := range e.data.Conversations {
		if prior.ID == in.ID {
			if e.conversationLocked(actor, in.ID) != nil && prior.Kind == c.Kind && prior.OwnerID == c.OwnerID && prior.ProjectID == c.ProjectID && prior.WorkspaceID == c.WorkspaceID && prior.Title == c.Title && prior.Context == c.Context {
				return prior, nil
			}
			return model.Conversation{}, ErrConflict
		}
	}
	e.data.Conversations = append(e.data.Conversations, c)
	return c, e.productCommitLocked(ctx, actor, c.ProjectID, "conversation_created", c.ID)
}

// A fork is another private chat backed by DSH's own inherited Session log.
func (e *Engine) RegisterChatFork(ctx context.Context, actor model.Actor, source, id, session, node string) (model.Conversation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	original := e.conversationLocked(actor, source)
	if original == nil || original.OwnerID != actor.ID || (original.Kind != "chat" && original.Kind != "assistant") {
		return model.Conversation{}, ErrNotFound
	}
	if err := e.productReadyLocked(); err != nil {
		return model.Conversation{}, err
	}
	for _, c := range e.data.Conversations {
		if c.ID == id {
			if c.OwnerID == actor.ID && c.SessionID == session {
				return c, nil
			}
			return model.Conversation{}, ErrConflict
		}
	}
	c := *original
	// The fork inherits the runtime's actual node, including on retries after
	// the personal assistant has moved to a different machine.
	if original.Kind == "assistant" && node != "" {
		c.Context.NodeID = node
	}
	c.ID = id
	c.Kind = "chat"
	c.Title = original.Title + " · 分支"
	c.SessionID = session
	c.Version = 1
	c.CreatedAt = now()
	c.ArchivedAt = nil
	e.data.Conversations = append(e.data.Conversations, c)
	return c, e.productCommitLocked(ctx, actor, "", "conversation_created", id)
}

// EnsureProjectAssistant returns the project's conversation with its project
// assistant, shared by every project member, creating it on first use.
func (e *Engine) EnsureProjectAssistant(ctx context.Context, actor model.Actor, project string) (model.Conversation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.Conversation{}, err
	}
	if !e.canAccessProjectLocked(actor, project) {
		return model.Conversation{}, ErrNotFound
	}
	for _, c := range e.data.Conversations {
		if c.Kind == "project_assistant" && c.ProjectID == project {
			return c, nil
		}
	}
	c := model.Conversation{ID: newID("conversation"), Kind: "project_assistant", ProjectID: project, Title: "项目助手", Version: 1, CreatedAt: now()}
	e.data.Conversations = append(e.data.Conversations, c)
	return c, e.productCommitLocked(ctx, actor, project, "conversation_created", c.ID)
}

func (e *Engine) EnsureDiscussion(ctx context.Context, actor model.Actor, project, task string) (model.Conversation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.Conversation{}, err
	}
	if !e.canAccessProjectLocked(actor, project) {
		return model.Conversation{}, ErrNotFound
	}
	kind := "project_group"
	title := "项目群"
	if task != "" {
		d := e.superagentDraftLocked(project, task)
		if d == nil {
			return model.Conversation{}, ErrNotFound
		}
		kind = "task"
		title = d.Title
	}
	for _, c := range e.data.Conversations {
		if c.Kind == kind && c.ProjectID == project && c.TaskID == task {
			return c, nil
		}
	}
	c := model.Conversation{ID: newID("conversation"), Kind: kind, ProjectID: project, TaskID: task, Title: title, Version: 1, CreatedAt: now()}
	e.data.Conversations = append(e.data.Conversations, c)
	return c, e.productCommitLocked(ctx, actor, project, "conversation_created", c.ID)
}

func (e *Engine) DiscussionMessages(actor model.Actor, id string, after, limit, through int) ([]model.DiscussionMessage, int, bool, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.conversationLocked(e.canonicalActorLocked(actor), id) == nil {
		return nil, 0, false, ErrNotFound
	}
	return e.discussionPageLocked(id, after, limit, through)
}

// Refresh only explicitly requested existing messages, after checking the same
// conversation permission as pagination. Runtime receipts remain read-only.
func (e *Engine) DiscussionMessageUpdates(actor model.Actor, id string, ids []string) ([]model.DiscussionMessage, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.conversationLocked(e.canonicalActorLocked(actor), id) == nil {
		return nil, ErrNotFound
	}
	if len(ids) > 100 {
		return nil, ErrBadRequest
	}
	wanted := map[string]bool{}
	for _, id := range ids {
		if len(id) > 300 {
			return nil, ErrBadRequest
		}
		wanted[id] = true
	}
	out := []model.DiscussionMessage{}
	if len(wanted) == 0 {
		return out, nil
	}
	for messageID := range wanted {
		var message model.DiscussionMessage
		found, err := e.recordLocked("discussion_messages", recordID(id, messageID), &message)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, message)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Sequence < out[j].Sequence })
	return out, nil
}

func (e *Engine) discussionPageLocked(id string, after, limit, through int) ([]model.DiscussionMessage, int, bool, error) {
	if after < 0 || limit < 1 || limit > 200 || through < 0 {
		return nil, 0, false, ErrBadRequest
	}
	out := []model.DiscussionMessage{}
	next := after
	rows, err := e.discussionRowsLocked(id, after, limit+1)
	if err != nil {
		return nil, 0, false, err
	}
	for _, m := range rows {
		if through > 0 && m.Sequence > through {
			break
		}
		if len(out) == limit {
			return out, next, true, nil
		}
		out = append(out, m)
		next = m.Sequence
	}
	return out, next, false, nil
}

type MessagePreview struct {
	Effect   string `json:"effect"`
	Reason   string `json:"reason"`
	TicketID string `json:"ticketId,omitempty"`
	ThreadID string `json:"threadId,omitempty"`
}

func (e *Engine) previewDiscussionLocked(c model.Conversation, in model.DiscussionInput, ticket, thread string) (MessagePreview, error) {
	p := MessagePreview{Effect: "discussion_only", Reason: "保存为讨论"}
	if c.Kind == "project_assistant" {
		// The conversation with the project assistant itself: every message is
		// for it, as in the prototype, where a person writes in the main Session.
		return MessagePreview{Effect: "router", Reason: "交给项目助手"}, nil
	}
	if in.Delivery == "discussion_only" {
		return p, nil
	}
	switch c.Kind {
	case "assistant", "chat":
		p.Effect = c.Kind
	case "project_group":
		// Group chat is human discussion unless this specific input explicitly
		// requests AI handling. Mentions, replies and task-like text do not opt in.
		p.Reason = "普通群消息仅保存，不交给 AI"
		if in.Delivery == "ai" {
			p.Effect = "router"
		}
	case "task":
		if ticket == "" {
			d := e.superagentDraftLocked(c.ProjectID, c.TaskID)
			if d == nil || d.Start == nil {
				p.Reason = "还没有交办；消息先保存为讨论，交办后任务助手才会处理"
				if in.Delivery == "ai" {
					return p, fmt.Errorf("%w: 这个事项还没有交办，请先交办", ErrConflict)
				}
				return p, nil
			}
			thread = d.Start.ThreadID
		}
		p.TicketID, p.ThreadID = ticket, thread
		if in.Delivery == "ai" {
			p.Effect = "worker"
			break
		}
		if len(in.Mentions) > 0 || in.MentionAll {
			break
		}
		if in.ReplyEvent != nil {
			p.Effect = "worker"
			break
		}
		if in.ReplyTo == "" {
			p.Effect = "worker"
			break
		}
		// A human-only reply does not erase the Worker ancestry of a thread.
		seen := map[string]bool{}
		for parent := in.ReplyTo; parent != "" && !seen[parent]; {
			seen[parent] = true
			var message model.DiscussionMessage
			exists, err := e.recordLocked("discussion_messages", recordID(c.ID, parent), &message)
			if err != nil {
				return p, err
			}
			var found *model.DiscussionMessage
			if exists {
				found = &message
			}
			if found == nil {
				break
			}
			if found.Effect == "worker" || found.ReplyEvent != nil {
				p.Effect = "worker"
				break
			}
			parent = found.ReplyTo
		}
	}
	if p.Effect != "discussion_only" {
		p.Reason = "投递给当前入口的 AI"
		if p.Effect == "worker" && p.TicketID == "" {
			p.Reason = "已交办，等待任务助手接收"
		}
	}
	return p, nil
}

func normalizeDiscussion(in *model.DiscussionInput) error {
	if len(in.Attachments) > 10 || in.Mode != "" && in.Mode != "queue" && in.Mode != "steer" {
		return ErrBadRequest
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Delivery == "" {
		in.Delivery = "auto"
	}
	in.Mentions = slices.Compact(slices.Sorted(slices.Values(in.Mentions)))
	if !draftIDPattern.MatchString(in.ID) || in.Text == "" || len(in.Text) > 80000 || len(in.Mentions) > 100 || !slices.Contains([]string{"auto", "ai", "discussion_only"}, in.Delivery) {
		return ErrBadRequest
	}
	return nil
}

func (e *Engine) PreviewDiscussion(actor model.Actor, id string, in model.DiscussionInput, ticket, thread string) (MessagePreview, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if err := normalizeDiscussion(&in); err != nil {
		return MessagePreview{}, err
	}
	c := e.conversationLocked(e.canonicalActorLocked(actor), id)
	if c == nil {
		return MessagePreview{}, ErrNotFound
	}
	return e.previewDiscussionLocked(*c, in, ticket, thread)
}

func (e *Engine) SaveDiscussion(ctx context.Context, actor model.Actor, id string, in model.DiscussionInput, ticket, thread string) (model.DiscussionMessage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.DiscussionMessage{}, err
	}
	if err := normalizeDiscussion(&in); err != nil {
		return model.DiscussionMessage{}, err
	}
	c := e.conversationLocked(actor, id)
	if c == nil {
		return model.DiscussionMessage{}, ErrNotFound
	}
	var prior model.DiscussionMessage
	exists, err := e.recordLocked("discussion_messages", recordID(id, in.ID), &prior)
	if err != nil {
		return model.DiscussionMessage{}, err
	}
	if exists {
		if prior.ActorID == actor.ID && string(mustJSON(prior.DiscussionInput)) == string(mustJSON(in)) {
			return prior, nil
		}
		return model.DiscussionMessage{}, ErrConflict
	}
	seq, err := e.discussionLatestLocked(id)
	if err != nil {
		return model.DiscussionMessage{}, err
	}
	replyFound := in.ReplyTo == ""
	if !replyFound {
		replyFound, err = e.recordLocked("discussion_messages", recordID(id, in.ReplyTo), &prior)
		if err != nil {
			return model.DiscussionMessage{}, err
		}
	}
	if !replyFound || in.ReplyTo != "" && in.ReplyEvent != nil {
		return model.DiscussionMessage{}, fmt.Errorf("%w: 回复来源不在此讨论", ErrBadRequest)
	}
	for _, mention := range in.Mentions {
		if c.ProjectID != "" && !e.canAccessProjectLocked(model.Actor{ID: mention}, c.ProjectID) {
			return model.DiscussionMessage{}, ErrBadRequest
		}
	}
	p, err := e.previewDiscussionLocked(*c, in, ticket, thread)
	if err != nil {
		return model.DiscussionMessage{}, err
	}
	source := "web"
	if actor.Channel == "dingtalk" {
		source = "im"
	}
	m := model.DiscussionMessage{InputID: newID("discussion-input"), DiscussionInput: in, ConversationID: id, Sequence: seq + 1, ActorID: actor.ID, Source: source, CreatedAt: now(), Effect: p.Effect, TicketID: p.TicketID, ThreadID: p.ThreadID, DeliveryState: "saved"}
	if m.Effect != "discussion_only" {
		m.DeliveryState = "pending"
	}
	e.stageDiscussion(m)
	e.autoFollowConversationLocked(*c, actor.ID)
	err = e.productCommitLocked(ctx, actor, c.ProjectID, "discussion_message_saved", id)
	return cloneProduct(m), err
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// DeliveryFailure describes why a saved message did not reach the AI.
type DeliveryFailure struct {
	Refused bool   // the runtime rejected it on purpose; retrying will not help
	Reason  string // what the person should know or do
}

func (e *Engine) RecordDiscussionDelivery(ctx context.Context, actor model.Actor, id, message string, receipt json.RawMessage, failure *DeliveryFailure) (model.DiscussionMessage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.DiscussionMessage{}, err
	}
	c := e.conversationLocked(actor, id)
	if c == nil {
		return model.DiscussionMessage{}, ErrNotFound
	}
	var messageValue model.DiscussionMessage
	found, err := e.recordLocked("discussion_messages", recordID(id, message), &messageValue)
	if err != nil {
		return model.DiscussionMessage{}, err
	}
	if found {
		m := &messageValue
		if m.ActorID != actor.ID {
			return model.DiscussionMessage{}, ErrForbidden
		}
		if m.DeliveryState == "accepted" {
			return cloneProduct(*m), nil
		}
		if failure != nil {
			m.DeliveryState = "failed"
			m.Error = "投递结果未确认，请重试同一消息"
			if failure.Refused {
				m.Error = "未交给 AI：" + failure.Reason
			}
		} else {
			m.DeliveryState = "accepted"
			m.Receipt = slices.Clone(receipt)
			m.Error = ""
		}
		e.stageDiscussion(*m)
		return cloneProduct(*m), e.productCommitLocked(ctx, actor, c.ProjectID, "discussion_delivery_changed", id)
	}
	return model.DiscussionMessage{}, ErrNotFound
}

// Auto-follows share the task/comment save transaction. Explicit choices always
// win, including legacy false rows whose original intent cannot be recovered.
func (e *Engine) autoFollowConversationLocked(c model.Conversation, actorID string) bool {
	if c.Kind != "task" || !e.canAccessProjectLocked(model.Actor{ID: actorID}, c.ProjectID) {
		return false
	}
	for i := range e.data.ConversationFollows {
		f := &e.data.ConversationFollows[i]
		if f.ConversationID == c.ID && f.ActorID == actorID {
			if !f.Automatic || f.Following {
				return false
			}
			f.Following = true
			return true
		}
	}
	e.data.ConversationFollows = append(e.data.ConversationFollows, model.ConversationFollow{ConversationID: c.ID, ActorID: actorID, Following: true, Automatic: true})
	return true
}

// Keep one task conversation and restore missing participation follows in the
// existing projection transaction. A list reader is never a task participant.
func (e *Engine) ensureTaskConversationLocked(d model.SuperagentDraft) (model.Conversation, bool) {
	var c model.Conversation
	for _, existing := range e.data.Conversations {
		if existing.Kind == "task" && existing.ProjectID == d.ProjectID && existing.TaskID == d.ID {
			c = existing
			break
		}
	}
	changed := c.ID == ""
	if changed {
		c = model.Conversation{ID: newID("conversation"), Kind: "task", ProjectID: d.ProjectID, TaskID: d.ID, Title: d.Title, Version: 1, CreatedAt: now()}
		e.data.Conversations = append(e.data.Conversations, c)
	}
	if d.Participants == nil {
		changed = e.autoFollowConversationLocked(c, d.OwnerID) || changed
		if d.Start != nil {
			changed = e.autoFollowConversationLocked(c, d.Start.ActorID) || changed
		}
	} else {
		for _, participant := range d.Participants {
			changed = e.autoFollowConversationLocked(c, participant) || changed
		}
	}

	return c, changed
}

// Ordinary messages and runtime progress use the same effective follow. The
// fallback lets old task participants receive messages before their next task
// projection persists the missing rows; mention recipients are not participants.
func (e *Engine) conversationFollowingLocked(actor model.Actor, id string) (bool, int) {
	c := e.conversationLocked(actor, id)
	if c == nil {
		return false, 0
	}
	read := 0
	for _, f := range e.data.ConversationFollows {
		if f.ConversationID == id && f.ActorID == actor.ID {
			read = f.ReadSequence
			if !f.Automatic || f.Following {
				return f.Following, read
			}
			break
		}
	}
	if c.Kind == "task" {
		if d := e.superagentDraftLocked(c.ProjectID, c.TaskID); d != nil {
			if d.Participants != nil && slices.Contains(d.Participants, actor.ID) || d.Participants == nil && (d.OwnerID == actor.ID || d.Start != nil && d.Start.ActorID == actor.ID) {
				return true, read
			}
		}
		rows, err := e.recordsLocked(store.Query{Collection: "discussion_messages", Scope: id, Actor: actor.ID, After: 0, Limit: 1})
		if err == nil && len(rows) > 0 {
			return true, read
		}
	}
	return false, read
}

func (e *Engine) FollowConversation(ctx context.Context, actor model.Actor, id string, following *bool, read *int) (model.ConversationFollow, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.ConversationFollow{}, err
	}
	c := e.conversationLocked(actor, id)
	if c == nil {
		return model.ConversationFollow{}, ErrNotFound
	}
	latest, err := e.discussionLatestLocked(id)
	if err != nil {
		return model.ConversationFollow{}, err
	}
	if read != nil && (*read < 0 || *read > latest) {
		return model.ConversationFollow{}, ErrBadRequest
	}
	i := slices.IndexFunc(e.data.ConversationFollows, func(f model.ConversationFollow) bool { return f.ConversationID == id && f.ActorID == actor.ID })
	if i < 0 {
		effective, _ := e.conversationFollowingLocked(actor, id)
		e.data.ConversationFollows = append(e.data.ConversationFollows, model.ConversationFollow{ConversationID: id, ActorID: actor.ID, Following: effective, Automatic: true})
		i = len(e.data.ConversationFollows) - 1
	}
	f := &e.data.ConversationFollows[i]
	if following != nil {
		f.Following = *following
		f.Automatic = false
	}
	if read != nil {
		f.ReadSequence = max(f.ReadSequence, *read)
	}
	return *f, e.productCommitLocked(ctx, actor, "", "conversation_follow_changed", id)
}

func (e *Engine) Inbox(actor model.Actor) []model.DiscussionMessage {
	e.mu.RLock()
	defer e.mu.RUnlock()
	actor = e.canonicalActorLocked(actor)
	return e.inboxMessagesLocked(actor)
}
func (e *Engine) inboxMessagesLocked(actor model.Actor) []model.DiscussionMessage {
	out := []model.DiscussionMessage{}
	for _, c := range e.data.Conversations {
		if e.conversationLocked(actor, c.ID) == nil {
			continue
		}
		following, read := e.conversationFollowingLocked(actor, c.ID)
		rows, err := e.recordsLocked(store.Query{Collection: "discussion_messages", Scope: c.ID, After: read, Limit: 200, Desc: true, UnreadBy: actor.ID, Following: following})
		if err != nil {
			continue
		}
		for _, row := range rows {
			var message model.DiscussionMessage
			if json.Unmarshal(row.Body, &message) == nil {
				out = append(out, message)
			}
		}

	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > 200 {
		out = out[:200]
	}
	slices.Reverse(out)
	return out
}

// Only the host-only runtime endpoint calls this method. Public callers must
// use DiscussionMessages with their own authenticated identity.
func (e *Engine) ProjectDiscussionSource(project, task string, after, limit, through int) (any, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.projectLocked(project).ID == "" {
		return nil, ErrNotFound
	}
	for _, c := range e.data.Conversations {
		if c.ProjectID == project && c.TaskID == task && c.Kind == "task" {
			messages, next, more, err := e.discussionPageLocked(c.ID, after, limit, through)
			if err != nil {
				return nil, err
			}
			return map[string]any{"conversationId": c.ID, "messages": messages, "next": next, "hasMore": more, "through": through}, nil
		}
	}
	return nil, ErrNotFound
}

type ProductProjectInput struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description"`
	NodeID      string `json:"nodeId"`
	Directory   string `json:"directory"`
}

func (e *Engine) CreateProductProject(ctx context.Context, actor model.Actor, in ProductProjectInput) (model.Project, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if !actor.IsOwner() {
		return model.Project{}, ErrForbidden
	}
	if err := e.productReadyLocked(); err != nil {
		return model.Project{}, err
	}
	in.Directory = strings.TrimSpace(in.Directory)
	if !draftIDPattern.MatchString(in.ID) || in.ID[0] == '-' || in.ID[0] == '_' {
		return model.Project{}, fmt.Errorf("%w: 项目标识须以字母或数字开头，只能使用英文字母、数字、下划线和连字符，最多 128 个字符", ErrBadRequest)
	}
	if strings.TrimSpace(in.Name) == "" || len([]rune(in.Name)) > 160 || len(in.Description) > 20000 {
		return model.Project{}, ErrBadRequest
	}
	if in.WorkspaceID != "" && e.workspaceLocked(actor, in.WorkspaceID) == nil {
		return model.Project{}, ErrNotFound
	}
	if in.NodeID == "" {
		in.NodeID = e.data.Settings.DefaultNode
	}
	if in.NodeID == "" {
		in.NodeID = "local"
	}
	directory, err := e.projectDirectoryLocked(in.NodeID, in.ID, in.Directory)
	if err != nil {
		return model.Project{}, err
	}
	in.Directory = directory
	p := model.Project{ID: in.ID, Name: strings.TrimSpace(in.Name), Description: in.Description, NodeID: in.NodeID, Path: in.Directory, OwnerID: actor.ID, AccessVersion: 1, WorkspaceOnly: true, CreatedAt: now()}
	prior := e.projectLocked(in.ID)
	if prior.ID != "" {
		if prior.OwnerID == actor.ID && prior.Name == p.Name && prior.Description == p.Description && prior.NodeID == p.NodeID && prior.Path == p.Path {
			if in.WorkspaceID != "" && !slices.ContainsFunc(e.data.ProjectAssociations, func(a model.ProjectAssociation) bool {
				return a.WorkspaceID == in.WorkspaceID && a.ProjectID == prior.ID
			}) {
				e.data.ProjectAssociations = append(e.data.ProjectAssociations, model.ProjectAssociation{WorkspaceID: in.WorkspaceID, ProjectID: prior.ID})
				return prior, e.productCommitLocked(ctx, actor, prior.ID, "workspace_projects_changed", in.WorkspaceID)
			}
			return prior, nil
		}
		return model.Project{}, ErrConflict
	}
	e.data.Projects = append(e.data.Projects, p)
	if in.WorkspaceID != "" {
		e.data.ProjectAssociations = append(e.data.ProjectAssociations, model.ProjectAssociation{WorkspaceID: in.WorkspaceID, ProjectID: p.ID})
	}
	return p, e.productCommitLocked(ctx, actor, p.ID, "project_created", p.ID)
}

// RecoverLegacyChatBinding adopts an already persisted runtime binding after the
// manual context-switch feature was removed. It never changes a native Session.
func (e *Engine) RecoverLegacyChatBinding(ctx context.Context, actor model.Actor, id string, expected, version int, binding model.ChatContext) (model.Conversation, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.Conversation{}, err
	}
	c := e.conversationLocked(actor, id)
	if c == nil || c.Kind != "chat" {
		return model.Conversation{}, ErrNotFound
	}
	if c.Version == version && c.Context == binding {
		return cloneProduct(*c), nil
	}
	if c.Version != expected || version != expected+1 || binding.Directory != "" && !filepath.IsAbs(binding.Directory) {
		return model.Conversation{}, ErrConflict
	}
	c.Context = binding
	c.Version = version
	return cloneProduct(*c), e.productCommitLocked(ctx, actor, "", "chat_binding_recovered", id)
}

// GroupAskInputs returns the input IDs of this project group's "ask AI"
// messages. Each one runs on its own thread, so replies are matched back to
// the group through the input that asked.
func (e *Engine) GroupAskInputs(actor model.Actor, conversation string) map[string]bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := map[string]bool{}
	if e.conversationLocked(e.canonicalActorLocked(actor), conversation) == nil {
		return out
	}
	rows, err := e.discussionRowsLocked(conversation, 0, 0)
	if err != nil {
		return out
	}
	for _, m := range rows {
		if m.Effect == "router" {
			out[m.InputID] = true
		}
	}
	return out
}

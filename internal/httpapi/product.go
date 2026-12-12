package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/superagent"
)

func queryInt(r *http.Request, key string, fallback int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return -2
	}
	return n
}

func productBody(w http.ResponseWriter, r *http.Request, out any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil {
		writeError(w, 400, "无效请求内容")
		return false
	}
	if d.Decode(new(any)) != io.EOF {
		writeError(w, 400, "请求只能包含一个 JSON 对象")
		return false
	}
	return true
}

func (s *Server) productResult(w http.ResponseWriter, result any, err error) {
	if err != nil {
		s.runtimeError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

// Returns false only for paths owned by an existing adapter.
func (s *Server) productAPI(w http.ResponseWriter, r *http.Request, actor model.Actor) bool {
	p := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/"), "/")
	if len(p) == 0 {
		return false
	}
	method := r.Method
	switch p[0] {
	case "workspaces":
		if len(p) == 2 && method == "GET" {
			spaces, err := s.e.PersonalWorkspaces(r.Context(), actor)
			if err != nil {
				s.productResult(w, nil, err)
				return true
			}
			for _, space := range spaces {
				if space.ID == p[1] {
					writeJSON(w, 200, space)
					return true
				}
			}
			writeError(w, 404, "个人空间不存在")
			return true
		}
		if len(p) == 1 && method == "GET" {
			v, err := s.e.PersonalWorkspaces(r.Context(), actor)
			s.productResult(w, map[string]any{"workspaces": v}, err)
			return true
		}
		if (len(p) == 1 && method == "POST") || (len(p) == 2 && method == "PATCH") {
			var in struct {
				ID              string `json:"id"`
				Name            string `json:"name"`
				ExpectedVersion int    `json:"expectedVersion"`
			}
			if !productBody(w, r, &in) {
				return true
			}
			if len(p) == 2 {
				if in.ID != "" && in.ID != p[1] {
					writeError(w, 400, "标识不一致")
					return true
				}
				in.ID = p[1]
			}
			v, err := s.e.SaveWorkspace(r.Context(), actor, in.ID, in.Name, in.ExpectedVersion)
			s.productResult(w, v, err)
			return true
		}
		if len(p) >= 3 && p[2] == "projects" {
			project := ""
			pinned, remove := false, false
			if len(p) == 4 && (method == "PUT" || method == "DELETE") {
				project = p[3]
				remove = method == "DELETE"
				if !remove {
					var in struct {
						Pinned bool `json:"pinned"`
					}
					if !productBody(w, r, &in) {
						return true
					}
					pinned = in.Pinned
				}
			} else if len(p) != 3 || method != "GET" {
				break
			}
			v, err := s.e.WorkspaceProjects(r.Context(), actor, p[1], project, pinned, remove)
			s.productResult(w, map[string]any{"projects": v}, err)
			return true
		}
		if len(p) == 3 && p[2] == "assistant" && method == "GET" {
			all, err := s.e.PersonalWorkspaces(r.Context(), actor)
			if err != nil {
				s.productResult(w, nil, err)
				return true
			}
			for _, space := range all {
				if space.ID == p[1] {
					v, e := s.e.Conversation(actor, space.AssistantID)
					s.productResult(w, v, e)
					return true
				}
			}
			writeError(w, 404, "个人空间不存在")
			return true
		}
		if len(p) >= 3 && (p[2] == "memory" || p[2] == "history") {
			return s.productMemory(w, r, actor, p)
		}
	case "chats":
		if len(p) == 1 && method == "GET" {
			writeJSON(w, 200, map[string]any{"chats": s.e.Conversations(actor, r.URL.Query().Get("workspaceId"), r.URL.Query().Get("projectId"), "chat", r.URL.Query().Get("archived") == "true")})
			return true
		}
		if len(p) == 1 && method == "POST" {
			var in engine.CreateChatInput
			if !productBody(w, r, &in) {
				return true
			}
			if err := s.resolveChatContext(r, actor, &in.Context); err != nil {
				s.productResult(w, nil, err)
				return true
			}
			v, err := s.e.CreateChat(r.Context(), actor, in)
			s.productResult(w, v, err)
			return true
		}
		if len(p) >= 2 {
			c, err := s.e.Conversation(actor, p[1])
			if err != nil || c.Kind != "chat" {
				writeError(w, 404, "Chat 不存在")
				return true
			}
			if len(p) == 2 && method == "GET" {
				writeJSON(w, 200, c)
				return true
			}
			if len(p) == 2 && method == "PATCH" {
				var in struct {
					ExpectedVersion int     `json:"expectedVersion"`
					Title           *string `json:"title,omitempty"`
					Archived        *bool   `json:"archived,omitempty"`
				}
				if !productBody(w, r, &in) {
					return true
				}
				v, err := s.e.UpdateChat(r.Context(), actor, c.ID, in.ExpectedVersion, in.Title, in.Archived)
				s.productResult(w, v, err)
				return true
			}
			if len(p) >= 3 {
				p[0] = "conversations"
				return s.productConversation(w, r, actor, p)
			}
		}
	case "conversations":
		return s.productConversation(w, r, actor, p)
	case "sessions":
		if len(p) == 4 && p[2] == "attachments" && method == "GET" {
			if s.cfg.Superagent == nil {
				s.productResult(w, nil, engine.ErrUnavailable)
				return true
			}
			response, err := s.cfg.Superagent.Stream(r.Context(), actor, "/v1/sessions/"+url.PathEscape(p[1])+"/attachments/"+url.PathEscape(p[3]))
			if err != nil {
				s.productResult(w, nil, err)
				return true
			}
			defer response.Body.Close()
			if response.StatusCode != 200 {
				writeError(w, response.StatusCode, "图片暂不可读取")
				return true
			}
			w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = io.Copy(w, response.Body)
			return true
		}

		if len(p) == 3 && p[2] == "follow" && method == "GET" {
			s.sessionStream(w, r, actor, p[1])
			return true
		}
		if (len(p) == 3 || len(p) == 4) && p[2] == "events" && method == "GET" {
			if s.cfg.Superagent == nil {
				s.productResult(w, nil, engine.ErrUnavailable)
				return true
			}
			path := "/v1/sessions/" + url.PathEscape(p[1]) + "/events"
			if len(p) == 4 {
				path += "/" + url.PathEscape(p[3])
			}
			v, err := s.cfg.Superagent.Request(r.Context(), actor, "GET", path+"?"+r.URL.RawQuery, nil)
			s.productResult(w, v, err)
			return true
		}
	case "media":
		if s.cfg.Superagent == nil {
			writeError(w, 503, "附件服务不可用")
			return true
		}
		var input any
		if method == "POST" && len(p) == 1 {
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 30_000_000))
			if d.Decode(&input) != nil {
				writeError(w, 400, "附件内容无效或过大")
				return true
			}
		} else if method != "GET" || !(len(p) == 2 || len(p) == 3 && p[2] == "content") {
			writeError(w, 404, "附件接口不存在")
			return true
		}
		path := "/v1/media"
		if len(p) >= 2 {
			path += "/" + url.PathEscape(p[1])
		}
		if len(p) == 3 {
			response, err := s.cfg.Superagent.Stream(r.Context(), actor, path+"/content")
			if err != nil {
				s.productResult(w, nil, err)
				return true
			}
			defer response.Body.Close()
			if response.StatusCode != 200 {
				writeError(w, response.StatusCode, "附件暂不可读取")
				return true
			}
			for _, header := range []string{"Content-Type", "Content-Disposition", "Cache-Control", "X-Content-Type-Options"} {
				w.Header().Set(header, response.Header.Get(header))
			}
			w.WriteHeader(200)
			_, _ = io.Copy(w, response.Body)
			return true
		}
		v, err := s.cfg.Superagent.Request(r.Context(), actor, method, path, input)
		s.productResult(w, v, err)
		return true
	case "node-access":
		if len(p) == 1 && method == http.MethodGet {
			project := r.URL.Query().Get("projectId")
			if project != "" {
				if err := s.e.RequireProjectAccess(actor, project); err != nil {
					s.productResult(w, nil, err)
					return true
				}
			}
			writeJSON(w, 200, map[string]any{"requests": s.e.NodeAccessViews(actor, project)})
			return true
		}
		if len(p) == 2 && method == http.MethodPost {
			var in struct {
				ExpectedVersion int    `json:"expectedVersion"`
				Action          string `json:"action"`
			}
			if !productBody(w, r, &in) {
				return true
			}
			v, err := s.e.DecideNodeAccess(r.Context(), actor, p[1], in.ExpectedVersion, in.Action)
			s.productResult(w, v, err)
			return true
		}
	case "inbox":
		if len(p) == 1 && method == "GET" {
			v, err := s.e.ProductInbox(r.Context(), actor)
			s.productResult(w, v, err)
			return true
		}
		if len(p) == 2 && p[1] == "read" && method == "POST" {
			var in struct {
				IDs []string `json:"ids"`
			}
			if !productBody(w, r, &in) {
				return true
			}
			v, err := s.e.ReadNotifications(r.Context(), actor, in.IDs)
			s.productResult(w, v, err)
			return true
		}
	case "projects":
		if len(p) == 3 && p[2] == "nodes" && method == "GET" {
			s.productProjectNodes(w, r, actor, p[1])
			return true
		}
		if len(p) == 2 && method == "PATCH" || len(p) == 3 && p[2] == "resources" && method == "PUT" {
			var in engine.ProductProjectUpdate
			if !productBody(w, r, &in) {
				return true
			}
			v, err := s.e.UpdateProductProject(r.Context(), actor, p[1], in)
			s.productResult(w, v, err)
			return true
		}
		if len(p) == 3 && (p[2] == "resources" || p[2] == "members") && method == "GET" {
			for _, project := range s.e.ProductProjects(actor) {
				if project.ID != p[1] {
					continue
				}
				if p[2] == "resources" {
					writeJSON(w, 200, map[string]any{"resources": project.Resources, "version": project.AccessVersion})
				} else {
					writeJSON(w, 200, map[string]any{"ownerId": project.OwnerID, "admins": project.Admins, "members": project.Members, "version": project.AccessVersion})
				}
				return true
			}
			writeError(w, 404, "项目不存在")
			return true
		}
		if len(p) == 3 && p[2] == "members" && method == "POST" || len(p) == 4 && p[2] == "members" && (method == "PATCH" || method == "DELETE") {
			var in struct {
				ActorID         string `json:"actorId"`
				Role            string `json:"role"`
				ExpectedVersion int    `json:"expectedVersion"`
			}
			if !productBody(w, r, &in) {
				return true
			}
			if len(p) == 4 {
				if in.ActorID != "" && in.ActorID != p[3] {
					writeError(w, 400, "标识不一致")
					return true
				}
				in.ActorID = p[3]
			}
			if method == "DELETE" {
				in.Role = "remove"
			}
			if in.Role == "" {
				in.Role = "member"
			}
			if err := s.importProjectShares(r, actor, p[1]); err != nil {
				s.productResult(w, nil, err)
				return true
			}
			actors, _ := s.superagentAccess()
			ids := []string{}
			for _, a := range actors {
				ids = append(ids, a.ID)
			}
			v, err := s.e.ProjectMember(r.Context(), actor, p[1], in.ActorID, in.Role, in.ExpectedVersion, ids)
			s.productResult(w, v, err)
			return true
		}
		if len(p) == 1 && method == "GET" {
			writeJSON(w, 200, map[string]any{"projects": s.e.ProductProjects(actor)})
			return true
		}
		if len(p) == 1 && method == "POST" {
			s.productCreateProject(w, r, actor)
			return true
		}
		if len(p) == 2 && method == "GET" {
			for _, project := range s.e.ProductProjects(actor) {
				if project.ID == p[1] {
					writeJSON(w, 200, project)
					return true
				}
			}
			writeError(w, 404, "项目不存在")
			return true
		}
		if len(p) >= 3 && p[2] == "tasks" {
			s.productTasks(w, r, actor, p)
			return true
		}
		if len(p) == 3 && p[2] == "assistant" && method == "GET" {
			v, err := s.e.EnsureProjectAssistant(r.Context(), actor, p[1])
			s.productResult(w, v, err)
			return true
		}
		if len(p) == 3 && p[2] == "group" && method == "GET" {
			v, err := s.e.EnsureDiscussion(r.Context(), actor, p[1], "")
			s.productResult(w, v, err)
			return true
		}
		if len(p) == 3 && p[2] == "members" && method == "PUT" {
			var in struct {
				ExpectedVersion int      `json:"expectedVersion"`
				Members         []string `json:"members"`
			}
			if !productBody(w, r, &in) {
				return true
			}
			actors, _ := s.superagentAccess()
			ids := []string{}
			for _, a := range actors {
				ids = append(ids, a.ID)
			}
			v, err := s.e.ProjectMembers(r.Context(), actor, p[1], in.ExpectedVersion, in.Members, ids)
			s.productResult(w, v, err)
			return true
		}
		if len(p) == 3 && p[2] == "leave" && method == "POST" {
			s.productLeave(w, r, actor, p[1])
			return true
		}
		if len(p) >= 3 && p[2] == "sessions" {
			s.productProjectSessions(w, r, actor, p)
			return true
		}
		return false
	case "nodes":
		if len(p) > 2 && p[2] == "shares" {
			s.productNodeShares(w, r, actor, p)
			return true
		}
		return false
	default:
		return false
	}
	writeError(w, 404, "接口不存在")
	return true
}

func (s *Server) productConversation(w http.ResponseWriter, r *http.Request, actor model.Actor, p []string) bool {
	if len(p) < 2 {
		writeError(w, 404, "对话不存在")
		return true
	}
	c, err := s.e.Conversation(actor, p[1])
	if err != nil {
		s.productResult(w, nil, err)
		return true
	}
	if len(p) == 2 && r.Method == "GET" {
		writeJSON(w, 200, c)
		return true
	}
	if len(p) == 3 && p[2] == "follow" && r.Method == "PUT" {
		var in struct {
			Following    *bool `json:"following"`
			ReadSequence *int  `json:"readSequence"`
		}
		if !productBody(w, r, &in) {
			return true
		}
		v, err := s.e.FollowConversation(r.Context(), actor, c.ID, in.Following, in.ReadSequence)
		s.productResult(w, v, err)
		return true
	}
	if len(p) >= 3 && p[2] == "session" {
		s.productConversationSession(w, r, actor, c, p[3:])
		return true
	}
	if len(p) == 3 && p[2] == "messages" && r.Method == "GET" {
		ids := r.URL.Query()["refresh"]
		updates, err := s.e.DiscussionMessageUpdates(actor, c.ID, ids)
		if err != nil {
			s.productResult(w, nil, err)
			return true
		}
		v, next, more, err := s.e.DiscussionMessages(actor, c.ID, queryInt(r, "after", 0), queryInt(r, "limit", 50), queryInt(r, "through", 0))
		result := map[string]any{"messages": v, "next": next, "hasMore": more}
		if err == nil {
			v = s.discussionReceipts(r, actor, c, v)
			result["messages"] = v
			if len(ids) > 0 {
				result["updates"] = s.discussionReceipts(r, actor, c, updates)
			}
			if (c.Kind == "project_group" || c.Kind == "project_assistant") && r.URL.Query().Get("replies") != "false" {
				result["replies"], result["repliesStatus"] = s.discussionReplies(r, actor, c)
				if c.Kind == "project_group" {
					result["taskUpdates"] = s.groupTasks(r, actor, c.ProjectID)
				}
			}
			_, err = s.e.Conversation(actor, c.ID) // membership may change during the runtime read
		}
		s.productResult(w, result, err)
		return true
	}
	preview := len(p) == 4 && p[2] == "messages" && p[3] == "preview"
	if (len(p) == 3 && p[2] == "messages" || preview) && r.Method == "POST" {
		var in model.DiscussionInput
		if !productBody(w, r, &in) {
			return true
		}
		ticket, thread := "", ""
		var err error
		if in.Delivery != "discussion_only" || in.ReplyEvent != nil {
			ticket, thread, err = s.e.DiscussionTarget(r.Context(), actor, c)
		}
		if err != nil {
			s.productResult(w, nil, err)
			return true
		}
		if in.ReplyEvent != nil {
			if err := s.validateDiscussionEvent(r, actor, c, ticket, *in.ReplyEvent); err != nil {
				s.productResult(w, nil, err)
				return true
			}
		}
		if preview {
			v, err := s.e.PreviewDiscussion(actor, c.ID, in, ticket, thread)
			s.productResult(w, v, err)
			return true
		}
		if len(in.Attachments) > 0 {
			if s.cfg.Superagent == nil {
				s.productResult(w, nil, engine.ErrUnavailable)
				return true
			}
			if _, err := s.cfg.Superagent.Request(r.Context(), actor, "POST", "/v1/media/validate", map[string]any{"ids": in.Attachments}); err != nil {
				s.productResult(w, nil, err)
				return true
			}
		}
		m, err := s.e.SaveDiscussion(r.Context(), actor, c.ID, in, ticket, thread)
		if err != nil {
			s.productResult(w, nil, err)
			return true
		}
		if len(m.Attachments) > 0 && c.ProjectID != "" {
			if err := s.e.EnsureProductRuntime(r.Context(), actor, c.ProjectID); err != nil {
				s.productResult(w, nil, err)
				return true
			}
			if _, err := s.cfg.Superagent.Request(r.Context(), actor, "POST", "/v1/media/grant", map[string]any{"ids": m.Attachments, "projectId": c.ProjectID}); err != nil {
				s.productResult(w, nil, err)
				return true
			}
		}
		if m.DeliveryState == "saved" || m.DeliveryState == "accepted" {
			writeJSON(w, 200, m)
			return true
		}
		receipt, sendErr := s.deliverDiscussion(r, actor, c, m)
		v, err := s.e.RecordDiscussionDelivery(r.Context(), actor, c.ID, m.ID, receipt, deliveryFailure(sendErr))
		if err != nil {
			s.productResult(w, nil, err)
			return true
		}
		writeJSON(w, http.StatusAccepted, v)
		return true
	}
	writeError(w, 404, "接口不存在")
	return true
}

func (s *Server) deliverDiscussion(r *http.Request, actor model.Actor, c model.Conversation, m model.DiscussionMessage) (json.RawMessage, error) {
	if s.cfg.Superagent == nil {
		return nil, engine.ErrUnavailable
	}
	if m.Effect == "worker" || m.Effect == "router" {
		if err := s.e.EnsureProductRuntime(r.Context(), actor, c.ProjectID); err != nil {
			return nil, err
		}
		thread := m.ThreadID
		if thread == "" {
			// Each "ask AI" in the project group is its own request. Sharing
			// the group's ID as the thread would let the first task created
			// from the group subscribe to it and receive every later request,
			// waking finished tasks instead of asking the Router.
			thread = c.ID
			if c.Kind == "project_group" {
				thread = "group-ask-" + m.InputID
			}
			if c.Kind == "project_assistant" {
				// Each message is its own request; the project assistant sees the
				// whole conversation in its own session anyway.
				thread = "assistant-ask-" + m.InputID
			}
		}
		text := m.Text + "\n\n[共同讨论来源 taskId=" + c.TaskID + "；可用 relay_discussion_read 分页读取。最新用户输入优先于旧积压，解释性提问不自动恢复之前的实施。]"
		if c.Kind == "project_group" {
			text = m.Text + "\n\n[项目群中明确交给 AI 的本条请求；群聊与任务评论区分别存在，其他普通群消息不是执行指令。]"
		}
		if c.Kind == "project_assistant" {
			text = m.Text + "\n\n[项目成员在项目助手对话中直接写给你的消息。能直接回答就用 orchestrator_reply purpose=answer 回答；明确要求做事时再建任务。]"
		}
		input := map[string]any{"id": m.InputID, "text": text, "threadId": thread, "explicit": true, "source": m.Source, "attachments": append([]string{}, m.Attachments...)}
		if m.TicketID != "" {
			input["ticketId"] = m.TicketID
		} else if m.Effect == "worker" {
			anchor, err := s.e.DiscussionDispatchAnchor(actor, c.ProjectID, c.TaskID)
			if err != nil {
				return nil, err
			}
			input["targetInputId"] = anchor
		}
		return s.cfg.Superagent.Request(r.Context(), actor, "POST", "/v1/projects/"+url.PathEscape(c.ProjectID)+"/inputs", input)
	}
	return s.personalRuntime(r, actor, c, "POST", "/inputs", map[string]any{"id": m.ID, "text": m.Text, "source": m.Source, "attachments": append([]string{}, m.Attachments...), "mode": func() string {
		if m.Mode == "queue" {
			return "queue"
		}
		return "steer"
	}()})
}

func (s *Server) productTasks(w http.ResponseWriter, r *http.Request, actor model.Actor, p []string) {
	project := p[1]
	if len(p) == 5 && p[4] == "collaboration" && r.Method == "PATCH" {
		var in struct {
			Version      *int      `json:"version"`
			Participants *[]string `json:"participants"`
			SyncToGroup  *bool     `json:"syncToGroup"`
		}
		if !productBody(w, r, &in) {
			return
		}
		if in.Version == nil || in.Participants == nil || in.SyncToGroup == nil {
			writeError(w, 400, "需要版本、参与人员和群同步设置")
			return
		}
		value, err := s.e.ConfigureTaskCollaboration(r.Context(), actor, project, p[3], *in.Version, *in.Participants, *in.SyncToGroup)
		s.productResult(w, value, err)
		return
	}
	if len(p) == 3 && r.Method == "POST" || len(p) == 4 && r.Method == "PATCH" {
		var in struct {
			engine.SuperagentDraftInput
			Dispatch  bool                        `json:"dispatch"`
			StartMode string                      `json:"startMode"`
			Source    *model.TaskMessageSelection `json:"source,omitempty"`
		}
		if !productBody(w, r, &in) {
			return
		}
		if in.StartMode != "" && in.StartMode != "planning" && in.StartMode != "discussion" {
			writeError(w, 400, "无效创建方式")
			return
		}
		if len(p) == 4 {
			if in.ID != "" && in.ID != p[3] {
				writeError(w, 400, "标识不一致")
				return
			}
			in.ID = p[3]
		}
		if in.Source != nil {
			source, err := s.taskMessageSource(r, actor, project, *in.Source)
			if err != nil {
				s.productResult(w, nil, err)
				return
			}
			in.SuperagentDraftInput.MessageSource = source
		}
		d, err := s.e.SaveProductTask(r.Context(), actor, project, in.SuperagentDraftInput)
		if err != nil {
			s.productResult(w, nil, err)
			return
		}
		c, err := s.e.EnsureDiscussion(r.Context(), actor, project, d.ID)
		if err == nil && (in.Dispatch || in.StartMode == "planning") {
			d, err = s.e.DispatchProductTask(r.Context(), actor, project, d.ID, d.Version)
			if err != nil && d.ID != "" {
				message := d.StartFailure
				if message == "" {
					message = "尚未确认项目助手是否接手，请在原任务核对或重试交办。"
				}
				writeJSON(w, http.StatusAccepted, map[string]any{"entry": d, "conversationId": c.ID, "dispatchError": message})
				return
			}
		}
		s.productResult(w, map[string]any{"entry": d, "conversationId": c.ID}, err)
		return
	}
	if len(p) == 5 && p[4] == "dispatch" && r.Method == "POST" {
		var in struct {
			Version int `json:"version"`
		}
		if !productBody(w, r, &in) {
			return
		}
		v, err := s.e.DispatchProductTask(r.Context(), actor, project, p[3], in.Version)
		s.productResult(w, v, err)
		return
	}
	tasks, err := s.e.ProductTasks(r.Context(), actor, project)
	if err != nil {
		s.productResult(w, nil, err)
		return
	}
	if len(p) == 3 && r.Method == "GET" {
		writeJSON(w, 200, map[string]any{"tasks": tasks})
		return
	}
	for _, task := range tasks {
		if len(p) < 4 || task.Entry.ID != p[3] {
			continue
		}
		if len(p) == 4 && r.Method == "GET" {
			writeJSON(w, 200, task)
			return
		}
		if len(p) == 5 && p[4] == "follow" && (r.Method == "PUT" || r.Method == "DELETE") {
			following := r.Method == "PUT"
			v, err := s.e.FollowConversation(r.Context(), actor, task.ConversationID, &following, nil)
			s.productResult(w, v, err)
			return
		}
		if task.Entry.TicketID == "" {
			writeError(w, 409, "事项尚未关联运行时任务")
			return
		}
		if len(p) >= 5 {
			if len(p) == 7 && p[4] == "questions" && p[6] == "answer" {
				p = p[:6]
			}
			copy := r.Clone(r.Context())
			u := *r.URL
			copy.URL = &u
			copy.URL.Path = "/api/superagent/projects/" + project + "/tasks/" + task.Entry.TicketID + "/" + strings.Join(p[4:], "/")
			s.superagent(w, copy, actor)
			return
		}
	}
	writeError(w, 404, "任务不存在")
}

// deliveryFailure separates a refusal the runtime decided on purpose from an
// outcome nobody knows. A refusal (4xx) carries a reason the person can act
// on and will repeat on retry; only transport errors and 5xx are "unconfirmed".
func deliveryFailure(err error) *engine.DeliveryFailure {
	if err == nil {
		return nil
	}
	var refused *superagent.Error
	if errors.As(err, &refused) && refused.Status >= 400 && refused.Status < 500 && refused.Message != "" {
		return &engine.DeliveryFailure{Refused: true, Reason: refused.Message}
	}
	if errors.Is(err, engine.ErrConflict) || errors.Is(err, engine.ErrForbidden) || errors.Is(err, engine.ErrNotFound) {
		return &engine.DeliveryFailure{Refused: true, Reason: engineErrorText(err)}
	}
	return &engine.DeliveryFailure{}
}

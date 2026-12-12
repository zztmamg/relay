package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/superagent"
)

func (s *Server) personalRuntime(r *http.Request, actor model.Actor, c model.Conversation, method, suffix string, body any) (json.RawMessage, error) {
	if s.cfg.Superagent == nil {
		return nil, engine.ErrUnavailable
	}
	if c.Kind != "assistant" && c.Kind != "chat" {
		return nil, engine.ErrBadRequest
	}
	owner := actor
	if c.OwnerID != "" {
		owner.ID = c.OwnerID
	}
	config := map[string]any{"id": c.ID, "sessionId": c.SessionID, "kind": c.Kind, "owner": map[string]any{"id": owner.ID, "role": owner.Role}, "version": c.Version}
	if c.WorkspaceID != "" {
		config["workspaceId"] = c.WorkspaceID
	}
	if c.Context.ProjectID != "" {
		config["defaultProjectId"] = c.Context.ProjectID
	}
	node := c.Context.NodeID
	if node == "" && c.Kind == "assistant" {
		// The personal assistant works on the node chosen in settings.
		node = s.e.DefaultNode(owner)
	}
	if node == "" {
		node = "local"
	}
	config["nodeId"] = node
	if c.Context.Directory != "" {
		config["cwd"] = c.Context.Directory
	}
	path := "/v1/conversations/" + url.PathEscape(c.ID)
	bound, err := s.cfg.Superagent.Request(r.Context(), actor, "PUT", path, config)
	if err != nil {
		return nil, err
	}
	// Old clients may still hold the pre-switch binding. Adopt only the
	// persisted runtime result; this cannot request or execute an environment change.
	var binding struct {
		ID        string            `json:"id"`
		SessionID string            `json:"sessionId"`
		Version   int               `json:"version"`
		Context   model.ChatContext `json:"context"`
	}
	if err := json.Unmarshal(bound, &binding); err != nil {
		return nil, fmt.Errorf("读取会话绑定失败: %w", err)
	}
	if c.Kind == "chat" && binding.Version > c.Version {
		if binding.ID != c.ID || binding.SessionID != c.SessionID {
			return nil, engine.ErrConflict
		}
		c, err = s.e.RecoverLegacyChatBinding(r.Context(), actor, c.ID, c.Version, binding.Version, binding.Context)
		if err != nil {
			return nil, err
		}
	}
	if c.Kind == "chat" && method == http.MethodPost && suffix == "/inputs" {
		if c.Context.NodeID == "" {
			c.Context.NodeID = "local"
		}
		nodeOwner, exists := s.nodeOwner(c.Context.NodeID)
		if !exists {
			return nil, engine.ErrNotFound
		}
		if nodeOwner != actor.ID {
			// Private history stays readable after project removal, but that
			// private ownership cannot grant new work on another user's node.
			target := c.Context
			if err := s.resolveChatContext(r, actor, &target); err != nil {
				return nil, err
			}
		}
	}
	if method == "PUT" && suffix == "" {
		return bound, nil
	}
	return s.cfg.Superagent.Request(r.Context(), actor, method, path+suffix, body)
}

func (s *Server) productConversationSession(w http.ResponseWriter, r *http.Request, actor model.Actor, c model.Conversation, parts []string) {
	suffix := ""
	if len(parts) > 0 {
		suffix = "/" + strings.Join(parts, "/")
	}
	if r.URL.RawQuery != "" {
		suffix += "?" + r.URL.RawQuery
	}
	var input any
	if r.Method != "GET" {
		if !productBody(w, r, &input) {
			return
		}
	}
	if c.Kind == "project_assistant" {
		if s.cfg.Superagent == nil {
			s.productResult(w, nil, engine.ErrUnavailable)
			return
		}
		if err := s.e.EnsureProductRuntime(r.Context(), actor, c.ProjectID); err != nil {
			s.productResult(w, nil, err)
			return
		}
		_, err := s.cfg.Superagent.Request(r.Context(), actor, "POST", "/v1/projects/"+url.PathEscape(c.ProjectID)+"/router", map[string]any{})
		if err != nil {
			s.productResult(w, nil, err)
			return
		}
		result, err := s.cfg.Superagent.Request(r.Context(), actor, r.Method, "/v1/projects/"+url.PathEscape(c.ProjectID)+"/sessions/"+url.PathEscape("relay-router-"+c.ProjectID)+suffix, input)
		if err == nil {
			_, err = s.e.Conversation(actor, c.ID)
		}
		s.productResult(w, result, err)
		return
	}
	if c.Kind == "task" {
		if s.cfg.Superagent == nil {
			s.productResult(w, nil, engine.ErrUnavailable)
			return
		}
		// A human stop forbids further delivery, not reading the original
		// Session. Only mutations need the live discussion target check.
		if r.Method != http.MethodGet {
			if _, _, err := s.e.DiscussionTarget(r.Context(), actor, c); err != nil {
				s.productResult(w, nil, err)
				return
			}
		}
		// The session id is read from the authoritative Ticket projection.
		tasks, err := s.e.ProductTasks(r.Context(), actor, c.ProjectID)
		if err != nil {
			s.productResult(w, nil, err)
			return
		}
		for _, t := range tasks {
			if t.Entry.ID != c.TaskID {
				continue
			}
			if t.Entry.TicketID == "" {
				writeError(w, 409, "任务助手还没有开始工作")
				return
			}
			var v struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(t.Runtime, &v)
			if v.SessionID == "" {
				writeError(w, 503, "会话尚未创建")
				return
			}
			result, err := s.cfg.Superagent.Request(r.Context(), actor, r.Method, "/v1/projects/"+url.PathEscape(c.ProjectID)+"/sessions/"+url.PathEscape(v.SessionID)+suffix, input)
			if err == nil {
				_, err = s.e.Conversation(actor, c.ID)
			}
			s.productResult(w, result, err)
			return
		}
		writeError(w, 404, "会话不存在")
		return
	}
	if len(parts) == 1 && parts[0] == "fork" && r.Method == "POST" {
		body, ok := input.(map[string]any)
		if !ok {
			s.productResult(w, nil, engine.ErrBadRequest)
			return
		}
		id, _ := body["id"].(string)
		if id == "" {
			s.productResult(w, nil, engine.ErrBadRequest)
			return
		}
		raw, err := s.personalRuntime(r, actor, c, "POST", "/fork", input)
		if err != nil {
			s.productResult(w, nil, err)
			return
		}
		var fork struct {
			NodeID    string `json:"nodeId"`
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(raw, &fork) != nil || fork.SessionID == "" {
			s.productResult(w, nil, engine.ErrUnavailable)
			return
		}
		v, err := s.e.RegisterChatFork(r.Context(), actor, c.ID, id, fork.SessionID, fork.NodeID)
		s.productResult(w, v, err)
		return
	}
	result, err := s.personalRuntime(r, actor, c, r.Method, suffix, input)
	s.productResult(w, result, err)
}

func (s *Server) validateDiscussionEvent(r *http.Request, actor model.Actor, c model.Conversation, ticket string, ref model.DiscussionEventRef) error {
	if ref.Sequence < 0 || ref.SessionID == "" || s.cfg.Superagent == nil {
		return engine.ErrBadRequest
	}
	path := ""
	if c.Kind == "task" {
		tasks, err := s.e.ProductTasks(r.Context(), actor, c.ProjectID)
		if err != nil {
			return err
		}
		for _, t := range tasks {
			if t.Entry.ID == c.TaskID {
				var rt struct {
					ID        string `json:"id"`
					SessionID string `json:"sessionId"`
				}
				_ = json.Unmarshal(t.Runtime, &rt)
				if rt.ID != ticket || rt.SessionID != ref.SessionID {
					return engine.ErrBadRequest
				}
				path = "/v1/projects/" + url.PathEscape(c.ProjectID) + "/sessions/" + url.PathEscape(ref.SessionID)
			}
		}
	} else if c.SessionID == ref.SessionID {
		path = "/v1/conversations/" + url.PathEscape(c.ID)
	}
	if path == "" {
		return engine.ErrBadRequest
	}
	raw, err := s.cfg.Superagent.Request(r.Context(), actor, "GET", fmt.Sprintf("%s?after=%d&limit=1", path, ref.Sequence-1), nil)
	if err != nil {
		return err
	}
	var page struct {
		Events []struct {
			Seq  int    `json:"seq"`
			Type string `json:"type"`
		} `json:"events"`
	}
	if json.Unmarshal(raw, &page) != nil || len(page.Events) != 1 || page.Events[0].Seq != ref.Sequence || page.Events[0].Type != "assistant/message" {
		return fmt.Errorf("%w: 回复引用必须是本会话的公开 AI 消息", engine.ErrBadRequest)
	}
	return nil
}

func (s *Server) productMemory(w http.ResponseWriter, r *http.Request, actor model.Actor, p []string) bool {
	spaces, err := s.e.PersonalWorkspaces(r.Context(), actor)
	if err != nil {
		s.productResult(w, nil, err)
		return true
	}
	found := false
	for _, space := range spaces {
		found = found || space.ID == p[1]
	}
	if !found {
		writeError(w, 404, "个人空间不存在")
		return true
	}
	if s.cfg.Superagent == nil {
		writeError(w, 503, "任务服务尚未连接")
		return true
	}
	if p[2] == "history" {
		if len(p) == 4 && p[3] == "search" && r.Method == "GET" {
			s.productHistory(w, r, actor, p[1])
			return true
		}
		writeError(w, 404, "接口不存在")
		return true
	}
	path := "/v1/memory/" + url.PathEscape(p[1])
	var input any
	if len(p) == 4 && p[3] == "operations" && r.Method == "POST" {
		path += "/operations"
		if !productBody(w, r, &input) {
			return true
		}
	} else if len(p) != 3 || r.Method != "GET" {
		writeError(w, 404, "接口不存在")
		return true
	}
	v, err := s.cfg.Superagent.Request(r.Context(), actor, r.Method, path, input)
	s.productResult(w, v, err)
	return true
}

func (s *Server) productHistory(w http.ResponseWriter, r *http.Request, actor model.Actor, workspace string) {
	if s.cfg.Superagent == nil {
		writeError(w, 503, "任务服务尚未连接")
		return
	}

	v, err := s.cfg.Superagent.Request(r.Context(), actor, "GET", "/v1/history/"+url.PathEscape(workspace)+"?"+r.URL.RawQuery, nil)
	s.productResult(w, v, err)
}

func projectReferencesNode(project model.Project, node string) bool {
	if project.NodeID == node {
		return true
	}
	for _, resource := range project.Resources {
		if resource.NodeID == node {
			return true
		}
	}
	return false
}

func (s *Server) resolveChatContext(r *http.Request, actor model.Actor, target *model.ChatContext) error {
	var project model.Project
	if target.ProjectID != "" {
		for _, p := range s.e.ProductProjects(actor) {
			if p.ID == target.ProjectID {
				project = p
				break
			}
		}
		if project.ID == "" {
			return engine.ErrNotFound
		}
		if target.NodeID == "" {
			target.NodeID = project.NodeID
		}
		if target.Directory == "" {
			target.Directory = project.Path
		}
	}
	if target.NodeID == "" {
		target.NodeID = "local"
	}
	// The control host holds platform credentials, every node's SSH identity
	// and all private sessions, so only its owner may start a personal chat
	// there. Other members use their own node or one shared to a project.
	if target.NodeID == "local" {
		if owner, _ := s.nodeOwner("local"); owner == actor.ID || actor.IsOwner() {
			return nil
		}
		return fmt.Errorf("%w: 控制主机只对所有者开放；请选择你自己的节点，或已向项目共享的节点", engine.ErrForbidden)
	}
	owner, exists := s.nodeOwner(target.NodeID)
	if !exists {
		return engine.ErrNotFound
	}
	if owner == actor.ID {
		return nil
	}
	if project.ID == "" {
		return engine.ErrForbidden
	}
	if !projectReferencesNode(project, target.NodeID) {
		return engine.ErrForbidden
	}
	if err := s.importProjectShares(r, actor, project.ID); err != nil {
		return err
	}
	for _, share := range s.e.NodeShares(actor, target.NodeID) {
		if share.ProjectID == project.ID && share.State == "active" {
			if share.RequireApproval {
				return fmt.Errorf("%w: 需要申请的节点不能作为私人会话的工作节点", engine.ErrForbidden)
			}
			return nil
		}
	}
	return fmt.Errorf("%w: 节点尚未向项目开放，或共享正在收尾／已撤销", engine.ErrConflict)
}

func (s *Server) productProjectSessions(w http.ResponseWriter, r *http.Request, actor model.Actor, p []string) {
	if len(p) == 3 && r.Method == "GET" {
		if err := s.e.RequireProjectAccess(actor, p[1]); err != nil {
			s.productResult(w, nil, err)
			return
		}
		v := json.RawMessage(`{"sessions":[]}`)
		status := "unconfigured"
		if s.cfg.Superagent != nil {
			raw, err := s.cfg.Superagent.Request(r.Context(), actor, "GET", "/v1/projects/"+url.PathEscape(p[1])+"/sessions", nil)
			if err == nil {
				v = raw
				status = "available"
			} else {
				status = "unavailable"
				var missing *superagent.Error
				if errors.As(err, &missing) && missing.Status == http.StatusNotFound {
					status = "unbound"
				}
			}
		}
		if err := s.e.RequireProjectAccess(actor, p[1]); err != nil {
			s.productResult(w, nil, err)
			return
		}
		s.productResult(w, map[string]any{"runtime": v, "runtimeStatus": status, "chats": s.e.Conversations(actor, "", p[1], "chat")}, nil)
		return
	}
	copy := r.Clone(r.Context())
	u := *r.URL
	copy.URL = &u
	copy.URL.Path = "/api/superagent/" + strings.Join(p, "/")
	s.superagent(w, copy, actor)
}

func (s *Server) productCreateProject(w http.ResponseWriter, r *http.Request, actor model.Actor) {
	var in engine.ProductProjectInput
	if !productBody(w, r, &in) {
		return
	}
	v, err := s.e.CreateProductProject(r.Context(), actor, in)
	s.productResult(w, v, err)
}

// AssistantRuntime lets the IM entry talk to the assistant of one of the
// person's own workspaces, through the same binding the web uses.
func (s *Server) AssistantRuntime(ctx context.Context, actor model.Actor, assistantID, method, suffix string, body any) (json.RawMessage, error) {
	c, err := s.e.Conversation(actor, assistantID)
	if err != nil || c.Kind != "assistant" {
		return nil, engine.ErrNotFound
	}
	r, err := http.NewRequestWithContext(ctx, method, "/", nil)
	if err != nil {
		return nil, err
	}
	return s.personalRuntime(r, actor, c, method, suffix, body)
}

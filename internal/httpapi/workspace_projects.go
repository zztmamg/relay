package httpapi

import (
	"net/http"
	"path/filepath"
	"relay/internal/engine"
	"relay/internal/model"
)

// These routes are only on the private DSH socket. The conversation's
// persisted owner and workspace, never a tool parameter, select the scope.
func (s *Server) workspaceProjects(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	actorID, conversationID, sessionID := q.Get("actor"), q.Get("conversation"), q.Get("session")
	actors, _ := s.superagentAccess()
	var actor model.Actor
	for _, a := range actors {
		if a.ID == actorID {
			actor = a
			break
		}
	}
	c, err := s.e.Conversation(actor, conversationID)
	if err != nil || actor.ID == "" || c.OwnerID != actor.ID || c.WorkspaceID == "" || c.SessionID != sessionID || (c.Kind != "assistant" && c.Kind != "chat") {
		writeError(w, 404, "原会话不存在或已切换，请刷新后重试")
		return
	}
	switch r.Method {
	case http.MethodGet:
		refs, err := s.e.WorkspaceProjects(r.Context(), actor, c.WorkspaceID, "", false, false)
		if err != nil {
			s.productResult(w, nil, err)
			return
		}
		linked := map[string]bool{}
		for _, ref := range refs {
			linked[ref.ProjectID] = true
		}
		// Attaching an explicit project to a private Chat does not automatically
		// pin it in the workspace or modify its membership.
		if c.Kind == "chat" && c.Context.ProjectID != "" {
			linked[c.Context.ProjectID] = true
		}
		type summary struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			NeedsDirectory bool   `json:"needsDirectory,omitempty"`
		}
		result := []summary{}
		for _, p := range s.e.ProductProjects(actor) {
			if linked[p.ID] {
				result = append(result, summary{ID: p.ID, Name: p.Name, NeedsDirectory: !filepath.IsAbs(p.Path)})
			}
		}
		writeJSON(w, 200, map[string]any{"projects": result})
	case http.MethodPost:
		if !actor.IsOwner() || c.Kind != "assistant" {
			writeError(w, 403, "项目须由所有者的个人助手创建")
			return
		}
		var in struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Description string `json:"description"`
			Directory   string `json:"directory"`
		}
		if !productBody(w, r, &in) {
			return
		}
		project, err := s.e.CreateProductProject(r.Context(), actor, engine.ProductProjectInput{
			ID: in.ID, WorkspaceID: c.WorkspaceID, Name: in.Name, Description: in.Description, Directory: in.Directory, NodeID: s.e.DefaultNode(actor),
		})
		if err != nil {
			s.productResult(w, nil, err)
			return
		}
		writeJSON(w, 200, map[string]string{"id": project.ID, "name": project.Name, "directory": project.Path, "nodeId": project.NodeID})
	default:
		writeError(w, 405, "不支持的操作")
	}
}

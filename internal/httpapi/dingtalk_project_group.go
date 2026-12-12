package httpapi

import (
	"net/http"
	"strings"
	"time"

	"relay/internal/dingtalkops"
	"relay/internal/model"
)

// The browser selects a project and a conversation. Organization, application
// and authorized profile come from the control host, never from form fields.
func (s *Server) dingTalkProjectGroup(w http.ResponseWriter, r *http.Request, actor model.Actor, run dingtalkops.Runner) {
	project := r.URL.Query().Get("project_id")
	binding, err := s.e.ProjectGroupBinding(actor, project)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var in struct {
			Action         string     `json:"action"`
			ConversationID string     `json:"conversation_id"`
			CreatedAt      *time.Time `json:"created_at"`
		}
		if !productBody(w, r, &in) {
			return
		}
		switch in.Action {
		case "bind":
			err = s.e.BindExistingProjectGroup(r.Context(), actor, project, in.ConversationID, run)
		case "unbind":
			_, err = s.e.Execute(r.Context(), actor, model.Command{Type: "project.group.unbind", Payload: map[string]any{
				"project_id": project, "conversation_id": in.ConversationID, "created_at": in.CreatedAt,
			}})
		default:
			writeError(w, http.StatusBadRequest, "请选择绑定或解绑")
			return
		}
		if err == nil {
			binding, err = s.e.ProjectGroupBinding(actor, project)
		}
		if err != nil {
			writeEngineError(w, err)
			return
		}
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	c := s.cfg.Connections.DingTalk()
	corp, user, ok := strings.Cut(c.DWSProfile, ":")
	view := map[string]any{
		"bound":              binding.ProjectID != "",
		"configured":         c.Enabled && c.ClientID != "" && c.ClientSecret != "",
		"profile_configured": ok && corp != "" && user != "" && !strings.Contains(user, ":") && (c.CorpID == "" || corp == c.CorpID),
	}
	if binding.ProjectID != "" {
		view["conversation_id"] = binding.ConversationID
		view["created_at"] = binding.CreatedAt
		view["current_application"] = binding.AccountID == c.ClientID && (c.CorpID == "" || binding.CorpID == c.CorpID)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, view)
}

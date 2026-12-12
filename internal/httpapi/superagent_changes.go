package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"

	"relay/internal/model"
)

func (s *Server) superagentChanges(w http.ResponseWriter, r *http.Request, actor model.Actor, project, ticket string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "不支持此操作")
		return
	}
	path := "/v1/projects/" + url.PathEscape(project) + "/tasks/" + url.PathEscape(ticket) + "/code?" + url.Values{"path": {r.URL.Query().Get("directory")}}.Encode()
	read := func() (model.SuperagentCode, error) {
		var code model.SuperagentCode
		raw, err := s.cfg.Superagent.Request(r.Context(), actor, http.MethodGet, path, nil)
		if err == nil {
			err = json.Unmarshal(raw, &code)
		}
		return code, err
	}
	code, err := read()
	if err != nil {
		s.runtimeError(w, err)
		return
	}
	if code.ProjectID != project || code.TaskID != ticket {
		writeError(w, http.StatusConflict, "任务代码归属已变化")
		return
	}
	scope := r.URL.Query().Get("scope")
	var comment model.ChangeComment
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		if json.NewDecoder(r.Body).Decode(&comment) != nil {
			writeError(w, http.StatusBadRequest, "评论格式无效")
			return
		}
		scope = comment.Scope
	}
	if scope == "" {
		scope = "working"
	}
	changes, err := s.e.SuperagentChanges(r.Context(), actor, code, scope)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	current, err := read()
	if err != nil {
		s.runtimeError(w, err)
		return
	}
	if current != code {
		writeError(w, http.StatusConflict, "任务或代码版本已变化，请重新读取")
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, changes)
		return
	}
	saved, err := s.e.CommentSuperagentChanges(r.Context(), actor, code, changes, comment)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

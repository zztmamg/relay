package httpapi

import (
	"encoding/json"
	"net/http"

	"relay/internal/engine"
	"relay/internal/model"
)

func (s *Server) superagentDrafts(w http.ResponseWriter, r *http.Request, actor model.Actor, project string, parts []string) {
	if len(parts) == 3 && r.Method == http.MethodGet {
		drafts, err := s.e.SuperagentDrafts(actor, project)
		if err != nil {
			writeEngineError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"drafts": drafts})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 100000)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if len(parts) == 3 && r.Method == http.MethodPost {
		var input engine.SuperagentDraftInput
		if err := decoder.Decode(&input); err != nil {
			writeError(w, 400, "无效待办内容")
			return
		}
		draft, err := s.e.SaveSuperagentDraft(r.Context(), actor, project, input)
		if err != nil {
			writeEngineError(w, err)
			return
		}
		writeJSON(w, 200, draft)
		return
	}
	if len(parts) == 5 && parts[4] == "start" && r.Method == http.MethodPost {
		var input struct {
			Version int `json:"version"`
		}
		if err := decoder.Decode(&input); err != nil {
			writeError(w, 400, "需要启动的保存版本")
			return
		}
		draft, err := s.e.StartSuperagentDraft(r.Context(), actor, project, parts[3], input.Version)
		if err != nil {
			s.runtimeError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, draft)
		return
	}
	writeError(w, 404, "接口不存在")
}

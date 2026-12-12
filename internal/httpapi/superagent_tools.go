package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"relay/internal/engine"
)

// Only the private runtime socket mounts this route. Model arguments never
// supply a project, Ticket, URL, authentication header or human identity.
func (s *Server) superagentProjectTools(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/project-tools/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		writeError(w, 404, "项目工具入口不存在")
		return
	}
	if r.Method == http.MethodGet {
		result, err := s.e.SuperagentToolCatalog(r.Context(), parts[0], parts[1])
		if err != nil {
			s.runtimeError(w, err)
			return
		}
		writeJSON(w, 200, result)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "方法不支持")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input engine.ProjectToolInput
	if decoder.Decode(&input) != nil {
		writeError(w, 400, "项目工具请求无效")
		return
	}
	result, err := s.e.CallSuperagentTool(r.Context(), parts[0], parts[1], input)
	if err != nil {
		s.runtimeError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

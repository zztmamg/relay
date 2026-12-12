package httpapi

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/superagent"
)

func (s *Server) superagent(w http.ResponseWriter, r *http.Request, actor model.Actor) {
	// Backlog persistence does not depend on a live or configured runtime.
	draftParts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/superagent"), "/"), "/")
	if len(draftParts) >= 3 && draftParts[0] == "projects" && draftParts[2] == "drafts" {
		s.superagentDrafts(w, r, actor, draftParts[1], draftParts)
		return
	}
	if len(draftParts) >= 3 && draftParts[0] == "projects" && draftParts[2] == "deployments" {
		s.deployments(w, r, actor, draftParts[1], draftParts)
		return
	}
	if s.cfg.Superagent == nil {
		writeError(w, http.StatusServiceUnavailable, "Super-agent 运行时尚未接入")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/superagent")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) > 0 && parts[0] == "wss" {
		s.superagentWss(w, r, actor, path, parts)
		return
	}
	if path == "/health" && r.Method == http.MethodGet {
		s.runtimeRequest(w, r, actor, "/v1/health", nil)
		return
	}
	if path == "/models" && r.Method == http.MethodGet {
		s.runtimeRequest(w, r, actor, "/v1/models", nil)
		return
	}
	if len(parts) < 2 || parts[0] != "projects" || strings.Contains(parts[1], "%") {
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}
	state, err := s.e.State(actor)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	var project *model.Project
	actor = state.Actor
	for i := range state.Projects {
		if state.Projects[i].ID == parts[1] {
			project = &state.Projects[i]
			break
		}
	}
	if project == nil {
		writeError(w, http.StatusNotFound, "项目不存在")
		return
	}
	if len(parts) == 5 && parts[2] == "tasks" && parts[4] == "changes" {
		s.superagentChanges(w, r, actor, project.ID, parts[3])
		return
	}
	var payload any
	if r.Method != http.MethodGet {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if json.NewDecoder(r.Body).Decode(&payload) != nil {
			writeError(w, http.StatusBadRequest, "无效的请求内容")
			return
		}
	}
	if len(parts) == 2 && r.Method == http.MethodPut {
		if !actor.IsOwner() {
			writeError(w, http.StatusForbidden, "只有所有者可以配置项目")
			return
		}
		input, ok := payload.(map[string]any)
		if !ok {
			writeError(w, http.StatusBadRequest, "无效的项目配置")
			return
		}
		// Updating defaults must preserve the original runtime binding. It may
		// have been created through ensure for a member-owned project; global
		// platform identities are not that project's member list.
		var current struct {
			Project map[string]any `json:"project"`
		}
		raw, readErr := s.cfg.Superagent.Request(r.Context(), actor, http.MethodGet, "/v1/projects/"+url.PathEscape(project.ID), nil)
		if readErr == nil {
			if json.Unmarshal(raw, &current) != nil || current.Project["id"] != project.ID {
				writeError(w, 503, "原项目运行配置无法核对，未保存修改")
				return
			}
		} else {
			var missing *superagent.Error
			if !errors.As(readErr, &missing) || missing.Status != http.StatusNotFound {
				s.runtimeError(w, readErr)
				return
			}
			source, sourceErr := s.e.ProjectResourceSource(project.ID)
			if sourceErr != nil {
				s.runtimeError(w, sourceErr)
				return
			}
			binding := source.(map[string]any)
			nodeID, _ := binding["nodeId"].(string)
			if nodeID == "" {
				nodeID = "local"
			}
			ownerID, _ := binding["ownerId"].(string)
			if ownerID == "" {
				ownerID = s.cfg.OwnerID
			}
			members, _ := binding["members"].([]string)
			if members == nil {
				members = []string{}
			}
			directory, _ := binding["directory"].(string)
			current.Project = map[string]any{"id": project.ID, "name": binding["name"], "ownerId": ownerID, "members": members,
				"directory": filepath.Join(directory, ".relay", "tasks"), "sourceDirectory": directory, "nodeId": nodeID}
		}
		if err := s.e.RequireProjectAccess(actor, project.ID); err != nil {
			s.runtimeError(w, err)
			return
		}
		for _, key := range []string{"routerModel", "workerModel", "github"} {
			if value, present := input[key]; present {
				current.Project[key] = value
			}
		}
		payload = current.Project
	} else if len(parts) == 5 && parts[2] == "tasks" && parts[4] == "approval" && r.Method == http.MethodPost {
		encoded, _ := json.Marshal(payload)
		var input struct {
			Version  int    `json:"version"`
			Decision string `json:"decision"`
		}
		if json.Unmarshal(encoded, &input) != nil || input.Version < 1 {
			writeError(w, http.StatusBadRequest, "需要具体方案版本")
			return
		}
		result, err := s.cfg.Superagent.DecidePlan(r.Context(), actor, project.ID, parts[3], input.Version, input.Decision, s.e)
		if err != nil {
			s.runtimeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
		return
	} else {
		if len(parts) == 5 && parts[2] == "sessions" && parts[4] == "model" && r.Method == http.MethodPost && !actor.IsOwner() {
			writeError(w, http.StatusForbidden, "只有所有者可以配置项目模型")
			return
		}
		allowed := (len(parts) == 2 && r.Method == http.MethodGet) ||
			(len(parts) == 3 && parts[2] == "github" && r.Method == http.MethodPost) ||
			(len(parts) == 3 && parts[2] == "tasks" && r.Method == http.MethodGet) ||
			(len(parts) == 3 && parts[2] == "inputs" && r.Method == http.MethodPost) ||
			(len(parts) == 4 && parts[2] == "sessions" && r.Method == http.MethodGet) ||
			(len(parts) == 5 && parts[2] == "sessions" && parts[4] == "model" && r.Method == http.MethodPost) ||
			(len(parts) == 3 && parts[2] == "router" && r.Method == http.MethodPost) ||
			(len(parts) == 6 && parts[2] == "sessions" && parts[4] == "events" && r.Method == http.MethodGet) ||
			(len(parts) == 5 && parts[2] == "tasks" && parts[4] == "stop" && r.Method == http.MethodPost) ||
			(len(parts) == 5 && parts[2] == "tasks" && parts[4] == "pause" && r.Method == http.MethodPost) ||
			(len(parts) == 5 && parts[2] == "tasks" && parts[4] == "files" && r.Method == http.MethodGet) ||
			(len(parts) == 5 && parts[2] == "tasks" && parts[4] == "github" && r.Method == http.MethodGet) ||
			(len(parts) == 6 && parts[2] == "tasks" && parts[4] == "questions" && r.Method == http.MethodPost)
		if !allowed {
			writeError(w, http.StatusNotFound, "接口不存在")
			return
		}
	}
	if r.Method == http.MethodPost && (len(parts) == 3 && parts[2] == "inputs" || len(parts) == 6 && parts[2] == "tasks" && parts[4] == "questions") {
		input, ok := payload.(map[string]any)
		if !ok {
			writeError(w, http.StatusBadRequest, "无效的回答内容")
			return
		}
		input["source"] = "web"
		delete(input, "inputId")
		delete(input, "originSessionId")
	}
	runtimePath := "/v1" + path
	if r.URL.RawQuery != "" {
		runtimePath += "?" + r.URL.RawQuery
	}
	if len(parts) == 2 && r.Method == http.MethodGet {
		// A new project's settings can be opened before its first chat.
		// Only a missing binding calls ensure. It does not prompt a model.
		result, err := s.cfg.Superagent.Request(r.Context(), actor, r.Method, runtimePath, nil)
		var missing *superagent.Error
		if errors.As(err, &missing) && missing.Status == http.StatusNotFound && (missing.Code == "project_not_found" || missing.Code == "") {
			if err = s.e.EnsureProductRuntime(r.Context(), actor, project.ID); err == nil {
				result, err = s.cfg.Superagent.Request(r.Context(), actor, r.Method, runtimePath, nil)
			}
		}
		if err == nil {
			err = s.e.RequireProjectAccess(actor, project.ID)
		}
		if err != nil {
			s.runtimeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
		return
	}
	s.runtimeRequest(w, r, actor, runtimePath, payload)
}

func (s *Server) superagentWss(w http.ResponseWriter, r *http.Request, actor model.Actor, path string, parts []string) {
	allowed := (len(parts) == 1 && r.Method == http.MethodGet) ||
		(len(parts) == 2 && parts[1] == "inputs" && r.Method == http.MethodPost) ||
		(len(parts) == 2 && parts[1] == "model" && r.Method == http.MethodPost) ||
		(len(parts) == 3 && parts[1] == "events" && r.Method == http.MethodGet)
	if !allowed {
		writeError(w, http.StatusNotFound, "接口不存在")
		return
	}
	state, err := s.e.State(actor)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	var payload any
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if json.NewDecoder(r.Body).Decode(&payload) != nil {
			writeError(w, http.StatusBadRequest, "无效的请求内容")
			return
		}
		if len(parts) == 2 && parts[1] == "inputs" {
			input, ok := payload.(map[string]any)
			if !ok {
				writeError(w, http.StatusBadRequest, "无效的输入内容")
				return
			}
			input["source"] = "web"
		}
	}
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	s.runtimeRequest(w, r, state.Actor, "/v1"+path, payload)
}

func (s *Server) runtimeRequest(w http.ResponseWriter, r *http.Request, actor model.Actor, path string, payload any) {
	result, err := s.cfg.Superagent.Request(r.Context(), actor, r.Method, path, payload)
	if err != nil {
		s.runtimeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
func (s *Server) runtimeError(w http.ResponseWriter, err error) {
	if errors.Is(err, engine.ErrBadRequest) || errors.Is(err, engine.ErrForbidden) || errors.Is(err, engine.ErrNotFound) || errors.Is(err, engine.ErrConflict) || errors.Is(err, engine.ErrUnavailable) {
		writeEngineError(w, err)
		return
	}
	var remote *superagent.Error
	if errors.As(err, &remote) {
		// A 5xx body is an internal exception (stack text, socket paths);
		// only deliberate 4xx refusals carry a message written for people.
		if remote.Status >= 500 {
			log.Printf("relay: runtime error %d: %s", remote.Status, remote.Message)
			writeError(w, remote.Status, "任务服务内部出错，请稍后重试；若持续出现请联系所有者查看服务日志")
			return
		}
		writeError(w, remote.Status, remote.Message)
		return
	}
	// Transport failures name sockets and internal URLs; keep them in the log.
	log.Printf("relay: runtime unreachable: %v", err)
	writeError(w, http.StatusServiceUnavailable, "任务服务暂时连接不上，请稍后重试")
}

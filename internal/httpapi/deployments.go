package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"relay/internal/engine"
	"relay/internal/model"
)

func (s *Server) deployments(w http.ResponseWriter, r *http.Request, actor model.Actor, project string, parts []string) {
	if len(parts) == 5 && parts[4] == "files" && r.Method == http.MethodGet {
		offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		file, err := s.e.DeploymentFile(r.Context(), actor, project, parts[3], r.URL.Query().Get("path"), offset)
		if err != nil {
			writeEngineError(w, err)
			return
		}
		writeJSON(w, 200, file)
		return
	}
	if len(parts) == 3 && r.Method == http.MethodGet {
		resources, values, err := s.e.DeploymentList(actor, project, r.URL.Query().Get("ticket"))
		if err != nil {
			writeEngineError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"resources": resources, "deployments": values})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var result model.Deployment
	var err error
	switch {
	case len(parts) == 3 && r.Method == http.MethodPost:
		var input engine.DeploymentStageInput
		if decoder.Decode(&input) != nil {
			writeError(w, 400, "无效发布候选请求")
			return
		}
		result, err = s.e.StageDeployment(r.Context(), actor, project, input)
	case len(parts) == 5 && parts[4] == "decision" && r.Method == http.MethodPost:
		var input struct {
			Decision      string `json:"decision"`
			AllowRollback bool   `json:"allow_rollback"`
			Minutes       int    `json:"minutes"`
		}
		if decoder.Decode(&input) != nil {
			writeError(w, 400, "无效发布批准请求")
			return
		}
		if input.Minutes == 0 {
			input.Minutes = 30
		}
		result, err = s.e.DecideDeployment(r.Context(), actor, project, parts[3], input.Decision, input.AllowRollback, input.Minutes)
	case len(parts) == 5 && parts[4] == "actions" && r.Method == http.MethodPost:
		var input struct {
			Operation string `json:"operation"`
		}
		if decoder.Decode(&input) != nil {
			writeError(w, 400, "无效发布动作")
			return
		}
		result, err = s.e.RunDeployment(r.Context(), actor, project, parts[3], input.Operation)
	default:
		writeError(w, 404, "发布接口不存在")
		return
	}
	if err != nil {
		s.runtimeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, result)
}

// This private route is called by a Worker-bound tool. It never accepts human
// decisions, actor IDs, SSH targets or source directories from model arguments.
func (s *Server) deploymentPlatform(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/deployments/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		writeError(w, 404, "发布接口不存在")
		return
	}
	project, ticket := parts[0], parts[1]
	actor := model.Actor{ID: "worker:" + ticket, Role: model.RoleMember}
	resources, values, err := s.e.DeploymentList(actor, project, ticket)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	if r.Method == http.MethodGet {
		if id := r.URL.Query().Get("id"); id != "" {
			found := false
			for _, value := range values {
				if value.ID == id {
					found = true
				}
			}
			if !found {
				writeError(w, 404, "候选不属于此任务")
				return
			}
			value, err := s.e.InspectDeployment(r.Context(), actor, project, id)
			if err != nil {
				s.runtimeError(w, err)
				return
			}
			writeJSON(w, 200, value)
			return
		}
		writeJSON(w, 200, map[string]any{"resources": resources, "deployments": values})
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "方法不支持")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input struct {
		Operation          string `json:"operation"`
		ID                 string `json:"id"`
		ResourceID         string `json:"resource_id,omitempty"`
		PlanVersion        int    `json:"plan_version,omitempty"`
		PipelineVersion    string `json:"pipeline_version,omitempty"`
		MigrationDirectory string `json:"migration_directory,omitempty"`
		WorktreePath       string `json:"worktree_path,omitempty"`
	}
	if decoder.Decode(&input) != nil {
		writeError(w, 400, "无效任务发布动作")
		return
	}
	var result model.Deployment
	if input.Operation == "stage" {
		result, err = s.e.StageDeployment(r.Context(), actor, project, engine.DeploymentStageInput{ID: input.ID, ResourceID: input.ResourceID, TicketID: ticket, PlanVersion: input.PlanVersion, PipelineVersion: input.PipelineVersion, MigrationDirectory: input.MigrationDirectory, WorktreePath: input.WorktreePath})
	} else {
		found := false
		for _, value := range values {
			if value.ID == input.ID {
				found = true
				break
			}
		}
		if !found {
			writeError(w, 404, "候选不属于此任务")
			return
		}
		result, err = s.e.RunDeployment(r.Context(), actor, project, input.ID, input.Operation)
	}
	if err != nil {
		s.runtimeError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, result)
}

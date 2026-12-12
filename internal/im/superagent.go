package im

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"relay/internal/model"
)

// A group member's explicit selection never changes another member's target.
type superagentTarget struct {
	ProjectID  string `json:"project_id"`
	TicketID   string `json:"ticket_id"`
	ThreadID   string `json:"thread_id"`
	QuestionID string `json:"question_id,omitempty"`
	// PlanVersion is the plan the person was last shown, so "批准" can only
	// approve what they actually saw.
	PlanVersion int `json:"plan_version,omitempty"`
}

type superagentTask struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	ThreadID string `json:"threadId"`
	// Triggers that created this task; used to find who asked for it.
	PrimaryTriggerIDs []string `json:"primaryTriggerIds"`
	Plan              *struct {
		Version          int             `json:"version"`
		Goal             string          `json:"goal"`
		Scope            string          `json:"scope"`
		Steps            []string        `json:"steps"`
		Acceptance       []string        `json:"acceptance"`
		CompletionTarget string          `json:"completionTarget"`
		Approval         json.RawMessage `json:"approval"`
	} `json:"plan"`
	PlanDecision *struct {
		Decision string `json:"decision"`
	} `json:"planDecision"`
	Ended *struct {
		By      string `json:"by"`
		Outcome string `json:"outcome"`
	} `json:"ended"`
	Report *struct {
		State   string `json:"state"`
		Summary string `json:"summary"`
		At      string `json:"at"`
	} `json:"report"`
	ExecutionStop *struct {
		State string `json:"state"`
		Error string `json:"error"`
	} `json:"executionStop"`
	Questions []struct {
		ID       string          `json:"id"`
		Question string          `json:"question"`
		Answer   json.RawMessage `json:"answer"`
	} `json:"questions"`
}

func saID(parts ...string) string {
	data, _ := json.Marshal(parts)
	digest := sha256.Sum256(data) // Stable message identity, unrelated to file operations.
	return "im-" + hex.EncodeToString(digest[:])
}
func saBase(project string) string       { return "/v1/projects/" + url.PathEscape(project) }
func saHasJSON(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }
func (r *Router) saTasks(ctx context.Context, actor model.Actor, project string) ([]superagentTask, error) {
	raw, err := r.Superagent.Request(ctx, actor, http.MethodGet, saBase(project)+"/tasks", nil)
	if err != nil {
		return nil, err
	}
	var value struct {
		Tasks []superagentTask `json:"tasks"`
	}
	if err = json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	return value.Tasks, nil
}
func (r *Router) saGroupProject(c conversation, state model.State) string {
	var key []string
	if json.Unmarshal([]byte(c.Key), &key) != nil || len(key) != 5 {
		return ""
	}
	for _, binding := range state.GroupBindings {
		if (binding.CorpID != "" && key[0] != "" && binding.CorpID != key[0]) || binding.AccountID != key[2] || binding.ConversationID != key[3] {
			continue
		}
		for _, project := range state.Projects {
			if project.ID == binding.ProjectID {
				return project.ID
			}
		}
	}
	return ""
}
func saTaskResponse(task superagentTask) Response {
	response := Response{Summary: task.Title, Status: "任务助手正在调查或执行；完整过程见工作台。"}
	if task.Report != nil {
		response.Detail = task.Report.Summary
	}
	if task.Plan != nil && !saHasJSON(task.Plan.Approval) {
		response.Status = fmt.Sprintf("方案 v%d 等待人工批准。", task.Plan.Version)
		response.Detail = fmt.Sprintf("目标：%s\n范围：%s\n步骤：%s\n验收：%s\n交付目标：%s", task.Plan.Goal, task.Plan.Scope, strings.Join(task.Plan.Steps, "；"), strings.Join(task.Plan.Acceptance, "；"), task.Plan.CompletionTarget)
		if task.PlanDecision != nil && task.PlanDecision.Decision == "reject" {
			response.Status = "方案已拒绝，等待任务助手修订。"
		}
	}
	for _, q := range task.Questions {
		if !saHasJSON(q.Answer) {
			response.Detail += "\n待回答：" + q.Question
		}
	}
	if task.Ended != nil {
		response.Status = "任务已结束：" + task.Ended.Outcome
		if task.Ended.By == "human" {
			response.Status = "停止请求已记录，执行停止结果待核对。"
			if task.ExecutionStop != nil {
				response.Status = "执行停止状态：" + task.ExecutionStop.State
				if task.ExecutionStop.Error != "" {
					response.Detail += "\n" + task.ExecutionStop.Error
				}
			}
		}
	}
	return response
}

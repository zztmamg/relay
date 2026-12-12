package superagent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"relay/internal/model"
)

type ApprovalRecorder interface {
	RecordSuperagentApproval(context.Context, model.Actor, string, string, int, string) (model.SuperagentApproval, error)
}

// DecidePlan is shared by authenticated Web and IM entry points. The platform
// records the first human decision; the runtime checks the version again when
// applying it. A transport retry reuses the platform's original decision ID.
func (c *Client) DecidePlan(ctx context.Context, actor model.Actor, project, ticket string, version int, decision string, records ApprovalRecorder) (json.RawMessage, error) {
	if version < 1 || (decision != "approve" && decision != "reject") {
		return nil, &Error{Status: http.StatusBadRequest, Message: "需要具体方案版本和明确决定"}
	}
	base := "/v1/projects/" + url.PathEscape(project) + "/tasks"
	raw, err := c.Request(ctx, actor, http.MethodGet, base, nil)
	if err != nil {
		return nil, err
	}
	var current struct {
		Tasks []struct {
			ID    string          `json:"id"`
			Ended json.RawMessage `json:"ended"`
			Plan  *struct {
				Version int `json:"version"`
			} `json:"plan"`
		} `json:"tasks"`
	}
	if json.Unmarshal(raw, &current) != nil {
		return nil, &Error{Status: http.StatusBadGateway, Message: "运行时任务响应无效"}
	}
	valid := false
	for _, task := range current.Tasks {
		if task.ID == ticket && task.Plan != nil && task.Plan.Version == version && (len(task.Ended) == 0 || string(task.Ended) == "null") {
			valid = true
		}
	}
	if !valid {
		return nil, &Error{Status: http.StatusConflict, Message: "任务或方案版本已变化，请查看当前方案"}
	}
	approval, err := records.RecordSuperagentApproval(ctx, actor, project, ticket, version, decision)
	if err != nil {
		return nil, err
	}
	return c.Request(ctx, actor, http.MethodPost, base+"/"+url.PathEscape(ticket)+"/approval", map[string]any{
		"version": approval.Version, "decision": approval.Decision, "approvalId": approval.ID, "actorId": approval.ActorID,
	})
}

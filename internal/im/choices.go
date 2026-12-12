package im

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"relay/internal/model"
)

func (r *Router) selectChoice(ctx context.Context, actor model.Actor, c *conversation, s model.State, n int, action string) (Response, error) {
	if n < 1 || n > len(c.Choices) {
		return say("此序号不在当前选项中。请发送“项目”“任务”“会话”或“审批”重新选择。"), nil
	}
	choice := c.Choices[n-1]
	if choice.Used {
		return say("该操作已处理，请刷新“审批”查看最新状态。"), nil
	}
	if action == "批准" || action == "拒绝" {
		if choice.Kind != "approval" && choice.Kind != "sa_approval" {
			return say("当前序号不是审批事项。请先发送“审批”。"), nil
		}
	}
	response, err := r.choose(ctx, actor, c, s, choice, action)
	if err == nil && (action == "批准" || action == "拒绝" || action == "接受") {
		for i := range c.Choices {
			if c.Choices[i].Reference == choice.Reference {
				c.Choices[i].Used = true
			}
		}
	}
	return response, err
}
func (r *Router) choose(ctx context.Context, actor model.Actor, c *conversation, s model.State, choice Choice, action string) (Response, error) {
	if strings.HasPrefix(choice.Kind, "sa_") {
		return r.chooseSuperagent(ctx, actor, c, s, choice, action)
	}
	return say("这个按钮属于已移除的旧功能。"), nil
}

// callback is the server-side boundary for numbered actions. An opaque
// reference is resolved within the authenticated sender's current conversation;
// an untrusted callback cannot supply an object ID, approval version or actor.
func (r *Router) callback(ctx context.Context, actor model.Actor, c *conversation, m Message) (Response, error) {
	if m.CardID != "" {
		return say("卡片交互已停用，请直接回复“批准”或“拒绝”，或在 Relay 网页操作。"), nil
	}

	if m.Action != "批准" && m.Action != "拒绝" && m.Action != "选择" && m.Action != "接受" {
		return say("不支持的交互动作，未执行。"), nil
	}
	for i, choice := range c.Choices {
		if choice.Reference == m.ActionRef {
			s, err := r.Snapshot(actor)
			if err != nil {
				return Response{}, err
			}
			return r.selectChoice(ctx, actor, c, s, i+1, m.Action)
		}
	}
	return say("这项交互已过期，或不属于当前账号与对话。请重新打开“审批”或选择菜单。"), nil
}
func taskStatus(t model.Task) string {
	switch t.State {
	case model.TaskCompleted:
		return "已交付"
	case model.TaskCancelled:
		return "已取消"
	case model.TaskFailed:
		return "处理失败，需要检查"
	case model.TaskStopped:
		return "已停止"
	case model.TaskStopping:
		return "正在停止"
	case model.TaskUnknown:
		return "运行状态待核对"
	}
	switch t.Phase {
	case model.PhasePlanning:
		return "Supervisor 正在准备方案"
	case model.PhaseAwaitingPlan:
		return "等待你确认方案"
	case model.PhaseExecuting:
		return "Worker 正在执行"
	case model.PhaseReviewing:
		return "Reviewer 正在审查"
	case model.PhaseDelivered:
		return "已交付"
	case model.PhaseAwaitingInput:
		switch t.Hold {
		case model.HoldAcceptance:
			return "等待你接受交付"
		case model.HoldQuestion:
			return "等待你补充需求"
		case model.HoldPlanRejected:
			return "方案已拒绝，等待调整意见"
		case model.HoldEvidence:
			return "验证尚未通过，需要处理"
		case model.HoldReview:
			return "审查未通过，需要处理"
		}
		return "等待你处理"
	}
	return "处理中"
}
func taskResponse(t model.Task, s model.State) Response {
	detail := []string{}
	if t.Phase == model.PhaseAwaitingPlan && t.Plan != nil {
		detail = append(detail, t.Plan.Summary)
		if len(t.Plan.Scope) > 0 {
			detail = append(detail, "修改范围："+strings.Join(t.Plan.Scope, "；"))
		}
		detail = append(detail, "发送“审批”核对并批准方案，或直接发送调整意见。")
	}
	if t.Clarification != nil && t.Hold == model.HoldQuestion {
		detail = append(detail, t.Clarification.Summary)
		for i, q := range t.Clarification.Questions {
			detail = append(detail, fmt.Sprintf("问题 %d：%s", i+1, q.Prompt))
			for j, option := range q.Options {
				detail = append(detail, fmt.Sprintf("%d. %s", j+1, option))
			}
		}
		detail = append(detail, "按顺序逐条回复即可回答问题；有备选答案时也可回复对应序号。")
	}
	if t.Error != "" {
		detail = append(detail, t.Error)
	}
	if t.Hold == model.HoldAcceptance {
		detail = append(detail, "审查与验证已完成。发送“接受交付”核对结果并确认。")
	}
	if t.Review != nil && (t.State == model.TaskCompleted || t.Hold == model.HoldAcceptance || t.Hold == model.HoldReview) {
		detail = append(detail, t.Review.Summary)
	}
	return Response{Watch: "task:" + t.ID, Summary: projectName(s, t.ProjectID) + " · " + t.Title, Status: taskStatus(t), Detail: strings.Join(detail, "\n")}
}
func sessionStatus(a model.Agent) string {
	switch a.Status {
	case "running", "starting":
		return "正在处理"
	case "completed", "idle":
		return "本轮完成"
	case "failed":
		return "处理失败"
	case "interrupted", "stopped":
		return "已中断"
	case "unknown":
		return "运行状态待核对"
	}
	return "等待处理"
}
func sessionResponse(a model.Agent) Response {
	detail := a.Summary
	if a.Error != "" {
		detail = a.Error
	}
	return Response{Watch: "session:" + a.ID, Summary: a.Name, Status: sessionStatus(a), Detail: detail}
}

func taskAction(t model.Task, s model.State) *Choice {
	if t.Hold == model.HoldAcceptance {
		return &Choice{Kind: "delivery", ID: t.ID, Label: t.Title, Epoch: t.Epoch, Candidate: t.CandidateCommit, Reference: uuid.NewString()}
	}
	for _, a := range s.Approvals {
		if a.TaskID == t.ID && a.Status == model.ApprovalPending {
			return &Choice{Kind: "approval", ID: a.ID, Label: a.Summary, Version: a.Version, Epoch: a.Epoch, RunID: a.RunID, OwnerOnly: a.OwnerOnly, Reference: uuid.NewString()}
		}
	}
	return nil
}

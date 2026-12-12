package httpapi

import (
	"encoding/json"
	"net/http"
	"time"

	"relay/internal/model"
)

type groupTask struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Status       string    `json:"status"`
	Summary      string    `json:"summary,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	Participants []string  `json:"participants"`
}

// One opt-in task card, projected from the same Ticket as its task page. Group
// synchronization never copies the task's comments or feeds them to Router.
func (s *Server) groupTasks(r *http.Request, actor model.Actor, project string) []groupTask {
	out := []groupTask{}
	entries, err := s.e.SuperagentDrafts(actor, project)
	if err != nil {
		return out
	}
	hasShared := false
	for _, entry := range entries {
		hasShared = hasShared || entry.SyncToGroup
	}
	if !hasShared {
		return out
	}
	tasks, err := s.e.ProductTasks(r.Context(), actor, project)
	if err != nil {
		return out
	}
	for _, task := range tasks {
		if !task.Entry.SyncToGroup {
			continue
		}
		card := groupTask{ID: task.Entry.ID, Title: task.Entry.Title, Status: "讨论中", CreatedAt: task.Entry.CreatedAt, Participants: task.Entry.Participants}
		var state struct {
			Ended *struct {
				By      string `json:"by"`
				Outcome string `json:"outcome"`
			} `json:"ended"`
			Plan *struct {
				Approval json.RawMessage `json:"approval"`
			} `json:"plan"`
			PlanDecision *struct {
				Decision string `json:"decision"`
			} `json:"planDecision"`
			Questions []struct {
				Answer json.RawMessage `json:"answer"`
			} `json:"questions"`
			Queue *struct {
				Reason string `json:"reason"`
			} `json:"queue"`
			Delivery      json.RawMessage `json:"delivery"`
			ExecutionStop *struct {
				State string `json:"state"`
			} `json:"executionStop"`
			Report *struct {
				State   string `json:"state"`
				Summary string `json:"summary"`
			} `json:"report"`
			Paused bool `json:"paused"`
			Pause  *struct {
				State string `json:"state"`
			} `json:"pause"`
		}
		if task.Entry.Start != nil || task.Entry.TicketID != "" {
			card.Status = "等待分派"
			if task.RuntimeStatus == "unavailable" {
				card.Status = "状态暂不可读取"
			}
		}
		if len(task.Runtime) > 0 && json.Unmarshal(task.Runtime, &state) == nil {
			card.Status = "调查中"
			if state.Plan != nil {
				card.Status = "待批准"
				if len(state.Plan.Approval) > 0 && string(state.Plan.Approval) != "null" {
					card.Status = "进行中"
				}
			}
			if state.Report != nil {
				card.Summary = state.Report.Summary
				if state.Report.State == "blocked" {
					card.Status = "受阻"
				}
				if state.Report.State == "failed" {
					card.Status = "失败"
				}
			}
			if card.Status == "进行中" {
				for _, question := range state.Questions {
					if len(question.Answer) == 0 || string(question.Answer) == "null" {
						card.Status = "等待回答"
						break
					}
				}
			}
			if state.PlanDecision != nil && state.PlanDecision.Decision == "reject" {
				card.Status = "方案待修订"
			}
			if len(state.Delivery) > 0 && string(state.Delivery) != "null" {
				card.Status = "投递待核对"
			}
			if state.Queue != nil && state.Queue.Reason == "ordinary_directory_busy" {
				card.Status = "等待执行目录"
			}
			if state.Paused {
				card.Status = "已暂停"
			}
			if state.Pause != nil {
				card.Status = map[string]string{"paused": "已暂停", "stopping": "暂停收束中", "responding": "暂停后答复中", "unknown": "暂停结果待核对"}[state.Pause.State]
				if card.Status == "" {
					card.Status = "状态待核对"
				}
			}
			if state.Ended != nil {
				card.Status = "已结束"
				if state.Ended.Outcome == "completed" {
					card.Status = "已完成"
				}
				if state.Ended.By == "human" {
					card.Status = "已终止"
				}
				if state.ExecutionStop == nil || state.ExecutionStop.State != "stopped" {
					card.Status += " · 执行收尾待核对"
				}
			}
		}
		out = append(out, card)
	}
	return out
}

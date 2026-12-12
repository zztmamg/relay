package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"relay/internal/model"
	"relay/internal/store"
	"slices"
)

type ProductNotification struct {
	ID             string          `json:"id"`
	Kind           string          `json:"kind"`
	ProjectID      string          `json:"projectId,omitempty"`
	TaskID         string          `json:"taskId,omitempty"`
	ConversationID string          `json:"conversationId,omitempty"`
	MessageID      string          `json:"messageId,omitempty"`
	Version        int             `json:"version,omitempty"`
	QuestionID     string          `json:"questionId,omitempty"`
	Text           string          `json:"text"`
	Read           bool            `json:"read"`
	NodeAccess     *NodeAccessView `json:"nodeAccess,omitempty"`
	// Title and ProjectName say which task and project a notice is about.
	Title       string `json:"title,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
}

// A projection of original task facts; notification/read metadata never wakes
// a Worker, creates an approval, or copies a private conversation into a project.
func (e *Engine) ProductInbox(ctx context.Context, actor model.Actor) (any, error) {
	e.mu.RLock()
	actor = e.canonicalActorLocked(actor)
	e.mu.RUnlock()
	notifications := []ProductNotification{}
	unavailable := []string{}
	for _, project := range e.ProductProjects(actor) {
		tasks, err := e.ProductTasks(ctx, actor, project.ID)
		if err != nil {
			return nil, err
		}
		for _, task := range tasks {
			if task.RuntimeStatus == "unavailable" {
				if !slices.Contains(unavailable, project.ID) {
					unavailable = append(unavailable, project.ID)
				}
				continue
			}
			e.mu.RLock()
			following, _ := e.conversationFollowingLocked(actor, task.ConversationID)
			e.mu.RUnlock()
			if !following {
				continue
			}
			var runtime struct {
				Plan *struct {
					Version  int       `json:"version"`
					Goal     string    `json:"goal"`
					Approval *struct{} `json:"approval"`
				} `json:"plan"`
				PlanDecision *struct {
					Version  int    `json:"version"`
					Decision string `json:"decision"`
				} `json:"planDecision"`
				Attention *struct {
					ID       string `json:"id"`
					Question string `json:"question"`
				} `json:"attention"`
				Questions []struct {
					ID     string    `json:"id"`
					Answer *struct{} `json:"answer"`
				} `json:"questions"`
				Report *struct {
					ID      string `json:"id"`
					At      string `json:"at"`
					State   string `json:"state"`
					Summary string `json:"summary"`
				} `json:"report"`
				Ended *struct {
					At      string `json:"at"`
					By      string `json:"by"`
					Outcome string `json:"outcome"`
				} `json:"ended"`
				ExecutionStop *struct {
					ActorID string `json:"actorId"`
					EndedAt string `json:"endedAt"`
				} `json:"executionStop"`
			}
			if len(task.Runtime) == 0 {
				continue
			}
			if json.Unmarshal(task.Runtime, &runtime) != nil {
				return nil, ErrUnavailable
			}
			base := ProductNotification{ProjectID: project.ID, TaskID: task.Entry.ID, ConversationID: task.ConversationID, Title: task.Entry.Title, ProjectName: project.Name}
			taskID := fmt.Sprintf("project/%s/task/%s", project.ID, task.Entry.ID)
			planDecided := runtime.Plan != nil && runtime.PlanDecision != nil && runtime.PlanDecision.Version == runtime.Plan.Version && (runtime.PlanDecision.Decision == "approve" || runtime.PlanDecision.Decision == "reject")
			if runtime.Plan != nil && runtime.Plan.Approval == nil && !planDecided && runtime.Ended == nil {
				n := base
				n.ID = fmt.Sprintf("%s/plan/%d", taskID, runtime.Plan.Version)
				n.Kind = "approval"
				n.Version = runtime.Plan.Version
				n.Text = runtime.Plan.Goal
				notifications = append(notifications, n)
			}
			answered := false
			if runtime.Attention != nil {
				for _, question := range runtime.Questions {
					if question.ID == runtime.Attention.ID && question.Answer != nil {
						answered = true
						break
					}
				}
			}
			if runtime.Attention != nil && !answered && runtime.Ended == nil {
				n := base
				n.ID = taskID + "/question/" + runtime.Attention.ID
				n.Kind = "question"
				n.QuestionID = runtime.Attention.ID
				n.Text = runtime.Attention.Question
				notifications = append(notifications, n)
			}
			// A task that is stuck or failed needs someone, just like a
			// question does; without this it only shows on the task page.
			if runtime.Ended == nil && (runtime.Attention == nil || answered) && runtime.Report != nil && (runtime.Report.State == "blocked" || runtime.Report.State == "failed") {
				n := base
				n.ID = taskID + "/problem/" + runtime.Report.At
				n.Kind = "problem"
				n.Text = runtime.Report.Summary
				notifications = append(notifications, n)
			}
			ownStop := runtime.Ended != nil && runtime.Ended.By == "human" && runtime.ExecutionStop != nil && runtime.ExecutionStop.ActorID == actor.ID && runtime.ExecutionStop.EndedAt != "" && runtime.ExecutionStop.EndedAt == runtime.Ended.At
			if runtime.Ended != nil && !ownStop {
				n := base
				n.ID = taskID + "/result/" + runtime.Ended.At
				n.Kind = "result"
				n.Text = runtime.Ended.Outcome
				if runtime.Report != nil {
					n.Text = runtime.Report.Summary
				}
				notifications = append(notifications, n)
			}
		}
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for i := len(e.data.NodeAccessRequests) - 1; i >= 0; i-- {
		d := e.data.NodeAccessRequests[i]
		view, ok := e.nodeAccessViewLocked(actor, d)
		if !ok || d.RequesterID != actor.ID && !view.CanDecide {
			continue
		}
		n := ProductNotification{
			ID: fmt.Sprintf("node-access/%s/%d/%s", d.ID, d.Version, view.State), Kind: "node_access", ProjectID: d.ProjectID, ProjectName: view.ProjectName,
			Title: view.NodeName, Text: d.Reason, Version: d.Version, NodeAccess: &view,
		}
		for _, task := range e.data.SuperagentDrafts {
			if task.TicketID == d.TicketID && task.ProjectID == d.ProjectID {
				n.TaskID = task.ID
				n.Title = task.Title
				break
			}
		}
		notifications = append(notifications, n)
	}
	// ProductTasks may have recovered a Router initiator's missing follow. Read
	// ordinary messages after that recovery so both views agree on this request.
	messages := e.inboxMessagesLocked(actor)
	messageNotifications := make([]ProductNotification, 0, len(messages)+len(notifications))
	for _, m := range messages {
		messageNotifications = append(messageNotifications, ProductNotification{ID: "message/" + m.ConversationID + "/" + m.ID, Kind: "message", ConversationID: m.ConversationID, MessageID: m.ID, Text: m.Text})
	}
	notifications = append(messageNotifications, notifications...)
	visible := notifications[:0]
	for _, n := range notifications {
		if n.ProjectID != "" && !e.canAccessProjectLocked(actor, n.ProjectID) || n.ConversationID != "" && e.conversationLocked(actor, n.ConversationID) == nil {
			continue
		}
		if n.Kind != "message" && n.Kind != "node_access" {
			if following, _ := e.conversationFollowingLocked(actor, n.ConversationID); !following {
				continue
			}
		}
		visible = append(visible, n)
	}
	// Read receipts only for the notifications visible in this response, in
	// bounded key batches; neither the actor's whole read history nor one store
	// lookup per notification is needed.
	if len(visible) > 0 {
		const readBatch = 200
		read := make(map[string]bool, len(visible))
		for start := 0; start < len(visible); start += readBatch {
			end := start + readBatch
			if end > len(visible) {
				end = len(visible)
			}
			keys := make([]string, 0, end-start)
			for _, n := range visible[start:end] {
				keys = append(keys, recordID(actor.ID, n.ID))
			}
			rows, err := e.recordsLocked(store.Query{Collection: "notification_reads", Scope: actor.ID, Keys: keys, After: -1})
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				var receipt model.NotificationRead
				if json.Unmarshal(row.Body, &receipt) == nil {
					read[receipt.ID] = true
				}
			}
		}
		for i := range visible {
			visible[i].Read = read[visible[i].ID]
		}
	}
	unavailable = slices.DeleteFunc(unavailable, func(project string) bool { return !e.canAccessProjectLocked(actor, project) })
	return map[string]any{"notifications": visible, "messages": messages, "unavailableProjects": unavailable}, nil
}

func (e *Engine) ReadNotifications(ctx context.Context, actor model.Actor, ids []string) (any, error) {
	if len(ids) == 0 || len(ids) > 200 {
		return nil, ErrBadRequest
	}
	view, err := e.ProductInbox(ctx, actor)
	if err != nil {
		return nil, err
	}
	known := map[string]ProductNotification{}
	for _, n := range view.(map[string]any)["notifications"].([]ProductNotification) {
		known[n.ID] = n
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		n, ok := known[id]
		if !ok || n.ProjectID != "" && !e.canAccessProjectLocked(actor, n.ProjectID) || n.ConversationID != "" && e.conversationLocked(actor, n.ConversationID) == nil {
			return nil, ErrNotFound
		}
	}
	for _, id := range ids {
		read := model.NotificationRead{ID: id, ActorID: actor.ID}
		e.stageRecord(store.Record{Collection: "notification_reads", Key: recordID(actor.ID, id), Scope: actor.ID, Body: mustJSON(read)})
	}
	return map[string]any{"read": ids}, e.productCommitLocked(ctx, actor, "", "inbox_read", actor.ID)
}

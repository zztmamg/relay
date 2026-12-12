package im

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"relay/internal/model"
	"relay/internal/superagent"

	"github.com/google/uuid"
)

type saProjectFact struct {
	ProjectID string `json:"projectId"`
	TicketID  string `json:"ticketId"`
}

func (r *Router) captureSuperagent(ctx context.Context, c *conversation, state model.State) error {
	if state.Actor.ID == "" {
		return nil
	}
	if c.Watches == nil {
		c.Watches = map[string]string{}
	}
	if c.ConversationType == "2" {
		project := r.saGroupProject(*c, state)
		if project == "" || project != c.ProjectID {
			return nil
		}
		tasks, err := r.saTasks(ctx, state.Actor, project)
		if err != nil {
			return err
		}
		for _, task := range tasks {
			// Tell only the conversation the request came from, and address
			// the person who asked. Other tasks of the project are not this
			// group's business just because the group is bound to it.
			requester, asked := "", false
			for _, input := range c.SuperagentInputs[project] {
				for _, trigger := range task.PrimaryTriggerIDs {
					if trigger == saTriggerKey(project, input) {
						requester, asked = c.InputActors[input], true
					}
				}
			}
			if !asked {
				continue
			}
			if err := r.captureSuperagentPlan(ctx, c, project, task, requester); err != nil {
				return err
			}
		}
		return nil
	}
	for key := range c.Watches {
		if key != "sa:wss" && !strings.HasPrefix(key, "sa:wss:") {
			continue
		}
		assistantID := strings.TrimPrefix(key, "sa:wss")
		assistantID = strings.TrimPrefix(assistantID, ":")
		if err := r.capturePrivateReplies(ctx, c, state, assistantID, key); err != nil {
			return err
		}
	}
	return nil
}
func (r *Router) capturePrivateReplies(ctx context.Context, c *conversation, state model.State, assistantID, key string) error {
	after, watched := c.Watches[key]
	scoped := *c
	scoped.AssistantID = assistantID

	if c.SuperagentActor != state.Actor.ID {
		return nil
	}
	// Only the authenticated person's public WSS messages reach this private
	// entry. Project tool logs and private source messages are never forwarded.
	raw := json.RawMessage(`{}`)
	var err error
	if watched {
		raw, err = r.assistant(ctx, state.Actor, &scoped, http.MethodGet, "?after="+after+"&limit=100", nil)
		if err != nil {
			return err
		}
	}
	var page struct {
		ProjectFacts []saProjectFact `json:"projectFacts"`
		NextAfter    int             `json:"nextAfter"`
		IMNextAfter  *int            `json:"imNextAfter"`
		IMReplies    []struct {
			Seq       int    `json:"seq"`
			RequestID string `json:"requestId"`
			ThreadID  string `json:"threadId"`
			Purpose   string `json:"purpose"`
			Text      string `json:"text"`
			ProjectID string `json:"projectId"`
			TicketID  string `json:"ticketId"`
			Success   bool   `json:"success"`
		} `json:"imReplies"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return err
	}
	if page.IMNextAfter != nil {
		page.NextAfter = *page.IMNextAfter
	}
	if target := c.SuperagentTargets[state.Actor.ID]; target.TicketID != "" {
		page.ProjectFacts = append(page.ProjectFacts, saProjectFact{ProjectID: target.ProjectID, TicketID: target.TicketID})
	}
	for _, fact := range page.ProjectFacts {
		tasks, err := r.saTasks(ctx, state.Actor, fact.ProjectID)
		if err != nil {
			return err
		}
		for _, task := range tasks {
			if task.ID != fact.TicketID {
				continue
			}
			if err := r.captureSuperagentPlan(ctx, c, fact.ProjectID, task, state.Actor.ID); err != nil {
				return err
			}
		}
	}
	for _, reply := range page.IMReplies {
		if strings.TrimSpace(reply.Text) == "" {
			continue
		}
		watch := fmt.Sprintf("sa:wss:%s:%s:%d", state.Actor.ID, assistantID, reply.Seq)
		answer := reply.Text
		if reply.Purpose == "result" {
			answer = notificationSummary(answer)
		}
		if err := r.saveNotification(ctx, *c, notification{ThreadID: reply.ThreadID, AssistantID: assistantID, Purpose: reply.Purpose, Success: reply.Success, SourceMessageID: c.InputMessages[reply.RequestID], ProjectID: reply.ProjectID, TicketID: reply.TicketID, ID: receiptKey(c.Key, watch), ConversationID: c.Key, SenderID: c.SenderID, ActorID: state.Actor.ID, Watch: watch, Fingerprint: watch, Response: say(answer)}); err != nil {
			return err
		}
	}

	if !watched || c.Watches[key] == strconv.Itoa(page.NextAfter) {
		return nil
	}
	c.Watches[key] = strconv.Itoa(page.NextAfter)
	return r.persistConversation(ctx, *c)
}

// Initial plan approval is a Relay product action. All ordinary task questions,
// answers and results come from the original Router/Replies/Outbox instead.
// The plan is shown in full once, to the person who asked for the task, and
// that person's next "批准" or "拒绝" applies to exactly this version.
func (r *Router) captureSuperagentPlan(ctx context.Context, c *conversation, project string, task superagentTask, requester string) error {
	if task.Plan == nil {
		return nil
	}
	sender := c.SenderID
	for input, actor := range c.InputActors {
		if actor == requester && c.InputSenders[input] != "" {
			sender = c.InputSenders[input]
			break
		}
	}
	if task.Ended != nil || saHasJSON(task.Plan.Approval) || task.PlanDecision != nil {
		watch := "sa:card-state:" + project + ":" + task.ID
		response := saTaskResponse(task)
		response.Detail = ""
		raw, _ := json.Marshal(response)
		fingerprint := string(raw)
		if c.Watches[watch] == fingerprint {
			return nil
		}
		c.Watches[watch] = fingerprint
		settle := []string{}
		if task.Ended != nil {
			for input, ticket := range c.InputTickets {
				if ticket == task.ID && c.InputMessages[input] != "" {
					settle = append(settle, c.InputMessages[input])
				}
			}
		}
		return r.saveNotification(ctx, *c, notification{SettleInputs: settle, ID: receiptKey(c.Key, watch), ConversationID: c.Key, SenderID: sender, ActorID: requester, ProjectID: project, TicketID: task.ID, ThreadID: task.ThreadID, Watch: watch, Fingerprint: fingerprint, Response: response, UpdateOnly: true})
	}
	watch := fmt.Sprintf("sa:plan:%s:%s:%d", project, task.ID, task.Plan.Version)
	if c.Watches[watch] != "" {
		return nil
	}
	plan := task.Plan
	detail := "目标：" + plan.Goal
	if plan.Scope != "" {
		detail += "\n范围：" + plan.Scope
	}
	for i, step := range plan.Steps {
		detail += fmt.Sprintf("\n%d. %s", i+1, step)
	}
	if len(plan.Acceptance) > 0 {
		detail += "\n完成条件：" + strings.Join(plan.Acceptance, "；")
	}
	detail += "\n\n回复“批准”开始执行；回复“拒绝”后说明要改什么。"
	response := Response{Summary: task.Title, Status: fmt.Sprintf("方案 v%d 等你批准。", plan.Version), Detail: detail,
		Action: &Choice{Kind: "sa_approval", ProjectID: project, ID: task.ID, Version: plan.Version,
			Reference: uuid.NewString(), Label: fmt.Sprintf("方案 v%d", plan.Version)}}
	c.Watches[watch] = watch

	return r.saveNotification(ctx, *c, notification{Purpose: "plan", ProjectID: project, TicketID: task.ID, ThreadID: task.ThreadID, ID: receiptKey(c.Key, watch), ConversationID: c.Key, SenderID: sender,
		ActorID: requester, Watch: watch, Fingerprint: watch, Response: response})
}

// The Source calls the existing transport directly. No second task outbox or
// task-state scanner decides what to send; the original Outbox owns retries.
func (r *Router) deliverSuperagentReply(ctx context.Context, project string, message superagent.SourceReply) (string, error) {
	if r.DeliverNotification == nil {
		return "waiting", nil
	}
	conversations, err := r.conversations(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range conversations {
		if !r.ownsConversation(c.Key) {
			continue
		}
		matches := false
		for _, input := range c.SuperagentInputs[project] {
			matches = matches || input == message.Channel.Address["inputId"]
		}
		if !matches {
			continue
		}
		sender := c.SenderID
		if c.ConversationType == "2" {
			sender = ""
			for input, actorID := range c.InputActors {
				if input == message.Channel.Address["inputId"] && actorID == message.Channel.Address["actorId"] {
					sender = c.InputSenders[input]
				}
			}
		}
		actor, bound := r.actor(conversationCorp(c.Key), sender)
		if !bound {
			return "gone", nil
		}
		state, err := r.Snapshot(actor)
		if err != nil {
			return "", err
		}
		allowed := false
		for _, p := range state.Projects {
			allowed = allowed || p.ID == project
		}
		if state.Actor.ID != message.Channel.Address["actorId"] {
			return "gone", nil
		}
		if !allowed || (c.ConversationType == "2" && r.saGroupProject(c, state) != project) ||
			(c.ConversationType != "2" && (c.SuperagentActor != state.Actor.ID || c.SuperagentActor != message.Channel.Address["actorId"])) {
			return "gone", nil
		}
		c.SenderID = sender
		n := notification{Quote: c.InputTexts[message.Channel.Address["inputId"]], Purpose: message.Purpose, ThreadID: message.Channel.Thread, SourceMessageID: c.InputMessages[message.Channel.Address["inputId"]], ID: receiptKey(project, message.ID), ConversationID: c.Key, SenderID: c.SenderID,
			ProjectID: project, TicketID: message.TicketID, Watch: "sa:reply:" + message.ID, Fingerprint: message.ID, Response: say(message.Text)}
		if message.Kind == "acknowledgement" {
			n.Purpose = "acknowledgement"
		}
		if message.Purpose == "result" {
			summary := message.Summary
			if summary == "" {
				summary = notificationSummary(message.Text)
			}
			n.Response = say(summary)
			task, found, err := r.saTask(ctx, state.Actor, project, message.TicketID)
			if err != nil {
				return "", err
			}
			n.Success = found && task.Report != nil && task.Report.State == "ready" && (task.Ended == nil || task.Ended.By != "human")
		}
		if err := r.DeliverNotification(ctx, c, n); err != nil {
			return "", err
		}
		// Relay just spoke to this person about this task: their next message
		// in this conversation continues it, without naming it again.
		if asker := message.Channel.Address["actorId"]; asker != "" && message.TicketID != "" {
			unlock := r.conversationsMu.Lock(c.Key)
			defer unlock()
			latest, err := r.loadConversation(ctx, c.Key, c.SenderID)
			if err != nil {
				return "", err
			}
			c = latest
			if c.InputTickets == nil {
				c.InputTickets = map[string]string{}
			}
			c.InputTickets[message.Channel.Address["inputId"]] = message.TicketID
			if c.SuperagentTargets == nil {
				c.SuperagentTargets = map[string]superagentTarget{}
			}
			previous := c.SuperagentTargets[asker]
			next := superagentTarget{ProjectID: project, TicketID: message.TicketID, ThreadID: message.Channel.Thread}
			if previous.TicketID == next.TicketID {
				next.PlanVersion = previous.PlanVersion
			}
			c.SuperagentTargets[asker] = next
			if err := r.persistConversation(ctx, c); err != nil {
				return "", err
			}
		}
		return "sent", nil
	}
	// The inbound receipt may still be committing its original entry mapping.
	return "waiting", nil
}

func (r *Router) persistConversation(ctx context.Context, c conversation) error {
	if r.DB == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
	}
	if r.DB == nil {
		r.mem().Conversations[c.Key] = cloneIM(c)
		return nil
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = r.DB.ExecContext(ctx, `UPDATE relay_im_conversations SET data=$2,updated_at=now() WHERE id=$1`, c.Key, data)
	return err
}

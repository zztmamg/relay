package im

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"relay/internal/dingtalkops"
)

type replyReference struct {
	Text   string           `json:"text"`
	Target superagentTarget `json:"target"`
}

func resolveReference(c conversation, m Message) (replyReference, bool) {
	if m.QuotedID != "" {
		if ref, ok := c.References[m.QuotedID]; ok {
			return ref, true
		}
	}
	var found replyReference
	count := 0
	if m.QuotedText != "" {
		for _, ref := range c.References {
			if strings.TrimSpace(ref.Text) == strings.TrimSpace(m.QuotedText) {
				if count == 0 || ref.Target != found.Target {
					count++
				}
				found = ref
			}
		}
	}
	return found, count == 1
}
func (b *Bridge) deliverNotification(ctx context.Context, c conversation, n notification) error {
	var scope []string
	if json.Unmarshal([]byte(c.Key), &scope) != nil || len(scope) != 5 {
		return errors.New("invalid notification route")
	}
	m := Message{ID: n.SourceMessageID, CorpID: scope[0], AccountID: scope[2], ConversationID: scope[3], SenderID: n.SenderID, ConversationType: c.ConversationType, Webhook: c.Webhook}
	if n.Purpose == "plan" {
		actor, ok := b.router.actor(m.CorpID, n.SenderID)
		if !ok {
			return nil
		}
		state, err := b.router.Snapshot(actor)
		if err != nil {
			return err
		}
		task, found, err := b.router.saTask(ctx, state.Actor, n.ProjectID, n.TicketID)
		if err != nil {
			return err
		}
		if !found || task.Plan == nil || n.Response.Action == nil || task.Plan.Version != n.Response.Action.Version || saHasJSON(task.Plan.Approval) || task.PlanDecision != nil || task.Ended != nil {
			return nil
		}
	}
	for _, id := range n.SettleInputs {
		source := m
		source.ID = id
		_ = b.react(ctx, source, "收到", true)
	}
	if n.UpdateOnly {
		return nil
	}
	text := b.notificationText(c, n)
	if c.ConversationType == "2" && n.Quote != "" {
		quote := []rune(strings.TrimSpace(n.Quote))
		if len(quote) > 120 {
			quote = append(quote[:120], '…')
		}
		text = "> " + strings.ReplaceAll(string(quote), "\n", "\n> ") + "\n\n" + text
	}
	unlockDelivery := b.router.deliveriesMu.Lock("notice:" + n.ID)
	defer unlockDelivery()
	if err := b.sendText(ctx, m, n.ID+":"+n.Fingerprint, text); err != nil {
		return err
	}
	b.recordReply("")
	if n.SourceMessageID != "" && n.Purpose != "acknowledgement" && n.Purpose != "plan" && n.Purpose != "attention" {
		_ = b.react(ctx, m, "收到", true)
		if n.Purpose == "answer" || n.Success {
			_ = b.react(ctx, m, "Done", false)
		}
	}
	if n.TicketID != "" {
		unlock := b.router.conversationsMu.Lock(c.Key)
		defer unlock()
		latest, err := b.router.loadConversation(ctx, c.Key, c.SenderID)
		if err != nil {
			return err
		}
		if latest.References == nil {
			latest.References = map[string]replyReference{}
		}
		target := superagentTarget{ProjectID: n.ProjectID, TicketID: n.TicketID, ThreadID: n.ThreadID}
		if n.Response.Action != nil {
			target.PlanVersion = n.Response.Action.Version
			if n.ActorID != "" {
				if latest.SuperagentTargets == nil {
					latest.SuperagentTargets = map[string]superagentTarget{}
				}
				latest.SuperagentTargets[n.ActorID] = target
			}
		}
		latest.References[n.ID] = replyReference{Text: text, Target: target}
		for i, part := range dingtalkops.MarkdownParts(text, 12000) {
			latest.References[n.ID+":"+fmt.Sprint(i)] = replyReference{Text: part.Text, Target: target}
		}
		return b.router.persistConversation(ctx, latest)
	}
	return nil
}

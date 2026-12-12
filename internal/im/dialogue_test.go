package im

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"relay/internal/model"
	"relay/internal/superagent"
)

func (f *saFixture) reply(t *testing.T, id, ticket, inputID, actor string) {
	t.Helper()
	message := superagent.SourceReply{ID: id, Kind: "reply", Text: "结果", TicketID: ticket}
	message.Channel.Source, message.Channel.Thread = "relay", "source-a"
	message.Channel.Address = map[string]string{"entry": "im", "actorId": actor, "inputId": inputID}
	f.router.DeliverNotification = func(context.Context, conversation, notification) error { return nil }
	if state, err := f.router.deliverSuperagentReply(context.Background(), "project-a", message); err != nil || state != "sent" {
		t.Fatal(state, err)
	}
}

// A request in a project group is passed on without a "received" message.
// After Relay speaks to the person about a task, their next message continues
// that task; other members and "/new" start fresh requests.
func TestGroupMessagesFollowTheTaskRelayLastSpokeAbout(t *testing.T) {
	f := newSAFixture(t)
	if response := f.message(t, "m1", "alice", "group", "修一下输入校验"); !response.Empty() {
		t.Fatal("a passed-on request must not be confirmed with a message:", response.Text())
	}
	first := f.posts("/v1/projects/project-a/inputs")[0]
	if first.Body["threadId"] != first.Body["id"] || first.Body["ticketId"] != nil {
		t.Fatal("a new request must start its own thread", first.Body)
	}
	f.reply(t, "r1", "ticket-a", first.Body["id"].(string), first.Actor)

	if response := f.message(t, "m2", "alice", "group", "顺便把报错文案也改了"); !response.Empty() {
		t.Fatal(response.Text())
	}
	follow := f.posts("/v1/projects/project-a/inputs")[1]
	if follow.Body["ticketId"] != "ticket-a" || follow.Body["threadId"] != "source-a" {
		t.Fatal("follow-up did not continue the task", follow.Body)
	}
	f.message(t, "m3", "bob", "group", "另一件事")
	if other := f.posts("/v1/projects/project-a/inputs")[2]; other.Body["ticketId"] != nil || other.Body["threadId"] != other.Body["id"] {
		t.Fatal("another member inherited the task", other.Body)
	}
	if response := f.message(t, "m4", "alice", "group", "/new"); response.Empty() {
		t.Fatal("/new must be acknowledged")
	}
	f.message(t, "m5", "alice", "group", "新的需求")
	if fresh := f.posts("/v1/projects/project-a/inputs")[3]; fresh.Body["ticketId"] != nil {
		t.Fatal("/new did not drop the task", fresh.Body)
	}
}

// Follow-ups belong to the Worker; only a real answer can resolve its question.
func TestGroupFollowupDoesNotAutomaticallyAnswerQuestion(t *testing.T) {
	f := newSAFixture(t)
	f.message(t, "m1", "alice", "group", "修一下输入校验")
	first := f.posts("/v1/projects/project-a/inputs")[0]
	f.reply(t, "r1", "ticket-a", first.Body["id"].(string), first.Actor)
	f.questions = []any{map[string]any{"id": "q1", "question": "能否重启服务？"}}
	for i, text := range []string{"先解释一下影响", "暂时不要重启", "用 zod"} {
		response := f.message(t, fmt.Sprint("follow", i), "alice", "group", text)
		if !response.Empty() {
			t.Fatal(response)
		}
	}
	if len(f.posts("/v1/projects/project-a/tasks/ticket-a/questions/q1")) != 0 {
		t.Fatal("follow-up consumed the question")
	}
	inputs := f.posts("/v1/projects/project-a/inputs")
	if len(inputs) != 4 {
		t.Fatal(inputs)
	}
	for _, input := range inputs[1:] {
		if input.Body["ticketId"] != "ticket-a" {
			t.Fatal("lost task", input)
		}
	}
}

// A plan is shown in full, once, only where the request came from, and
// "批准" approves exactly the version that was shown.
func TestPlanGoesToTheRequesterAndApprovalIsVersioned(t *testing.T) {
	f := newSAFixture(t)
	ctx := context.Background()
	bridge := New(Config{SendText: func(context.Context, string, string, string, string) error { return nil }}, f.router.Handle)
	bridge.router = f.router
	f.router.DeliverNotification = bridge.deliverNotification
	f.message(t, "m1", "alice", "group", "修一下输入校验")
	input := f.posts("/v1/projects/project-a/inputs")[0].Body["id"].(string)

	// A task this group did not ask for produces no notice here.
	f.triggers = []string{"someone-else"}
	if err := f.router.CaptureNotifications(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.router.mem().Outbox) != 0 {
		t.Fatal("a plan was announced to a group that did not ask for the task")
	}
	f.triggers = []string{saTriggerKey("project-a", input)}
	for i := 0; i < 2; i++ {
		if err := f.router.CaptureNotifications(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.router.mem().Outbox) != 1 {
		t.Fatal("plan must be announced exactly once", len(f.router.mem().Outbox))
	}
	for _, n := range f.router.mem().Outbox {
		if text := n.Response.Text(); !strings.Contains(text, "Fix input") || !strings.Contains(text, "1. Read") || !strings.Contains(text, "回复“批准”") {
			t.Fatal("the plan message must carry the plan itself:", text)
		}
	}
	if err := f.router.FlushNotifications(ctx, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if response := f.message(t, "m2", "bob", "group", "批准"); !strings.Contains(response.Summary, "没有等你决定的方案") {
		t.Fatal("a member who was not shown the plan approved it:", response.Text())
	}
	f.version = 2
	if response := f.message(t, "m3", "alice", "group", "批准"); !strings.Contains(response.Summary, "方案已经更新") || f.approved {
		t.Fatal("a newer plan was approved through the older notice:", response.Text())
	}
	if err := f.router.CaptureNotifications(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.router.FlushNotifications(ctx, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if response := f.message(t, "m4", "alice", "group", "批准"); !strings.Contains(response.Summary, "已批准方案 v2") || !f.approved {
		t.Fatal(response.Text())
	}
	approvals := f.posts("/v1/projects/project-a/tasks/ticket-a/approval")
	if len(approvals) != 1 || approvals[0].Body["version"] != float64(2) || approvals[0].Body["decision"] != "approve" {
		t.Fatal(approvals)
	}
}

// The private chat is the personal assistant. Its replies are forwarded only
// while the person is talking to it from DingTalk.
func TestPrivateChatForwardsAssistantRepliesOnlyWhileTalkingInDingTalk(t *testing.T) {
	f := newSAFixture(t)
	ctx := context.Background()
	if response := f.message(t, "m1", "alice", "private", "帮我看看今天的任务"); !response.Empty() {
		t.Fatal(response.Text())
	}
	if inputs := f.posts("/v1/wss/inputs"); len(inputs) != 1 || inputs[0].Body["source"] != "im" {
		t.Fatal(inputs)
	}
	f.privateReplies = []map[string]any{{"seq": 9, "requestId": "im-request", "purpose": "answer", "text": "IM 回复"}, {"seq": 13, "requestId": "im-followup", "purpose": "answer", "text": "又回到 IM"}}
	if err := f.router.CaptureNotifications(ctx); err != nil {
		t.Fatal(err)
	}
	var forwarded []string
	for _, n := range f.router.mem().Outbox {
		forwarded = append(forwarded, n.Response.Summary)
	}
	joined := strings.Join(forwarded, "|")
	if len(forwarded) != 2 || !strings.Contains(joined, "IM 回复") || !strings.Contains(joined, "又回到 IM") || strings.Contains(joined, "网页回复") {
		t.Fatal("wrong replies forwarded to DingTalk:", forwarded)
	}
}

// "/空间" lists personal workspaces and switches which assistant the private
// chat talks to.
func TestPrivateChatSwitchesWorkspace(t *testing.T) {
	f := newSAFixture(t)
	var sent []string
	f.router.Workspaces = func(context.Context, model.Actor) ([]model.PersonalWorkspace, error) {
		return []model.PersonalWorkspace{{ID: "w1", Name: "日常", AssistantID: "a1"}, {ID: "w2", Name: "研究", AssistantID: "a2"}}, nil
	}
	f.router.Assistant = func(_ context.Context, _ model.Actor, assistant, method, suffix string, _ any) (json.RawMessage, error) {
		sent = append(sent, assistant+" "+method+" "+suffix)
		return json.RawMessage(`{"latestSequence":3}`), nil
	}
	if list := f.message(t, "m1", "alice", "private", "/空间").Summary; !strings.Contains(list, "1. 日常（当前）") || !strings.Contains(list, "2. 研究") {
		t.Fatal(list)
	}
	if response := f.message(t, "m2", "alice", "private", "/空间 研究"); !strings.Contains(response.Summary, "已切换到「研究」") {
		t.Fatal(response.Text())
	}
	f.message(t, "m3", "alice", "private", "继续昨天的调研")
	if len(f.posts("/v1/wss/inputs")) != 0 || sent[len(sent)-1] != "a2 POST /inputs" {
		t.Fatal("the message did not go to the selected workspace's assistant:", sent)
	}
	if response := f.message(t, "m4", "alice", "private", "/空间 9"); !strings.Contains(response.Summary, "没有找到") {
		t.Fatal(response.Text())
	}
	// In a group the command is just text for the project assistant.
	if response := f.message(t, "m5", "alice", "group", "/空间"); !response.Empty() {
		t.Fatal(response.Text())
	}
}

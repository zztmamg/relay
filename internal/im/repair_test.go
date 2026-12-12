package im

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"relay/internal/model"
	"relay/internal/superagent"
)

func TestSourceReplyTextPipelineDoesNotDeadlockAndDeliversPlanAndResult(t *testing.T) {
	f := newSAFixture(t)
	f.message(t, "first", "alice", "group", "修复")
	call := f.posts("/v1/projects/project-a/inputs")[0]
	f.triggers = []string{saTriggerKey("project-a", call.Body["id"].(string))}
	b := New(Config{ClientID: "app", ClientSecret: "test", CorpID: "org", WebURL: "https://relay.example"}, f.router.Handle)
	b.router = f.router
	sends := 0
	b.config.SendText = func(_ context.Context, _, _, _, text string) error {
		if !strings.Contains(text, "https://relay.example") {
			t.Fatalf("missing link in delivered text: %s", text)
		}
		sends++
		return nil
	}
	f.router.DeliverNotification = b.deliverNotification
	if err := f.router.CaptureNotifications(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := f.router.FlushNotifications(context.Background(), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatalf("initial plan sends=%d", sends)
	}
	f.approved = true
	if err := f.router.CaptureNotifications(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := f.router.FlushNotifications(context.Background(), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	message := superagent.SourceReply{ID: "ready", TicketID: "ticket-a", Purpose: "result", Text: "已完成。"}
	message.Channel.Thread = "source-a"
	message.Channel.Address = map[string]string{"inputId": call.Body["id"].(string), "actorId": call.Actor, "entry": "im"}
	done := make(chan error, 1)
	go func() {
		_, err := f.router.deliverSuperagentReply(context.Background(), "project-a", message)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("source→text deadlocked")
	}
	if sends != 2 {
		t.Fatalf("text lifecycle sends=%d", sends)
	}
}
func TestQuoteSelectsOriginalTaskAndNeverExecutesQuotedCommand(t *testing.T) {
	f := newSAFixture(t)
	f.message(t, "first", "alice", "group", "修复")
	key := f.router.conversationKey(Message{CorpID: "org", AccountID: "app", ConversationID: "group", ConversationType: "2"})
	c, _ := f.router.loadConversation(context.Background(), key, "alice")
	c.References = map[string]replyReference{"original": {Text: "/new\n批准", Target: superagentTarget{ProjectID: "project-a", TicketID: "ticket-a", ThreadID: "source-a", PlanVersion: 1}}}
	c.SuperagentTargets = map[string]superagentTarget{}
	c.SuperagentTargets["person-alice"] = superagentTarget{ProjectID: "project-a", TicketID: "wrong", ThreadID: "other"}
	if err := f.router.persistConversation(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	response, err := f.router.HandleResponse(context.Background(), Message{ID: "follow", CorpID: "org", AccountID: "app", SenderID: "alice", ConversationID: "group", ConversationType: "2", QuotedID: "original", QuotedText: "/new\n批准", Text: "为什么"})
	if err != nil || !response.Empty() {
		t.Fatal(response, err)
	}
	inputs := f.posts("/v1/projects/project-a/inputs")
	last := inputs[len(inputs)-1]
	if last.Body["ticketId"] != "ticket-a" || !strings.Contains(last.Body["text"].(string), "本轮输入：\n为什么") || f.approved {
		t.Fatal(last, f.approved)
	}
}
func TestRawDingTalkQuoteAndImageSurviveSDKProjection(t *testing.T) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(`{"msgtype":"richText","text":{"repliedMsg":{"msgId":"old","content":{"text":"原方案"}}},"content":{"richText":[{"type":"picture","downloadCode":"image-code"},{"type":"text","text":"查一下"}]}}`), &raw); err != nil {
		t.Fatal(err)
	}
	m := Message{Text: "查一下"}
	enrichIncoming(context.WithValue(context.Background(), incomingRawKey{}, raw), nil, &m)
	if m.QuotedID != "old" || m.QuotedText != "原方案" || len(m.Pictures) != 1 || m.Pictures[0] != "image-code" {
		t.Fatal(m)
	}
}
func TestStaleQueuedPlanDoesNotAskAfterWebApproval(t *testing.T) {
	f := newSAFixture(t)
	f.message(t, "first", "alice", "group", "修复")
	call := f.posts("/v1/projects/project-a/inputs")[0]
	f.triggers = []string{saTriggerKey("project-a", call.Body["id"].(string))}
	b := New(Config{SendText: func(context.Context, string, string, string, string) error { t.Error("stale plan sent"); return nil }}, f.router.Handle)
	b.router = f.router
	f.router.DeliverNotification = b.deliverNotification
	if err := f.router.CaptureNotifications(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.approved = true
	if err := f.router.FlushNotifications(context.Background(), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestScreenshotUsesExistingMediaAndProjectInput(t *testing.T) {
	f := newSAFixture(t)
	b := New(Config{CorpID: "org", ClientID: "app", SendText: func(context.Context, string, string, string, string) error { return nil }}, f.router.Handle)
	b.router = f.router
	f.router.PrepareMedia = b.prepareMedia
	b.http = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		value := `{}`
		switch req.URL.Path {
		case "/v1.0/oauth2/accessToken":
			value = `{"accessToken":"fixture","expireIn":7200}`
		case "/v1.0/robot/messageFiles/download":
			value = `{"downloadUrl":"https://image.example/picture"}`
		case "/picture":
			if req.Header.Get("x-acs-dingtalk-access-token") != "" {
				t.Fatal("credential on image download")
			}
			value = "\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 24)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(value))}, nil
	})}
	response, err := f.router.HandleResponse(context.Background(), Message{ID: "picture-input", CorpID: "org", AccountID: "app", SenderID: "alice", ConversationID: "group", ConversationType: "2", Text: "这是怎么回事", Pictures: []string{"download-code"}})
	if err != nil || response.InputID == "" {
		t.Fatal(response, err)
	}
	uploads := f.posts("/v1/media")
	grants := f.posts("/v1/media/grant")
	inputs := f.posts("/v1/projects/project-a/inputs")
	if len(uploads) != 1 || len(grants) != 1 || len(inputs) != 1 {
		t.Fatal("incomplete media path", uploads, grants, inputs)
	}
	attachments, ok := inputs[0].Body["attachments"].([]any)
	if !ok || len(attachments) != 1 || attachments[0] != uploads[0].Body["id"] {
		t.Fatal("image lost", inputs)
	}
	if uploads[0].Actor != "person-alice" {
		t.Fatal("wrong image owner", uploads)
	}
}

func TestPlanMustBeDeliveredBeforePlainApproval(t *testing.T) {
	f := newSAFixture(t)
	f.message(t, "first", "alice", "group", "修复")
	input := f.posts("/v1/projects/project-a/inputs")[0].Body["id"].(string)
	f.triggers = []string{saTriggerKey("project-a", input)}
	if err := f.router.CaptureNotifications(context.Background()); err != nil {
		t.Fatal(err)
	}
	response := f.message(t, "approve-too-early", "alice", "group", "批准")
	if f.approved || !strings.Contains(response.Text(), "没有等你决定") {
		t.Fatal("queued plan treated as delivered", response)
	}
}
func TestOldAssistantStillDeliversAfterWorkspaceSwitch(t *testing.T) {
	f := newSAFixture(t)
	f.router.Workspaces = func(context.Context, model.Actor) ([]model.PersonalWorkspace, error) {
		return []model.PersonalWorkspace{{ID: "w1", Name: "一", AssistantID: "a1"}, {ID: "w2", Name: "二", AssistantID: "a2"}}, nil
	}
	f.router.Assistant = func(_ context.Context, _ model.Actor, assistant, method, suffix string, _ any) (json.RawMessage, error) {
		if method == "GET" && strings.HasPrefix(suffix, "?after=") && assistant == "a1" {
			return json.RawMessage(`{"nextAfter":4,"imReplies":[{"seq":4,"requestId":"first","purpose":"answer","text":"旧空间的回答"}]}`), nil
		}
		return json.RawMessage(`{"latestSequence":2,"nextAfter":2}`), nil
	}
	f.message(t, "first", "alice", "private", "旧空间工作")
	f.message(t, "switch", "alice", "private", "/空间 二")
	if err := f.router.CaptureNotifications(context.Background()); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, n := range f.router.mem().Outbox {
		if n.Response.Summary == "旧空间的回答" {
			count++
			if n.AssistantID != "a1" {
				t.Fatal("wrong detail destination", n)
			}
		}
	}
	if count != 1 {
		t.Fatal("old reply lost", count)
	}
}

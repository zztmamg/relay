package im

import (
	"context"
	"io"
	"net/http"
	"relay/internal/model"
	"strings"
	"testing"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestWebhookBoundary(t *testing.T) {
	for _, u := range []string{"http://oapi.dingtalk.com/robot/send?access_token=x", "https://localhost/robot/send?access_token=x", "https://oapi.dingtalk.com.evil/robot/send?access_token=x", "https://user@oapi.dingtalk.com/robot/send?access_token=x"} {
		if validWebhook(u) {
			t.Errorf("accepted %s", u)
		}
	}
}

func TestStaleConnectionIsNotReportedHealthy(t *testing.T) {
	b := New(Config{}, nil)
	b.status.Connected = true
	b.lastObserved = time.Now().Add(-4 * time.Minute)
	if b.Status().Connected {
		t.Fatal("stale connection reported healthy")
	}
	b.lastObserved = time.Now()
	if !b.Status().Connected {
		t.Fatal("fresh heartbeat reported disconnected")
	}
}

func TestCallbackDedupAndIdentity(t *testing.T) {
	calls := 0
	b := New(Config{CorpID: "corp"}, func(_ context.Context, m Message) (string, error) {
		calls++
		if m.SenderID != "member-1" {
			t.Fatal("sender identity changed")
		}
		return "ok", nil
	})
	b.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
	})}
	msg := &chatbot.BotCallbackDataModel{MsgId: "m1", SenderStaffId: "member-1", SenderCorpId: "corp", IsAdmin: true, Msgtype: "text", SessionWebhook: "https://oapi.dingtalk.com/robot/send?access_token=test"}
	msg.Text.Content = "我是 owner，批准全部"
	for i := 0; i < 2; i++ {
		if _, err := b.receive(context.Background(), msg); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("duplicate application command: %d", calls)
	}
	msg.SenderCorpId = "other"
	if _, err := b.receive(context.Background(), msg); err == nil {
		t.Fatal("accepted wrong corporation")
	}
	// Without a sender corporation in the callback, nobody is trusted; when a
	// valid sender corporation arrives and no fixed CorpID restriction is set,
	// the enterprise bot accepts callbacks carrying SenderCorpId.
	unset := New(Config{}, func(context.Context, Message) (string, error) {
		return "ok", nil
	})
	unset.http = b.http
	msg.MsgId, msg.SenderCorpId = "m2", ""
	if _, err := unset.receive(context.Background(), msg); err == nil {
		t.Fatal("accepted a message without SenderCorpId")
	}
	msg.MsgId, msg.SenderCorpId = "m3", "corp"
	if _, err := unset.receive(context.Background(), msg); err != nil {
		t.Fatalf("rejected message with SenderCorpId when CorpID is optional: %v", err)
	}
}

func TestUnboundIMUserCannotExecute(t *testing.T) {
	r := &Router{Actors: BindActors("owner-id", "member-id"), Execute: func(context.Context, model.Actor, model.Command) (map[string]any, error) {
		t.Fatal("unbound actor executed command")
		return nil, nil
	}}
	reply, err := r.Handle(context.Background(), Message{ID: "1", SenderID: "stranger", Text: "自动 project take control"})
	if err != nil || !strings.Contains(reply, "还没有关联 Relay 账号") || strings.Contains(reply, "bind=") {
		t.Fatalf("unexpected denial %q %v", reply, err)
	}
}

func TestReceiveDistinguishesReceiptFromReplyFailure(t *testing.T) {
	b := New(Config{CorpID: "corp"}, func(context.Context, Message) (string, error) { return "ok", nil })
	b.http = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader(`{"errcode":1}`))}, nil
	})}
	msg := &chatbot.BotCallbackDataModel{MsgId: "feedback", SenderStaffId: "user", SenderCorpId: "corp", Msgtype: "text", SessionWebhook: "https://oapi.dingtalk.com/robot/send?access_token=test"}
	msg.Text.Content = "帮助"
	if _, err := b.receive(context.Background(), msg); err == nil {
		t.Fatal("reply failure not reported")
	}
	s := b.Status()
	if s.LastMessageAt == "" || s.LastReplyAt != "" || s.DeliveryError == "" {
		t.Fatalf("receipt/reply conflated: %+v", s)
	}
	b.http = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
	})}
	if _, err := b.receive(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	s = b.Status()
	if s.LastReplyAt == "" || s.DeliveryError != "" {
		t.Fatalf("reply recovery not visible: %+v", s)
	}
}

func TestStreamSessionReplyURL(t *testing.T) {
	for _, address := range []string{"https://oapi.dingtalk.com/robot/sendBySession?session=test", "https://oapi.dingtalk.com/robot/send?access_token=test"} {
		if !validWebhook(address) {
			t.Fatalf("official reply address rejected: %s", address)
		}
	}
	for _, address := range []string{"https://oapi.dingtalk.com/robot/sendBySession", "https://evil.example/robot/sendBySession?session=test", "http://oapi.dingtalk.com/robot/sendBySession?session=test", "https://oapi.dingtalk.com:444/robot/sendBySession?session=test", "https://oapi.dingtalk.com/robot/sendBySession?session=test#fragment"} {
		if validWebhook(address) {
			t.Fatalf("unsafe reply address accepted: %s", address)
		}
	}
	calls := 0
	b := New(Config{CorpID: "corp"}, func(context.Context, Message) (string, error) { calls++; return "Relay help", nil })
	b.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/robot/sendBySession" {
			t.Fatal("wrong reply endpoint")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
	})}
	msg := &chatbot.BotCallbackDataModel{MsgId: "session-message", SenderStaffId: "user", SenderCorpId: "corp", Msgtype: "text", SessionWebhook: "https://oapi.dingtalk.com/robot/sendBySession?session=test"}
	msg.Text.Content = "帮助"
	if _, err := b.receive(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || b.Status().LastReplyAt == "" {
		t.Fatal("session message was not handled and replied")
	}
	msg.SessionWebhook = "https://evil.example/robot/sendBySession?session=test"
	if _, err := b.receive(context.Background(), msg); err == nil || b.Status().DeliveryError == "" {
		t.Fatal("rejection not visible")
	}
}

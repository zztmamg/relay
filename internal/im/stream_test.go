package im

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/client"
)

func TestReconnectStopsWithConfigurationContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	b := New(Config{}, nil)
	attempts := 0
	err := b.reconnect(ctx, func(context.Context) error {
		attempts++
		if attempts == 2 {
			cancel()
		}
		return nil
	}, time.Millisecond)
	if err != context.Canceled || attempts != 2 || b.Status().Connected {
		t.Fatalf("reconnect escaped cancellation: %d %v", attempts, err)
	}
}

func TestStreamPongAndCancellation(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		<-release
		_ = c.WriteControl(websocket.PongMessage, nil, time.Now().Add(time.Second))
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := New(Config{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.serveStream(ctx, c, client.NewStreamClient(client.WithAutoReconnect(false))) }()
	deadline := time.Now().Add(time.Second)
	for !b.Status().Connected && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	b.mu.Lock()
	b.lastObserved = time.Now().Add(-4 * time.Minute)
	b.mu.Unlock()
	close(release)
	deadline = time.Now().Add(time.Second)
	for !b.Status().Connected && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !b.Status().Connected {
		t.Fatal("pong did not refresh health")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("socket outlived cancellation")
	}
}

func TestSlowCallbackDoesNotBlockAnotherConversation(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{})
	received := make(chan string, 4)
	b := New(Config{CorpID: "org", SendText: func(context.Context, string, string, string, string) error { return nil }}, func(ctx context.Context, m Message) (string, error) {
		if m.ConversationID == "slow" {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "answer", nil
	})
	cli := client.NewStreamClient(client.WithAutoReconnect(false))
	cli.RegisterChatBotCallbackRouter(b.receive)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for _, chat := range []string{"slow", "fast"} {
			body, _ := json.Marshal(map[string]any{"msgId": chat, "conversationId": chat, "conversationType": "1", "senderStaffId": "alice", "senderCorpId": "org", "msgtype": "text", "text": map[string]string{"content": "question"}})
			_ = c.WriteJSON(map[string]any{"type": "CALLBACK", "headers": map[string]string{"topic": "/v1.0/im/bot/messages/get", "messageId": chat}, "data": string(body)})
		}
		for {
			var response struct {
				Headers map[string]string `json:"headers"`
			}
			if c.ReadJSON(&response) != nil {
				return
			}
			received <- response.Headers["messageId"]
		}
	}))
	defer server.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.serveStream(ctx, conn, cli) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("callback not entered")
	}
	select {
	case id := <-received:
		if id != "fast" {
			t.Fatal("wrong callback", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("slow callback blocked other conversation")
	}
	close(release)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("callbacks did not stop")
	}
}

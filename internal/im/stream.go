package im

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/client"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/utils"
)

// Own the socket lifecycle: SDK v0.9.1 reconnects with Background even after Close.
// Keep its authentication and protocol handlers, but never start its read loop.
func (b *Bridge) runStream(ctx context.Context) error {
	cli := client.NewStreamClient(client.WithAppCredential(client.NewAppCredentialConfig(b.config.ClientID, b.config.ClientSecret)), client.WithAutoReconnect(false))
	cli.RegisterChatBotCallbackRouter(b.receive)
	return b.reconnect(ctx, func(ctx context.Context) error {
		endpoint, err := cli.GetConnectionEndpoint(ctx)
		if err != nil {
			return err
		}
		u, err := url.Parse(endpoint.Endpoint)
		if err != nil {
			return err
		}
		q := u.Query()
		q.Set("ticket", endpoint.Ticket)
		u.RawQuery = q.Encode()
		conn, resp, err := websocket.DefaultDialer.DialContext(ctx, u.String(), nil)
		if err != nil {
			if resp != nil {
				resp.Body.Close()
			}
			return err
		}
		return b.serveStream(ctx, conn, cli)
	}, 3*time.Second)
}

func (b *Bridge) reconnect(ctx context.Context, connect func(context.Context) error, delay time.Duration) error {
	defer func() { b.mu.Lock(); b.status.Started = false; b.status.Connected = false; b.mu.Unlock() }()
	for ctx.Err() == nil {
		_ = connect(ctx)
		b.mu.Lock()
		b.status.Connected = false
		b.status.Error = "钉钉 Stream 连接中断，正在重连；请检查应用配置与网络"
		b.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (b *Bridge) observed() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastObserved = time.Now()
	b.status.Started = true
	b.status.Connected = true
	b.status.Error = ""
}

func (b *Bridge) serveStream(parent context.Context, conn *websocket.Conn, cli *client.StreamClient) error {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				conn.Close()
				return
			case <-tick.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
					conn.Close()
					return
				}
			}
		}
	}()
	var callbacks sync.WaitGroup
	var writer sync.Mutex
	slots := make(chan struct{}, 16)
	var tailMu sync.Mutex
	tails := map[string]chan struct{}{}
	defer func() { cancel(); conn.Close(); <-done; callbacks.Wait() }()
	conn.SetReadLimit(2 << 20)
	refresh := func() error { b.observed(); return conn.SetReadDeadline(time.Now().Add(90 * time.Second)) }
	conn.SetPongHandler(func(string) error { return refresh() })
	_ = refresh()
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		_ = refresh()
		frame, err := payload.DecodeDataFrame(raw)
		if err != nil || frame == nil || frame.Headers == nil {
			b.observeMalformedFrame()
			continue
		}
		if frame.Type != utils.SubscriptionTypeKSystem {
			b.observeInboundFrame(frame)
		}
		if frame.Type == utils.SubscriptionTypeKSystem && frame.GetTopic() == "disconnect" {
			return errors.New("server requested reconnect")
		}
		handle := func(frame *payload.DataFrame) {
			handler, err := cli.GetHandler(frame.Type, frame.GetTopic())
			ack := payload.NewDataFrameResponse(payload.DataFrameResponseStatusCodeKHandlerNotFound)
			if err == nil && handler != nil {
				callbackContext := ctx
				if frame.GetTopic() == payload.BotMessageCallbackTopic {
					var raw map[string]any
					if json.Unmarshal([]byte(frame.Data), &raw) == nil {
						callbackContext = context.WithValue(ctx, incomingRawKey{}, raw)
					}
				}
				ack, err = handler(callbackContext, frame)
				if err != nil && frame.Type != utils.SubscriptionTypeKSystem && b.Status().Inbound.Stage == "frame_received" {
					if frame.GetTopic() == payload.BotMessageCallbackTopic {
						b.inboundOutcome("callback_decode_failed", "已收到机器人消息帧，但 SDK 无法解析回调", "")
					} else {
						b.inboundOutcome("callback_failed", "回调处理失败", "")
					}
				}
				if err != nil && ack == nil {
					ack = payload.NewErrorDataFrameResponse(errors.New("callback failed"))
				}
			} else if frame.Type != utils.SubscriptionTypeKSystem {
				b.inboundOutcome("unhandled_topic", "未注册此消息主题的处理器", "")
			}
			if ack == nil {
				ack = payload.NewSuccessDataFrameResponse()
			}
			ack.SetHeader(payload.DataFrameHeaderKMessageId, frame.GetMessageId())
			ack.SetHeader(payload.DataFrameHeaderKContentType, payload.DataFrameContentTypeKJson)
			writer.Lock()
			defer writer.Unlock()
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteJSON(ack); err != nil {
				conn.Close()
			}
		}
		if frame.Type == utils.SubscriptionTypeKSystem {
			handle(frame)
		} else {
			select {
			case slots <- struct{}{}:
				var route struct {
					ConversationID string `json:"conversationId"`
					OutTrackID     string `json:"outTrackId"`
				}
				_ = json.Unmarshal([]byte(frame.Data), &route)
				key := route.ConversationID
				if key == "" {
					key = route.OutTrackID
				}
				if key == "" {
					key = frame.GetTopic()
				}
				settled := make(chan struct{})
				tailMu.Lock()
				previous := tails[key]
				tails[key] = settled
				tailMu.Unlock()
				callbacks.Add(1)
				go func() {
					defer callbacks.Done()
					defer func() {
						<-slots
						close(settled)
						tailMu.Lock()
						if tails[key] == settled {
							delete(tails, key)
						}
						tailMu.Unlock()
					}()
					if previous != nil {
						select {
						case <-previous:
						case <-ctx.Done():
							return
						}
					}
					handle(frame)
				}()

			default:
				// Leave the frame unacknowledged; the durable input receipt handles its
				// redelivery. Keep consuming heartbeat frames while callbacks are busy.
				b.inboundOutcome("busy", "输入正在排队，等待钉钉重投", "")
			}
		}

	}
}

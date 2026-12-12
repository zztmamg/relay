// Package superagent connects the Go product layer to the single authoritative
// TypeScript task runtime. It does not implement task orchestration.
package superagent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"relay/internal/model"
)

type Client struct{ http *http.Client }

// Stream uses the same private transport without a whole-response timeout.
// The browser's lifetime and server authorization own cancellation instead.
func (c *Client) Stream(ctx context.Context, actor model.Actor, path string) (*http.Response, error) {
	parsed, parseErr := url.Parse(path)
	if parseErr != nil || !(strings.HasPrefix(parsed.Path, "/v1/sessions/") && (strings.HasSuffix(parsed.Path, "/follow") || strings.Contains(parsed.Path, "/attachments/")) || strings.HasPrefix(parsed.Path, "/v1/media/") && strings.HasSuffix(parsed.Path, "/content")) {
		return nil, fmt.Errorf("invalid stream path")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "http://relay-runtime"+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Relay-Actor", actor.ID)
	req.Header.Set("X-Relay-Role", string(actor.Role))
	client := &http.Client{Transport: c.http.Transport}
	return client.Do(req)
}

func New(socket string) *Client {
	// The runtime bounds its own long operations (GitHub calls up to 90 s,
	// node setup with two SSH handshakes); a shorter limit here reported work
	// as failed that the runtime then finished. Callers' contexts still apply.
	return &Client{http: &http.Client{Timeout: 2 * time.Minute, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
}

type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func (c *Client) Request(ctx context.Context, actor model.Actor, method, path string, body any) (json.RawMessage, error) {
	return c.request(ctx, actor, method, path, body)
}

func (c *Client) request(ctx context.Context, actor model.Actor, method, path string, body any) (json.RawMessage, error) {
	if !strings.HasPrefix(path, "/v1/") || strings.ContainsAny(path, "\r\n") {
		return nil, fmt.Errorf("invalid runtime path")
	}
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://relay-runtime"+path, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Relay-Actor", actor.ID)
	req.Header.Set("X-Relay-Role", string(actor.Role))
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("superagent runtime unavailable: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 8<<20 {
		return nil, fmt.Errorf("runtime response exceeds limit")
	}
	if resp.StatusCode >= 400 {
		var detail struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &detail) != nil {
			detail.Message = "运行时返回了无效错误响应"
		}
		return nil, &Error{Status: resp.StatusCode, Code: detail.Error, Message: detail.Message}
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("runtime returned invalid JSON")
	}
	return json.RawMessage(data), nil
}

package dingtalkops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"relay/internal/keylock"
	"relay/internal/localconfig"
)

// AppRequest never exposes provider response bodies or app credentials.
func AppRequest(ctx context.Context, path string, body any, token string) (map[string]any, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.dingtalk.com"+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("x-acs-dingtalk-access-token", token)
	}
	res, err := (&http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect not allowed") }}).Do(req)
	if err != nil {
		return nil, UnknownDelivery("钉钉请求结果未确认，请检查网络")
	}
	defer res.Body.Close()
	var out map[string]any
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out) != nil {
		return nil, UnknownDelivery("钉钉返回格式无法确认")
	}
	if res.StatusCode >= 500 {
		return nil, UnknownDelivery("钉钉服务返回异常，投递结果待核对")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 || (out["code"] != nil && out["code"] != "" && out["code"] != "0") {
		code, _ := out["code"].(string)
		if strings.Contains(strings.ToLower(code), "forbidden") || strings.Contains(strings.ToLower(code), "permission") {
			return nil, RejectedDelivery("应用缺少此操作权限，请检查钉钉应用权限和发布状态", false)
		}
		return nil, RejectedDelivery("钉钉应用请求被拒绝，请检查应用凭据、权限和发布状态", res.StatusCode == 429 || res.StatusCode == 401 || strings.Contains(strings.ToLower(code), "throttl"))
	}
	return out, nil
}
func AppToken(ctx context.Context, c localconfig.DingTalk) (string, error) {
	out, err := AppRequest(ctx, "/v1.0/oauth2/accessToken", map[string]string{"appKey": c.ClientID, "appSecret": c.ClientSecret}, "")
	if err != nil {
		return "", err
	}
	token, _ := out["accessToken"].(string)
	if token == "" {
		return "", errors.New("应用授权响应缺少 accessToken")
	}
	return token, nil
}

var robotJobs keylock.Map
var robotTargets keylock.Map

// Each logical reply retains its original text and confirmed part cursor.
// A lost response holds precisely that part; a retry never repeats prior parts.
func SendRobotOnce(ctx context.Context, store *localconfig.Store, id, conversation, user, text string) error {
	unlock := robotJobs.Lock(store.PrivateDir() + ":" + id)
	defer unlock()
	if !safeJob.MatchString(id) {
		return errors.New("invalid notification ID")
	}
	c := store.DingTalk()
	j, err := LoadJob(store, id)
	if err == nil {
		if j.Transport != "app" || (c.CorpID != "" && j.CorpID != "" && j.CorpID != c.CorpID) || j.AccountID != c.ClientID || j.ConversationID != conversation || j.RecipientID != user || j.Text != text {
			return errors.New("notification belongs to another source or payload")
		}
		if j.Step == "completed" {
			return nil
		}
		if j.Step == "notify_unknown" {
			return UnknownDelivery("消息投递结果未知，请在设置中核对；不会自动重发")
		}
		if j.Step == "rejected" {
			return RejectedDelivery(j.Error, false)
		}
	} else if !os.IsNotExist(err) {
		return err
	} else {
		j = Job{ID: id, Transport: "app", CorpID: c.CorpID, AccountID: c.ClientID, ConversationID: conversation, RecipientID: user, Text: text, Revision: c.Revision, Step: "retry_requested"}
	}
	parts := MarkdownParts(j.Text, 12000)
	j.PartCount = len(parts)
	targetUnlock := robotTargets.Lock(c.CorpID + ":" + c.ClientID + ":" + conversation + ":" + user)
	defer targetUnlock()
	for j.NextPart < len(parts) {
		if err := ctx.Err(); err != nil {
			return err
		}
		token, err := AppToken(ctx, c)
		if err != nil {
			return err
		}
		j.Step = "notify_unknown"
		j.Error = ""
		if err = saveJob(store, j); err != nil {
			return err
		}
		part := parts[j.NextPart].Text
		param, _ := json.Marshal(map[string]string{"title": part, "text": part})
		body := map[string]any{"robotCode": c.ClientID, "msgKey": "sampleMarkdown", "msgParam": string(param)}
		path := "/v1.0/robot/groupMessages/send"
		if user != "" {
			path = "/v1.0/robot/oToMessages/batchSend"
			body["userIds"] = []string{user}
		} else {
			body["openConversationId"] = conversation
		}
		result, err := AppRequest(ctx, path, body, token)
		if err == nil {
			if items, ok := result["invalidUserIdList"].([]any); ok && len(items) > 0 {
				err = RejectedDelivery("目标用户无效，消息未投递", false)
			}
			if items, ok := result["flowControlledStaffIdList"].([]any); ok && len(items) > 0 {
				err = RejectedDelivery("目标用户限流，稍后重试", true)
			}
			if key, _ := result["processQueryKey"].(string); key == "" && err == nil {
				err = UnknownDelivery("机器人消息回执不完整，请核对实际投递")
			}
		}
		if err != nil {
			j.Error = fmt.Sprintf("第 %d/%d 段：%s", j.NextPart+1, j.PartCount, err.Error())
			var outcome *DeliveryError
			if errors.As(err, &outcome) && !outcome.Unknown {
				j.Step = "rejected"
				if outcome.Retryable {
					j.Step = "retry_requested"
				}
			}
			if saveErr := saveJob(store, j); saveErr != nil {
				return saveErr
			}
			return err
		}
		j.NextPart++
		j.Step = "retry_requested"
		if j.NextPart == len(parts) {
			j.Step = "completed"
		}
		if err = saveJob(store, j); err != nil {
			return err
		}
		if j.NextPart < len(parts) {
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	return nil
}

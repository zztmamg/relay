// Package dingtalkops adapts the supported DWS CLI. Stream reception stays in im.
// No shell evaluation, credential arguments, or unscoped profile fallback.
package dingtalkops

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"relay/internal/localconfig"
)

type Check struct {
	Optional   bool       `json:"optional,omitempty"`
	Historical bool       `json:"historical,omitempty"`
	EvidenceAt *time.Time `json:"evidence_at,omitempty"`
	ID         string     `json:"id"`
	Status     string     `json:"status"`
	Detail     string     `json:"detail"`
}
type Report struct {
	Ready     bool      `json:"ready"`
	CheckedAt time.Time `json:"checked_at"`
	Checks    []Check   `json:"checks"`
}
type Runner func(context.Context, ...string) ([]byte, error)

func Run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "dws", args...)
	// stderr may contain authentication diagnostics. Never return it to clients/models.
	data, err := cmd.Output()
	if err != nil {
		if reason := KnownFailure(string(data)); reason != "" {
			return nil, errors.New(reason)
		}
		if failure, ok := err.(*exec.ExitError); ok {
			if reason := KnownFailure(string(failure.Stderr)); reason != "" {
				return nil, errors.New(reason)
			}
		}
		return nil, errors.New("DWS 操作未获确认；请检查网络、授权和权限，未知结果需核对后再继续")
	}
	return data, nil
}
func Doctor(ctx context.Context, c localconfig.DingTalk, run Runner) Report {
	r := basicDoctor(ctx, c, run)
	r.Checks = append(r.Checks, applicationPermissions(ctx, c, run, r)...)
	r.Ready = true
	for _, check := range r.Checks {
		if !check.Optional && check.Status != "passed" {
			r.Ready = false
		}
	}
	return r
}

// Group operations use these prerequisites without repeating diagnostic scope queries.
func basicDoctor(ctx context.Context, c localconfig.DingTalk, run Runner) Report {
	r := Report{CheckedAt: time.Now().UTC(), Checks: []Check{}}
	add := func(id, status, detail string) {
		r.Checks = append(r.Checks, Check{ID: id, Status: status, Detail: detail, Optional: id == "dws" || id == "authorization"})
	}
	data, err := run(ctx, "--version")
	if err != nil || !supportedVersion(data) {
		add("dws", "failed", "需要 DWS v1.0.59 或更新版本")
	} else {
		add("dws", "passed", strings.TrimSpace(string(data)))
	}
	if c.ClientID == "" || c.ClientSecret == "" {
		add("application", "failed", "配置应用 Client ID 与 Client Secret")
	} else {
		add("application", "passed", "应用配置字段完整")
	}
	profileCorp, profileUser, hasProfile := strings.Cut(c.DWSProfile, ":")
	expectedCorp := c.CorpID
	if expectedCorp == "" {
		expectedCorp = profileCorp
	}
	if !hasProfile || profileCorp == "" || profileUser == "" || (c.CorpID != "" && profileCorp != c.CorpID) {
		add("authorization", "failed", "请完成当前企业下的 DWS 账号授权")
	} else {
		// Refresh only the explicitly configured identity; never select a default account.
		statusData, statusErr := run(ctx, "auth", "status", "--profile", c.DWSProfile, "--format", "json")
		var status map[string]any
		statusOK := statusErr == nil && json.Unmarshal(statusData, &status) == nil && status["authenticated"] == true &&
			(status["corp_id"] == nil || status["corp_id"] == expectedCorp) &&
			(status["user_id"] == nil || status["user_id"] == profileUser)
		data, err = run(ctx, "profile", "list", "--format", "json")
		var profiles struct {
			Success  bool `json:"success"`
			Profiles []struct {
				Profile   string `json:"profile"`
				CorpID    string `json:"corpId"`
				Status    string `json:"status"`
				ExpiresAt string `json:"expiresAt"`
			} `json:"profiles"`
		}
		found := false
		if err == nil && json.Unmarshal(data, &profiles) == nil && profiles.Success {
			for _, p := range profiles.Profiles {
				if p.Profile == c.DWSProfile && p.CorpID == expectedCorp && p.Status == "active" {
					expires, parseErr := time.Parse(time.RFC3339, p.ExpiresAt)
					if parseErr != nil || !expires.After(time.Now()) {
						continue
					}
					found = true
				}
			}
		}
		if found && statusOK {
			add("authorization", "passed", "本企业账号的本地授权未过期；具体群操作仍受资源权限约束")
		} else if statusErr != nil {
			add("authorization", "failed", statusErr.Error())
		} else {
			detail := "授权账号不存在或已失效，请重新授权"
			if reason := KnownFailure(string(statusData)); reason != "" {
				detail = reason
			}
			add("authorization", "failed", detail)
		}
	}
	r.Ready = false
	return r
}

func Call(ctx context.Context, run Runner, profile string, args ...string) (map[string]any, error) {
	if profile == "" {
		return nil, errors.New("an explicit authorized DWS profile is required")
	}
	args = append(args, "--profile", profile, "--format", "json")
	data, err := run(ctx, args...)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if json.Unmarshal(data, &out) != nil {
		return nil, errors.New("DWS returned invalid JSON")
	}
	if incomplete(out) || out["dry_run"] == true || out["executed"] == false {
		return nil, errors.New("DWS returned a partial or failed result; inspect before retrying")
	}
	// v1.0.59 shortcuts do not share an envelope. Match the actual command
	// contract, not an assumed global success field (see implementation record).
	switch {
	case len(args) >= 2 && args[0] == "chat" && args[1] == "+chat-members-list":
		if err := validateGroupMembers(out); err != nil {
			return nil, err
		}
	case len(args) >= 2 && args[0] == "chat" && args[1] == "+messages-send":
		_, resultOK := out["result"].(map[string]any)
		if out["ok"] != true || out["identity"] != "bot" || out["tool"] != "send_robot_group_message" || !resultOK {
			return nil, errors.New("DWS bot send receipt is not confirmed; inspect delivery before retrying")
		}
	case len(args) >= 2 && args[0] == "chat" && (args[1] == "+chat-create" || args[1] == "+chat-add-bot"),
		len(args) >= 3 && args[0] == "contact" && args[1] == "user" && args[2] == "search":
		if out["success"] != true {
			return nil, errors.New("DWS operation did not return its expected success envelope")
		}
	default:
		return nil, errors.New("DWS command has no verified response adapter")
	}
	return out, nil
}
func incomplete(m map[string]any) bool {
	if m["partial"] == true || m["complete"] == false || m["success"] == false || m["ok"] == false {
		return true
	}
	for _, k := range []string{"failedCount", "failed_count", "failureCount"} {
		if n, ok := m[k].(float64); ok && n > 0 {
			return true
		}
	}
	for _, k := range []string{"result", "data"} {
		if child, ok := m[k].(map[string]any); ok && incomplete(child) {
			return true
		}
	}
	return false
}

// minDWS is the first DWS version whose output Relay was verified against.
// Later releases are accepted: pinning an exact version made every DWS
// upgrade look like a broken installation.
var minDWS = [3]int{1, 0, 59}

var dwsVersion = regexp.MustCompile(`(?:^|[^0-9A-Za-z.])v?(\d+)\.(\d+)\.(\d+)(?:[^0-9A-Za-z.-]|$)`)

func supportedVersion(data []byte) bool {
	m := dwsVersion.FindSubmatch(data)
	if m == nil {
		return false
	}
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(string(m[i+1]))
		if err != nil {
			return false
		}
		if n != minDWS[i] {
			return n > minDWS[i]
		}
	}
	return true
}

// KnownFailure maps only explicit diagnostics, never arbitrary provider prose.
func KnownFailure(raw string) string {
	for _, item := range []struct {
		keys    []string
		message string
	}{
		{[]string{"该组织尚未开启 CLI 数据访问权限", "该组织已禁止所有成员使用 CLI"}, "组织未开启或已禁止 CLI 访问，请按官方说明联系管理员"},
		{[]string{"不在该组织的 CLI 授权人员范围内", "channel_not_allowed"}, "当前账号或渠道不在组织 CLI 授权范围内"},
		{[]string{"invalid_grant", "认证已失效", "refresh_token expired"}, "DWS 授权已失效，请重新授权"},
		{[]string{"insufficient_scope", "缺少权限", "PAT_AUTH_REQUIRED"}, "当前操作缺少授权范围，请在钉钉完成对应权限授权"},
		{[]string{"Forbidden", "非群主", "无权操作"}, "当前账号没有目标资源的操作权限"},
		{[]string{"connection refused", "no such host", "网络错误", "timeout"}, "网络连接暂不可用，未判断为组织权限问题"},
	} {
		for _, key := range item.keys {
			if strings.Contains(raw, key) {
				return item.message
			}
		}
	}
	return ""
}

// GroupAuthorization is checked only for operations that need personal DWS.
func GroupAuthorization(ctx context.Context, c localconfig.DingTalk, user string, run Runner) error {
	profileCorp, profileUser, hasProfile := strings.Cut(c.DWSProfile, ":")
	if user == "" || !hasProfile || profileCorp == "" || profileUser != user || (c.CorpID != "" && profileCorp != c.CorpID) {
		return errors.New("请在设置 → 钉钉授权当前企业的所有者账号；需求已保留，授权后可继续")
	}
	if strings.TrimSpace(c.OwnerIDs) != "" {
		owner := false
		for _, id := range strings.Split(c.OwnerIDs, ",") {
			if strings.TrimSpace(id) == user {
				owner = true
			}
		}
		if !owner {
			return errors.New("建群需要已绑定的所有者账号")
		}
	}
	r := basicDoctor(ctx, c, run)
	for _, check := range r.Checks {
		if (check.ID == "authorization" || check.ID == "dws" || check.ID == "application") && check.Status != "passed" {
			return errors.New(check.Detail)
		}
	}
	return nil
}

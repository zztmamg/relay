package dingtalkops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"relay/internal/localconfig"
)

// DWS v1.0.59 dev app permission list is an official, read-only query of
// application scopeValue/authed. It does not send a message or create a card.
// --format json also disables DWS's automatic PAT browser/retry interaction.
func applicationPermissions(ctx context.Context, c localconfig.DingTalk, run Runner, prerequisites Report) []Check {
	scopes := []struct{ id, scope string }{{"robot_send", "qyapi_robot_sendmsg"}}
	checks := make([]Check, len(scopes))
	for i, scope := range scopes {
		checks[i] = Check{ID: scope.id, Optional: false, Status: "unverified", Detail: "无法读取应用权限：需要当前企业的有效 DWS 授权；可在开发者后台核对 " + scope.scope}
	}
	for _, check := range prerequisites.Checks {
		if check.Status != "passed" {
			return checks
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	app, err := readDevApp(ctx, run, c.DWSProfile, "get", "--app-key", c.ClientID)
	appID, _ := app["unifiedAppId"].(string)
	key, _ := app["appKey"].(string)
	if err != nil || appID == "" || (key != "" && key != c.ClientID) {
		for i, scope := range scopes {
			checks[i].Detail = "应用权限查询未完成；请检查网络、DWS 授权和应用开发者查看权限，或在开发者后台核对 " + scope.scope
		}
		return checks
	}
	for i, scope := range scopes {
		data, err := readDevApp(ctx, run, c.DWSProfile, "permission", "list", "--unified-app-id", appID, "--scope-type", "APP", "--scope-value", scope.scope, "--auth-status", "ALL")
		if err != nil {
			checks[i].Detail = "应用权限查询未完成；请检查网络和开发者查看权限，或在开发者后台核对 " + scope.scope
			continue
		}
		authed, found := exactScopeAuthorization(data, scope.scope)
		if !found {
			checks[i].Detail = "应用权限查询未返回明确授权状态：" + scope.scope
			continue
		}
		if !authed {
			checks[i].Status = "failed"
			checks[i].Detail = "缺少权限：" + scope.scope
			continue
		}
		now := time.Now().UTC()
		checks[i].Status = "passed"
		checks[i].Detail = "已开通 " + scope.scope
		checks[i].EvidenceAt = &now
	}
	return checks
}

func readDevApp(ctx context.Context, run Runner, profile string, args ...string) (map[string]any, error) {
	argv := append([]string{"dev", "app"}, args...)
	argv = append(argv, "--profile", profile, "--format", "json")
	raw, err := run(ctx, argv...)
	if err != nil {
		return nil, err
	}
	// Dev commands use the unified DWS envelope, not the legacy success/result
	// shortcut envelope. Reject dry-run, partial and malformed success responses.
	var envelope struct {
		OK      bool           `json:"ok"`
		Outcome string         `json:"outcome"`
		DryRun  bool           `json:"dry_run"`
		Data    map[string]any `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || !envelope.OK || envelope.Outcome != "success" || envelope.DryRun || envelope.Data == nil || incomplete(envelope.Data) {
		return nil, errors.New("DWS did not return a complete application permission result")
	}
	return envelope.Data, nil
}

func exactScopeAuthorization(data map[string]any, scope string) (bool, bool) {
	// Official detail mode can return the item directly, while list mode returns
	// items. Never treat a catalog entry, similarly named scope, or authStatus
	// filter echo as proof of an authorization.
	if value, _ := data["scopeValue"].(string); value == scope {
		authed, ok := data["authed"].(bool)
		return authed, ok
	}
	items, _ := data["items"].([]any)
	found, authorized := false, false
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		value, _ := row["scopeValue"].(string)
		if strings.TrimSpace(value) != scope {
			continue
		}
		authed, ok := row["authed"].(bool)
		if !ok || found {
			return false, false
		}
		found, authorized = true, authed
	}
	return authorized, found
}

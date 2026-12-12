package dingtalkops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"relay/internal/localconfig"
)

func TestApplicationPermissionsProbeExactScopesWithoutWrites(t *testing.T) {
	c := localconfig.DingTalk{ClientID: "bot", CorpID: "org", DWSProfile: "org:owner"}
	calls := 0
	run := func(_ context.Context, args ...string) ([]byte, error) {
		calls++
		line := strings.Join(args, " ")
		if !strings.Contains(line, "--profile org:owner --format json") || strings.Contains(line, "secret") {
			t.Fatalf("unsafe command: %s", line)
		}
		if strings.HasPrefix(line, "dev app get --app-key bot ") {
			return []byte(`{"ok":true,"outcome":"success","data":{"unifiedAppId":"app","appKey":"bot"}}`), nil
		}
		if !strings.HasPrefix(line, "dev app permission list --unified-app-id app ") {
			t.Fatalf("unexpected operation: %s", line)
		}
		scope := ""
		for i, arg := range args {
			if arg == "--scope-value" {
				scope = args[i+1]
			}
		}
		if scope == "" {
			t.Fatal("missing exact scope")
		}
		return json.Marshal(map[string]any{"ok": true, "outcome": "success", "data": map[string]any{"items": []any{map[string]any{"scopeValue": scope, "authed": true}}}})
	}
	checks := applicationPermissions(context.Background(), c, run, Report{Checks: []Check{{Status: "passed"}}})
	if calls != 2 || len(checks) != 1 || checks[0].Status != "passed" {
		t.Fatalf("calls=%d checks=%+v", calls, checks)
	}
	if checks[0].EvidenceAt == nil || checks[0].Historical {
		t.Fatal("current query needs current evidence")
	}
}

func TestApplicationPermissionLookupFailureIsNotMissingWritePermission(t *testing.T) {
	c := localconfig.DingTalk{ClientID: "bot", DWSProfile: "org:owner"}
	run := func(context.Context, ...string) ([]byte, error) {
		return nil, errors.New("Forbidden: sensitive provider text")
	}
	for _, check := range applicationPermissions(context.Background(), c, run, Report{}) {
		if check.Status != "unverified" || strings.Contains(check.Detail, "sensitive") || strings.Contains(check.Detail, "缺少权限") {
			t.Fatalf("misleading or unsafe check %+v", check)
		}
	}
}

func TestExactScopeAuthorizationRejectsAmbiguousOrMissingEvidence(t *testing.T) {
	for _, raw := range []string{
		`{"items":[{"scopeValue":"Card.Instance.Write","authStatus":"AUTHED"}]}`,
		`{"items":[{"scopeValue":"Card.Instance.Write","authed":"true"}]}`,
		`{"items":[{"scopeValue":"Card.Streaming.Write","authed":true}]}`,
		`{"items":[{"scopeValue":"Card.Instance.Write","authed":true},{"scopeValue":"Card.Instance.Write","authed":false}]}`,
		`{"items":[]}`,
	} {
		var data map[string]any
		_ = json.Unmarshal([]byte(raw), &data)
		if _, found := exactScopeAuthorization(data, "Card.Instance.Write"); found {
			t.Fatalf("accepted unsupported evidence %s", raw)
		}
	}
}

func TestDevAppPermissionEnvelopeRejectsPartialOrDryRun(t *testing.T) {
	for _, raw := range []string{
		`{"success":true,"data":{"authed":true}}`,
		`{"ok":false,"outcome":"success","data":{}}`,
		`{"ok":true,"outcome":"success","dry_run":true,"data":{}}`,
		`{"ok":true,"outcome":"success","data":{"partial":true}}`,
		`{"ok":true,"outcome":"success","data":{"failedCount":1}}`,
	} {
		run := func(context.Context, ...string) ([]byte, error) { return []byte(raw), nil }
		if _, err := readDevApp(context.Background(), run, "org:owner", "get"); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

package dingtalkops

import (
	"context"
	"errors"
	"relay/internal/localconfig"
	"strings"
	"testing"
)

func testStore(t *testing.T) *localconfig.Store {
	t.Helper()
	s, err := localconfig.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SaveDingTalk(localconfig.DingTalk{ClientID: "bot", ClientSecret: "secret", CorpID: "org", OwnerIDs: "owner", DWSProfile: "org:owner"}); err != nil {
		t.Fatal(err)
	}
	return s
}
func TestGroupUnknownCreateIsNotRetried(t *testing.T) {
	s := testStore(t)
	calls := 0
	run := func(context.Context, ...string) ([]byte, error) { calls++; return nil, errors.New("connection lost") }
	for i := 0; i < 2; i++ {
		j, err := CreateGroup(context.Background(), s, run, "job", "Project", "owner", "hello")
		if err == nil || j.Step != "create_unknown" {
			t.Fatalf("lost result not held: %+v %v", j, err)
		}
	}
	if calls != 1 {
		t.Fatalf("duplicate external write: %d", calls)
	}
}
func TestGroupLifecycleUsesBoundProfileAndDoesNotResend(t *testing.T) {
	s := testStore(t)
	calls := 0
	run := func(_ context.Context, args ...string) ([]byte, error) {
		calls++
		line := strings.Join(args, " ")
		if !strings.Contains(line, "--profile org:owner") {
			t.Fatal("unscoped profile")
		}
		switch {
		case strings.Contains(line, "+chat-create"):
			return []byte(`{"success":true,"result":{"openConversationId":"cid"}}`), nil
		case strings.Contains(line, "+chat-members-list"):
			return []byte(groupMembersReply), nil
		case strings.Contains(line, "contact user search"):
			return []byte(`{"success":true,"result":[{"userId":"owner","openDingTalkId":"open-owner"}]}`), nil
		case strings.Contains(line, "+messages-send"):
			return []byte(botMessageReply), nil
		default:
			return []byte(`{"success":true}`), nil
		}
	}
	for i := 0; i < 2; i++ {
		j, err := CreateGroup(context.Background(), s, run, "job", "Project", "owner", "hello")
		if err != nil || j.Step != "completed" {
			t.Fatalf("%+v %v", j, err)
		}
	}
	if calls != 5 {
		t.Fatalf("unexpected external calls: %d", calls)
	}
	if _, err := CreateGroup(context.Background(), s, run, "other", "Project", "another-user", "hello"); err == nil {
		t.Fatal("borrowed another user's authorization")
	}
}
func TestDoctorDoesNotClaimWritePermissionsFromLogin(t *testing.T) {
	s := testStore(t)
	if err := saveJob(s, Job{ID: "old-receipt", Transport: "app", CorpID: "org", AccountID: "bot", Step: "completed"}); err != nil {
		t.Fatal(err)
	}
	run := func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "--version" {
			return []byte("dws version v1.0.59"), nil
		}
		if args[0] == "auth" {
			return []byte(`{"authenticated":true}`), nil
		}
		return []byte(`{"success":true,"profiles":[{"profile":"org:owner","corpId":"org","status":"active","expiresAt":"2099-01-01T00:00:00Z"}]}`), nil
	}
	r := CheckedDoctor(context.Background(), s, run)
	if r.Ready {
		t.Fatal("login alone must not prove application permissions")
	}
	for _, check := range r.Checks {
		if check.ID == "group_create" || check.ID == "group_membership" || check.ID == "handoff" || check.ID == "mention" {
			t.Fatalf("business acceptance step leaked into doctor: %s", check.ID)
		}
		if check.ID == "robot_send" && check.Status == "passed" {
			t.Fatal("login was treated as proof of robot permission")
		}
	}
}

func TestNotificationUnknownIsHeldAcrossRetries(t *testing.T) {
	s := testStore(t)
	calls := 0
	run := func(context.Context, ...string) ([]byte, error) { calls++; return nil, errors.New("lost response") }
	for i := 0; i < 2; i++ {
		if err := SendOnce(context.Background(), s, run, "notice-1", "group", "result"); err == nil {
			t.Fatal("unknown delivery considered sent")
		}
	}
	if calls != 1 {
		t.Fatal("notification was sent twice")
	}
}
func TestPartialResultIsNotAccepted(t *testing.T) {
	run := func(context.Context, ...string) ([]byte, error) {
		return []byte(`{"success":true,"result":{"partial":true,"failedCount":1}}`), nil
	}
	if _, err := Call(context.Background(), run, "org:owner", "chat", "test"); err == nil {
		t.Fatal("partial result accepted")
	}
}

func TestExplicitReconciliationCanResumeAfterCredentialRevision(t *testing.T) {
	s := testStore(t)
	fail := func(context.Context, ...string) ([]byte, error) { return nil, errors.New("unknown") }
	if _, err := CreateGroup(context.Background(), s, fail, "job", "Project", "owner", "hello"); err == nil {
		t.Fatal("expected unknown")
	}
	if err := s.SaveDingTalk(s.DingTalk()); err != nil {
		t.Fatal(err)
	}
	// Credential/config revision changes do not lose the operation's identity.
	if _, err := ReconcileGroup(context.Background(), s, fail, "job", "", false, false); err == nil {
		t.Fatal("reconciled without evidence")
	}
	j, err := ReconcileGroup(context.Background(), s, fail, "job", "", false, true)
	if err != nil || j.Step != "pending" || !j.ConfirmedByOwner {
		t.Fatalf("explicit retry not recorded: %+v %v", j, err)
	}
	jobs, err := ListJobs(s)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("operation disappeared after config update: %v %v", jobs, err)
	}
}

func TestProjectBindingHappensBeforeHandoff(t *testing.T) {
	s := testStore(t)
	bound := false
	run := func(_ context.Context, args ...string) ([]byte, error) {
		line := strings.Join(args, " ")
		switch {
		case strings.Contains(line, "+chat-create"):
			return []byte(`{"success":true,"openConversationId":"cid"}`), nil
		case strings.Contains(line, "contact user search"):
			return []byte(`{"success":true,"result":[{"userId":"owner","openDingTalkId":"open-owner"}]}`), nil
		case strings.Contains(line, "+chat-members-list"):
			return []byte(groupMembersReply), nil
		case strings.Contains(line, "+messages-send"):
			if !bound {
				t.Fatal("handoff sent before routing was bound")
			}
			return []byte(botMessageReply), nil
		}
		return []byte(`{"success":true}`), nil
	}
	_, err := CreateGroup(context.Background(), s, run, "job", "Project", "owner", "hello", func(id string) error {
		if id != "cid" {
			t.Fatal(id)
		}
		bound = true
		return nil
	})
	if err != nil || !bound {
		t.Fatalf("handoff binding: %v", err)
	}
}

// Anonymized fields from v1.0.59 live member/identity reads; the message
// envelope follows executeUnifiedMessageWrite, not a legacy success flag.
const groupMembersReply = `{"contractVersion":"im.group-members.v1","conversationId":"cid","users":[{"openDingtalkId":"open-owner","role":"群主"}],"bots":[{"robotCode":"bot","openBotId":"open-bot"}],"buckets":{"users":{"complete":true},"bots":{"complete":true}},"complete":true,"hasMore":false,"partial":false,"failedCount":0,"failures":[]}`
const botMessageReply = `{"ok":true,"identity":"bot","tool":"send_robot_group_message","result":{}}`

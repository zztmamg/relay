package dingtalkops

import (
	"context"
	"errors"

	"relay/internal/localconfig"
)

// DWS v1.0.59 +chat-members-list emits im.group-members.v1 directly.
// Both typed buckets must be complete; an empty/malformed envelope is not proof.
func validateGroupMembers(out map[string]any) error {
	fail := errors.New("DWS 群成员回读不完整或格式不匹配，保留已有群，等待核对")
	if out["contractVersion"] != "im.group-members.v1" || out["complete"] != true || out["hasMore"] != false || out["partial"] != false || out["failedCount"] != float64(0) {
		return fail
	}
	failures, ok := out["failures"].([]any)
	if !ok || len(failures) != 0 {
		return fail
	}
	buckets, ok := out["buckets"].(map[string]any)
	if !ok {
		return fail
	}
	for _, name := range []string{"users", "bots"} {
		rows, ok := out[name].([]any)
		bucket, bucketOK := buckets[name].(map[string]any)
		if !ok || !bucketOK || bucket["complete"] != true {
			return fail
		}
		for _, row := range rows {
			if _, ok := row.(map[string]any); !ok {
				return fail
			}
		}
	}
	return nil
}

func readGroupMembers(ctx context.Context, run Runner, profile, conversation string) (map[string]any, error) {
	out, err := Call(ctx, run, profile, "chat", "+chat-members-list", "--group", conversation)
	if err != nil {
		return nil, err
	}
	if out["conversationId"] != conversation {
		return nil, errors.New("DWS returned members of another conversation")
	}
	return out, nil
}

// Follow DWS's own resolveUserOpenDingTalkID mechanism. Match userId exactly;
// never equate a display name, role, or openDingtalkId with an enterprise ID.
func memberUserOpenID(ctx context.Context, run Runner, profile, user string) (string, error) {
	out, err := Call(ctx, run, profile, "contact", "user", "search", "--query", user)
	if err != nil {
		return "", err
	}
	rows, ok := out["result"].([]any)
	if !ok {
		return "", errors.New("DWS identity lookup did not return a user list")
	}
	openID := ""
	for _, value := range rows {
		row, ok := value.(map[string]any)
		if !ok || row["userId"] != user {
			continue
		}
		id, _ := row["openDingTalkId"].(string)
		if id == "" {
			id, _ = row["openDingtalkId"].(string)
		}
		if id == "" || openID != "" && openID != id {
			return "", errors.New("DWS 发起人身份映射缺失或不唯一，不能按姓名猜测")
		}
		openID = id
	}
	if openID == "" {
		return "", errors.New("DWS 未返回发起人 userId 对应的 openDingTalkId")
	}
	return openID, nil
}

// Only top-level IDs on actual member records prove group membership.
// Embedded metadata (for example, the person who invited a member) cannot.
func hasMember(bucket any, key, value string) bool {
	rows, _ := bucket.([]any)
	for _, row := range rows {
		if member, ok := row.(map[string]any); ok && value != "" && member[key] == value {
			return true
		}
	}
	return false
}

// VerifyGroup confirms the initiating user and optional application bot in one existing group.
func VerifyGroup(ctx context.Context, run Runner, c localconfig.DingTalk, conversation, user string, requireBot bool) error {
	members, err := readGroupMembers(ctx, run, c.DWSProfile, conversation)
	if err != nil {
		return err
	}
	if requireBot && !hasMember(members["bots"], "robotCode", c.ClientID) {
		return errors.New("群中尚未确认当前应用机器人，保留已有群等待核对")
	}
	openID, err := memberUserOpenID(ctx, run, c.DWSProfile, user)
	if err != nil {
		return err
	}
	if !hasMember(members["users"], "openDingtalkId", openID) {
		return errors.New("群中尚未确认原发起用户，不能接续")
	}
	return nil
}

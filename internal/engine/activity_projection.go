package engine

import (
	"encoding/json"
	"relay/internal/native"
	"strings"
)

// Deliberately excludes native reasoning, provider metadata, environment and
// arbitrary nested payloads. Unknown tools retain their name and public output.
func hiddenNativeActivity(ev native.Event) bool {
	typ := strings.ToLower(ev.Type)
	if (strings.Contains(typ, "reasoning") || strings.Contains(typ, "thinking")) && typ != "thinking_started" {
		return true
	}
	var root map[string]any
	if json.Unmarshal(ev.Raw, &root) != nil {
		return false
	}
	if p, ok := root["params"].(map[string]any); ok {
		root = p
	}
	if item, ok := root["item"].(map[string]any); ok {
		typ, _ = item["type"].(string)
		typ = strings.ToLower(typ)
		return strings.Contains(typ, "reasoning") || strings.Contains(typ, "thinking")
	}
	return false
}
func projectActivityDetail(ev native.Event, d map[string]any) {
	var root map[string]any
	_ = json.Unmarshal(ev.Raw, &root)
	roots := []map[string]any{root}
	if n, ok := root["native"].(map[string]any); ok {
		roots = append(roots, n)
	}
	if n, ok := root["params"].(map[string]any); ok {
		roots = append(roots, n)
		if i, ok := n["item"].(map[string]any); ok {
			roots = append(roots, i)
		}
	}
	if n, ok := root["item"].(map[string]any); ok {
		roots = append(roots, n)
	}
	budget := 24000
	put := func(key string, value any) {
		if value == nil || budget <= 0 {
			return
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return
		}
		if len(raw) > budget {
			d["truncated"] = true
			if s, ok := value.(string); ok {
				v, _ := boundedDisplay(s, max(0, budget-32))
				d[key] = v
				budget = 0
			}
			return
		}
		d[key] = value
		budget -= len(raw)
	}
	d["provenance"] = "native_event"
	d["update_mode"] = "replace"
	if strings.HasSuffix(ev.Type, "_delta") {
		d["update_mode"] = "append"
	}
	for _, r := range roots {
		for src, dest := range map[string]string{"toolName": "native_name", "tool_name": "native_name", "name": "native_name", "tool": "native_name", "server": "tool_server", "phase": "phase", "status": "status", "cwd": "cwd", "exitCode": "exit_code", "exit_code": "exit_code", "command": "command", "messageId": "message_id"} {
			if v, ok := r[src]; ok {
				switch v.(type) {
				case string, float64, bool:
					put(dest, v)
				}
			}
		}
		if success, ok := r["success"].(bool); ok && !success {
			put("is_error", true)
			put("status", "failed")
		}
		if failure, ok := r["error"].(string); ok && failure != "" {
			put("error", failure)
			put("is_error", true)
		}
		if result, ok := r["result"].(map[string]any); ok {
			if failure, ok := result["isError"].(bool); ok && failure {
				put("is_error", true)
				put("status", "failed")
			}
		}
		if typ, _ := r["type"].(string); typ != "" {
			put("item_type", typ)
			if d["native_name"] == nil {
				switch typ {
				case "commandExecution", "fileChange", "webSearch", "mcpToolCall", "dynamicToolCall":
					put("native_name", typ)
				}
			}
		}
		for _, key := range []string{"args", "arguments", "input"} {
			args, ok := r[key].(map[string]any)
			if !ok {
				continue
			}
			allowed := map[string]any{}
			for _, k := range []string{"path", "file_path", "filePath", "command", "cmd", "query", "pattern", "url", "offset", "limit", "start_line", "end_line", "oldText", "newText", "old_string", "new_string", "content"} {
				if v, ok := args[k]; ok {
					switch v.(type) {
					case string, float64, bool:
						allowed[k] = v
					}
				}
			}
			if len(allowed) > 0 {
				put("arguments", allowed)
				put("input", allowed)
			}
			if args["oldText"] != nil || args["old_string"] != nil || args["content"] != nil {
				put("change_kind", "requested_edit")
			}
		}
		if v, ok := r["diff"].(string); ok {
			put("diff", v)
			put("change_kind", "native_diff")
		}
		if changes, ok := r["changes"].([]any); ok {
			safe := []map[string]any{}
			for _, v := range changes[:min(len(changes), 30)] {
				if c, ok := v.(map[string]any); ok {
					part := map[string]any{}
					for _, k := range []string{"path", "kind", "diff"} {
						if val, ok := c[k].(string); ok {
							part[k] = val
						}
					}
					safe = append(safe, part)
				}
			}
			put("changes", safe)
			put("change_kind", "native_diff")
			if len(changes) > 30 {
				d["truncated"] = true
			}
		}
		if plan, ok := r["plan"].([]any); ok {
			safe := []map[string]string{}
			for _, v := range plan[:min(len(plan), 50)] {
				if item, ok := v.(map[string]any); ok {
					step, _ := item["step"].(string)
					status, _ := item["status"].(string)
					safe = append(safe, map[string]string{"step": step, "status": status})
				}
			}
			put("plan", safe)
			if len(plan) > 50 {
				d["truncated"] = true
			}
		}
		if details, ok := r["result"].(map[string]any); ok {
			if inner, ok := details["details"].(map[string]any); ok {
				if v, ok := inner["diff"].(string); ok {
					put("diff", v)
					put("change_kind", "native_diff")
				}
			}
		}
	}
	if d["native_name"] == nil {
		if name, ok := d["tool_name"].(string); ok {
			put("native_name", name)
		}
	}
	if ev.MessageID != "" {
		d["message_id"] = ev.MessageID
	}
	if ev.Type == "message_completed" {
		if d["message_id"] == nil {
			d["message_id"] = d["call_id"]
		}
	}
}

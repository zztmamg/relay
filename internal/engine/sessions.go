package engine

import (
	"encoding/json"
	"strings"

	"relay/internal/native"
)

func firstRuntime(names ...string) string {
	for _, n := range names {
		if strings.TrimSpace(n) != "" {
			return strings.TrimSpace(n)
		}
	}
	return "pi"
}

func (e *Engine) RuntimeCapabilities() map[string]native.CapabilityReport {
	if r, ok := e.runner.(interface {
		RuntimeCapabilities() map[string]native.CapabilityReport
	}); ok {
		reports := r.RuntimeCapabilities()
		for name, report := range reports {
			if tool, ok := report.Capability("platform_tools"); ok && tool.WrapperExposed && e.connections != nil {
				features := make(map[string]native.Capability, len(report.Features))
				for key, feature := range report.Features {
					features[key] = feature
				}
				features["mcp"] = native.Capability{Mode: native.CapabilityBridge, Support: native.CapabilityBridge, WrapperExposed: true, Source: "Relay project/role scoped Streamable HTTP bridge; native MCP transports remain disabled"}
				report.Features = features
				reports[name] = report
			}
		}
		return reports
	}
	return map[string]native.CapabilityReport{}
}

func projectActivityIdentity(raw json.RawMessage, detail map[string]any) {
	var root map[string]any
	if json.Unmarshal(raw, &root) != nil {
		return
	}
	for _, key := range []string{"native", "params", "item"} {
		if v, ok := root[key].(map[string]any); ok {
			for k, x := range v {
				if _, exists := root[k]; !exists {
					root[k] = x
				}
			}
		}
	}
	for source, target := range map[string]string{"toolCallId": "call_id", "call_id": "call_id", "messageId": "message_id", "partId": "part_id", "toolName": "tool_name", "tool_name": "tool_name", "callId": "call_id", "itemId": "call_id"} {
		if v, ok := root[source].(string); ok && v != "" {
			detail[target] = v
		}
	}
	if item, ok := root["item"].(map[string]any); ok {
		if id, ok := item["id"].(string); ok {
			detail["call_id"] = id
		}
	}
	// Publish identity metadata; the separate bounded display projection selects
	// allowed argument fields without exposing the complete protocol payload.
	for _, key := range []string{"tool_name", "status"} {
		if value, ok := root[key].(string); ok && value != "" {
			detail[key] = value
		}
	}
	if args, ok := root["args"].(map[string]any); ok {
		for _, key := range []string{"path", "file_path"} {
			if path, ok := args[key].(string); ok && path != "" {
				detail["input"] = map[string]string{"path": path}
				break
			}
		}
	}
	if value, ok := root["isError"].(bool); ok {
		detail["is_error"] = value
		if root["type"] == "tool_execution_end" && detail["status"] == nil {
			detail["status"] = "completed"
			if value {
				detail["status"] = "failed"
			}
		}
	}
	if message, ok := root["message"].(map[string]any); ok {
		if id, ok := message["id"].(string); ok {
			detail["message_id"] = id
		}
	}
}

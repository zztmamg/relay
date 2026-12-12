package localconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// CatalogMetadata records an upstream declaration, never a transport setting or
// proof of a successful model call. It stays out of native Agent configuration.
type CatalogMetadata struct {
	Source        string   `json:"source"`
	FetchedAt     string   `json:"fetched_at"`
	EndpointTypes []string `json:"endpoint_types,omitempty"`
	SupportedAPIs []string `json:"supported_apis,omitempty"`
}

type ModelDiscovery struct {
	Models    []map[string]any `json:"models"`
	Count     int              `json:"count"`
	FetchedAt string           `json:"fetched_at"`
	Warnings  []string         `json:"warnings,omitempty"`
}

func catalogAPI(endpoint string) string {
	switch endpoint {
	case "openai":
		return "openai-completions"
	case "openai-response":
		return "openai-responses"
	case "anthropic":
		return "anthropic-messages"
	case "gemini":
		return "google-generative-ai"
	}
	// Compact, image and embedding endpoints do not imply chat/agent support.
	return ""
}

func normalizedCatalog(c CatalogMetadata) CatalogMetadata {
	result := CatalogMetadata{Source: "upstream", FetchedAt: c.FetchedAt}
	seen := map[string]bool{}
	for _, endpoint := range c.EndpointTypes {
		endpoint = strings.TrimSpace(endpoint)
		if endpoint == "" || len(endpoint) > 100 || seen[endpoint] {
			continue
		}
		seen[endpoint] = true
		result.EndpointTypes = append(result.EndpointTypes, endpoint)
		if api := catalogAPI(endpoint); api != "" {
			result.SupportedAPIs = append(result.SupportedAPIs, api)
		}
	}
	return result
}

func parseModelCatalog(body []byte) (*ModelDiscovery, error) {
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil || envelope == nil {
		return nil, errors.New("模型列表不是有效的 JSON 对象")
	}
	if failure := bytes.TrimSpace(envelope["error"]); len(failure) > 0 && string(failure) != "null" {
		return nil, errors.New("上游返回了错误信息，未更新模型列表；请检查供应商地址、凭据和接口格式")
	}
	if bytes.Equal(bytes.TrimSpace(envelope["success"]), []byte("false")) {
		return nil, errors.New("上游报告获取模型失败，未更新模型列表")
	}
	list, exists := envelope["data"]
	if !exists {
		list = envelope["models"]
	}
	list = bytes.TrimSpace(list)
	var entries []json.RawMessage
	if len(list) == 0 || list[0] != '[' || json.Unmarshal(list, &entries) != nil {
		return nil, errors.New("模型列表格式不正确：需要 data 或 models 数组；空数组有效，缺少字段或 null 无效")
	}
	result := &ModelDiscovery{Models: []map[string]any{}, FetchedAt: time.Now().UTC().Format(time.RFC3339)}
	seen := map[string]bool{}
	invalidMetadata := false
	for i, entry := range entries {
		var fields map[string]json.RawMessage
		if json.Unmarshal(entry, &fields) != nil || fields == nil {
			return nil, fmt.Errorf("模型列表第 %d 项不是有效对象，未更新列表", i+1)
		}
		readString := func(key string) string {
			var value string
			_ = json.Unmarshal(fields[key], &value)
			return strings.TrimSpace(value)
		}
		id := readString("id")
		if id == "" {
			id = strings.TrimPrefix(readString("name"), "models/")
		}
		if id == "" || len(id) > 300 {
			return nil, fmt.Errorf("模型列表第 %d 项缺少有效 ID；仅包含 slug 的 Codex manifest 不能作为标准模型列表导入", i+1)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		name := readString("display_name")
		if name == "" {
			name = readString("displayName")
		}
		if name == "" {
			name = id
		}
		catalog := CatalogMetadata{FetchedAt: result.FetchedAt}
		if raw, ok := fields["supported_endpoint_types"]; ok {
			if json.Unmarshal(raw, &catalog.EndpointTypes) != nil {
				invalidMetadata = true
				catalog.EndpointTypes = nil
			}
		}
		result.Models = append(result.Models, map[string]any{"id": id, "name": name, "catalog": normalizedCatalog(catalog)})
	}
	result.Count = len(result.Models)
	if invalidMetadata {
		result.Warnings = append(result.Warnings, "部分模型的接口声明格式无效，已标为未知；模型 ID 可正常添加。")
	}
	return result, nil
}

func nativeProvider(p map[string]any) map[string]any {
	result := clone(p)
	if models, ok := result["models"].([]any); ok {
		for _, value := range models {
			if model, ok := value.(map[string]any); ok {
				delete(model, "catalog")
			}
		}
	}
	return result
}

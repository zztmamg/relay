package native

import (
	"errors"
	"strings"
)

type ProviderConfig struct {
	Model   string
	BaseURL string
	APIKey  string
	Headers map[string]string
}

type ProviderResolver func(model string) (ProviderConfig, error)

// ProviderFromPiConfig converts the existing operator-owned provider format.
// It never accepts executable key resolvers; localconfig resolves those first.
func ProviderFromPiConfig(spec string, models map[string]any) (ProviderConfig, error) {
	id, model, ok := strings.Cut(spec, "/")
	if !ok || id == "" || model == "" {
		return ProviderConfig{}, errors.New("Codex requires an explicit provider/model")
	}
	providers, _ := models["providers"].(map[string]any)
	p, _ := providers[id].(map[string]any)
	if p == nil {
		return ProviderConfig{}, errors.New("Codex provider is not configured")
	}
	var selected map[string]any
	if list, ok := p["models"].([]any); ok {
		for _, item := range list {
			if m, ok := item.(map[string]any); ok && m["id"] == model {
				selected = m
				break
			}
		}
	}
	if selected == nil {
		return ProviderConfig{}, errors.New("Codex model is not registered")
	}
	api, _ := selected["api"].(string)
	if api == "" {
		api, _ = p["api"].(string)
	}
	if api != "openai-responses" {
		return ProviderConfig{}, errors.New("Codex requires an openai-responses model; configure its API format on the model or provider")
	}
	base, _ := p["baseUrl"].(string)
	if override, _ := selected["baseUrl"].(string); override != "" {
		base = override
	}
	key, _ := p["apiKey"].(string)
	headers := map[string]string{}
	if values, ok := p["headers"].(map[string]any); ok {
		for name, value := range values {
			v, ok := value.(string)
			if !ok {
				return ProviderConfig{}, errors.New("provider header must be literal text")
			}
			headers[name] = v
		}
	}
	if strings.HasPrefix(key, "!") {
		return ProviderConfig{}, errors.New("Codex provider key must be resolved by Relay")
	}
	return ProviderConfig{Model: model, BaseURL: base, APIKey: key, Headers: headers}, nil
}

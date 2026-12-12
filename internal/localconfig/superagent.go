package localconfig

import (
	"sort"
	"strings"
)

// SuperagentModels returns only model configuration and compatibility facts.
// Credentials are resolved separately for each host-side inference request.
func (s *Store) SuperagentModels() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.data.Providers))
	for id := range s.data.Providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := []map[string]any{}
	for _, id := range ids {
		p := s.data.Providers[id]
		view := publicProvider(id, p)
		if headers, ok := p["headers"].(map[string]any); ok && len(headers) > 0 {
			metadata := map[string]string{}
			for name, raw := range headers {
				if strings.EqualFold(name, "User-Agent") || strings.EqualFold(name, "Anthropic-Version") || strings.EqualFold(name, "OpenAI-Beta") {
					if value, ok := raw.(string); ok {
						metadata[name] = value
					}
				} else {
					view["has_headers"] = true
				}
			}
			view["headers"] = metadata
		}
		out = append(out, view)
	}
	return clone(out)
}

func (s *Store) ProviderCredential(id string) (string, error) {
	p, err := s.Provider(id)
	if err != nil {
		return "", err
	}
	return literal(p["apiKey"])
}

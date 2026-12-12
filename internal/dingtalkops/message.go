package dingtalkops

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// MessagePart keeps original content separate from synthetic Markdown fences.
// The budget includes both title and body and JSON escaping, not rune count.
type MessagePart struct {
	Content string
	Text    string
}

func MarkdownParts(text string, budget int) []MessagePart {
	var result []MessagePart
	fence := ""
	for text != "" {
		prefix := ""
		if fence != "" {
			prefix = fence + "\n"
		}
		fits := func(n int) bool {
			part := prefix + text[:n]
			next := markdownFence(text[:n], fence)
			if next != "" {
				part += "\n```"
			}
			raw, _ := json.Marshal(map[string]string{"title": part, "text": part})
			return len(raw) <= budget
		}
		end := len(text)
		if !fits(end) {
			lo, hi := 0, len(text)
			for lo < hi {
				mid := (lo + hi + 1) / 2
				if fits(mid) {
					lo = mid
				} else {
					hi = mid - 1
				}
			}
			end = lo
			for end > 0 && !utf8.RuneStart(text[end]) {
				end--
			}
			if cut := strings.LastIndex(text[:end], "\n"); cut > end/2 {
				end = cut + 1
			}
		}
		if end == 0 {
			_, end = utf8.DecodeRuneInString(text)
		}
		raw := text[:end]
		next := markdownFence(raw, fence)
		rendered := prefix + raw
		if next != "" {
			rendered += "\n```"
		}
		result = append(result, MessagePart{Content: raw, Text: rendered})
		text = text[end:]
		fence = next
	}
	return result
}
func markdownFence(text, open string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") {
			if open != "" {
				open = ""
			} else if len(line) < 256 {
				open = line
			}
		}
	}
	return open
}

package im

import "strings"

// Only the channel notification is shortened. The authoritative Web reply
// remains complete, and direct questions are not treated as notifications.
func notificationSummary(text string) string {
	text = strings.TrimSpace(text)
	paragraphs := strings.Split(text, "\n\n")
	summary := paragraphs[0]
	// Preserve material caveats from the full report. The model normally supplies
	// a dedicated summary; this fallback must not turn an incomplete result into success.
	for _, paragraph := range paragraphs[1:] {
		if strings.Contains(paragraph, "限制") || strings.Contains(paragraph, "失败") || strings.Contains(paragraph, "未完成") || strings.Contains(paragraph, "尚未") || strings.Contains(paragraph, "未部署") {
			summary += "\n\n" + paragraph
		}
	}
	chars := []rune(summary)
	if len(chars) > 320 && summary == paragraphs[0] {
		end := 320
		// Prefer a complete sentence; never imply that a cut paragraph is a
		// complete implementation report. The original reply remains intact.
		for i := 319; i >= 80; i-- {
			if strings.ContainsRune("。！？.!?", chars[i]) {
				end = i + 1
				break
			}
		}
		summary = string(chars[:end]) + "…"
	}
	if summary != text {
		summary += "\n完整说明与工具过程见网页。"
	}
	return summary
}

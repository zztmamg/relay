package im

import (
	"net/url"
	"strings"
)

// Native robot messaging is independent of the owner's DWS authorization.
func (b *Bridge) notificationText(c conversation, n notification) string {
	text := n.Response.Text()
	if n.Response.DetailURL == "" {
		if link := b.notificationURL(c, n); link != "" {
			text += "\n查看完整对话与过程：" + link
		}
	}
	return text
}
func (b *Bridge) notificationURL(c conversation, n notification) string {
	if usableNotificationURL(b.config.WebURL) {
		q := url.Values{"view": {"tasks"}}
		if strings.HasPrefix(n.Watch, "sa:") {
			q.Set("view", "projects")
			q.Set("section", "assistant")
			if strings.HasPrefix(n.Watch, "sa:wss") {
				q.Set("view", "personal")
				q.Set("section", "assistant")
				if n.AssistantID != "" {
					q.Set("chat", n.AssistantID)
				}
			}
		}
		if c.ProjectID != "" {
			q.Set("project", c.ProjectID)
		}
		if strings.HasPrefix(n.Watch, "task:") {
			q.Set("task", strings.TrimPrefix(n.Watch, "task:"))
		}
		if n.ProjectID != "" {
			q.Set("project", n.ProjectID)
		}
		if n.TicketID != "" {
			q.Set("task", n.TicketID)
			q.Del("section")
		}
		return strings.TrimRight(b.config.WebURL, "/") + "/?" + q.Encode()
	}
	return ""
}

func usableNotificationURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host != "localhost" && host != "127.0.0.1" && host != "::1" && !strings.HasSuffix(host, ".localhost")
}

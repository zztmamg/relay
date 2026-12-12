package localconfig

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"relay/internal/model"
)

// MCPServer is private control-plane configuration. Never marshal it into a
// native Request, event, node configuration, or HTTP response; use MCPServerView.
type MCPServer struct {
	ProjectID     string            `json:"project_id"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	URL           string            `json:"url"`
	Transport     string            `json:"transport"`
	SecretHeaders map[string]string `json:"secret_headers,omitempty"`
	Enabled       bool              `json:"enabled"`
	Roles         []string          `json:"roles"`
	Revision      int64             `json:"revision"`
}
type MCPServerView struct {
	ProjectID string   `json:"project_id"`
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Transport string   `json:"transport"`
	Enabled   bool     `json:"enabled"`
	Roles     []string `json:"roles"`
	Revision  int64    `json:"revision"`
	HasSecret bool     `json:"has_secret"`
}

func (s MCPServer) View() MCPServerView {
	return MCPServerView{ProjectID: s.ProjectID, ID: s.ID, Name: s.Name, URL: s.URL, Transport: s.Transport, Enabled: s.Enabled, Roles: append([]string(nil), s.Roles...), Revision: s.Revision, HasSecret: len(s.SecretHeaders) > 0}
}
func (s *Store) PrivateDir() string { return s.dir }
func ValidateMCPServer(in MCPServer) error {
	if !identifier.MatchString(in.ProjectID) || !identifier.MatchString(in.ID) || strings.TrimSpace(in.Name) == "" || len(in.Name) > 200 {
		return errors.New("MCP requires project ID, server ID and name")
	}
	if in.Transport != "streamable_http" {
		return errors.New("MCP transport unsupported; only streamable_http is available")
	}
	if err := validURL(in.URL); err != nil {
		return errors.New("MCP URL must be an HTTP(S) address without credentials, query or fragment")
	}
	u, _ := url.Parse(in.URL)
	host := strings.ToLower(u.Hostname())
	ip := net.ParseIP(host)
	if u.Scheme != "https" && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("remote MCP requires HTTPS; HTTP is limited to loopback")
	}
	for _, role := range in.Roles {
		if role != "worker" && role != "supervisor" && role != "reviewer" {
			return errors.New("MCP roles must be worker, supervisor or reviewer")
		}
	}
	if len(in.SecretHeaders) > 16 {
		return errors.New("too many MCP authentication headers")
	}
	for k, v := range in.SecretHeaders {
		if !validHeaderName(k) || len(v) > 8192 || strings.ContainsAny(v, "\r\n\x00") {
			return errors.New("invalid MCP authentication header")
		}
		switch http.CanonicalHeaderKey(k) {
		case "Host", "Content-Type", "Content-Length", "Accept", "Connection", "Transfer-Encoding", "Mcp-Session-Id", "Mcp-Protocol-Version", "Proxy-Authorization", "Upgrade":
			return errors.New("MCP protocol or proxy headers cannot be overridden")
		}
	}
	return nil
}
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r > 127 || !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", r)) {
			return false
		}
	}
	return true
}
func (s *Store) SaveMCP(actor model.Actor, in MCPServer) error {
	if !actor.IsOwner() {
		return errors.New("only the owner can configure project MCP servers")
	}
	in.ProjectID = strings.TrimSpace(in.ProjectID)
	in.ID = strings.TrimSpace(in.ID)
	in.Name = strings.TrimSpace(in.Name)
	in.URL = strings.TrimSpace(in.URL)
	if in.Transport == "" {
		in.Transport = "streamable_http"
	}
	if len(in.Roles) == 0 {
		in.Roles = []string{"worker"}
	}
	roles := map[string]bool{}
	for _, role := range in.Roles {
		roles[role] = true
	}
	in.Roles = nil
	for role := range roles {
		in.Roles = append(in.Roles, role)
	}
	sort.Strings(in.Roles)
	if err := ValidateMCPServer(in); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := clone(s.data)
	index := -1
	for i, v := range d.MCP {
		if v.ProjectID == in.ProjectID && v.ID == in.ID {
			index = i
			if in.SecretHeaders == nil {
				in.SecretHeaders = clone(v.SecretHeaders)
			}
			break
		}
	}
	if in.SecretHeaders == nil {
		in.SecretHeaders = map[string]string{}
	}
	canonical := map[string]string{}
	for k, v := range in.SecretHeaders {
		canonical[http.CanonicalHeaderKey(k)] = v
	}
	in.SecretHeaders = canonical
	d.MCPRevision++
	in.Revision = d.MCPRevision
	if index < 0 {
		d.MCP = append(d.MCP, in)
	} else {
		d.MCP[index] = in
	}
	if err := s.persistLocked(d); err != nil {
		return errors.New("could not save project MCP configuration")
	}
	s.data = d
	return nil
}
func (s *Store) DeleteMCP(actor model.Actor, projectID, id string) error {
	if !actor.IsOwner() {
		return errors.New("only the owner can remove project MCP servers")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := clone(s.data)
	found := false
	for i, v := range d.MCP {
		if v.ProjectID == projectID && v.ID == id {
			d.MCP = append(d.MCP[:i], d.MCP[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		return errors.New("project MCP server not found")
	}
	d.MCPRevision++
	if err := s.persistLocked(d); err != nil {
		return errors.New("could not remove project MCP configuration")
	}
	s.data = d
	return nil
}
func (s *Store) mcpViewsLocked(projectID string) []MCPServerView {
	out := []MCPServerView{}
	for _, v := range s.data.MCP {
		if projectID == "" || v.ProjectID == projectID {
			out = append(out, v.View())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProjectID == out[j].ProjectID {
			return out[i].ID < out[j].ID
		}
		return out[i].ProjectID < out[j].ProjectID
	})
	return out
}
func (s *Store) MCPView(projectID string) []MCPServerView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mcpViewsLocked(projectID)
}

// MCPSnapshot is private, deeply copied and limited to explicit project bindings.
// Disabled entries remain visible to discovery so readiness is never implied.
func (s *Store) MCPSnapshot(projectIDs []string) []MCPServer {
	s.mu.Lock()
	defer s.mu.Unlock()
	bound := map[string]bool{}
	for _, id := range projectIDs {
		bound[id] = true
	}
	out := []MCPServer{}
	for _, v := range s.data.MCP {
		if bound[v.ProjectID] {
			out = append(out, clone(v))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProjectID == out[j].ProjectID {
			return out[i].ID < out[j].ID
		}
		return out[i].ProjectID < out[j].ProjectID
	})
	return out
}
func NormalizeMCPRole(role string) string {
	if role == "manager" {
		return "supervisor"
	}
	return role
}
func (s *Store) MCPAllowed(projectID, id string, revision int64, role string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	role = NormalizeMCPRole(role)
	for _, v := range s.data.MCP {
		if v.ProjectID == projectID && v.ID == id && v.Revision == revision && v.Enabled {
			for _, allowed := range v.Roles {
				if allowed == role {
					return true
				}
			}
		}
	}
	return false
}

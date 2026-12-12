package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"relay/internal/localconfig"
	"relay/internal/mcpbridge"
	"relay/internal/model"
)

func (s *Server) projectTools(w http.ResponseWriter, r *http.Request, actor model.Actor) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/projects/"), "/")
	if len(parts) < 2 || parts[1] != "mcp" || len(parts) > 4 {
		writeError(w, 404, "route not found")
		return
	}
	if s.cfg.Connections == nil {
		writeError(w, 503, "project tool configuration unavailable")
		return
	}
	state, err := s.e.State(actor)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	found := false
	for _, project := range state.Projects {
		if project.ID == parts[0] {
			found = true
			break
		}
	}
	if !found {
		writeError(w, 404, "project not found")
		return
	}
	if r.Method == http.MethodGet && len(parts) == 2 {
		writeJSON(w, 200, map[string]any{"servers": s.cfg.Connections.MCPView(parts[0])})
		return
	}
	if !actor.IsOwner() {
		writeError(w, 403, "only the owner can configure or probe project tools")
		return
	}
	if r.Method == http.MethodPost && len(parts) == 2 {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var in localconfig.MCPServer
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF {
			writeError(w, 400, "invalid MCP server configuration")
			return
		}
		if in.ProjectID != "" && in.ProjectID != parts[0] {
			writeError(w, 400, "project binding does not match route")
			return
		}
		in.ProjectID = parts[0]
		if err = s.cfg.Connections.SaveMCP(actor, in); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "servers": s.cfg.Connections.MCPView(parts[0])})
		return
	}
	var selected *localconfig.MCPServer
	if len(parts) >= 3 {
		for _, server := range s.cfg.Connections.MCPSnapshot([]string{parts[0]}) {
			if server.ID == parts[2] {
				copy := server
				selected = &copy
				break
			}
		}
	}
	if selected == nil {
		writeError(w, 404, "project MCP server not found")
		return
	}
	if r.Method == http.MethodDelete && len(parts) == 3 {
		if err = s.cfg.Connections.DeleteMCP(actor, parts[0], parts[2]); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if r.Method == http.MethodPost && len(parts) == 4 && parts[3] == "probe" {
		role := "worker"
		if len(selected.Roles) > 0 {
			role = selected.Roles[0]
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		session, err := mcpbridge.Open(ctx, mcpbridge.Scope{SessionID: "probe", ProjectIDs: []string{parts[0]}, Role: role, Timeout: 15 * time.Second, SecretsProtected: true}, []localconfig.MCPServer{*selected}, s.cfg.Connections.MCPAllowed)
		if err != nil {
			writeError(w, 502, "project tool probe could not finish")
			return
		}
		defer session.Close()
		writeJSON(w, 200, map[string]any{"reports": session.Reports(), "tools": session.Definitions()})
		return
	}
	writeError(w, 405, "method not allowed")
}

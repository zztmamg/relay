package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/wikifs"
)

// wiki serves /api/projects/{id}/wiki…: where the Wiki lives, its pages,
// search, history, and undoing a change.
func (s *Server) wiki(w http.ResponseWriter, r *http.Request, actor model.Actor) {
	p := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/projects/"), "/")
	if len(p) < 2 || len(p) > 3 || p[1] != "wiki" {
		writeError(w, 404, "接口不存在")
		return
	}
	project, op, q := p[0], "", r.URL.Query()
	if len(p) == 3 {
		op = p[2]
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	run := func(call wikifs.Call) {
		result, err := s.e.Wiki(r.Context(), actor, project, call)
		s.productResult(w, result, err)
	}
	switch {
	case op == "" && r.Method == http.MethodGet:
		status, err := s.e.WikiStatus(actor, project)
		s.productResult(w, status, err)
	case op == "config" && r.Method == http.MethodPut:
		var in struct {
			Enabled   bool   `json:"enabled"`
			NodeID    string `json:"nodeId"`
			Directory string `json:"directory"`
		}
		if !productBody(w, r, &in) {
			return
		}
		status, err := s.e.ConfigureWiki(r.Context(), actor, project, in.Enabled, in.NodeID, in.Directory)
		s.productResult(w, status, err)
	case op == "pages" && r.Method == http.MethodGet:
		if q.Get("preview") == "true" {
			run(wikifs.Call{Operation: "preview"})
		} else {
			run(wikifs.Call{Operation: "tree"})
		}
	case op == "page" && r.Method == http.MethodGet:
		run(wikifs.Call{Operation: "read", Path: q.Get("path")})
	case op == "search" && r.Method == http.MethodGet:
		run(wikifs.Call{Operation: "search", Query: q.Get("query"), Limit: limit})
	case op == "history" && r.Method == http.MethodGet:
		run(wikifs.Call{Operation: "history", Path: q.Get("path"), Limit: limit})
	case op == "change" && r.Method == http.MethodGet:
		run(wikifs.Call{Operation: "show", Commit: q.Get("commit")})
	case op == "revert" && r.Method == http.MethodPost:
		var in struct {
			Commit string `json:"commit"`
		}
		if !productBody(w, r, &in) {
			return
		}
		run(wikifs.Call{Operation: "revert", Commit: in.Commit})
	case op == "notes" && r.Method == http.MethodPost:
		s.wikiNote(w, r, actor, project)
	default:
		writeError(w, 404, "接口不存在")
	}
}

// wikiNote saves one message from the caller's own private conversation. The
// text is read from the runtime, not taken from the request, so a caller
// cannot file words under a message that never said them.
func (s *Server) wikiNote(w http.ResponseWriter, r *http.Request, actor model.Actor, project string) {
	var in struct {
		ConversationID string `json:"conversationId"`
		Seq            *int   `json:"seq"`
	}
	if !productBody(w, r, &in) {
		return
	}
	if in.Seq == nil || *in.Seq < 0 {
		s.productResult(w, nil, engine.ErrBadRequest)
		return
	}
	if err := s.e.RequireProjectAccess(actor, project); err != nil {
		s.productResult(w, nil, err)
		return
	}
	c, err := s.e.Conversation(actor, in.ConversationID)
	if err != nil {
		s.productResult(w, nil, err)
		return
	}
	if c.OwnerID != actor.ID || (c.Kind != "assistant" && c.Kind != "chat") {
		s.productResult(w, nil, engine.ErrNotFound)
		return
	}
	raw, err := s.personalRuntime(r, actor, c, "GET", fmt.Sprintf("/archive-source/%d", *in.Seq), nil)
	if err != nil {
		s.productResult(w, nil, err)
		return
	}
	var source struct {
		SessionID string `json:"sessionId"`
		Seq       int    `json:"seq"`
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
	}
	if json.Unmarshal(raw, &source) != nil || source.Seq != *in.Seq || source.SessionID != c.SessionID {
		writeError(w, 502, "读取这条消息失败，请重试")
		return
	}
	result, err := s.e.SaveNoteToWiki(r.Context(), actor, project, c.ID, source.SessionID, source.Seq, source.Text, source.Truncated)
	s.productResult(w, result, err)
}

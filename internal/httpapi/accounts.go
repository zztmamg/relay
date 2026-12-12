package httpapi

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"relay/internal/model"
)

// loginLimiter slows password guessing: ten failures per key in ten minutes.
// The key is the username (or "token"), not the client address, because Relay
// sits behind a reverse proxy and every request appears to come from it.
type loginLimiter struct {
	mu       sync.Mutex
	failures map[string][]time.Time
}

func (l *loginLimiter) recent(key string) []time.Time {
	cutoff := time.Now().Add(-10 * time.Minute)
	kept := l.failures[key][:0]
	for _, at := range l.failures[key] {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	return kept
}
func (l *loginLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failures == nil {
		return true
	}
	kept := l.recent(key)
	if len(kept) == 0 {
		delete(l.failures, key)
	} else {
		l.failures[key] = kept
	}
	return len(kept) < 10
}
func (l *loginLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failures == nil {
		l.failures = map[string][]time.Time{}
	}
	if len(l.failures) > 10000 { // bound memory under a username spray
		l.failures = map[string][]time.Time{}
	}
	l.failures[key] = append(l.recent(key), time.Now())
}

// publicAccount serves the invite page before anyone is signed in.
func (s *Server) publicAccount(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.URL.Path == "/api/invite" && r.Method == http.MethodGet:
		reset, username, err := s.e.InviteStatus(r.URL.Query().Get("code"))
		if err != nil {
			writeEngineError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"reset": reset, "username": username})
	case r.URL.Path == "/api/invite/accept" && r.Method == http.MethodPost:
		if !sameOriginMutation(r) {
			writeError(w, http.StatusForbidden, "请求来源校验失败，请刷新页面后重试")
			return true
		}
		var in struct {
			Code     string `json:"code"`
			Username string `json:"username"`
			Name     string `json:"name"`
			Password string `json:"password"`
		}
		if !productBody(w, r, &in) {
			return true
		}
		if !s.logins.allow("invite") {
			writeError(w, http.StatusTooManyRequests, "尝试次数过多，请 10 分钟后再试")
			return true
		}
		actor, err := s.e.AcceptInvite(r.Context(), in.Code, in.Username, in.Name, in.Password)
		if err != nil {
			s.logins.fail("invite")
			writeEngineError(w, err)
			return true
		}
		s.signIn(w, r, actor)
	default:
		return false
	}
	return true
}

func (s *Server) accountAPI(w http.ResponseWriter, r *http.Request, actor model.Actor) bool {
	path := r.URL.Path
	if path != "/api/me" && path != "/api/accounts" && !strings.HasPrefix(path, "/api/accounts/") && !strings.HasPrefix(path, "/api/account/") {
		return false
	}
	ok := func(err error) {
		if err != nil {
			writeEngineError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
	switch {
	case path == "/api/me" && r.Method == http.MethodGet:
		// passwordSet tells the page whether the owner still signs in with
		// the recovery token and should choose a username and password.
		passwordSet := false
		for _, a := range s.e.Accounts(actor) {
			if a.ID == actor.ID && a.Username != "" {
				passwordSet = true
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"actor": actor, "passwordSet": passwordSet, "workNode": s.e.DefaultNode(actor)})
	case path == "/api/accounts" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"accounts": s.e.Accounts(actor)})
	case path == "/api/accounts/invites" && r.Method == http.MethodGet:
		invites, err := s.e.Invites(actor)
		if err != nil {
			writeEngineError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
	case path == "/api/accounts/invites" && r.Method == http.MethodPost:
		var in struct {
			AccountID string `json:"accountId"`
		}
		if !productBody(w, r, &in) {
			return true
		}
		code, invite, err := s.e.CreateInvite(r.Context(), actor, in.AccountID)
		if err != nil {
			writeEngineError(w, err)
			return true
		}
		// The secret is shown once; only its hash is stored.
		writeJSON(w, http.StatusOK, map[string]any{"invite": invite, "code": code})
	case strings.HasPrefix(path, "/api/accounts/invites/") && r.Method == http.MethodDelete:
		ok(s.e.RevokeInvite(r.Context(), actor, strings.TrimPrefix(path, "/api/accounts/invites/")))
	case strings.HasPrefix(path, "/api/accounts/") && strings.HasSuffix(path, "/disabled") && r.Method == http.MethodPut:
		var in struct {
			Disabled bool `json:"disabled"`
		}
		if !productBody(w, r, &in) {
			return true
		}
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/accounts/"), "/disabled")
		ok(s.e.SetAccountDisabled(r.Context(), actor, id, in.Disabled))
	case path == "/api/account/password" && r.Method == http.MethodPost:
		var in struct {
			Current string `json:"current"`
			Next    string `json:"next"`
		}
		if !productBody(w, r, &in) {
			return true
		}
		session := ""
		if c, err := r.Cookie(s.cfg.CookieName); err == nil {
			session = c.Value
		}
		ok(s.e.ChangePassword(r.Context(), actor, in.Current, in.Next, session))
	case path == "/api/account/owner-credentials" && r.Method == http.MethodPost:
		var in struct {
			Username string `json:"username"`
			Name     string `json:"name"`
			Password string `json:"password"`
		}
		if !productBody(w, r, &in) {
			return true
		}
		if err := s.e.SetOwnerCredentials(r.Context(), actor, in.Username, in.Name, in.Password); err != nil {
			writeEngineError(w, err)
			return true
		}
		s.signIn(w, r, actor)
	case path == "/api/account/work-node" && r.Method == http.MethodPut:
		var in struct {
			NodeID string `json:"nodeId"`
		}
		if !productBody(w, r, &in) {
			return true
		}
		// Only a node this person owns; the control host only for its owner.
		owner, exists := s.nodeOwner(in.NodeID)
		if in.NodeID == "local" {
			exists, owner = actor.IsOwner(), actor.ID
		}
		if !exists || owner != actor.ID {
			writeError(w, http.StatusForbidden, "只能选择你自己的节点")
			return true
		}
		ok(s.e.SetWorkNode(r.Context(), actor, in.NodeID))
	case path == "/api/account/bindings" && r.Method == http.MethodPost:
		var in struct {
			Token string `json:"token"`
		}
		if !productBody(w, r, &in) {
			return true
		}
		link, err := s.e.RedeemBinding(r.Context(), actor, in.Token)
		if err != nil {
			writeEngineError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "link": link})
	default:
		writeError(w, http.StatusNotFound, "接口不存在")
	}
	return true
}

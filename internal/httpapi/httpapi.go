// Package httpapi exposes the documented desktop API. It deliberately keeps
// transport concerns out of engine so IM and future TUI calls use the same
// command/state machine.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"relay/internal/dingtalkops"
	"relay/internal/engine"
	"relay/internal/execnode"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/superagent"
)

const defaultCookieName = "relay_token"

type Config struct {
	Superagent       *superagent.Client
	SourceReply      func(context.Context, string, superagent.SourceReply) (string, error)
	Connections      *localconfig.Store
	Nodes            *execnode.Registry
	OnDingTalk       func(localconfig.DingTalk) error
	OwnerToken       string
	MemberToken      string
	OwnerID          string
	OwnerName        string
	MemberID         string
	MemberName       string
	CookieName       string
	WebDir           string
	NodeArtifactsDir string
}

func ConfigFromEnv() Config {
	// People sign in with their own account. The owner token remains for first
	// setup and recovery; the shared member token is no longer read, so
	// MemberToken exists only for tests and scripted clients that set it.
	c := Config{OwnerToken: os.Getenv("RELAY_OWNER_TOKEN"), OwnerID: "owner", OwnerName: "Owner", MemberID: "member", MemberName: "Member", CookieName: defaultCookieName, WebDir: os.Getenv("RELAY_WEB_DIR")}
	if socket := os.Getenv("RELAY_SUPERAGENT_SOCKET"); socket != "" {
		c.Superagent = superagent.New(socket)
	}
	if v := os.Getenv("RELAY_OWNER_ID"); v != "" {
		c.OwnerID = v
	}
	if v := os.Getenv("RELAY_OWNER_NAME"); v != "" {
		c.OwnerName = v
	}
	if v := os.Getenv("RELAY_MEMBER_ID"); v != "" {
		c.MemberID = v
	}
	if v := os.Getenv("RELAY_MEMBER_NAME"); v != "" {
		c.MemberName = v
	}
	return c
}

type Server struct {
	dwsAuth        dingtalkops.AuthManager
	sessionUpdates sessionUpdates
	logins         loginLimiter
	nodeUpdates    nodeUpdates
	e              *engine.Engine
	cfg            Config
}

func New(e *engine.Engine, cfg Config) *Server {
	if cfg.CookieName == "" {
		cfg.CookieName = defaultCookieName
	}
	if cfg.OwnerID == "" {
		cfg.OwnerID = "owner"
	}
	if cfg.OwnerName == "" {
		cfg.OwnerName = "Owner"
	}
	if cfg.MemberID == "" {
		cfg.MemberID = "member"
	}
	if cfg.MemberName == "" {
		cfg.MemberName = "Member"
	}
	return &Server{e: e, cfg: cfg}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Baseline browser protections for every response. HSTS only applies
	// when the request reached Relay over HTTPS (directly or via the proxy).
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
	if r.URL.Path == "/api/health" && r.Method == http.MethodGet {
		s.health(w, r)
		return
	}
	if r.URL.Path == "/api/login" && r.Method == http.MethodPost {
		s.login(w, r)
		return
	}
	if r.URL.Path == "/api/logout" && r.Method == http.MethodPost {
		s.logout(w, r)
		return
	}
	if s.publicAccount(w, r) {
		return
	}
	if s.nodeInstallation(w, r) {
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		s.web(w, r)
		return
	}
	actor, bearer, ok := s.authenticate(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "请先登录")
		return
	}
	if isMutation(r.Method) && !bearer && !sameOriginMutation(r) {
		writeError(w, http.StatusForbidden, "请求来源校验失败，请刷新页面后重试")
		return
	}
	if s.nodeEnrollment(w, r, actor) {
		return
	}
	if s.accountAPI(w, r, actor) {
		return
	}
	for _, prefix := range []string{"/api/projects/", "/api/superagent/projects/"} {
		if strings.HasPrefix(r.URL.Path, prefix) {
			id := strings.Split(strings.TrimPrefix(r.URL.Path, prefix), "/")[0]
			if err := s.e.RequireProjectAccess(actor, id); err != nil {
				writeEngineError(w, err)
				return
			}
		}
	}
	if s.productAPI(w, r, actor) {
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/agents/") || strings.HasPrefix(r.URL.Path, "/api/tasks/") || r.URL.Path == "/api/runtimes" {
		writeError(w, http.StatusGone, "旧任务与原生历史已移除，请使用项目工作台")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/connections") || r.URL.Path == "/api/nodes" {
		s.connections(w, r, actor)
		return
	}
	switch {
	case strings.HasPrefix(r.URL.Path, "/api/superagent/"):
		s.superagent(w, r, actor)
	case isWikiPath(r.URL.Path):
		s.wiki(w, r, actor)
	case strings.HasPrefix(r.URL.Path, "/api/projects/"):
		s.projectTools(w, r, actor)
	case r.URL.Path == "/api/state" && r.Method == http.MethodGet:
		st, err := s.e.State(actor)
		if err != nil {
			writeEngineError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	case r.URL.Path == "/api/commands" && r.Method == http.MethodPost:
		s.command(w, r, actor)
	case r.URL.Path == "/api/events" && r.Method == http.MethodGet:
		s.events(w, r, actor)
	default:
		writeError(w, http.StatusNotFound, "route not found")
	}
}

// health answers anyone with whether the service works. The IM connection
// details (message counters, last conversation, errors) are for the platform
// owner only.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.e.PersistError(); err != nil {
		writeError(w, http.StatusServiceUnavailable, "数据保存失败，服务正在重启")
		return
	}
	st, err := s.e.State(model.Actor{})
	if err != nil {
		writeEngineError(w, err)
		return
	}
	if actor, _, ok := s.authenticate(r); ok && s.e.CanonicalActor(actor).IsOwner() {
		writeJSON(w, http.StatusOK, st.Health)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "database": st.Health.Database})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !sameOriginMutation(r) {
		writeError(w, http.StatusForbidden, "请求来源校验失败，请刷新页面后重试")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var in struct {
		Token    string `json:"token"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "请求内容格式不正确")
		return
	}
	key := "token"
	if in.Token == "" {
		key = "user:" + strings.ToLower(strings.TrimSpace(in.Username))
	}
	if !s.logins.allow(key) {
		writeError(w, http.StatusTooManyRequests, "尝试次数过多，请 10 分钟后再试")
		return
	}
	if in.Token != "" {
		actor, ok := s.actorForToken(in.Token)
		if !ok {
			s.logins.fail(key)
			writeError(w, http.StatusUnauthorized, "恢复令牌不正确")
			return
		}
		s.setAuthCookies(w, r, in.Token)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "actor": actor})
		return
	}
	actor, ok := s.e.Authenticate(in.Username, in.Password)
	if !ok {
		s.logins.fail(key)
		writeError(w, http.StatusUnauthorized, "用户名或密码不正确")
		return
	}
	s.signIn(w, r, actor)
}

// signIn starts a server-side session; the cookie holds only its random ID.
func (s *Server) signIn(w http.ResponseWriter, r *http.Request, actor model.Actor) {
	session, err := s.e.StartSession(r.Context(), actor.ID)
	if err != nil {
		writeEngineError(w, err)
		return
	}
	s.setAuthCookies(w, r, session)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "actor": actor})
}

func (s *Server) setAuthCookies(w http.ResponseWriter, r *http.Request, value string) {
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{Name: s.cfg.CookieName, Value: value, Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode, MaxAge: 86400 * 30})
	http.SetCookie(w, &http.Cookie{Name: "relay_csrf", Value: randomToken(18), Path: "/", HttpOnly: false, Secure: secure, SameSite: http.SameSiteStrictMode, MaxAge: 86400 * 30})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.authenticate(r); !ok {
		writeError(w, http.StatusUnauthorized, "请先登录")
		return
	}
	if !sameOriginMutation(r) && r.Header.Get("Authorization") == "" {
		writeError(w, http.StatusForbidden, "请求来源校验失败，请刷新页面后重试")
		return
	}
	if c, err := r.Cookie(s.cfg.CookieName); err == nil {
		_ = s.e.EndSession(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: s.cfg.CookieName, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: "relay_csrf", Value: "", Path: "/", SameSite: http.SameSiteStrictMode, MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) command(w http.ResponseWriter, r *http.Request, actor model.Actor) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var in struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid command JSON")
		return
	}
	var payload any
	if len(in.Payload) > 0 && string(in.Payload) != "null" {
		if err := json.Unmarshal(in.Payload, &payload); err != nil {
			writeError(w, http.StatusBadRequest, "invalid command payload")
			return
		}
	}
	result, err := s.e.Execute(r.Context(), actor, model.Command{Type: in.Type, Payload: payload})
	if err != nil {
		writeEngineError(w, err)
		return
	}
	if result == nil {
		result = map[string]any{"ok": true}
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request, actor model.Actor) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	// Subscribe before the snapshot so a commit between them cannot disappear.
	ch, cancel := s.e.Subscribe()
	defer cancel()
	sessions, cancelSessions := s.sessionUpdates.subscribe()
	defer cancelSessions()
	st := s.e.LiveChanges(actor, -1)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	writeSSERevision(w, flusher, st.Revision)
	lastRevision := st.Revision
	lastHealth := st.Health
	lastDatabaseFailed := st.DatabaseFailed
	refresh := func() {
		// Re-read authorization on every projection. Channel revisions are wake
		// hints; use the current snapshot to coalesce bursts and recover drops.
		visible := s.e.LiveChanges(actor, lastRevision)
		topics, projects, stateChanged := s.changeTopics(actor, visible.Events, lastRevision)
		stateChanged = stateChanged || visible.Gap || lastHealth != visible.Health || lastDatabaseFailed != visible.DatabaseFailed
		if visible.Gap {
			topics = append(topics, "*")
		}

		data, _ := json.Marshal(map[string]any{"revision": visible.Revision, "state": stateChanged})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
		if len(topics) > 0 {
			writeResourceTopics(w, flusher, topics, projects)
		}
		lastRevision = visible.Revision
		lastHealth = visible.Health
		lastDatabaseFailed = visible.DatabaseFailed
	}
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
			refresh()
		case <-ticker.C:
			// Heartbeats maintain the connection, without building State or
			// asking every connected browser to fetch it again.
			_, _ = fmt.Fprint(w, "event: heartbeat\ndata: {}\n\n")
			flusher.Flush()
		case updates := <-sessions:
			topics := []string{}
			projects := []string{}
			for _, update := range updates {
				if update.ProjectID != "" {
					// Membership is re-checked per hint, so a removed member
					// stops hearing about the project immediately.
					if s.e.RequireProjectAccess(actor, update.ProjectID) == nil {
						topics = append(topics, "project:"+update.ProjectID, "inbox")
						projects = append(projects, update.ProjectID)
					}
					continue
				}
				if _, err := s.e.Conversation(actor, update.ConversationID); err == nil {
					topics = append(topics, "conversation:"+update.ConversationID, "session:"+update.SessionID)
				}
			}
			if len(topics) > 0 {
				writeResourceTopics(w, flusher, topics, projects)
			}
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) web(w http.ResponseWriter, r *http.Request) {
	if s.cfg.WebDir == "" {
		writeError(w, http.StatusNotFound, "web assets are not configured")
		return
	}
	// FileServer cleans paths and serves only the explicitly configured web
	// directory; API routes never reach this branch.
	http.FileServer(http.Dir(s.cfg.WebDir)).ServeHTTP(w, r)
}

func (s *Server) authenticate(r *http.Request) (model.Actor, bool, bool) {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		if a, ok := s.actorForToken(strings.TrimSpace(auth[7:])); ok {
			return a, true, true
		}
	}
	if c, err := r.Cookie(s.cfg.CookieName); err == nil {
		if a, ok := s.e.SessionActor(c.Value); ok {
			return a, false, true
		}
		if a, ok := s.actorForToken(c.Value); ok {
			return a, false, true
		}
	}
	return model.Actor{}, false, false
}
func (s *Server) actorForToken(token string) (model.Actor, bool) {
	if token != "" && constantEqual(token, s.cfg.OwnerToken) {
		return model.Actor{Channel: "web", ID: s.cfg.OwnerID, Name: s.cfg.OwnerName, Role: model.RoleOwner}, true
	}
	if token != "" && constantEqual(token, s.cfg.MemberToken) {
		return model.Actor{Channel: "web", ID: s.cfg.MemberID, Name: s.cfg.MemberName, Role: model.RoleMember}, true
	}
	return model.Actor{}, false
}
func constantEqual(a, b string) bool {
	if a == "" || b == "" || len(a) != len(b) {
		return false
	}
	var x byte
	for i := range a {
		x |= a[i] ^ b[i]
	}
	return x == 0
}
func isMutation(method string) bool {
	return method != "GET" && method != "HEAD" && method != "OPTIONS"
}
func sameOriginMutation(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host != r.Host {
			return false
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return false
		}
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	// Once signed in the browser holds a CSRF cookie and must echo it. Login
	// and invite acceptance run before that cookie exists.
	if c, err := r.Cookie("relay_csrf"); err == nil {
		if r.Header.Get("X-Relay-CSRF") != c.Value {
			return false
		}
	}
	return true
}
func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().String()))
	}
	return hex.EncodeToString(b)
}
func writeSSERevision(w http.ResponseWriter, f http.Flusher, revision int64) {
	b, _ := json.Marshal(map[string]int64{"revision": revision})
	_, _ = w.Write([]byte("data: " + string(b) + "\n\n"))
	f.Flush()
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
func writeEngineError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, engine.ErrBadRequest):
		status = http.StatusBadRequest
	case errors.Is(err, engine.ErrForbidden):
		status = http.StatusForbidden
	case errors.Is(err, engine.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, engine.ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, engine.ErrUnavailable):
		status = http.StatusServiceUnavailable
	}
	writeError(w, status, engineErrorText(err))
}

// engineErrorText turns the English engine sentinels into text a user can act
// on. A wrapped error keeps its own explanation and only loses the sentinel
// prefix; a bare sentinel gets a plain description.
func engineErrorText(err error) string {
	plain := map[error]string{
		engine.ErrBadRequest:  "请求内容不完整或格式不正确",
		engine.ErrForbidden:   "你没有执行此操作的权限",
		engine.ErrNotFound:    "内容不存在，或你已无权访问",
		engine.ErrConflict:    "内容已被更新或当前状态不允许此操作，请刷新后重试",
		engine.ErrUnavailable: "服务暂时不可用，请稍后重试",
	}
	text := err.Error()
	for sentinel, message := range plain {
		if !errors.Is(err, sentinel) {
			continue
		}
		if rest, ok := strings.CutPrefix(text, sentinel.Error()+": "); ok && rest != "" {
			return rest
		}
		if text == sentinel.Error() {
			return message
		}
	}
	return text
}

func (s *Server) Close() { s.dwsAuth.Close() }

// isWikiPath reports /api/projects/{id}/wiki and anything below it.
func isWikiPath(p string) bool {
	rest, ok := strings.CutPrefix(p, "/api/projects/")
	if !ok {
		return false
	}
	_, rest, _ = strings.Cut(rest, "/")
	return rest == "wiki" || strings.HasPrefix(rest, "wiki/")
}

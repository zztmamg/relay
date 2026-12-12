package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"relay/internal/engine"
	"relay/internal/model"
	"relay/internal/store"
)

type browser struct {
	t       *testing.T
	s       *Server
	cookies map[string]string
}

func (b *browser) do(method, path, body string, status int) map[string]any {
	b.t.Helper()
	r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	r.Header.Set("Origin", "http://example.com")
	for name, value := range b.cookies {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	if csrf := b.cookies["relay_csrf"]; csrf != "" && method != "GET" {
		r.Header.Set("X-Relay-CSRF", csrf)
	}
	w := httptest.NewRecorder()
	b.s.ServeHTTP(w, r)
	if w.Code != status {
		b.t.Fatalf("%s %s = %d %s, want %d", method, path, w.Code, w.Body.String(), status)
	}
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func TestInviteAccountsSessionsAndDisable(t *testing.T) {
	ctx := context.Background()
	e, err := engine.New(ctx, engine.Config{Store: store.NewMemory(nil)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "owner-recovery-token"})
	owner := &browser{t: t, s: s, cookies: map[string]string{}}
	alice := &browser{t: t, s: s, cookies: map[string]string{}}
	bob := &browser{t: t, s: s, cookies: map[string]string{}}

	// The owner starts with the recovery token, then chooses a password.
	owner.do("POST", "/api/login", `{"token":"wrong"}`, 401)
	owner.do("POST", "/api/login", `{"token":"owner-recovery-token"}`, 200)
	if me := owner.do("GET", "/api/me", "", 200); me["passwordSet"] != false {
		t.Fatal(me)
	}
	owner.do("POST", "/api/account/owner-credentials", `{"username":"boss","name":"Boss","password":"short"}`, 400)
	owner.do("POST", "/api/account/owner-credentials", `{"username":"boss","name":"Boss","password":"a-long-password"}`, 200)
	if me := owner.do("GET", "/api/me", "", 200); me["passwordSet"] != true || me["actor"].(map[string]any)["role"] != "owner" {
		t.Fatal(me)
	}
	if owner.cookies[defaultCookieName] == "owner-recovery-token" {
		t.Fatal("cookie still carries the recovery token after a password was set")
	}

	// Invite links work once and create separate people.
	link := func() string {
		return owner.do("POST", "/api/accounts/invites", `{}`, 200)["code"].(string)
	}
	first, second := link(), link()
	if strings.Contains(first, "invite-") {
		t.Fatal("invite secret must not be the invite id")
	}
	alice.do("GET", "/api/invite?code=nope", "", 404)
	alice.do("GET", "/api/invite?code="+first, "", 200)
	alice.do("POST", "/api/invite/accept", `{"code":"`+first+`","username":"Alice","name":"Alice","password":"alice-password"}`, 200)
	bob.do("POST", "/api/invite/accept", `{"code":"`+first+`","username":"bob","name":"Bob","password":"bob-password-1"}`, 404)
	bob.do("POST", "/api/invite/accept", `{"code":"`+second+`","username":"alice","name":"Bob","password":"bob-password-1"}`, 409)
	bob.do("POST", "/api/invite/accept", `{"code":"`+second+`","username":"bob","name":"Bob","password":"bob-password-1"}`, 200)
	aliceID := alice.do("GET", "/api/me", "", 200)["actor"].(map[string]any)["id"].(string)
	bobID := bob.do("GET", "/api/me", "", 200)["actor"].(map[string]any)["id"].(string)
	if aliceID == bobID || aliceID == "member" {
		t.Fatal("members must be distinct people", aliceID, bobID)
	}

	// Members are members, and cannot manage accounts.
	alice.do("POST", "/api/accounts/invites", `{}`, 403)
	alice.do("PUT", "/api/accounts/"+bobID+"/disabled", `{"disabled":true}`, 403)

	// Private chats are private between members, which the shared member
	// token could not provide.
	owner.do("PUT", "/api/accounts/"+bobID+"/disabled", `{"disabled":false}`, 200)
	alice.do("POST", "/api/workspaces", `{"id":"alice-space","name":"Alice","expectedVersion":0}`, 200)
	bob.do("GET", "/api/workspaces/alice-space/assistant", "", 404)

	// A mutation without the CSRF header is refused.
	r := httptest.NewRequest("POST", "/api/workspaces", strings.NewReader(`{"id":"x","name":"x","expectedVersion":0}`))
	for name, value := range alice.cookies {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("mutation without CSRF header = %d", w.Code)
	}

	// Changing the password keeps this browser and ends the others.
	other := &browser{t: t, s: s, cookies: map[string]string{}}
	other.do("POST", "/api/login", `{"username":"alice","password":"alice-password"}`, 200)
	alice.do("POST", "/api/account/password", `{"current":"wrong-password","next":"alice-password-2"}`, 403)
	alice.do("POST", "/api/account/password", `{"current":"alice-password","next":"alice-password-2"}`, 200)
	alice.do("GET", "/api/me", "", 200)
	other.do("GET", "/api/me", "", 401)
	other.cookies = map[string]string{}
	other.do("POST", "/api/login", `{"username":"alice","password":"alice-password"}`, 401)
	other.do("POST", "/api/login", `{"username":"alice","password":"alice-password-2"}`, 200)

	// Disabling ends access immediately, and re-enabling restores sign-in.
	owner.do("PUT", "/api/accounts/"+aliceID+"/disabled", `{"disabled":true}`, 200)
	alice.do("GET", "/api/me", "", 401)
	other.cookies = map[string]string{}
	other.do("POST", "/api/login", `{"username":"alice","password":"alice-password-2"}`, 401)
	owner.do("PUT", "/api/accounts/owner/disabled", `{"disabled":true}`, 409)
	owner.do("PUT", "/api/accounts/"+aliceID+"/disabled", `{"disabled":false}`, 200)

	// A reset link sets a new password for the same person.
	reset := owner.do("POST", "/api/accounts/invites", `{"accountId":"`+aliceID+`"}`, 200)["code"].(string)
	if status := alice.do("GET", "/api/invite?code="+reset, "", 200); status["reset"] != true || status["username"] != "alice" {
		t.Fatal(status)
	}
	alice.cookies = map[string]string{}
	alice.do("POST", "/api/invite/accept", `{"code":"`+reset+`","password":"alice-password-3"}`, 200)
	if id := alice.do("GET", "/api/me", "", 200)["actor"].(map[string]any)["id"]; id != aliceID {
		t.Fatal("reset created another person", id)
	}

	// Logging out ends the server-side session, not just the cookie.
	old := alice.cookies[defaultCookieName]
	alice.do("POST", "/api/logout", "", 200)
	alice.cookies = map[string]string{defaultCookieName: old}
	alice.do("GET", "/api/me", "", 401)

	// Nothing secret is stored in the clear.
	state, _ := e.State(model.Actor{ID: "owner", Role: model.RoleOwner})
	raw, _ := json.Marshal(state)
	for _, secret := range []string{"alice-password-3", "a-long-password", first, reset, old} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("state projection leaks a secret")
		}
	}
}

func TestLoginIsRateLimitedPerUsername(t *testing.T) {
	e, err := engine.New(context.Background(), engine.Config{Store: store.NewMemory(nil)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := New(e, Config{OwnerToken: "owner-recovery-token"})
	b := &browser{t: t, s: s, cookies: map[string]string{}}
	for i := 0; i < 10; i++ {
		b.do("POST", "/api/login", `{"username":"ghost","password":"wrong-password"}`, 401)
	}
	b.do("POST", "/api/login", `{"username":"ghost","password":"wrong-password"}`, 429)
	// Another username, and the owner's recovery token, are unaffected.
	b.do("POST", "/api/login", `{"username":"other","password":"wrong-password"}`, 401)
	b.do("POST", "/api/login", `{"token":"owner-recovery-token"}`, 200)
}

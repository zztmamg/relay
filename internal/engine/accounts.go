package engine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"relay/internal/model"
)

const (
	inviteLifetime  = 7 * 24 * time.Hour
	sessionLifetime = 30 * 24 * time.Hour
	bindingLifetime = 15 * time.Minute
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{2,31}$`)

func secretHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func newSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("%w: 无法生成随机凭据", ErrUnavailable)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// argon2id with the OWASP-recommended minimum (19 MiB, 2 passes).
func hashPassword(password string) (string, error) {
	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return "", fmt.Errorf("%w: 无法生成随机凭据", ErrUnavailable)
	}
	key := argon2.IDKey([]byte(password), salt[:], 2, 19*1024, 1, 32)
	return "argon2id$2$19456$" + base64.RawStdEncoding.EncodeToString(salt[:]) + "$" + base64.RawStdEncoding.EncodeToString(key), nil
}

func verifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != "argon2id" || parts[1] != "2" || parts[2] != "19456" {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[3])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[4])
	if err1 != nil || err2 != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, 2, 19*1024, 1, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func validPassword(password string) error {
	if n := utf8.RuneCountInString(password); n < 10 || len(password) > 200 {
		return fmt.Errorf("%w: 密码至少 10 个字符，最多 200 个字节", ErrBadRequest)
	}
	return nil
}

func (e *Engine) accountLocked(id string) *model.Account {
	for i := range e.data.Accounts {
		if e.data.Accounts[i].ID == id {
			return &e.data.Accounts[i]
		}
	}
	return nil
}

func accountActor(a model.Account) model.Actor {
	return model.Actor{Channel: "web", ID: a.ID, Name: a.Name, Role: a.Role}
}

// AccountView is the part of an account other signed-in people may see.
type AccountView struct {
	ID       string     `json:"id"`
	Username string     `json:"username,omitempty"`
	Name     string     `json:"name"`
	Role     model.Role `json:"role"`
	Disabled bool       `json:"disabled,omitempty"`
}

// Accounts lists people for name display and member pickers. Usernames and
// disabled accounts are shown to the owner only.
func (e *Engine) Accounts(actor model.Actor) []AccountView {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := []AccountView{}
	for _, a := range e.data.Accounts {
		if a.DisabledAt != nil && !actor.IsOwner() {
			continue
		}
		view := AccountView{ID: a.ID, Name: a.Name, Role: a.Role, Disabled: a.DisabledAt != nil}
		if actor.IsOwner() || actor.ID == a.ID {
			view.Username = a.Username
		}
		out = append(out, view)
	}
	return out
}

// InviteView never carries the secret; the raw link is returned once, by
// CreateInvite.
type InviteView struct {
	ID        string    `json:"id"`
	AccountID string    `json:"accountId,omitempty"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (e *Engine) Invites(actor model.Actor) ([]InviteView, error) {
	if !actor.IsOwner() {
		return nil, ErrForbidden
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := []InviteView{}
	for _, in := range e.data.AccountInvites {
		if in.UsedAt == nil && now().Before(in.ExpiresAt) {
			out = append(out, InviteView{ID: in.ID, AccountID: in.AccountID, ExpiresAt: in.ExpiresAt})
		}
	}
	return out, nil
}

// CreateInvite mints a one-time link. accountID empty invites a new person;
// otherwise the link lets that account set a new password.
func (e *Engine) CreateInvite(ctx context.Context, actor model.Actor, accountID string) (string, InviteView, error) {
	if !actor.IsOwner() {
		return "", InviteView{}, ErrForbidden
	}
	raw, err := newSecret()
	if err != nil {
		return "", InviteView{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return "", InviteView{}, err
	}
	if accountID != "" && e.accountLocked(accountID) == nil {
		return "", InviteView{}, ErrNotFound
	}
	kept := e.data.AccountInvites[:0]
	for _, in := range e.data.AccountInvites {
		// Drop spent and expired links, and any older reset link for the same account.
		if in.UsedAt == nil && now().Before(in.ExpiresAt) && (accountID == "" || in.AccountID != accountID) {
			kept = append(kept, in)
		}
	}
	invite := model.AccountInvite{ID: newID("invite"), CodeHash: secretHash(raw), AccountID: accountID, CreatedBy: actor.ID, CreatedAt: now(), ExpiresAt: now().Add(inviteLifetime)}
	e.data.AccountInvites = append(kept, invite)
	if err := e.saveLocked(ctx, nil); err != nil {
		return "", InviteView{}, err
	}
	return raw, InviteView{ID: invite.ID, AccountID: accountID, ExpiresAt: invite.ExpiresAt}, nil
}

func (e *Engine) RevokeInvite(ctx context.Context, actor model.Actor, id string) error {
	if !actor.IsOwner() {
		return ErrForbidden
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return err
	}
	for i, in := range e.data.AccountInvites {
		if in.ID == id {
			e.data.AccountInvites = append(e.data.AccountInvites[:i], e.data.AccountInvites[i+1:]...)
			return e.saveLocked(ctx, nil)
		}
	}
	return ErrNotFound
}

func (e *Engine) inviteLocked(raw string) int {
	hash := secretHash(raw)
	for i, in := range e.data.AccountInvites {
		if subtle.ConstantTimeCompare([]byte(in.CodeHash), []byte(hash)) == 1 && in.UsedAt == nil && now().Before(in.ExpiresAt) {
			return i
		}
	}
	return -1
}

// InviteStatus tells the sign-up page what the link is for, without consuming it.
func (e *Engine) InviteStatus(raw string) (reset bool, username string, err error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	i := e.inviteLocked(raw)
	if i < 0 {
		return false, "", fmt.Errorf("%w: 链接无效、已使用或已过期，请向所有者索取新的链接", ErrNotFound)
	}
	if id := e.data.AccountInvites[i].AccountID; id != "" {
		if a := e.accountLocked(id); a != nil {
			return true, a.Username, nil
		}
		return false, "", ErrNotFound
	}
	return false, "", nil
}

// AcceptInvite creates the account (or sets the new password) and spends the link.
func (e *Engine) AcceptInvite(ctx context.Context, raw, username, name, password string) (model.Actor, error) {
	if err := validPassword(password); err != nil {
		return model.Actor{}, err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return model.Actor{}, err
	}
	username, name = strings.ToLower(strings.TrimSpace(username)), strings.TrimSpace(name)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return model.Actor{}, err
	}
	i := e.inviteLocked(raw)
	if i < 0 {
		return model.Actor{}, fmt.Errorf("%w: 链接无效、已使用或已过期，请向所有者索取新的链接", ErrNotFound)
	}
	at := now()
	var account model.Account
	if id := e.data.AccountInvites[i].AccountID; id != "" {
		existing := e.accountLocked(id)
		if existing == nil || existing.DisabledAt != nil {
			return model.Actor{}, fmt.Errorf("%w: 此账号已停用", ErrForbidden)
		}
		existing.PasswordHash = hash
		e.dropSessionsLocked(id, "")
		account = *existing
	} else {
		if !usernamePattern.MatchString(username) {
			return model.Actor{}, fmt.Errorf("%w: 用户名需为 3–32 位小写字母、数字、下划线或连字符，并以字母或数字开头", ErrBadRequest)
		}
		if name == "" || utf8.RuneCountInString(name) > 40 {
			return model.Actor{}, fmt.Errorf("%w: 请填写显示名称，最多 40 个字符", ErrBadRequest)
		}
		for _, a := range e.data.Accounts {
			if a.Username == username {
				return model.Actor{}, fmt.Errorf("%w: 用户名已被使用", ErrConflict)
			}
		}
		account = model.Account{ID: newID("user"), Username: username, Name: name, Role: model.RoleMember, PasswordHash: hash, CreatedAt: at}
		e.data.Accounts = append(e.data.Accounts, account)
	}
	e.data.AccountInvites[i].UsedAt = &at
	if err := e.saveLocked(ctx, nil); err != nil {
		return model.Actor{}, err
	}
	return accountActor(account), nil
}

// SetOwnerCredentials gives the built-in owner a username and password, so the
// owner token is only needed for first setup and recovery.
func (e *Engine) SetOwnerCredentials(ctx context.Context, actor model.Actor, username, name, password string) error {
	if !actor.IsOwner() || actor.ID != e.ownerID {
		return ErrForbidden
	}
	if err := validPassword(password); err != nil {
		return err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	username, name = strings.ToLower(strings.TrimSpace(username)), strings.TrimSpace(name)
	if !usernamePattern.MatchString(username) || name == "" || utf8.RuneCountInString(name) > 40 {
		return fmt.Errorf("%w: 用户名需为 3–32 位小写字母、数字、下划线或连字符；显示名称最多 40 个字符", ErrBadRequest)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return err
	}
	for _, a := range e.data.Accounts {
		if a.Username == username && a.ID != e.ownerID {
			return fmt.Errorf("%w: 用户名已被使用", ErrConflict)
		}
	}
	if a := e.accountLocked(e.ownerID); a != nil {
		a.Username, a.Name, a.PasswordHash = username, name, hash
		e.dropSessionsLocked(a.ID, "")
	} else {
		e.data.Accounts = append(e.data.Accounts, model.Account{ID: e.ownerID, Username: username, Name: name, Role: model.RoleOwner, PasswordHash: hash, CreatedAt: now()})
	}
	return e.saveLocked(ctx, nil)
}

// Authenticate checks a username and password. The slow hash runs outside the
// engine lock, and an unknown username costs the same as a wrong password.
func (e *Engine) Authenticate(username, password string) (model.Actor, bool) {
	username = strings.ToLower(strings.TrimSpace(username))
	e.mu.RLock()
	var found model.Account
	for _, a := range e.data.Accounts {
		if a.Username == username {
			found = a
			break
		}
	}
	e.mu.RUnlock()
	encoded := found.PasswordHash
	if encoded == "" {
		encoded = "argon2id$2$19456$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	}
	ok := verifyPassword(encoded, password)
	if !ok || found.ID == "" || found.DisabledAt != nil {
		return model.Actor{}, false
	}
	return accountActor(found), true
}

func (e *Engine) StartSession(ctx context.Context, accountID string) (string, error) {
	raw, err := newSecret()
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return "", err
	}
	a := e.accountLocked(accountID)
	if a == nil || a.DisabledAt != nil {
		return "", ErrForbidden
	}
	kept := e.data.WebSessions[:0]
	for _, s := range e.data.WebSessions {
		if now().Before(s.ExpiresAt) {
			kept = append(kept, s)
		}
	}
	e.data.WebSessions = append(kept, model.WebSession{TokenHash: secretHash(raw), AccountID: accountID, CreatedAt: now(), ExpiresAt: now().Add(sessionLifetime)})
	return raw, e.saveLocked(ctx, nil)
}

// SessionActor resolves a session cookie. A disabled account loses access at
// once, without waiting for its sessions to expire.
func (e *Engine) SessionActor(raw string) (model.Actor, bool) {
	if raw == "" {
		return model.Actor{}, false
	}
	hash := secretHash(raw)
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, s := range e.data.WebSessions {
		if s.TokenHash == hash && now().Before(s.ExpiresAt) {
			if a := e.accountLocked(s.AccountID); a != nil && a.DisabledAt == nil {
				return accountActor(*a), true
			}
			return model.Actor{}, false
		}
	}
	return model.Actor{}, false
}

func (e *Engine) EndSession(ctx context.Context, raw string) error {
	hash := secretHash(raw)
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, s := range e.data.WebSessions {
		if s.TokenHash == hash {
			e.data.WebSessions = append(e.data.WebSessions[:i], e.data.WebSessions[i+1:]...)
			return e.saveLocked(ctx, nil)
		}
	}
	return nil
}

// dropSessionsLocked signs an account out everywhere except keepHash.
func (e *Engine) dropSessionsLocked(accountID, keepHash string) {
	kept := e.data.WebSessions[:0]
	for _, s := range e.data.WebSessions {
		if s.AccountID != accountID || (keepHash != "" && s.TokenHash == keepHash) {
			kept = append(kept, s)
		}
	}
	e.data.WebSessions = kept
}

// ChangePassword keeps the current browser signed in and signs out the rest.
func (e *Engine) ChangePassword(ctx context.Context, actor model.Actor, current, next, sessionRaw string) error {
	if err := validPassword(next); err != nil {
		return err
	}
	e.mu.RLock()
	a := e.accountLocked(actor.ID)
	var encoded string
	if a != nil {
		encoded = a.PasswordHash
	}
	e.mu.RUnlock()
	if encoded == "" {
		return fmt.Errorf("%w: 此身份尚未设置密码", ErrConflict)
	}
	if !verifyPassword(encoded, current) {
		return fmt.Errorf("%w: 当前密码不正确", ErrForbidden)
	}
	hash, err := hashPassword(next)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return err
	}
	a = e.accountLocked(actor.ID)
	if a == nil || a.PasswordHash != encoded {
		return ErrConflict
	}
	a.PasswordHash = hash
	keep := ""
	if sessionRaw != "" {
		keep = secretHash(sessionRaw)
	}
	e.dropSessionsLocked(a.ID, keep)
	return e.saveLocked(ctx, nil)
}

// SetAccountDisabled stops or restores one person's access. Their projects,
// chats and nodes are kept; disabling only ends sign-in and IM use.
func (e *Engine) SetAccountDisabled(ctx context.Context, actor model.Actor, id string, disabled bool) error {
	if !actor.IsOwner() {
		return ErrForbidden
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return err
	}
	a := e.accountLocked(id)
	if a == nil {
		return ErrNotFound
	}
	if a.Role == model.RoleOwner {
		return fmt.Errorf("%w: 不能停用所有者账号", ErrConflict)
	}
	if disabled == (a.DisabledAt != nil) {
		return nil
	}
	if disabled {
		at := now()
		a.DisabledAt = &at
		e.dropSessionsLocked(id, "")
	} else {
		a.DisabledAt = nil
	}
	return e.saveLocked(ctx, nil)
}

// ActiveAccounts are the people the runtime may act for.
func (e *Engine) activeAccountActorsLocked() []model.Actor {
	out := []model.Actor{}
	for _, a := range e.data.Accounts {
		if a.DisabledAt == nil {
			out = append(out, model.Actor{ID: a.ID, Role: a.Role})
		}
	}
	return out
}

// MintBinding creates the link an unlinked IM sender opens in the browser.
func (e *Engine) MintBinding(ctx context.Context, origin model.Actor) (string, error) {
	if origin.Channel == "" || origin.OriginID == "" || origin.CorpID == "" {
		return "", ErrBadRequest
	}
	raw, err := newSecret()
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return "", err
	}
	kept := e.data.BindingTokens[:0]
	for _, t := range e.data.BindingTokens {
		same := t.OriginID == origin.OriginID && t.Channel == origin.Channel && t.CorpID == origin.CorpID && t.AccountID == origin.AccountID
		if now().Before(t.ExpiresAt) && !same {
			kept = append(kept, t)
		}
	}
	e.data.BindingTokens = append(kept, model.BindingToken{TokenHash: secretHash(raw), OriginID: origin.OriginID, Channel: origin.Channel, CorpID: origin.CorpID, AccountID: origin.AccountID, ExpiresAt: now().Add(bindingLifetime)})
	return raw, e.saveLocked(ctx, nil)
}

// RedeemBinding links the IM identity behind the token to the signed-in person.
func (e *Engine) RedeemBinding(ctx context.Context, actor model.Actor, raw string) (model.IdentityLink, error) {
	if actor.Channel != "web" || actor.ID == "" {
		return model.IdentityLink{}, ErrForbidden
	}
	hash := secretHash(raw)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.productReadyLocked(); err != nil {
		return model.IdentityLink{}, err
	}
	idx := -1
	for i, t := range e.data.BindingTokens {
		if t.TokenHash == hash && now().Before(t.ExpiresAt) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return model.IdentityLink{}, fmt.Errorf("%w: 绑定链接无效或已过期，请在钉钉里重新给机器人发一条消息获取新链接", ErrNotFound)
	}
	t := e.data.BindingTokens[idx]
	for _, link := range e.data.IdentityLinks {
		if link.OriginID == t.OriginID && link.Channel == t.Channel && link.CorpID == t.CorpID && link.AccountID == t.AccountID {
			if link.PersonID == actor.ID {
				return link, nil
			}
			return model.IdentityLink{}, fmt.Errorf("%w: 这个钉钉账号已绑定到另一位成员，需先由对方解除绑定", ErrConflict)
		}
	}
	link := model.IdentityLink{ID: newID("identity"), OriginID: t.OriginID, PersonID: actor.ID, Channel: t.Channel, CorpID: t.CorpID, AccountID: t.AccountID, CreatedAt: now()}
	e.data.IdentityLinks = append(e.data.IdentityLinks, link)
	e.data.BindingTokens = append(e.data.BindingTokens[:idx], e.data.BindingTokens[idx+1:]...)
	if err := e.saveLocked(ctx, nil); err != nil {
		return model.IdentityLink{}, err
	}
	return link, nil
}

	// LinkedActor resolves an IM sender to the person they linked to. The role is
	// the linked person's own role, and a disabled account cannot act through IM.
	func (e *Engine) LinkedActor(channel, corpID, accountID, originID string) (model.Actor, bool) {
		e.mu.RLock()
		defer e.mu.RUnlock()
		for _, link := range e.data.IdentityLinks {
			if link.OriginID != originID || link.Channel != channel || (corpID != "" && link.CorpID != "" && link.CorpID != corpID) || link.AccountID != accountID {
				continue
			}
			resolvedCorp := link.CorpID
			if resolvedCorp == "" {
				resolvedCorp = corpID
			}
			actor := model.Actor{OriginID: originID, Channel: channel, CorpID: resolvedCorp, AccountID: accountID, ID: originID, Name: "钉钉用户", Role: model.RoleMember}
			if a := e.accountLocked(link.PersonID); a != nil {
				if a.DisabledAt != nil {
					return model.Actor{}, false
				}
				actor.Name, actor.Role = a.Name, a.Role
				return actor, true
			}
			if link.PersonID == e.ownerID {
				actor.Role = model.RoleOwner
				return actor, true
			}
			return model.Actor{}, false
		}
		return model.Actor{}, false
	}

// RetireSharedMember removes the old shared "member" identity from every
// project's member and admin lists. That identity was one login used by
// several people; it can no longer sign in, and leaving it listed would show a
// member nobody can be. Its private chats stay stored but unreachable.
func (e *Engine) RetireSharedMember(ctx context.Context, id string) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if id == "" || id == e.ownerID || e.accountLocked(id) != nil {
		return 0, nil
	}
	strip := func(ids []string) ([]string, bool) {
		kept := ids[:0:0]
		for _, v := range ids {
			if v != id {
				kept = append(kept, v)
			}
		}
		return kept, len(kept) != len(ids)
	}
	changed := 0
	for i := range e.data.Projects {
		p := &e.data.Projects[i]
		if p.OwnerID == id {
			continue // never leave a project without its owner
		}
		members, a := strip(p.Members)
		admins, b := strip(p.Admins)
		if a || b {
			p.Members, p.Admins = members, admins
			p.AccessVersion++
			changed++
		}
	}
	if changed == 0 {
		return 0, nil
	}
	return changed, e.saveLocked(ctx, nil)
}

// DefaultNode is where a person's personal assistant does work: the node they
// chose, or the platform default. Members never fall back to the control host;
// an empty answer for them means they have not chosen a node yet.
func (e *Engine) DefaultNode(actor model.Actor) string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	actor = e.canonicalActorLocked(actor)
	for _, a := range e.data.Accounts {
		if a.ID == actor.ID && a.WorkNode != "" {
			return a.WorkNode
		}
	}
	if actor.IsOwner() {
		if e.data.Settings.DefaultNode != "" {
			return e.data.Settings.DefaultNode
		}
		return "local"
	}
	return ""
}

// SetWorkNode records the node a person's assistant works on. The caller has
// already checked that the person may use that node.
func (e *Engine) SetWorkNode(ctx context.Context, actor model.Actor, node string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return err
	}
	found := false
	for i := range e.data.Accounts {
		if e.data.Accounts[i].ID == actor.ID {
			e.data.Accounts[i].WorkNode, found = node, true
		}
	}
	if !found {
		if !actor.IsOwner() {
			return ErrNotFound
		}
		// The owner may still be signing in with the recovery token only.
		e.data.Settings.DefaultNode = node
	}
	// A session's machine is fixed when it starts, so each personal assistant
	// continues in a new session on the chosen node.
	at := now().Unix()
	for i := range e.data.Conversations {
		c := &e.data.Conversations[i]
		if c.Kind == "assistant" && c.OwnerID == actor.ID {
			c.SessionID, c.Version = fmt.Sprintf("relay-assistant-v2-%s-%d", c.WorkspaceID, at), c.Version+1
		}
	}
	return e.productCommitLocked(ctx, actor, "", "account_updated", actor.ID)
}

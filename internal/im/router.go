package im

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"relay/internal/keylock"
	"relay/internal/model"
	"relay/internal/superagent"
)

// Router delegates every action to the same application used by HTTP. Staff IDs
// are explicitly bound by the operator; DingTalk's isAdmin is never authority.
type Router struct {
	Superagent          *superagent.Client
	SuperagentApprovals superagent.ApprovalRecorder
	Actors              map[string]model.Actor
	// Resolve finds the person an IM sender linked their account to. Actors
	// above holds the staff IDs the operator listed in the connection settings.
	Resolve func(corpID, senderID string) (model.Actor, bool)
	// MintBinding returns a one-time token an unlinked sender opens on the web.
	MintBinding func(ctx context.Context, corpID, senderID string) (string, error)
	WebURL      string
	// Workspaces and Assistant reach a person's personal workspaces and the
	// assistant conversation of one of them. Without them a private chat
	// talks to the assistant of the person's first workspace only.
	Workspaces          func(context.Context, model.Actor) ([]model.PersonalWorkspace, error)
	Assistant           func(ctx context.Context, actor model.Actor, assistantID, method, suffix string, body any) (json.RawMessage, error)
	PrepareMedia        func(context.Context, model.Actor, *Message) error
	Snapshot            func(model.Actor) (model.State, error)
	Execute             func(context.Context, model.Actor, model.Command) (map[string]any, error)
	DB                  *sql.DB
	CorpID              string
	AccountID           string
	DeliverNotification func(context.Context, conversation, notification) error
	mu                  sync.Mutex
	conversationsMu     keylock.Map
	deliveriesMu        keylock.Map
	memory              *memoryStorage // Used only by fixture routers without a database.
}

// actor returns who a sender acts as. A linked account wins over the static
// list, so disabling an account also ends its IM access.
func (r *Router) actor(corpID, senderID string) (model.Actor, bool) {
	if r.Resolve != nil {
		if a, ok := r.Resolve(corpID, senderID); ok {
			return a, true
		}
	}
	a, ok := r.Actors[senderID]
	if ok && a.CorpID == "" && corpID != "" {
		a.CorpID = corpID
	}
	return a, ok
}

func (r *Router) Init(ctx context.Context) error {
	if r.DB == nil {
		return errors.New("IM requires durable receipt storage")
	}
	return r.initStorage(ctx)
}
func (r *Router) Handle(ctx context.Context, m Message) (string, error) {
	response, err := r.HandleResponse(ctx, m)
	return response.Text(), err
}

func BindActors(ownerIDs, memberIDs string) map[string]model.Actor {
	actors := map[string]model.Actor{}
	for _, pair := range []struct {
		ids  string
		role model.Role
	}{{memberIDs, model.RoleMember}, {ownerIDs, model.RoleOwner}} {
		for _, id := range strings.Split(pair.ids, ",") {
			id = strings.TrimSpace(id)
			if id != "" {
				actors[id] = model.Actor{ID: "dingtalk:" + id, Name: "钉钉用户", Role: pair.role}
			}
		}
	}
	return actors
}

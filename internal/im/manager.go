package im

import (
	"context"
	"encoding/json"
	"sync"

	"relay/internal/engine"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/superagent"
)

// Manager replaces one Stream connection after the owner saves its config.
type Manager struct {
	Superagent *superagent.Client
	// Set before Apply so private chats can reach every personal workspace.
	Workspaces func(context.Context, model.Actor) ([]model.PersonalWorkspace, error)
	Assistant  func(ctx context.Context, actor model.Actor, assistantID, method, suffix string, body any) (json.RawMessage, error)
	mu         sync.Mutex
	Ctx        context.Context
	Engine     *engine.Engine
	DSN        string
	stop       func()
	router     *Router
}

func (m *Manager) Apply(c localconfig.DingTalk) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.router = nil
	if m.stop != nil {
		m.stop()
		m.stop = nil
	}
	m.Engine.SetIMStatus(model.IMHealth{})
	if !c.Enabled {
		return nil
	}
	stop, err := AttachConfig(m.Ctx, m.Engine, m.DSN, Config{WebURL: c.WebURL, ClientID: c.ClientID, ClientSecret: c.ClientSecret, CorpID: c.CorpID, DWSProfile: c.DWSProfile, Workspaces: m.Workspaces, Assistant: m.Assistant, OnRouter: func(r *Router) { m.router = r }}, c.OwnerIDs, c.MemberIDs, m.Superagent)
	if err != nil {
		m.router = nil
	}
	m.stop = stop
	return err
}
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.router = nil
	if m.stop != nil {
		m.stop()
		m.stop = nil
	}
}

func (m *Manager) DeliverSuperagent(ctx context.Context, project string, message superagent.SourceReply) (string, error) {
	m.mu.Lock()
	router := m.router
	m.mu.Unlock()
	if router == nil {
		return "waiting", nil
	}
	return router.deliverSuperagentReply(ctx, project, message)
}

package engine

import (
	"strings"

	"relay/internal/model"
)

func (e *Engine) coordinationLocked(id string) *model.Coordination {
	for i := range e.data.Coordinations {
		if e.data.Coordinations[i].ID == id {
			return &e.data.Coordinations[i]
		}
	}
	return nil
}
func (e *Engine) coordinationInputLocked(id string) *model.CoordinationInput {
	for i := range e.data.CoordinationInputs {
		if e.data.CoordinationInputs[i].ID == id {
			return &e.data.CoordinationInputs[i]
		}
	}
	return nil
}
func (e *Engine) delegationLocked(id string) *model.Delegation {
	for i := range e.data.Delegations {
		if e.data.Delegations[i].ID == id {
			return &e.data.Delegations[i]
		}
	}
	return nil
}
func shortText(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
func (e *Engine) coordinationAuthorizedLocked(in model.CoordinationInput) bool {
	if in.Actor.ID == "" {
		return false
	}
	origin := actorOriginID(in.Actor)
	if in.Actor.Channel != "dingtalk" && !strings.HasPrefix(origin, "dingtalk:") {
		return true
	}
	if !strings.HasPrefix(origin, "dingtalk:") {
		return false
	}
	authenticated := in.Actor
	authenticated.ID = origin
	if e.canonicalActorLocked(authenticated).ID != in.Actor.ID {
		return false
	}
	if e.connections == nil {
		return true
	}
	cfg := e.connections.DingTalk()
	if !cfg.Enabled || (cfg.CorpID != "" && in.CorpID != "" && in.CorpID != cfg.CorpID) || (in.AccountID != "" && in.AccountID != cfg.ClientID) || (cfg.CorpID != "" && in.Actor.CorpID != "" && in.Actor.CorpID != cfg.CorpID) || (in.Actor.AccountID != "" && in.Actor.AccountID != cfg.ClientID) {
		return false
	}
	uid := strings.TrimPrefix(origin, "dingtalk:")
	allowed := cfg.MemberIDs + "," + cfg.OwnerIDs
	if in.Actor.IsOwner() {
		allowed = cfg.OwnerIDs
	}
	for _, id := range strings.FieldsFunc(allowed, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' }) {
		if id == uid {
			return true
		}
	}
	return false
}
func (e *Engine) validCoordinationTurnLocked(c model.Coordination, in model.CoordinationInput) bool {
	current := e.coordinationLocked(c.ID)
	stored := e.coordinationInputLocked(in.ID)
	return !e.closed && e.persistErr == nil && current != nil && stored != nil && current.AgentID == c.AgentID && current.Generation == c.Generation && stored.Generation == c.Generation && stored.Status == "running" && e.coordinationAuthorizedLocked(*stored)
}

type coordinationGuardKey struct{}
type coordinationGuard struct {
	Context model.Coordination
	Input   model.CoordinationInput
}

func containsString(ids []string, id string) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

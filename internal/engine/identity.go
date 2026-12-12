package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"relay/internal/model"
)

func (e *Engine) CanonicalActor(actor model.Actor) model.Actor {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.canonicalActorLocked(actor)
}

func (e *Engine) canonicalActorLocked(actor model.Actor) model.Actor {
	if actor.OriginID == "" {
		actor.OriginID = actor.ID
	}
	for _, link := range e.data.IdentityLinks {
		if link.OriginID == actor.OriginID && link.Channel == actor.Channel && (actor.CorpID == "" || link.CorpID == "" || link.CorpID == actor.CorpID) && link.AccountID == actor.AccountID {
			actor.ID = link.PersonID
			if actor.CorpID == "" {
				actor.CorpID = link.CorpID
			}
			break
		}
	}
	// Role always comes from the authenticated origin, never from the linked user.
	return actor
}

func (e *Engine) identityCommandLocked(ctx context.Context, actor model.Actor, cmd model.Command) (any, error) {
	switch cmd.Type {
	case "identity.link.request":
		if actor.Channel != "web" || actor.ID == "" {
			return nil, ErrForbidden
		}
		var secret [20]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return nil, fmt.Errorf("%w: cannot generate identity linking code", ErrUnavailable)
		}
		code := "link_" + hex.EncodeToString(secret[:])
		expiry := now().Add(10 * time.Minute)
		pending := []model.IdentityChallenge{}
		for _, c := range e.data.IdentityChallenges {
			if c.PersonID != actor.ID && now().Before(c.ExpiresAt) {
				pending = append(pending, c)
			}
		}
		e.data.IdentityChallenges = append(pending, model.IdentityChallenge{Code: code, PersonID: actor.ID, ExpiresAt: expiry})
		// Never put the bearer code into the public activity log or state projection.
		if err := e.saveLocked(ctx, nil); err != nil {
			return nil, err
		}
		return map[string]any{"code": code, "expires_at": expiry}, nil
	case "identity.link.confirm":
		if actor.Channel != "dingtalk" || actor.CorpID == "" || actor.AccountID == "" {
			return nil, ErrForbidden
		}
		var in struct {
			Code string `json:"code"`
		}
		if err := decode(cmd.Payload, &in); err != nil {
			return nil, bad(err)
		}
		idx := -1
		for i, c := range e.data.IdentityChallenges {
			if c.Code == strings.TrimSpace(in.Code) && now().Before(c.ExpiresAt) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, fmt.Errorf("%w: linking code is invalid or expired", ErrBadRequest)
		}
		c := e.data.IdentityChallenges[idx]
		for _, link := range e.data.IdentityLinks {
			if link.OriginID == actor.OriginID && link.Channel == actor.Channel && link.CorpID == actor.CorpID && link.AccountID == actor.AccountID {
				return nil, fmt.Errorf("%w: this identity is already linked; unlink it first", ErrConflict)
			}
		}
		// Do not change the owner of a live/queued old WSS, or merge its history.
		for _, co := range e.data.Coordinations {
			if co.ProjectID == "" && (co.ActorID == actor.OriginID || co.ActorID == c.PersonID) {
				for _, input := range e.data.CoordinationInputs {
					if input.ContextID == co.ID && (input.Status == "running" || input.Status == "queued" || input.Status == "unknown") {
						return nil, fmt.Errorf("%w: finish or reconcile both WSS turns before linking", ErrConflict)
					}
				}
			}
		}
		link := model.IdentityLink{ID: newID("identity"), OriginID: actor.OriginID, PersonID: c.PersonID, Channel: actor.Channel, CorpID: actor.CorpID, AccountID: actor.AccountID, CreatedAt: now()}
		e.data.IdentityLinks = append(e.data.IdentityLinks, link)
		e.data.IdentityChallenges = append(e.data.IdentityChallenges[:idx], e.data.IdentityChallenges[idx+1:]...)
		if err := e.saveLocked(ctx, nil); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "person_id": c.PersonID}, nil
	case "identity.unlink":
		var in struct {
			ID string `json:"id"`
		}
		if err := decode(cmd.Payload, &in); err != nil {
			return nil, bad(err)
		}
		for i, link := range e.data.IdentityLinks {
			if link.ID == in.ID {
				if link.PersonID != actor.ID {
					return nil, ErrForbidden
				}
				for _, co := range e.data.Coordinations {
					if co.ActorID == actor.ID && co.ProjectID == "" {
						for _, input := range e.data.CoordinationInputs {
							if input.ContextID == co.ID && (input.Status == "running" || input.Status == "queued" || input.Status == "unknown") {
								return nil, fmt.Errorf("%w: finish or reconcile WSS before unlinking", ErrConflict)
							}
						}
					}
				}
				e.data.IdentityLinks = append(e.data.IdentityLinks[:i], e.data.IdentityLinks[i+1:]...)
				return map[string]any{"ok": true}, e.saveLocked(ctx, nil)
			}
		}
	}
	return nil, ErrNotFound
}

func actorOriginID(actor model.Actor) string {
	if actor.OriginID != "" {
		return actor.OriginID
	}
	return actor.ID
}
func (e *Engine) visibleIdentitiesLocked(actor model.Actor) []model.IdentityLink {
	out := []model.IdentityLink{}
	for _, link := range e.data.IdentityLinks {
		if link.PersonID == actor.ID {
			out = append(out, link)
		}
	}
	return out
}

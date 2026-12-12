package engine

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"relay/internal/model"
)

func (e *Engine) projectAdminLocked(actor model.Actor, p model.Project) bool {
	return p.AccessVersion == 0 && actor.IsOwner() || p.OwnerID == actor.ID || slices.Contains(p.Admins, actor.ID)
}

func (e *Engine) ProjectMember(ctx context.Context, actor model.Actor, project, person, role string, version int, identities []string) (model.Project, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.Project{}, err
	}
	if !e.canAccessProjectLocked(actor, project) {
		return model.Project{}, ErrNotFound
	}
	input := map[string]string{"operation": "member", "person": person, "role": role}
	var prior model.Project
	if found, err := e.productMutationLocked(actor, "project/"+project, version, input, &prior); found {
		return prior, err
	}
	for i := range e.data.Projects {
		next := cloneProduct(e.data.Projects[i])
		p := &next
		if p.ID != project {
			continue
		}
		if !e.projectAdminLocked(actor, *p) {
			return model.Project{}, ErrForbidden
		}
		if version != p.AccessVersion {
			return model.Project{}, ErrConflict
		}
		if !slices.Contains(identities, person) || !slices.Contains([]string{"owner", "admin", "member", "remove"}, role) {
			return model.Project{}, ErrBadRequest
		}
		if p.AccessVersion == 0 {
			p.OwnerID = actor.ID
			p.Members = slices.Clone(identities)
		}
		if p.OwnerID == person && role != "owner" {
			return model.Project{}, fmt.Errorf("%w: 最后一位所有者须先转交", ErrConflict)
		}
		if (role == "owner" || role == "admin" || slices.Contains(p.Admins, person)) && p.OwnerID != actor.ID {
			return model.Project{}, ErrForbidden
		}
		if role == "owner" {
			if !slices.Contains(p.Members, p.OwnerID) {
				p.Members = append(p.Members, p.OwnerID)
			}
			p.OwnerID = person
		}
		p.Admins = slices.DeleteFunc(p.Admins, func(id string) bool { return id == person })
		if role == "admin" {
			p.Admins = append(p.Admins, person)
		}
		p.Members = slices.DeleteFunc(p.Members, func(id string) bool { return id == person })
		if role != "remove" && role != "owner" {
			p.Members = append(p.Members, person)
		}
		if role == "remove" {
			e.drainMemberSharesLocked(project, person)
		}
		p.AccessVersion++
		e.data.Projects[i] = next
		e.recordProductMutationLocked(actor, "project/"+project, version, input, *p)
		return cloneProduct(*p), e.productCommitLocked(ctx, actor, project, "project_members_changed", project)
	}
	return model.Project{}, ErrNotFound
}

type ProductProjectUpdate struct {
	ExpectedVersion int                      `json:"expectedVersion"`
	Name            *string                  `json:"name,omitempty"`
	Description     *string                  `json:"description,omitempty"`
	Resources       *[]model.ProjectResource `json:"resources,omitempty"`
}

func (e *Engine) UpdateProductProject(ctx context.Context, actor model.Actor, project string, in ProductProjectUpdate) (model.Project, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	actor = e.canonicalActorLocked(actor)
	if err := e.productReadyLocked(); err != nil {
		return model.Project{}, err
	}
	if !e.canAccessProjectLocked(actor, project) {
		return model.Project{}, ErrNotFound
	}
	var prior model.Project
	if found, err := e.productMutationLocked(actor, "project/"+project, in.ExpectedVersion, in, &prior); found {
		return prior, err
	}
	for i := range e.data.Projects {
		p := &e.data.Projects[i]
		if p.ID != project {
			continue
		}
		if !e.projectAdminLocked(actor, *p) {
			return model.Project{}, ErrForbidden
		}
		if p.AccessVersion != in.ExpectedVersion {
			return model.Project{}, ErrConflict
		}
		next := cloneProduct(*p)
		if in.Name != nil {
			next.Name = strings.TrimSpace(*in.Name)
			if next.Name == "" || len(next.Name) > 160 {
				return model.Project{}, ErrBadRequest
			}
		}
		if in.Description != nil {
			if len(*in.Description) > 20000 {
				return model.Project{}, ErrBadRequest
			}
			next.Description = *in.Description
		}
		if in.Resources != nil {
			if len(*in.Resources) > 100 {
				return model.Project{}, ErrBadRequest
			}
			ids := map[string]bool{}
			for _, resource := range *in.Resources {
				if !draftIDPattern.MatchString(resource.ID) || ids[resource.ID] || !slices.Contains([]string{"repository", "directory", "reference"}, resource.Kind) || strings.TrimSpace(resource.Name) == "" {
					return model.Project{}, ErrBadRequest
				}
				ids[resource.ID] = true
				if resource.Path != "" && (!filepath.IsAbs(resource.Path) || resource.NodeID == "") {
					return model.Project{}, ErrBadRequest
				}
				if resource.Path == "" && resource.URL == "" {
					return model.Project{}, ErrBadRequest
				}
				if resource.URL != "" {
					u, err := url.Parse(resource.URL)
					if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "ssh" {
						return model.Project{}, ErrBadRequest
					}
				}
			}
			next.Resources = cloneProduct(*in.Resources)
		}
		next.AccessVersion++
		*p = next
		e.recordProductMutationLocked(actor, "project/"+project, in.ExpectedVersion, in, next)
		return cloneProduct(next), e.productCommitLocked(ctx, actor, project, "project_updated", project)
	}
	return model.Project{}, ErrNotFound
}

// Private runtime resource, bound to a project by the original resource host.
func (e *Engine) ProjectResourceSource(project string) (any, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	p := e.projectLocked(project)
	if p.ID == "" {
		return nil, ErrNotFound
	}
	owner := p.OwnerID
	if owner == "" {
		owner = e.superagentOwner
	}
	return map[string]any{"id": p.ID, "name": p.Name, "description": p.Description, "version": p.AccessVersion, "ownerId": owner, "members": slices.Clone(p.Members), "nodeId": p.NodeID, "directory": p.Path, "reference": p.NodeID + ":" + p.Path, "resources": cloneProduct(p.Resources)}, nil
}

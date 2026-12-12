package engine

import (
	"context"
	"net/http"
	"net/url"
	"relay/internal/model"
)

// Use the same runtime project registry as the existing configuration API.
// Reads and human-only drafts need no binding or model call.
func (e *Engine) EnsureProductRuntime(ctx context.Context, actor model.Actor, project string) error {
	if e.superagent == nil {
		return ErrUnavailable
	}
	if err := e.RequireProjectAccess(actor, project); err != nil {
		return err
	}
	// The runtime reads the server-owned binding. The initiating member keeps
	// their real platform role; project ownership never promotes that role.
	_, err := e.superagent.Request(ctx, actor, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/ensure", nil)
	if err == nil {
		err = e.RequireProjectAccess(actor, project)
	}
	return err
}

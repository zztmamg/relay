package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

func TestNodeRequestConsentAndApprovalAreSeparate(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "relay-consent-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "app.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var version atomic.Int32
	version.Store(1)
	var ended atomic.Bool
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/projects/p/tasks" {
			t.Errorf("unexpected side effect %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		task := map[string]any{"id": "t", "title": "查日志", "origin": map[string]any{"triggerId": "original"}, "inputs": []map[string]any{{"triggerId": "extra", "human": true}}, "plan": map[string]any{"version": version.Load(), "approval": map[string]any{"actorId": "owner"}}}
		if ended.Load() {
			task["ended"] = map[string]any{"by": "human"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tasks": []any{task}})
	})}
	go server.Serve(l)
	defer server.Close()
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "p", Name: "项目", NodeID: "dev", OwnerID: "owner", Members: []string{"alice", "bob", "reviewer"}, Admins: []string{"reviewer"}, AccessVersion: 1}}})
	newEngine := func() *Engine {
		e, err := New(ctx, Config{Store: st, Superagent: superagent.New(socket)})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	owner := model.Actor{ID: "owner", Role: model.RoleOwner}
	alice := model.Actor{ID: "alice", Role: model.RoleMember}
	bob := model.Actor{ID: "bob", Role: model.RoleMember}
	admin := model.Actor{ID: "reviewer", Role: model.RoleMember}
	e := newEngine()
	if _, err := e.SaveNodeShareMode(ctx, owner, "dev", "p", "owner", 0, false, true); !errors.Is(err, ErrBadRequest) {
		t.Fatal("primary node was marked request-only", err)
	}
	share, err := e.SaveNodeShareMode(ctx, owner, "prod", "p", "owner", 0, false, true)
	if err != nil || !share.RequireApproval {
		t.Fatal(share, err)
	}
	if _, err := e.SaveNodeShareMode(ctx, owner, "prod", "p", "owner", share.Version, false, false); !errors.Is(err, ErrConflict) {
		t.Fatal("silent downgrade", err)
	}
	draft := NodeAccessDraft{ProjectID: "p", TicketID: "t", TriggerID: "original", NodeID: "prod", RequesterID: "alice", PlanVersion: 1, Reason: "核实退票失败时间", Minutes: 10}
	first, err := e.DraftNodeAccess(ctx, draft)
	if err != nil || first.State != "draft" || first.SentAt != nil {
		t.Fatal(first, err)
	}
	retry, err := e.DraftNodeAccess(ctx, draft)
	if err != nil || retry.ID != first.ID {
		t.Fatal("request replay", retry, err)
	}
	if v := e.NodeAccessViews(alice, ""); len(v) != 1 || !v[0].CanForward || v[0].CanDecide {
		t.Fatal(v)
	}
	for _, actor := range []model.Actor{owner, admin, bob, alice} {
		if len(e.NodeAccessViews(actor, "p")) != 0 {
			t.Fatal("unsent draft in group", actor)
		}
		if actor.ID != "alice" && len(e.NodeAccessViews(actor, "")) != 0 {
			t.Fatal("private draft disclosed", actor)
		}
		if actor.ID != "alice" {
			if _, err := e.DecideNodeAccess(ctx, actor, first.ID, 1, "forward"); !errors.Is(err, ErrNotFound) {
				t.Fatal("another person could post", actor, err)
			}
		}
	}
	inbox := func(actor model.Actor) int {
		result, err := e.ProductInbox(ctx, actor)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, n := range result.(map[string]any)["notifications"].([]ProductNotification) {
			if n.NodeAccess != nil {
				count++
				if n.Text != draft.Reason {
					t.Fatal(n)
				}
			}
		}
		return count
	}
	if inbox(alice) != 1 || inbox(admin) != 0 {
		t.Fatal("private delivery failed")
	}
	if _, err := e.DecideNodeAccess(ctx, alice, first.ID, 1, "approve"); !errors.Is(err, ErrForbidden) {
		t.Fatal("self approval", err)
	}
	e.Close()
	e = newEngine()
	defer e.Close()
	forwarded, err := e.DecideNodeAccess(ctx, alice, first.ID, 1, "forward")
	if err != nil || forwarded.State != "pending" || forwarded.ExpiresAt != nil || forwarded.DecidedBy != "" || forwarded.CanDecide {
		t.Fatal(forwarded, err)
	}
	if inbox(admin) != 1 || inbox(bob) != 0 || len(e.NodeAccessViews(bob, "p")) != 1 {
		t.Fatal("wrong audience")
	}
	if _, err = e.DecideNodeAccess(ctx, bob, first.ID, 2, "approve"); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	if _, err = e.DecideNodeAccess(ctx, admin, first.ID, 1, "approve"); !errors.Is(err, ErrConflict) {
		t.Fatal("stale", err)
	}
	version.Store(2)
	if _, err = e.DecideNodeAccess(ctx, admin, first.ID, 2, "approve"); !errors.Is(err, ErrConflict) {
		t.Fatal("plan change", err)
	}
	version.Store(1)
	ended.Store(true)
	if _, err = e.DecideNodeAccess(ctx, admin, first.ID, 2, "approve"); !errors.Is(err, ErrConflict) {
		t.Fatal("ended ticket", err)
	}
	ended.Store(false)
	approved, err := e.DecideNodeAccess(ctx, admin, first.ID, 2, "approve")
	if err != nil || approved.State != "approved" || approved.DecidedBy != admin.ID || approved.ExpiresAt.Sub(*approved.DecidedAt) != 10*time.Minute {
		t.Fatal(approved, err)
	}
	if _, err = e.DecideNodeAccess(ctx, admin, first.ID, 2, "approve"); !errors.Is(err, ErrConflict) {
		t.Fatal("approval extended", err)
	}
	if !e.NodeShares(bob, "prod")[0].RequireApproval {
		t.Fatal("decision silently became a blanket grant")
	}
	e.data.NodeAccessRequests[0].ExpiresAt = func() *time.Time { v := now().Add(-time.Minute); return &v }()
	if r := e.NodeAccessViews(alice, ""); r[0].State != "expired" {
		t.Fatal(r)
	}
	draft.TriggerID = "extra"
	second, err := e.DraftNodeAccess(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.DecideNodeAccess(ctx, alice, second.ID, 1, "cancel"); err != nil {
		t.Fatal(err)
	}
	if retry, err := e.DraftNodeAccess(ctx, draft); err != nil || retry.State != "cancelled" {
		t.Fatal("cancelled application retried", retry, err)
	}
	if len(e.NodeAccessViews(admin, "p")) != 1 {
		t.Fatal("private cancellation appeared in group")
	}
	draft.TriggerID = "unrelated"
	d, err := e.DraftNodeAccess(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.DecideNodeAccess(ctx, alice, d.ID, 1, "forward"); !errors.Is(err, ErrConflict) {
		t.Fatal("unrelated origin", err)
	}
	if _, err = e.SaveNodeShare(ctx, owner, "prod", "p", "owner", share.Version, true); err != nil {
		t.Fatal(err)
	}
	if v := e.NodeAccessViews(alice, ""); v[0].State != "invalid" || v[0].CanForward {
		t.Fatal(v)
	}
	if _, err = e.DraftNodeAccess(ctx, draft); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if r, err := e.State(bob); err != nil || strings.Contains(string(mustJSON(r)), draft.Reason) {
		t.Fatal("request exposed through generic state")
	}
}

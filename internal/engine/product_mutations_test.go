package engine

import (
	"context"
	"errors"
	"relay/internal/model"
	"relay/internal/store"
	"testing"
)

func TestProductMutationRetriesSurviveRestartAndNeverRestoreAccess(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "p", OwnerID: "owner", Members: []string{"member"}, AccessVersion: 1}}})
	e, err := New(ctx, Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	owner, member := model.Actor{ID: "owner", Role: model.RoleOwner}, model.Actor{ID: "member", Role: model.RoleMember}
	identities := []string{"owner", "member"}
	transfer, err := e.ProjectMember(ctx, owner, "p", "member", "owner", 1, identities)
	if err != nil {
		t.Fatal(err)
	}
	if transfer.OwnerID != "member" || transfer.AccessVersion != 2 {
		t.Fatal(transfer)
	}
	e.Close()
	e, err = New(ctx, Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	prior, err := e.ProjectMember(ctx, owner, "p", "member", "owner", 1, identities)
	if err != nil || prior.AccessVersion != 2 {
		t.Fatal(prior, err)
	}
	if _, err = e.ProjectMember(ctx, owner, "p", "member", "member", 1, identities); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err = e.ProjectMember(ctx, member, "p", "owner", "remove", 2, identities); err != nil {
		t.Fatal(err)
	}
	if _, err = e.ProjectMember(ctx, owner, "p", "member", "owner", 1, identities); !errors.Is(err, ErrNotFound) {
		t.Fatal("receipt leaked after removal", err)
	}
	name := "New title"
	input := ProductProjectUpdate{ExpectedVersion: 3, Name: &name}
	updated, err := e.UpdateProductProject(ctx, member, "p", input)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := e.UpdateProductProject(ctx, member, "p", input); err != nil || retry.AccessVersion != updated.AccessVersion {
		t.Fatal(retry, err)
	}
	name = "Different title"
	if _, err = e.UpdateProductProject(ctx, member, "p", input); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestNodeShareRetryAndFinishedWorkDoesNotBlockDrain(t *testing.T) {
	ctx := context.Background()
	actor := model.Actor{ID: "owner", Role: model.RoleOwner}
	e, err := New(ctx, Config{Store: store.NewMemory(&model.Data{Projects: []model.Project{{ID: "p", OwnerID: "owner", AccessVersion: 1}}, Deployments: []model.Deployment{{ID: "done", Manifest: model.DeploymentManifest{ProjectID: "p", NodeID: "local"}, Status: "succeeded"}}})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err = e.SaveNodeShare(ctx, actor, "absent", "p", "owner", 0, true); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if shares := e.NodeShares(actor, "absent"); len(shares) != 0 {
		t.Fatal("failed withdrawal created a share", shares)
	}
	one, err := e.SaveNodeShare(ctx, actor, "local", "p", "owner", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := e.SaveNodeShare(ctx, actor, "local", "p", "owner", 0, false); err != nil || retry.Version != one.Version {
		t.Fatal(retry, err)
	}
	withdrawing, err := e.SaveNodeShare(ctx, actor, "local", "p", "owner", one.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.UpdateShareSettlement(ctx, "local", "p", withdrawing.RequestID, "withdrawn", "settled"); err != nil {
		t.Fatal(err)
	}
	if got := e.NodeShares(actor, "local")[0]; got.State != "withdrawn" {
		t.Fatal(got)
	}
	if retry, err := e.SaveNodeShare(ctx, actor, "local", "p", "owner", one.Version, true); err != nil || retry.RequestID != withdrawing.RequestID {
		t.Fatal(retry, err)
	}
}

// The runtime repeats "withdrawn" every tick. While Go still has a blocker the
// share stays draining with the same reason, which must not be committed again.
func TestRepeatedShareSettlementWithBlockerDoesNotCommit(t *testing.T) {
	ctx := context.Background()
	actor := model.Actor{ID: "owner", Role: model.RoleOwner}
	e, err := New(ctx, Config{Store: store.NewMemory(&model.Data{Projects: []model.Project{{ID: "p", OwnerID: "owner", AccessVersion: 1}}, Deployments: []model.Deployment{{ID: "open", Manifest: model.DeploymentManifest{ProjectID: "p", NodeID: "local"}, Status: "awaiting_approval"}}})})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	one, err := e.SaveNodeShare(ctx, actor, "local", "p", "owner", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	withdrawing, err := e.SaveNodeShare(ctx, actor, "local", "p", "owner", one.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.UpdateShareSettlement(ctx, "local", "p", withdrawing.RequestID, "withdrawn", "settled"); err != nil {
		t.Fatal(err)
	}
	first, _ := e.State(actor)
	if got := e.NodeShares(actor, "local")[0]; got.State != "draining" || got.Reason == "settled" {
		t.Fatal(got)
	}
	for i := 0; i < 5; i++ {
		if err = e.UpdateShareSettlement(ctx, "local", "p", withdrawing.RequestID, "withdrawn", "settled"); err != nil {
			t.Fatal(err)
		}
	}
	if after, _ := e.State(actor); after.Revision != first.Revision {
		t.Fatalf("repeated settlement committed %d more times", after.Revision-first.Revision)
	}
}

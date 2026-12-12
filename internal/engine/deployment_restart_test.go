package engine

import (
	"context"
	"testing"

	"relay/internal/model"
	"relay/internal/store"
)

// A release operation that was running when the control plane stopped can
// never be finished by the new process. It must become "unknown" so the
// person can check the node's receipt, instead of staying "running" forever.
func TestInterruptedDeploymentBecomesUnknownOnStartup(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory(&model.Data{Deployments: []model.Deployment{
		{ID: "d1", Status: "running", Operations: []model.DeploymentOperation{{ID: "op1", Operation: "deploy", State: "running"}}},
		{ID: "d2", Status: "approved"},
	}})
	e, err := New(ctx, Config{Store: st})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.mu.RLock()
	defer e.mu.RUnlock()
	d1, d2 := e.data.Deployments[0], e.data.Deployments[1]
	if d1.Status != "unknown" || d1.Operations[0].State != "unknown" || d1.Operations[0].FinishedAt == nil || d1.Error == "" {
		t.Fatalf("interrupted deployment not settled: %+v", d1)
	}
	if d2.Status != "approved" {
		t.Fatalf("an idle deployment changed: %+v", d2)
	}
}

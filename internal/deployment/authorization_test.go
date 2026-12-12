package deployment

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"relay/internal/model"
)

func TestDeploymentAuthorizationBindsActionAndExpiry(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	request := model.DeploymentRequest{Operation: "switch", ResourceID: "web", ResourceRevision: 2, DeploymentID: "release-one", ApprovalID: "approval-one", IssuedAt: now, ExpiresAt: now.Add(time.Minute)}
	envelope, err := Sign(private, request)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Verify(public, envelope, now); err != nil || got.ResourceRevision != 2 {
		t.Fatal(err, got)
	}
	if _, err := Verify(public, envelope, now.Add(time.Minute)); err == nil {
		t.Fatal("expired action accepted")
	}
	if _, err := Verify(public, envelope, now.Add(-30*time.Second)); err != nil {
		t.Fatal("bounded cross-host signing skew rejected", err)
	}
	if _, err := Verify(public, envelope, now.Add(-MaxIssuedAtSkew-time.Second)); err == nil {
		t.Fatal("future signing outside bounded skew accepted")
	}
	envelope.Payload[len(envelope.Payload)/2] ^= 1
	if _, err := Verify(public, envelope, now); err == nil {
		t.Fatal("changed target/version accepted")
	}
	for _, update := range []func(*model.DeploymentRequest){
		func(r *model.DeploymentRequest) { r.ApprovalID = "" },
		func(r *model.DeploymentRequest) { r.Operation = "rollback" },
		func(r *model.DeploymentRequest) { r.Operation = "shell" },
		func(r *model.DeploymentRequest) { r.ExpiresAt = now.Add(24 * time.Hour) },
		func(r *model.DeploymentRequest) { r.IssuedAt = now.Add(time.Minute) },
	} {
		invalid := request
		update(&invalid)
		signed, _ := Sign(private, invalid)
		if _, err := Verify(public, signed, now); err == nil {
			t.Fatal("invalid authorization accepted", invalid.Operation)
		}
	}
}

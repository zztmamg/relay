// Package deployment implements the resource-bound node publishing protocol.
// Task creation, planning, assignment and completion remain in Super-agent.
package deployment

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"time"

	"relay/internal/model"
)

const MaxAuthorization = 30 * time.Minute

// Only issued-at tolerates bounded host clock skew. The approval's absolute
// expiry remains strict; a late or expired action never receives a grace period.
const MaxIssuedAtSkew = time.Minute

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func Sign(key ed25519.PrivateKey, request model.DeploymentRequest) (model.DeploymentEnvelope, error) {
	if len(key) != ed25519.PrivateKeySize {
		return model.DeploymentEnvelope{}, errors.New("deployment signing key is unavailable")
	}
	body, err := json.Marshal(request)
	if err != nil {
		return model.DeploymentEnvelope{}, err
	}
	return model.DeploymentEnvelope{Payload: body, Signature: ed25519.Sign(key, body)}, nil
}

func Verify(key ed25519.PublicKey, envelope model.DeploymentEnvelope, now time.Time) (model.DeploymentRequest, error) {
	var request model.DeploymentRequest
	if len(key) != ed25519.PublicKeySize || len(envelope.Payload) > 65536 || !ed25519.Verify(key, envelope.Payload, envelope.Signature) {
		return request, errors.New("deployment request signature is invalid")
	}
	decoder := json.NewDecoder(bytes.NewReader(envelope.Payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return request, errors.New("invalid deployment request")
	}
	var trailing any
	if decoder.Decode(&trailing) != io.EOF {
		return request, errors.New("deployment request has trailing data")
	}
	if request.IssuedAt.After(now.Add(MaxIssuedAtSkew)) || !request.ExpiresAt.After(now) || request.ExpiresAt.Sub(request.IssuedAt) > MaxAuthorization || !request.ExpiresAt.After(request.IssuedAt) {
		return request, errors.New("deployment authorization expired or has an invalid lifetime")
	}
	if !identifier.MatchString(request.ResourceID) || !identifier.MatchString(request.DeploymentID) || request.DeploymentID == "current" || request.ResourceRevision < 1 {
		return request, errors.New("invalid deployment binding")
	}
	switch request.Operation {
	case "inspect", "read", "stage", "migrate", "switch", "health", "rollback", "reconcile", "revoke":
	default:
		return request, errors.New("unsupported deployment operation")
	}
	if request.Operation == "stage" {
		if !identifier.MatchString(request.TicketID) || request.PlanVersion < 1 || request.PipelineVersion == "" || request.SourceRevision == "" {
			return request, errors.New("staging requires the approved task and exact source/pipeline version")
		}
	} else if request.Operation != "inspect" && request.Operation != "reconcile" && request.Operation != "read" {
		if !identifier.MatchString(request.ApprovalID) {
			return request, errors.New("protected deployment action requires a concrete approval")
		}
		if request.Operation == "rollback" && !request.AllowRollback {
			return request, errors.New("rollback is outside this authorization")
		}
	}
	return request, nil
}

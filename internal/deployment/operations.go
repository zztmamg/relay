//go:build linux || darwin

package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"relay/internal/model"
)

func currentRelease(resource NodeResource) (string, error) {
	path, err := os.Readlink(filepath.Join(resource.ReleaseRoot, "current"))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("current release must be a publishing-owned symbolic link")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(resource.ReleaseRoot, path)
	}
	if filepath.Dir(filepath.Clean(path)) != resource.ReleaseRoot || !identifier.MatchString(filepath.Base(path)) || filepath.Base(path) == "current" {
		return "", errors.New("current release points outside the registered release root")
	}
	if err := ownedDirectory(path); err != nil {
		return "", err
	}
	return filepath.Base(path), nil
}

func selectRelease(resource NodeResource, id string) error {
	if !identifier.MatchString(id) || id == "current" {
		return errors.New("invalid release")
	}
	path := filepath.Join(resource.ReleaseRoot, id)
	if err := ownedDirectory(path); err != nil {
		return err
	}
	link, err := os.CreateTemp(resource.ReleaseRoot, ".release-link-")
	if err != nil {
		return err
	}
	name := link.Name()
	link.Close()
	defer os.Remove(name)
	if err := os.Remove(name); err != nil {
		return err
	}
	if err := os.Symlink(path, name); err != nil {
		return err
	}
	if err := os.Rename(name, filepath.Join(resource.ReleaseRoot, "current")); err != nil {
		return err
	}
	return syncDirectory(resource.ReleaseRoot)
}

func readRecord(path string, target any) error {
	body, err := privateFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, target)
}

func (n *Node) loadCandidate(dir string, request model.DeploymentRequest) (model.DeploymentManifest, json.RawMessage, error) {
	var manifest model.DeploymentManifest
	var service json.RawMessage
	if err := readRecord(filepath.Join(dir, request.DeploymentID+".manifest.json"), &manifest); err != nil {
		return manifest, service, errors.New("immutable deployment manifest is missing")
	}
	if manifest.ID != request.DeploymentID || manifest.ResourceID != request.ResourceID || manifest.ResourceRevision != request.ResourceRevision || manifest.NodeID != n.config.NodeID {
		return manifest, service, errors.New("deployment manifest does not match the requested resource version")
	}
	if err := readRecord(filepath.Join(dir, request.DeploymentID+".service.json"), &service); err != nil {
		return manifest, service, errors.New("staged service definition is missing")
	}
	return manifest, service, nil
}

type environmentOwner struct {
	DeploymentID string `json:"deployment_id"`
}

func reserveEnvironment(dir, id string) error {
	var owner environmentOwner
	err := readRecord(filepath.Join(dir, "active.json"), &owner)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if owner.DeploymentID != "" && owner.DeploymentID != id {
		return errors.New("another deployment owns this environment; reconcile it first")
	}
	return durableWrite(filepath.Join(dir, "active.json"), environmentOwner{DeploymentID: id})
}

func releaseEnvironment(dir, id string) error {
	var owner environmentOwner
	err := readRecord(filepath.Join(dir, "active.json"), &owner)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if owner.DeploymentID != id {
		return nil
	}
	if err := os.Remove(filepath.Join(dir, "active.json")); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func revokedPath(dir string, request model.DeploymentRequest) string {
	return filepath.Join(dir, request.DeploymentID+"."+request.ApprovalID+".revoked.json")
}

func operationContext(ctx context.Context, dir string, request model.DeploymentRequest) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithDeadline(ctx, request.ExpiresAt)
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := os.Stat(revokedPath(dir, request)); err == nil || !os.IsNotExist(err) {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, cancel
}

// Execute persists each side-effect boundary under the existing OS resource
// lock. It is an operation receipt, not a second task queue or Agent loop.
func (n *Node) Execute(ctx context.Context, envelope model.DeploymentEnvelope) (model.DeploymentReply, error) {
	request, err := Verify(n.config.PublicKey, envelope, time.Now().UTC())
	if err != nil {
		return model.DeploymentReply{}, err
	}
	if request.Operation == "stage" {
		manifest, err := n.Stage(ctx, envelope)
		if err != nil {
			return model.DeploymentReply{}, err
		}
		return model.DeploymentReply{Manifest: &manifest}, nil
	}
	resource, err := n.resource(request)
	if err != nil {
		return model.DeploymentReply{}, err
	}
	if request.Operation == "read" {
		return n.readCandidate(resource, request)
	}
	if request.Operation == "revoke" {
		dir := filepath.Join(n.config.StateDir, request.ResourceID)
		// Independent of operation.lock so a live migration can see revocation.
		if err := durableWrite(revokedPath(dir, request), request); err != nil {
			return model.DeploymentReply{}, err
		}
		return model.DeploymentReply{Receipt: &model.DeploymentReceipt{ID: request.DeploymentID, ResourceID: request.ResourceID, ApprovalID: request.ApprovalID, State: "revocation_recorded", UpdatedAt: time.Now().UTC()}}, nil
	}
	dir, unlock, err := n.lock(request.ResourceID)
	if err != nil {
		return model.DeploymentReply{}, err
	}
	defer unlock()
	manifest, service, err := n.loadCandidate(dir, request)
	if err != nil {
		return model.DeploymentReply{}, err
	}
	receipt := model.DeploymentReceipt{ID: manifest.ID, ResourceID: manifest.ResourceID, State: "prepared", MigrationVersion: -1}
	receiptPath := filepath.Join(dir, manifest.ID+".receipt.json")
	if err := readRecord(receiptPath, &receipt); err != nil && !os.IsNotExist(err) {
		return model.DeploymentReply{}, err
	}
	reply := model.DeploymentReply{Manifest: &manifest, Receipt: &receipt}
	if request.Operation == "inspect" || request.Operation == "reconcile" {
		if receipt.State == "running" {
			receipt.State = "unknown"
			receipt.Error = "prior helper ended without a final receipt; inspect the actual operation"
		}
		observeErr := n.observe(ctx, dir, resource, manifest, &receipt)
		if observeErr != nil {
			receipt.Error = observeErr.Error()
			receipt.State = "unknown"
		}
		if request.Operation == "reconcile" && observeErr == nil {
			reconcileReceipt(manifest, &receipt)
		}
		receipt.UpdatedAt = time.Now().UTC()
		if err := durableWrite(receiptPath, receipt); err != nil {
			return reply, err
		}
		if receipt.State == "succeeded" || receipt.State == "rolled_back" {
			return reply, releaseEnvironment(dir, manifest.ID)
		}
		return reply, nil
	}
	if receipt.ApprovalID != "" && receipt.ApprovalID != request.ApprovalID {
		return reply, errors.New("deployment has already used another approval")
	}
	if _, err := os.Stat(revokedPath(dir, request)); err == nil || !os.IsNotExist(err) {
		return reply, errors.New("deployment approval was revoked or cannot be verified")
	}
	// A duplicate phase returns its durable outcome and never repeats a command.
	for _, step := range receipt.Steps {
		if step.Operation == request.Operation {
			if step.State == "running" {
				receipt.State = "unknown"
				receipt.Error = "prior action was interrupted; reconcile the node before continuing"
			}
			return reply, nil
		}
	}
	if receipt.State == "succeeded" || receipt.State == "rolled_back" {
		return reply, errors.New("deployment already reached its terminal result")
	}
	if receipt.State == "unknown" || receipt.State == "failed" {
		if request.Operation != "rollback" {
			return reply, errors.New("prior action requires reconciliation or an explicitly authorized rollback")
		}
	}
	ctx, cancel := operationContext(ctx, dir, request)
	defer cancel()
	if err := n.precondition(ctx, dir, resource, manifest, service, request, &receipt); err != nil {
		return reply, err
	}
	if err := ctx.Err(); err != nil {
		return reply, errors.New("deployment authorization ended before execution")
	}
	if err := reserveEnvironment(dir, manifest.ID); err != nil {
		return reply, err
	}
	receipt.ApprovalID, receipt.Phase, receipt.State = request.ApprovalID, request.Operation, "running"
	receipt.Error = ""
	receipt.Steps = append(receipt.Steps, model.DeploymentStep{Operation: request.Operation, State: "running", StartedAt: time.Now().UTC()})
	receipt.UpdatedAt = time.Now().UTC()
	if err := durableWrite(receiptPath, receipt); err != nil {
		return reply, err
	}
	var runErr error
	switch request.Operation {
	case "migrate":
		_, runErr = applyMigrations(ctx, resource, manifest, request.ExpiresAt)
	case "switch", "rollback":
		target, definition := manifest.ID, service
		if request.Operation == "rollback" {
			target = manifest.PreviousRelease
			runErr = readRecord(filepath.Join(dir, target+".service.json"), &definition)
		}
		if runErr == nil {
			runErr = selectRelease(resource, target)
		}
		if runErr == nil {
			runErr = n.services.switchTo(ctx, resource, filepath.Join(resource.ReleaseRoot, target), definition)
		}
	case "health":
		// The observation below performs the owner-registered GET and verifies
		// the running process/container belongs to this exact release.
		runErr = n.waitForHealth(ctx, dir, resource, manifest, &receipt)
	default:
		runErr = errors.New("unsupported protected action")
	}
	if request.Operation == "rollback" && runErr == nil {
		runErr = n.waitForHealth(ctx, dir, resource, manifest, &receipt)
	}
	checkCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	observeErr := n.observe(checkCtx, dir, resource, manifest, &receipt)
	step := &receipt.Steps[len(receipt.Steps)-1]
	step.EndedAt = time.Now().UTC()
	if runErr != nil || ctx.Err() != nil || observeErr != nil {
		receipt.State, step.State = "unknown", "unknown"
		receipt.Error = "action did not establish a known result; reconcile the node before continuing"
	} else {
		switch request.Operation {
		case "migrate":
			if receipt.MigrationDirty || receipt.MigrationVersion != int(manifest.MigrationTo) {
				receipt.State = "unknown"
			} else {
				receipt.State = "migrated"
			}
		case "switch":
			receipt.State = "switched"
		case "health", "rollback":
			if receipt.Service.Active && receipt.Service.Health == "healthy" && !receipt.MigrationDirty {
				if request.Operation == "rollback" {
					receipt.State = "rolled_back"
				} else {
					receipt.State = "succeeded"
				}
			} else {
				receipt.State = "failed"
				receipt.Error = "registered release health check failed"
			}
		}
		step.State = "succeeded"
		if receipt.State == "unknown" || receipt.State == "failed" {
			step.State = receipt.State
		}
	}
	step.Error = receipt.Error
	receipt.UpdatedAt = time.Now().UTC()
	if err := durableWrite(receiptPath, receipt); err != nil {
		return reply, err
	}
	if receipt.State == "succeeded" || receipt.State == "rolled_back" {
		return reply, releaseEnvironment(dir, manifest.ID)
	}
	return reply, nil
}

func (n *Node) readCandidate(resource NodeResource, request model.DeploymentRequest) (model.DeploymentReply, error) {
	if !safeRelative(request.Path) || request.Offset < 0 {
		return model.DeploymentReply{}, errors.New("invalid candidate file path or offset")
	}
	manifest, _, err := n.loadCandidate(filepath.Join(n.config.StateDir, request.ResourceID), request)
	if err != nil {
		return model.DeploymentReply{}, err
	}
	var size int64 = -1
	for _, file := range manifest.Files {
		if file.Path == request.Path {
			size = file.Size
			break
		}
	}
	if size < 0 || request.Offset > size {
		return model.DeploymentReply{}, errors.New("file is not part of this immutable candidate")
	}
	root, err := os.OpenRoot(filepath.Join(resource.ReleaseRoot, request.DeploymentID))
	if err != nil {
		return model.DeploymentReply{}, err
	}
	defer root.Close()
	file, err := root.Open(request.Path)
	if err != nil {
		return model.DeploymentReply{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return model.DeploymentReply{}, errors.New("candidate file is no longer the staged regular file")
	}
	if _, err := file.Seek(request.Offset, io.SeekStart); err != nil {
		return model.DeploymentReply{}, err
	}
	body, err := io.ReadAll(io.LimitReader(file, 65536))
	if err != nil {
		return model.DeploymentReply{}, err
	}
	content := &model.DeploymentFileContent{Path: request.Path, Size: size, Offset: request.Offset, Data: body}
	if next := request.Offset + int64(len(body)); next < size {
		content.NextOffset = &next
	}
	return model.DeploymentReply{Manifest: &manifest, File: content}, nil
}

func (n *Node) waitForHealth(ctx context.Context, dir string, resource NodeResource, manifest model.DeploymentManifest, receipt *model.DeploymentReceipt) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		if err := n.observe(ctx, dir, resource, manifest, receipt); err != nil {
			return err
		}
		if receipt.Service.Active && receipt.Service.Health == "healthy" {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (n *Node) precondition(ctx context.Context, dir string, resource NodeResource, manifest model.DeploymentManifest, service json.RawMessage, request model.DeploymentRequest, receipt *model.DeploymentReceipt) error {
	current, err := currentRelease(resource)
	if err != nil {
		return err
	}
	if request.Operation == "health" {
		if current != manifest.ID || receipt.State != "switched" {
			return errors.New("health completion requires this deployment's recorded switch")
		}
		return n.services.check(ctx, resource, filepath.Join(resource.ReleaseRoot, manifest.ID), service)
	}
	if request.Operation == "rollback" {
		if manifest.PreviousRelease == "" || current != manifest.ID {
			return errors.New("rollback requires the approved previous release and the current candidate")
		}
		var previous json.RawMessage
		if err := readRecord(filepath.Join(dir, manifest.PreviousRelease+".service.json"), &previous); err != nil {
			return errors.New("approved previous service definition is unavailable")
		}
		return n.services.check(ctx, resource, filepath.Join(resource.ReleaseRoot, manifest.PreviousRelease), previous)
	}
	if current != manifest.PreviousRelease {
		return errors.New("environment version changed since staging; prepare a new manifest")
	}
	if err := n.services.check(ctx, resource, filepath.Join(resource.ReleaseRoot, manifest.ID), service); err != nil {
		return err
	}
	if request.Operation == "migrate" && len(manifest.Migrations) == 0 {
		return errors.New("manifest contains no approved migrations")
	}
	if request.Operation == "switch" && len(manifest.Migrations) > 0 {
		state, err := inspectMigrations(ctx, resource)
		if err != nil || state.Dirty || state.Version != int(manifest.MigrationTo) || receipt.State != "migrated" {
			return errors.New("approved migration must establish its recorded clean target before switching")
		}
	}
	return nil
}

func (n *Node) observe(ctx context.Context, dir string, resource NodeResource, manifest model.DeploymentManifest, receipt *model.DeploymentReceipt) error {
	current, err := currentRelease(resource)
	if err != nil {
		return err
	}
	receipt.CurrentRelease = current
	if resource.MigrationDSNFile != "" {
		state, err := inspectMigrations(ctx, resource)
		if err != nil {
			return err
		}
		receipt.MigrationVersion, receipt.MigrationDirty = state.Version, state.Dirty
	}
	if current == "" {
		receipt.Service = model.DeploymentServiceStatus{State: "no-release", Health: "unknown", ObservedAt: time.Now().UTC()}
		return nil
	}
	var service json.RawMessage
	if err := readRecord(filepath.Join(dir, current+".service.json"), &service); err != nil {
		return errors.New("current service is outside the recorded releases")
	}
	if err := n.services.check(ctx, resource, filepath.Join(resource.ReleaseRoot, current), service); err != nil {
		return err
	}
	status, err := n.services.observe(ctx, resource, filepath.Join(resource.ReleaseRoot, current), service)
	if err != nil {
		return err
	}
	receipt.Service = status
	return nil
}

func reconcileReceipt(manifest model.DeploymentManifest, receipt *model.DeploymentReceipt) {
	if len(receipt.Steps) == 0 {
		return
	}
	step := &receipt.Steps[len(receipt.Steps)-1]
	if receipt.MigrationDirty {
		receipt.State = "unknown"
		return
	}
	switch step.Operation {
	case "migrate":
		if receipt.MigrationVersion != int(manifest.MigrationTo) {
			return
		}
		receipt.State = "migrated"
	case "switch", "health":
		if receipt.CurrentRelease != manifest.ID || !receipt.Service.Active || receipt.Service.Health != "healthy" {
			return
		}
		receipt.State = "succeeded"
	case "rollback":
		if receipt.CurrentRelease != manifest.PreviousRelease || !receipt.Service.Active || receipt.Service.Health != "healthy" {
			return
		}
		receipt.State = "rolled_back"
	default:
		return
	}
	receipt.Error, step.Error, step.State, step.EndedAt = "", "", "succeeded", time.Now().UTC()
}

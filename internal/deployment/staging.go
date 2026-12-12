//go:build linux || darwin

package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"relay/internal/localconfig"
	"relay/internal/model"
)

var regexpUnit = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]*\.service$`)

func containsPath(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func safeRelative(path string) bool {
	return path != "" && path != "." && filepath.IsLocal(path) && filepath.Clean(path) == path && !strings.ContainsRune(path, 0)
}

type Node struct {
	config   NodeConfig
	services serviceManager
}

func NewNode(config NodeConfig) (*Node, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	return &Node{config: config, services: systemServices{}}, nil
}

func (n *Node) resource(request model.DeploymentRequest) (NodeResource, error) {
	for _, resource := range n.config.Resources {
		if resource.Binding.ID == request.ResourceID {
			readOrRevoke := request.Operation == "inspect" || request.Operation == "reconcile" || request.Operation == "revoke" || request.Operation == "read"
			if (!resource.Binding.Enabled && !readOrRevoke) || resource.Binding.Revision != request.ResourceRevision {
				return resource, errors.New("deployment resource was disabled or its version changed")
			}
			return resource, nil
		}
	}
	return NodeResource{}, errors.New("deployment resource is not registered on this node")
}

func (n *Node) lock(resourceID string) (string, func(), error) {
	dir := filepath.Join(n.config.StateDir, resourceID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", nil, err
	}
	file, err := os.OpenFile(filepath.Join(dir, "operation.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		return "", nil, errors.New("deployment environment is handling another operation")
	}
	return dir, func() { _ = unix.Flock(int(file.Fd()), unix.LOCK_UN); _ = file.Close() }, nil
}

func (n *Node) Stage(ctx context.Context, envelope model.DeploymentEnvelope) (model.DeploymentManifest, error) {
	request, err := Verify(n.config.PublicKey, envelope, time.Now().UTC())
	if err != nil {
		return model.DeploymentManifest{}, err
	}
	if request.Operation != "stage" {
		return model.DeploymentManifest{}, errors.New("expected a staging authorization")
	}
	resource, err := n.resource(request)
	if err != nil {
		return model.DeploymentManifest{}, err
	}
	dir, unlock, err := n.lock(request.ResourceID)
	if err != nil {
		return model.DeploymentManifest{}, err
	}
	defer unlock()
	manifestPath := filepath.Join(dir, request.DeploymentID+".manifest.json")
	var manifest model.DeploymentManifest
	if body, err := os.ReadFile(manifestPath); err == nil {
		if err := json.Unmarshal(body, &manifest); err != nil {
			return manifest, err
		}
		if manifest.TicketID != request.TicketID || manifest.PlanVersion != request.PlanVersion || manifest.SourceDirectory != request.SourceDirectory || manifest.SourceRevision != request.SourceRevision || manifest.PipelineVersion != request.PipelineVersion || manifest.ResourceRevision != request.ResourceRevision || manifest.MigrationDirectory != request.MigrationDirectory {
			return manifest, errors.New("deployment ID was already staged with different inputs")
		}
		return manifest, nil
	} else if !os.IsNotExist(err) {
		return manifest, err
	}
	canonicalRoot, err := filepath.EvalSymlinks(resource.SourceRoot)
	if err != nil {
		return manifest, err
	}
	if canonicalRoot != resource.SourceRoot {
		return manifest, errors.New("registered source root changed or is not canonical")
	}
	canonicalSource, err := filepath.EvalSymlinks(request.SourceDirectory)
	if err != nil {
		return manifest, err
	}
	if !filepath.IsAbs(request.SourceDirectory) || !containsPath(canonicalRoot, canonicalSource) {
		return manifest, errors.New("candidate source is outside the registered development directory")
	}
	targetPath := filepath.Join(resource.ReleaseRoot, request.DeploymentID)
	if err := os.Mkdir(targetPath, 0700); err != nil {
		return manifest, errors.New("candidate directory already exists or cannot be created; inspect an incomplete staging operation")
	}
	// A failed stage keeps its unique candidate for inspection, never reuses or
	// overwrites it on retry. No app/unit/DB operation occurs during staging.
	target, err := os.OpenRoot(targetPath)
	if err != nil {
		return manifest, err
	}
	defer target.Close()
	manifest = model.DeploymentManifest{ID: request.DeploymentID, ResourceID: request.ResourceID, ResourceRevision: request.ResourceRevision,
		ProjectID: resource.Binding.ProjectID, NodeID: n.config.NodeID, TicketID: request.TicketID, PlanVersion: request.PlanVersion,
		PipelineVersion: request.PipelineVersion, SourceRevision: request.SourceRevision, SourceDirectory: request.SourceDirectory, MigrationFrom: -1, CreatedAt: time.Now().UTC()}
	manifest.PreviousRelease, err = currentRelease(resource)
	if err != nil {
		return manifest, err
	}
	stageCtx, cancel := context.WithDeadline(ctx, request.ExpiresAt)
	defer cancel()
	manifest.Files, err = copyCandidate(stageCtx, resource.DeveloperUID, canonicalSource, target)
	if err != nil {
		return manifest, err
	}
	if len(manifest.Files) == 0 {
		return manifest, errors.New("empty candidate")
	}
	sort.Slice(manifest.Files, func(i, j int) bool { return manifest.Files[i].Path < manifest.Files[j].Path })
	if err := prepareMigrations(stageCtx, resource, target, request.MigrationDirectory, &manifest); err != nil {
		return manifest, err
	}
	// The unprivileged Compose parser needs read access to the sealed files.
	// Ownership and file modes still prevent development writes.
	if err := target.Chmod(".", 0755); err != nil {
		return manifest, err
	}
	var service json.RawMessage
	manifest.ServicePlan, service, err = n.services.prepare(stageCtx, resource, targetPath)
	if err != nil {
		return manifest, err
	}
	if resource.Binding.Kind == "compose" {
		var snapshot serviceSnapshot
		if err := json.Unmarshal(service, &snapshot); err != nil {
			return manifest, err
		}
		file, err := target.OpenFile(".relay-deployment-compose.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0444)
		if err != nil {
			return manifest, err
		}
		_, writeErr := file.Write(snapshot.Compose)
		if writeErr == nil {
			writeErr = file.Sync()
		}
		closeErr := file.Close()
		if writeErr != nil {
			return manifest, writeErr
		}
		if closeErr != nil {
			return manifest, closeErr
		}
	}
	if err := durableWrite(filepath.Join(dir, request.DeploymentID+".service.json"), service); err != nil {
		return manifest, err
	}
	if err := target.Chmod(".", 0555); err != nil {
		return manifest, err
	}
	if err := durableWrite(manifestPath, manifest); err != nil {
		return manifest, err
	}
	return manifest, nil
}

func durableWrite(path string, value any) error {
	if err := localconfig.WritePrivate(path, value); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

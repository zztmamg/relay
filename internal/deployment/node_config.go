//go:build linux || darwin

package deployment

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"relay/internal/model"
)

// NodeResource is installed by the resource owner under the publishing
// identity. Neither model arguments nor public resource APIs set these paths.
type NodeResource struct {
	Binding            model.DeploymentResource `json:"binding"`
	SourceRoot         string                   `json:"source_root"`
	ReleaseRoot        string                   `json:"release_root"`
	DeveloperUID       int                      `json:"developer_uid"`
	ApplicationUser    string                   `json:"application_user"`
	SystemdUnit        string                   `json:"systemd_unit,omitempty"`
	ComposeProject     string                   `json:"compose_project,omitempty"`
	ComposeFile        string                   `json:"compose_file,omitempty"`
	ComposeBindRoots   []string                 `json:"compose_bind_roots,omitempty"`
	ComposeSecretFiles []string                 `json:"compose_secret_files,omitempty"`
	HealthURL          string                   `json:"health_url"`
	HealthText         string                   `json:"health_text,omitempty"`
	MigrationDSNFile   string                   `json:"migration_dsn_file,omitempty"`
	MigrationSchema    string                   `json:"migration_schema,omitempty"`
	MigrationTable     string                   `json:"migration_table,omitempty"`
	ApplicationDBUser  string                   `json:"application_db_user,omitempty"`
	QueryDBUser        string                   `json:"query_db_user,omitempty"`
}

type NodeConfig struct {
	NodeID    string            `json:"node_id"`
	StateDir  string            `json:"state_dir"`
	PublicKey ed25519.PublicKey `json:"public_key"`
	Resources []NodeResource    `json:"resources"`
}

func privateFile(path string) ([]byte, error) {
	if err := protectedParents(path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || int(stat.Uid) != os.Geteuid() {
		return nil, errors.New("deployment private file must be owned by the publishing identity with mode 0600")
	}
	return os.ReadFile(path)
}

// A protected leaf under a development-writable parent can be replaced. A
// root-owned child under a root-owned sticky /tmp is protected from that swap.
func protectedParents(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("protected path must be clean and absolute")
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() || (int(stat.Uid) != os.Geteuid() && stat.Uid != 0) || (info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0) {
			return errors.New("protected path has a replaceable parent")
		}
		if dir == "/" {
			return nil
		}
	}
}

func LoadNodeConfig(path string) (NodeConfig, error) {
	var config NodeConfig
	body, err := privateFile(path)
	if err != nil {
		return config, err
	}
	if err := json.Unmarshal(body, &config); err != nil {
		return config, errors.New("invalid deployment node configuration")
	}
	return config, config.validate()
}

func ownedDirectory(path string) error {
	if err := protectedParents(path); err != nil {
		return err
	}
	if !filepath.IsAbs(path) {
		return errors.New("publishing directory must be absolute")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm()&0022 != 0 || int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("publishing directory must be owned and writable only by the publishing identity: %s", path)
	}
	return nil
}

func (c NodeConfig) validate() error {
	if os.Geteuid() != 0 {
		return errors.New("protected system publishing requires the dedicated privileged helper identity")
	}
	if !identifier.MatchString(c.NodeID) || len(c.PublicKey) != ed25519.PublicKeySize {
		return errors.New("invalid node identity or verification key")
	}
	if err := ownedDirectory(c.StateDir); err != nil {
		return err
	}
	ids := map[string]bool{}
	targets := map[string]bool{}
	protected := []string{c.StateDir}
	for _, resource := range c.Resources {
		binding := resource.Binding
		if !identifier.MatchString(binding.ID) || ids[binding.ID] || !identifier.MatchString(binding.ProjectID) || binding.NodeID != c.NodeID || binding.Revision < 1 {
			return errors.New("invalid or duplicate deployment resource binding")
		}
		ids[binding.ID] = true
		if resource.DeveloperUID < 0 {
			return errors.New("development identity must be a valid UID (default root)")
		}
		if _, err := user.LookupId(strconv.Itoa(resource.DeveloperUID)); err != nil {
			return errors.New("development identity does not exist")
		}
		if !filepath.IsAbs(resource.SourceRoot) || filepath.Clean(resource.SourceRoot) == "/" || resource.ApplicationUser == "" || resource.ApplicationUser == "root" {
			return errors.New("resource requires an explicit source root and unprivileged application identity")
		}
		application, err := user.Lookup(resource.ApplicationUser)
		if err != nil {
			return errors.New("application identity does not exist")
		}
		applicationUID, err := strconv.Atoi(application.Uid)
		if err != nil || applicationUID == 0 || applicationUID == resource.DeveloperUID {
			return errors.New("application identity must be non-root and differ from development identity")
		}
		if err := unprivilegedGroups(application); err != nil {
			return err
		}
		if err := ownedDirectory(resource.ReleaseRoot); err != nil {
			return err
		}
		for _, root := range protected {
			if containsPath(root, resource.ReleaseRoot) || containsPath(resource.ReleaseRoot, root) {
				return errors.New("deployment resources must have independent protected roots")
			}
		}
		protected = append(protected, resource.ReleaseRoot)
		if resource.HealthURL != "" {
			u, err := url.Parse(resource.HealthURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Fragment != "" {
				return errors.New("health check requires an owner-registered HTTP endpoint")
			}
		}
		for _, root := range resource.ComposeBindRoots {
			if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" || strings.Contains(root, "docker.sock") || containsPath(root, c.StateDir) || containsPath(root, resource.SourceRoot) {
				return errors.New("invalid registered Compose mount root")
			}
			for _, system := range []string{"/proc", "/sys", "/dev", "/run", "/var/run", "/var/lib/docker", "/etc", "/root"} {
				if containsPath(root, system) || containsPath(system, root) {
					return errors.New("Compose application data cannot mount system administration paths")
				}
			}
		}
		for _, path := range resource.ComposeSecretFiles {
			if containsPath(resource.SourceRoot, path) || protectedServiceFile(path) != nil {
				return errors.New("Compose secret file must be an owner-protected registered reference")
			}
		}
		if containsPath(resource.SourceRoot, resource.ReleaseRoot) || containsPath(resource.ReleaseRoot, resource.SourceRoot) || containsPath(resource.SourceRoot, c.StateDir) {
			return errors.New("publishing and development roots must be separate")
		}
		switch binding.Kind {
		case "systemd":
			if !regexpUnit.MatchString(resource.SystemdUnit) {
				return errors.New("systemd resource requires an exact service unit")
			}
			if targets["systemd:"+resource.SystemdUnit] {
				return errors.New("systemd unit belongs to another resource")
			}
			targets["systemd:"+resource.SystemdUnit] = true
		case "compose":
			if !identifier.MatchString(resource.ComposeProject) || !safeRelative(resource.ComposeFile) {
				return errors.New("Compose resource requires an exact project and relative definition file")
			}
			if targets["compose:"+resource.ComposeProject] {
				return errors.New("Compose project belongs to another resource")
			}
			targets["compose:"+resource.ComposeProject] = true
		default:
			return errors.New("unsupported deployment resource kind")
		}
	}
	return nil
}

func unprivilegedGroups(identity *user.User) error {
	ids, err := identity.GroupIds()
	if err != nil {
		return err
	}
	for _, id := range ids {
		group, err := user.LookupGroupId(id)
		if err != nil {
			return errors.New("cannot verify execution identity groups")
		}
		switch group.Name {
		case "root", "sudo", "wheel", "admin", "docker", "lxd", "incus-admin":
			return errors.New("execution identity has system administration groups")
		}
	}
	return nil
}

func protectedServiceFile(path string) error {
	if err := protectedParents(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return errors.New("service reference is not owner-protected")
	}
	return nil
}

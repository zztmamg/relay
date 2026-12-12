//go:build linux || darwin

package deployment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"relay/internal/model"
)

// The service manager is deliberately separate from DSH background jobs. No
// caller-provided command or shell is accepted by this adapter.
type serviceManager interface {
	prepare(context.Context, NodeResource, string) (json.RawMessage, json.RawMessage, error)
	check(context.Context, NodeResource, string, json.RawMessage) error
	switchTo(context.Context, NodeResource, string, json.RawMessage) error
	observe(context.Context, NodeResource, string, json.RawMessage) (model.DeploymentServiceStatus, error)
}

type systemServices struct{}

func serviceCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return serviceCommandAs(ctx, 0, name, args...)
}

func serviceCommandAs(ctx context.Context, uid int, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// SSH may start the helper in /root, which the parsing identity cannot
	// stat. All resource paths below are absolute and Compose has an explicit
	// project directory, so no caller working directory is inherited.
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "HOME=/root", "SYSTEMD_COLORS=0", "SYSTEMD_PAGER=cat"}
	if uid != 0 {
		identity, err := user.LookupId(strconv.Itoa(uid))
		if err != nil {
			return nil, err
		}
		gid, err := strconv.ParseUint(identity.Gid, 10, 32)
		if err != nil {
			return nil, err
		}
		ids, err := identity.GroupIds()
		if err != nil {
			return nil, err
		}
		var groups []uint32
		for _, id := range ids {
			value, err := strconv.ParseUint(id, 10, 32)
			if err != nil {
				return nil, err
			}
			groups = append(groups, uint32(value))
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups}}
		cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "HOME=" + identity.HomeDir}
	}
	var output limitedOutput
	cmd.Stdout = &output
	// Unit arguments, application logs and database credentials must not leak
	// into a public error. The resource owner can inspect them on the node.
	if err := cmd.Run(); err != nil {
		return nil, errors.New("registered service command failed or was interrupted")
	}
	return output.Bytes(), nil
}

func systemdProperties(ctx context.Context, resource NodeResource, properties string) (map[string]string, error) {
	body, err := serviceCommand(ctx, "/usr/bin/systemctl", "show", "--no-pager", "--property="+properties, "--", resource.SystemdUnit)
	if err != nil {
		return nil, err
	}
	result := map[string]string{}
	for _, line := range strings.Split(string(body), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			result[key] = value
		}
	}
	return result, nil
}

type serviceSnapshot struct {
	UnitFiles  map[string]string `json:"unit_files,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
	Compose    json.RawMessage   `json:"compose,omitempty"`
}

func systemdDefinition(ctx context.Context, resource NodeResource) (serviceSnapshot, error) {
	properties, err := systemdProperties(ctx, resource, "LoadState,User,Group,WorkingDirectory,PermissionsStartOnly,FragmentPath,DropInPaths,NoNewPrivileges,DynamicUser")
	if err != nil {
		return serviceSnapshot{}, err
	}
	if properties["LoadState"] != "loaded" || properties["User"] != resource.ApplicationUser || properties["WorkingDirectory"] != filepath.Join(resource.ReleaseRoot, "current") || properties["PermissionsStartOnly"] == "yes" || properties["DynamicUser"] == "yes" || properties["NoNewPrivileges"] != "yes" {
		return serviceSnapshot{}, errors.New("systemd unit must use the registered application identity and current release directory")
	}
	files := map[string]string{}
	paths := append([]string{properties["FragmentPath"]}, strings.Fields(properties["DropInPaths"])...)
	for _, path := range paths {
		if err := protectedParents(path); err != nil {
			return serviceSnapshot{}, err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return serviceSnapshot{}, err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.Mode().IsRegular() || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 || info.Size() > 1<<20 {
			return serviceSnapshot{}, errors.New("systemd definition is not protected by the resource owner")
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return serviceSnapshot{}, err
		}
		for _, line := range strings.Split(string(body), "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
			prefix := strings.TrimLeft(value, " -:@")
			if ok && strings.HasPrefix(key, "Exec") && (strings.HasPrefix(prefix, "+") || strings.HasPrefix(prefix, "!")) {
				return serviceSnapshot{}, errors.New("systemd executable privilege overrides are outside the registered application identity")
			}
			if ok && strings.HasPrefix(key, "Exec") && strings.Contains(value, resource.SourceRoot) {
				return serviceSnapshot{}, errors.New("systemd command depends on the mutable development directory")
			}
		}
		files[path] = string(body)
	}
	return serviceSnapshot{UnitFiles: files, Properties: properties}, nil
}

func (systemServices) prepare(ctx context.Context, resource NodeResource, candidate string) (json.RawMessage, json.RawMessage, error) {
	if resource.HealthURL == "" {
		return nil, nil, errors.New("register a concrete service health endpoint before staging a deployment")
	}
	var snapshot serviceSnapshot
	var err error
	if resource.Binding.Kind == "systemd" {
		snapshot, err = systemdDefinition(ctx, resource)
	} else {
		snapshot.Compose, err = composeDefinition(ctx, resource, candidate)
	}
	if err != nil {
		return nil, nil, err
	}
	private, err := json.Marshal(snapshot)
	if err != nil {
		return nil, nil, err
	}
	// Raw unit content can contain inline secrets. Keep it in protected node
	// state; the public approval shows identity, target and registered checks.
	publicHealth, _ := url.Parse(resource.HealthURL)
	publicHealth.RawQuery, publicHealth.Fragment, publicHealth.ForceQuery = "", "", false
	plan, err := json.Marshal(map[string]any{"kind": resource.Binding.Kind, "systemd_unit": resource.SystemdUnit, "compose_project": resource.ComposeProject, "application_user": resource.ApplicationUser, "release_root": resource.ReleaseRoot, "health_url": publicHealth.String(), "health_text": resource.HealthText, "compose": snapshot.Compose, "switch_requires_restart": true})
	return plan, private, err
}

func (systemServices) check(ctx context.Context, resource NodeResource, candidate string, saved json.RawMessage) error {
	var snapshot serviceSnapshot
	if err := json.Unmarshal(saved, &snapshot); err != nil {
		return errors.New("staged service definition is missing")
	}
	if resource.Binding.Kind == "compose" {
		actual, err := composeDefinition(ctx, resource, candidate)
		if err != nil {
			return err
		}
		if !equalJSON(actual, snapshot.Compose) {
			return errors.New("Compose definition changed after staging")
		}
		return nil
	}
	actual, err := systemdDefinition(ctx, resource)
	if err != nil {
		return err
	}
	left, _ := json.Marshal(actual)
	right, _ := json.Marshal(snapshot)
	if !bytes.Equal(left, right) {
		return errors.New("systemd definition changed after staging; prepare a new candidate and approval")
	}
	return nil
}

func equalJSON(left, right []byte) bool {
	var a, b any
	if json.Unmarshal(left, &a) != nil || json.Unmarshal(right, &b) != nil {
		return false
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func (systemServices) switchTo(ctx context.Context, resource NodeResource, candidate string, saved json.RawMessage) error {
	if resource.Binding.Kind == "systemd" {
		_, err := serviceCommand(ctx, "/usr/bin/systemctl", "restart", "--", resource.SystemdUnit)
		return err
	}
	config, err := resolvedComposeFile(resource, candidate, saved)
	if err != nil {
		return err
	}
	_, err = serviceCommand(ctx, "/usr/bin/docker", append(composeArguments(resource, candidate, config), "up", "--detach", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "60")...)
	return err
}

func checkHealth(ctx context.Context, resource NodeResource) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, resource.HealthURL, nil)
	if err != nil {
		return "unknown"
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return "unhealthy"
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 65537))
	if err != nil || len(body) > 65536 || response.StatusCode < 200 || response.StatusCode >= 300 || (resource.HealthText != "" && !strings.Contains(string(body), resource.HealthText)) {
		return "unhealthy"
	}
	return "healthy"
}

func (systemServices) observe(ctx context.Context, resource NodeResource, candidate string, saved json.RawMessage) (model.DeploymentServiceStatus, error) {
	status := model.DeploymentServiceStatus{ObservedAt: time.Now().UTC(), Health: "unknown", State: "unknown"}
	if resource.Binding.Kind == "compose" {
		return composeStatus(ctx, resource, candidate, saved)
	}
	properties, err := systemdProperties(ctx, resource, "ActiveState,SubState,MainPID,InvocationID")
	if err != nil {
		return status, err
	}
	status.State = properties["ActiveState"] + "/" + properties["SubState"]
	status.MainPID, _ = strconv.Atoi(properties["MainPID"])
	status.InvocationID = properties["InvocationID"]
	status.Active = properties["ActiveState"] == "active" && status.MainPID > 0
	if status.Active {
		cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", status.MainPID))
		if err != nil || filepath.Clean(cwd) != filepath.Clean(candidate) {
			status.Active = false
			status.State = "release-mismatch"
		}
	}
	status.Health = checkHealth(ctx, resource)
	return status, nil
}

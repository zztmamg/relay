//go:build linux || darwin

package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"relay/internal/model"
)

var pinnedImage = regexp.MustCompile(`^[^\s]+@sha256:[0-9a-f]{64}$`)

func composeArguments(resource NodeResource, candidate, file string) []string {
	return []string{"compose", "--project-name", resource.ComposeProject, "--project-directory", candidate, "--env-file", "/dev/null", "--file", file}
}

func composeDefinition(ctx context.Context, resource NodeResource, candidate string) (json.RawMessage, error) {
	args := append(composeArguments(resource, candidate, filepath.Join(candidate, resource.ComposeFile)), "config", "--format", "json", "--no-env-resolution")
	// Compose include/extends can read files while parsing. Keep the mature
	// native parser, but parse untrusted source with the development identity.
	body, err := serviceCommandAs(ctx, resource.DeveloperUID, "/usr/bin/docker", args...)
	if err != nil {
		return nil, err
	}
	var config map[string]any
	if err := json.Unmarshal(body, &config); err != nil {
		return nil, errors.New("Compose did not produce a resolved definition")
	}
	if err := validateCompose(resource, candidate, config); err != nil {
		return nil, err
	}
	return json.Marshal(config)
}

func valueMap(value any) map[string]any { result, _ := value.(map[string]any); return result }
func valueString(value any) string      { result, _ := value.(string); return result }
func valueList(value any) []any         { result, _ := value.([]any); return result }

func validateCompose(resource NodeResource, candidate string, config map[string]any) error {
	application, err := user.Lookup(resource.ApplicationUser)
	if err != nil {
		return errors.New("application identity unavailable")
	}
	services := valueMap(config["services"])
	if len(services) == 0 {
		return errors.New("Compose has no services")
	}
	for name, raw := range services {
		service := valueMap(raw)
		if !identifier.MatchString(name) || !pinnedImage.MatchString(valueString(service["image"])) {
			return errors.New("Compose services require explicit immutable image references")
		}
		uid := strings.Split(valueString(service["user"]), ":")[0]
		if uid != application.Uid {
			return errors.New("Compose user must be the registered numeric application identity")
		}
		// These mechanisms can run outside the declared application identity or
		// escape the resource. They are not delegated by a code release approval.
		for _, key := range []string{"build", "privileged", "cap_add", "devices", "device_cgroup_rules", "gpus", "pid", "ipc", "uts", "userns_mode", "network_mode", "volumes_from", "group_add", "post_start", "pre_stop", "develop", "use_api_socket", "credential_spec", "container_name", "cgroup", "cgroup_parent", "runtime", "sysctls"} {
			if value, ok := service[key]; ok && value != nil && value != false {
				return errors.New("Compose uses an unregistered privileged or indirect configuration: " + key)
			}
		}
		for _, file := range valueList(service["env_file"]) {
			path := valueString(file)
			if path == "" {
				path = valueString(valueMap(file)["path"])
			}
			if !registeredSecret(resource, path) {
				return errors.New("Compose environment file is not registered by the resource owner")
			}
		}
		security := valueList(service["security_opt"])
		if len(security) != 1 || (security[0] != "no-new-privileges:true" && security[0] != "no-new-privileges") {
			return errors.New("Compose must enforce no-new-privileges")
		}
		drop := valueList(service["cap_drop"])
		if len(drop) != 1 || strings.ToUpper(valueString(drop[0])) != "ALL" {
			return errors.New("Compose must drop application capabilities")
		}
		for _, rawMount := range valueList(service["volumes"]) {
			mount := valueMap(rawMount)
			if mount["type"] == "volume" {
				if _, ok := valueMap(config["volumes"])[valueString(mount["source"])]; !ok {
					return errors.New("Compose volume is not part of the registered project")
				}
				continue
			}
			if mount["type"] != "bind" {
				return errors.New("unsupported Compose mount type")
			}
			source := valueString(mount["source"])
			canonical, err := filepath.EvalSymlinks(source)
			if err != nil || canonical != source {
				return errors.New("Compose bind source must be an existing canonical path")
			}
			allowed := containsPath(candidate, source) && mount["read_only"] == true
			for _, root := range resource.ComposeBindRoots {
				if containsPath(root, source) {
					allowed = true
				}
			}
			if !allowed {
				return errors.New("Compose bind mount is outside owner-registered paths")
			}
			if info, err := os.Stat(source); err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
				return errors.New("Compose cannot mount sockets, devices or special files")
			}
		}
	}
	for _, key := range []string{"secrets", "configs"} {
		for _, raw := range valueMap(config[key]) {
			entry := valueMap(raw)
			if entry["external"] == true || entry["environment"] != nil || !registeredSecret(resource, valueString(entry["file"])) {
				return errors.New("Compose secret/config source is not an owner-registered file")
			}
		}
	}
	for _, category := range []string{"volumes", "networks"} {
		for _, value := range valueMap(config[category]) {
			entry := valueMap(value)
			if entry["external"] == true || len(valueMap(entry["driver_opts"])) > 0 {
				return errors.New("Compose external resources and driver options are outside this binding")
			}
			if name := valueString(entry["name"]); name != "" && !strings.HasPrefix(name, resource.ComposeProject+"_") {
				return errors.New("Compose resource name belongs to another project")
			}
			driver := valueString(entry["driver"])
			if driver != "" && !(category == "networks" && driver == "bridge") && !(category == "volumes" && driver == "local") {
				return errors.New("unregistered Compose driver")
			}
		}
	}
	return nil
}

func registeredSecret(resource NodeResource, path string) bool {
	for _, allowed := range resource.ComposeSecretFiles {
		if allowed == path {
			return protectedServiceFile(path) == nil
		}
	}
	return false
}

func resolvedComposeFile(resource NodeResource, candidate string, saved json.RawMessage) (string, error) {
	// The candidate has already been copied to a publishing-owned directory;
	// the resolved definition is stored there before it is made read-only.
	path := filepath.Join(candidate, ".relay-deployment-compose.json")
	var snapshot serviceSnapshot
	if err := json.Unmarshal(saved, &snapshot); err != nil || len(snapshot.Compose) == 0 {
		return "", errors.New("staged Compose definition missing")
	}
	body, err := os.ReadFile(path)
	if err != nil || !equalJSON(body, snapshot.Compose) {
		return "", errors.New("staged resolved Compose definition changed")
	}
	return path, nil
}

func composeStatus(ctx context.Context, resource NodeResource, candidate string, saved json.RawMessage) (model.DeploymentServiceStatus, error) {
	status := model.DeploymentServiceStatus{State: "unknown", Health: "unknown", ObservedAt: time.Now().UTC()}
	file, err := resolvedComposeFile(resource, candidate, saved)
	if err != nil {
		return status, err
	}
	body, err := serviceCommand(ctx, "/usr/bin/docker", append(composeArguments(resource, candidate, file), "ps", "--all", "--quiet")...)
	if err != nil {
		return status, err
	}
	ids := strings.Fields(string(body))
	if len(ids) == 0 {
		status.State = "stopped"
		return status, nil
	}
	body, err = serviceCommand(ctx, "/usr/bin/docker", append([]string{"inspect"}, ids...)...)
	if err != nil {
		return status, err
	}
	var containers []struct {
		ID     string `json:"Id"`
		Config struct {
			Image  string
			Labels map[string]string
		}
		State struct {
			Running bool
			Health  *struct{ Status string }
		}
	}
	if err := json.Unmarshal(body, &containers); err != nil {
		return status, errors.New("cannot read Compose container state")
	}
	var snapshot serviceSnapshot
	if err := json.Unmarshal(saved, &snapshot); err != nil {
		return status, err
	}
	var config map[string]any
	if err := json.Unmarshal(snapshot.Compose, &config); err != nil {
		return status, err
	}
	expected, seen := valueMap(config["services"]), map[string]bool{}
	status.Active = true
	for _, container := range containers {
		labels := container.Config.Labels
		name := labels["com.docker.compose.service"]
		service, exists := expected[name]
		if !exists || !container.State.Running || labels["com.docker.compose.project"] != resource.ComposeProject || labels["com.docker.compose.project.config_files"] != file || container.Config.Image != valueString(valueMap(service)["image"]) || (container.State.Health != nil && container.State.Health.Status != "healthy") {
			status.Active = false
		}
		seen[name] = true
		status.InvocationID += container.ID + " "
	}
	for name := range expected {
		if !seen[name] {
			status.Active = false
		}
	}
	status.State = "release-mismatch"
	if status.Active {
		status.State = "running"
	}
	status.Health = checkHealth(ctx, resource)
	return status, nil
}

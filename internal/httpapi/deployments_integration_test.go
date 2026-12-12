//go:build linux || darwin

package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"relay/internal/deployment"
	"relay/internal/engine"
	"relay/internal/localconfig"
	"relay/internal/model"
	"relay/internal/store"
	"relay/internal/superagent"
)

// Opt-in end-to-end fixture: only the model choices are scripted. Both human
// approvals, the DSH loop/tools, Go bridge, SSH signature and services are real.
func TestDeploymentDSHSSHServiceIntegration(t *testing.T) {
	if os.Getenv("RELAY_DSH_RELEASE_INTEGRATION") != "1" {
		t.Skip("requires built DSH and isolated SSH service validation")
	}
	host, base := os.Getenv("RELAY_DSH_TEST_SSH"), os.Getenv("RELAY_DSH_TEST_REMOTE_ROOT")
	if host == "" || !filepath.IsAbs(base) {
		t.Fatal("explicit SSH host and isolated installed helper root required")
	}
	for _, kind := range []string{"systemd", "compose"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
			defer cancel()
			dir, err := os.MkdirTemp("/tmp", "relay-release-product-")
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if t.Failed() && os.Getenv("RELAY_RELEASE_KEEP_TEST") == "1" {
					t.Log("retained local fixture:", dir)
					return
				}
				_ = os.RemoveAll(dir)
			}()
			remote := "/tmp/" + filepath.Base(dir)
			unit := filepath.Base(dir) + ".service"
			quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
			ssh := func(command string, input []byte) ([]byte, error) {
				cmd := exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=15", host, command)
				cmd.Stdin = bytes.NewReader(input)
				return cmd.CombinedOutput()
			}
			run := func(command string) string {
				t.Helper()
				output, err := ssh(command, nil)
				if err != nil {
					t.Fatalf("isolated node command: %s (%v)", output, err)
				}
				return strings.TrimSpace(string(output))
			}
			run("set -eu\ninstall -d -m 755 " + quote(remote) + " " + quote(remote+"/releases") + "\ninstall -d -m 700 " + quote(remote+"/state") + "\ninstall -d -m 755 -o nobody -g nogroup " + quote(remote+"/source"))
			defer func() {
				cleanupCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
				defer stop()
				cleanup := "systemctl stop " + quote(unit) + " 2>/dev/null || true\nrm -f -- " + quote("/run/systemd/system/"+unit) + "\nsystemctl daemon-reload\n"
				if kind == "compose" {
					cleanup += "if test -f " + quote(remote+"/releases/release-one/.relay-deployment-compose.json") + "; then docker compose --project-name " + quote(filepath.Base(dir)) + " --project-directory " + quote(remote+"/releases/release-one") + " -f " + quote(remote+"/releases/release-one/.relay-deployment-compose.json") + " down --volumes; fi\n"
				}
				cleanup += "rm -rf -- " + quote(remote)
				output, err := exec.CommandContext(cleanupCtx, "ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", host, cleanup).CombinedOutput()
				if err != nil {
					t.Errorf("isolated cleanup: %s (%v)", output, err)
				}
			}()
			writeRemote := func(path string, body []byte, mode string) {
				t.Helper()
				output, err := ssh("umask 077\ncat > "+quote(path)+"\nchmod "+mode+" "+quote(path), body)
				if err != nil {
					t.Fatalf("isolated file setup: %s (%v)", output, err)
				}
			}
			port, err := strconv.Atoi(run("python3 -c 'import socket; s=socket.socket(); s.bind((\"127.0.0.1\",0)); print(s.getsockname()[1]); s.close()'"))
			if err != nil {
				t.Fatal(err)
			}
			binding := model.DeploymentResource{ID: "web", ProjectID: "alpha", NodeID: "release-node", Revision: 1, Enabled: true, Kind: kind, Name: "Isolated service", Environment: "validation"}
			resource := deployment.NodeResource{Binding: binding, SourceRoot: remote + "/source", ReleaseRoot: remote + "/releases", DeveloperUID: 65534, ApplicationUser: "www-data", HealthURL: fmt.Sprintf("http://127.0.0.1:%d/", port), HealthText: "relay-release-check product"}
			text := "RELEASE_TASK"
			var database string
			if kind == "systemd" {
				writeRemote(remote+"/source/index.html", []byte("original project content\n"), "644")
				run("chown nobody:nogroup " + quote(remote+"/source/index.html") + "\nrunuser -u nobody -- git -C " + quote(remote+"/source") + " init\nrunuser -u nobody -- git -C " + quote(remote+"/source") + " add index.html\nrunuser -u nobody -- git -C " + quote(remote+"/source") + " -c user.name=RelayTest -c user.email=test@example.invalid commit -m Initial")
				text += " RELEASE_CODE " + remote + "/source"
				container := os.Getenv("RELAY_RELEASE_TEST_PG_CONTAINER")
				if container != "relay-dsh-backup-validation-20261103" {
					t.Fatal("explicit isolated PostgreSQL validation container required")
				}
				database = "release_product_" + strings.TrimPrefix(filepath.Base(dir), "relay-release-product-")
				secret := make([]byte, 24)
				if _, err := rand.Read(secret); err != nil {
					t.Fatal(err)
				}
				password := fmt.Sprintf("%x", secret)
				psql := "docker exec -i " + quote(container) + " psql -X -U postgres -v ON_ERROR_STOP=1"
				defer func() {
					cleanupCtx, stop := context.WithTimeout(context.Background(), 20*time.Second)
					defer stop()
					cmd := exec.CommandContext(cleanupCtx, "ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", host, psql)
					cmd.Stdin = strings.NewReader("DROP DATABASE IF EXISTS " + database + ";\nDROP ROLE IF EXISTS " + database + ";\n")
					if output, err := cmd.CombinedOutput(); err != nil {
						t.Errorf("isolated migration cleanup: %s (%v)", output, err)
					}
				}()
				if _, err := ssh(psql, []byte("CREATE ROLE "+database+" LOGIN PASSWORD '"+password+"' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;\nCREATE DATABASE "+database+" OWNER "+database+";\n")); err != nil {
					t.Fatal("isolated migration database setup failed", err)
				}
				resource.MigrationDSNFile, resource.MigrationSchema, resource.MigrationTable = remote+"/migration-dsn", "public", "schema_migrations"
				resource.ApplicationDBUser, resource.QueryDBUser = "release_app", "release_query"
				writeRemote(resource.MigrationDSNFile, []byte("postgres://"+database+":"+password+"@127.0.0.1:32768/"+database+"?sslmode=disable"), "600")
				text += " RELEASE_MIGRATION"
				resource.SystemdUnit = unit
				writeRemote("/run/systemd/system/"+unit, []byte(fmt.Sprintf("[Unit]\nDescription=Relay isolated DSH delivery validation\n[Service]\nUser=www-data\nGroup=www-data\nNoNewPrivileges=yes\nWorkingDirectory=%s/current\nExecStart=/usr/bin/python3 -m http.server %d --bind 127.0.0.1\n", resource.ReleaseRoot, port)), "644")
				run("systemctl daemon-reload")
			} else {
				image := os.Getenv("RELAY_RELEASE_COMPOSE_IMAGE")
				if !strings.Contains(image, "@sha256:") {
					t.Fatal("preinstalled pinned Compose image is required")
				}
				resource.ComposeProject, resource.ComposeFile = filepath.Base(dir), "compose.json"
				compose := map[string]any{"services": map[string]any{"web": map[string]any{"image": image, "user": "33:33", "cap_drop": []string{"ALL"}, "security_opt": []string{"no-new-privileges:true"}, "read_only": true, "working_dir": "/site", "command": []string{"python3", "-m", "http.server", "8080", "--bind", "0.0.0.0"}, "volumes": []string{"./:/site:ro"}, "ports": []string{fmt.Sprintf("127.0.0.1:%d:8080", port)}}}}
				body, _ := json.Marshal(compose)
				writeRemote(remote+"/compose.json", body, "644")
				text += " " + remote + "/compose.json"
			}
			public, private, _ := ed25519.GenerateKey(rand.Reader)
			nodeConfig := deployment.NodeConfig{NodeID: "release-node", StateDir: remote + "/state", PublicKey: public, Resources: []deployment.NodeResource{resource}}
			body, _ := json.Marshal(nodeConfig)
			writeRemote(remote+"/node.json", body, "600")
			writeRemote(remote+"/developer-node", []byte("#!/bin/sh\nexec /usr/sbin/runuser -u nobody -- /opt/relay/runtime/node/bin/node \"$@\"\n"), "755")
			// The fixed SSH provider requires this protocol handshake identity. It
			// is not used as a file-transfer or archive verification checksum.
			dshHelper := filepath.Join(base, "helper/node_modules/@deepseek-ai/dsh-ssh/lib/helper.js")
			handshake := strings.Fields(run("sha256sum -- " + quote(dshHelper)))[0]
			caller, err := deployment.NewClient(deployment.ControlConfig{PrivateKey: private, Endpoints: []deployment.Endpoint{{Binding: binding, Host: host, Helper: filepath.Join(base, "relay-release-helper-continuation"), Config: remote + "/node.json"}}})
			if err != nil {
				t.Fatal(err)
			}
			wd, _ := os.Getwd()
			runtimeDir := filepath.Clean(filepath.Join(wd, "../../runtime"))
			fixture := filepath.Join(runtimeDir, "lib", filepath.Base(dir)+".js")
			defer os.Remove(fixture)
			build := exec.CommandContext(ctx, filepath.Join(runtimeDir, "node_modules/.bin/esbuild"), filepath.Join(runtimeDir, "test/fixture-provider.ts"), "--bundle", "--packages=external", "--platform=node", "--format=esm", "--outfile="+fixture)
			if output, err := build.CombinedOutput(); err != nil {
				t.Fatalf("fixture build: %s (%v)", output, err)
			}
			writeJSON := func(path string, value any) {
				t.Helper()
				body, _ := json.Marshal(value)
				if err := os.WriteFile(path, body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			bridge := superagent.New(filepath.Join(dir, "runtime.sock"))
			writeJSON(filepath.Join(dir, "connections.json"), map[string]any{"providers": map[string]any{}, "nodes": []any{}})
			connections, err := localconfig.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			st := store.NewMemory(&model.Data{Projects: []model.Project{{ID: "alpha", Name: "Release validation", NodeID: "release-node", Path: remote + "/source"}}})
			e, err := engine.New(ctx, engine.Config{Store: st, Superagent: bridge, SuperagentOwner: "owner", Deployments: caller})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			s := New(e, Config{Connections: connections, Superagent: bridge, OwnerToken: "fixture-owner", MemberToken: "fixture-member"})
			defer s.Close()
			closePlatform, err := s.ServeSuperagentPlatform(filepath.Join(dir, "platform.sock"))
			if err != nil {
				t.Fatal(err)
			}
			defer closePlatform()
			patch := filepath.Join(dir, "fixture.patch.yml")
			writeJSON(patch, []any{map[string]any{"insert": []any{map[string]any{"id": "release-fixture", "name": fixture, "config": map[string]any{"requestTrace": filepath.Join(dir, "requests.jsonl")}}}}})
			config := filepath.Join(dir, "runtime.json")
			writeJSON(config, map[string]any{"stateDir": filepath.Join(dir, "state"), "dshHome": filepath.Join(dir, "dsh"), "cwd": dir, "socketPath": filepath.Join(dir, "runtime.sock"), "platformSocket": filepath.Join(dir, "platform.sock"), "provider": "relay-test", "model": "router-test", "patches": []string{patch},
				"nodes": []any{map[string]any{"id": "release-node", "ssh": map[string]any{"host": host, "workspace": remote + "/source", "helper": dshHelper, "helperHash": handshake, "launch": map[string]any{"kind": "node-script", "node": remote + "/developer-node"}}}}})
			log, err := os.Create(filepath.Join(dir, "runtime.log"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			command := exec.CommandContext(ctx, "node", filepath.Join(runtimeDir, "start.mjs"), config)
			command.Dir, command.Stdout, command.Stderr, command.SysProcAttr = runtimeDir, log, log, &syscall.SysProcAttr{Setpgid: true}
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- command.Wait() }()
			var once sync.Once
			stopRuntime := func() {
				once.Do(func() {
					_ = command.Process.Signal(syscall.SIGTERM)
					select {
					case <-done:
					case <-time.After(20 * time.Second):
						_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
						<-done
					}
				})
			}
			defer func() {
				stopRuntime()
				if t.Failed() {
					body, _ := os.ReadFile(filepath.Join(dir, "runtime.log"))
					if len(body) > 6000 {
						body = body[len(body)-6000:]
					}
					t.Log(string(body))
				}
			}()
			owner := model.Actor{ID: "owner", Role: model.RoleOwner}
			poll := func(label string, fn func() bool) {
				t.Helper()
				for ctx.Err() == nil {
					select {
					case err := <-done:
						once.Do(func() {})
						t.Fatalf("runtime exited while waiting for %s: %v", label, err)
					default:
					}
					if fn() {
						return
					}
					time.Sleep(100 * time.Millisecond)
				}
				t.Fatal("timed out: " + label)
			}
			poll("runtime ready", func() bool {
				raw, err := bridge.Request(ctx, owner, "GET", "/v1/health", nil)
				return err == nil && strings.Contains(string(raw), `"ready":true`)
			})
			api := func(method, path, token string, value any) *httptest.ResponseRecorder {
				t.Helper()
				body, _ := json.Marshal(value)
				req := httptest.NewRequest(method, path, bytes.NewReader(body)).WithContext(ctx)
				req.Header.Set("Authorization", "Bearer "+token)
				response := httptest.NewRecorder()
				s.ServeHTTP(response, req)
				return response
			}
			check := func(response *httptest.ResponseRecorder, status int) {
				t.Helper()
				if response.Code != status {
					t.Fatalf("HTTP %d wanted %d: %s", response.Code, status, response.Body.String())
				}
			}
			check(api("PUT", "/api/superagent/projects/alpha", "fixture-owner", map[string]any{"routerModel": map[string]string{"provider": "relay-test", "model": "router-test"}, "workerModel": map[string]string{"provider": "relay-test", "model": "worker-test"}}), 200)
			check(api("POST", "/api/superagent/projects/alpha/inputs", "fixture-member", map[string]any{"id": "release-input", "threadId": "release-thread", "text": text, "explicit": true}), 200)
			var tasks struct {
				Tasks []struct {
					ID         string
					SessionID  string
					Ended      json.RawMessage
					Completion json.RawMessage
					Execution  struct{ Directory string }
					Plan       *struct {
						Version  int
						Approval json.RawMessage
					}
				}
			}
			readTasks := func() {
				response := api("GET", "/api/superagent/projects/alpha/tasks", "fixture-owner", nil)
				check(response, 200)
				if err := json.Unmarshal(response.Body.Bytes(), &tasks); err != nil {
					t.Fatal(err)
				}
			}
			poll("initial plan", func() bool { readTasks(); return len(tasks.Tasks) == 1 && tasks.Tasks[0].Plan != nil })
			ticket := tasks.Tasks[0].ID
			_, values, err := e.DeploymentList(owner, "alpha", ticket)
			if err != nil || len(values) != 0 {
				t.Fatal("preapproval staged candidate", values, err)
			}
			check(api("POST", "/api/superagent/projects/alpha/tasks/"+ticket+"/approval", "fixture-owner", map[string]any{"version": 1, "decision": "approve"}), 200)
			var candidate model.Deployment
			poll("candidate awaiting approval", func() bool {
				_, values, err := e.DeploymentList(owner, "alpha", ticket)
				if err != nil {
					t.Fatal(err)
				}
				if len(values) > 0 {
					candidate = values[0]
					if candidate.Status == "unknown" {
						t.Fatal(candidate.Error)
					}
					return candidate.Status == "awaiting_approval"
				}
				return false
			})
			readTasks()
			if len(tasks.Tasks[0].Ended) > 0 && string(tasks.Tasks[0].Ended) != "null" {
				t.Fatal("file fact completed deployment before approval")
			}
			expectedDirectory := tasks.Tasks[0].Execution.Directory
			if kind == "systemd" {
				expectedDirectory = filepath.Join(expectedDirectory, "worktree")
			}
			if candidate.Manifest.NodeID != "release-node" || candidate.Manifest.SourceDirectory != expectedDirectory {
				t.Fatal("wrong actual node directory binding", candidate.Manifest)
			}
			check(api("POST", "/api/superagent/projects/alpha/deployments/release-one/decision", "fixture-member", map[string]any{"decision": "approve"}), 403)
			check(api("POST", "/api/superagent/projects/alpha/deployments/release-one/actions", "fixture-member", map[string]any{"operation": "switch"}), 403)
			run("test ! -L " + quote(remote+"/releases/current"))
			if database != "" {
				if actual := run("runuser -u nobody -- git -C " + quote(expectedDirectory) + " rev-parse HEAD"); actual != candidate.Manifest.SourceRevision {
					t.Fatal("candidate did not bind the actual worktree commit")
				}
				if actual := run("cat " + quote(remote+"/source/index.html")); actual != "original project content" {
					t.Fatal("task modified the source checkout", actual)
				}
				if value := run("docker exec relay-dsh-backup-validation-20261103 psql -X -U postgres -d " + quote(database) + " -Atqc \"select to_regclass('public.delivered') is null and to_regclass('public.schema_migrations') is null\""); value != "t" {
					t.Fatal("migration changed schema before approval", value)
				}
				if candidate.Manifest.MigrationTo != 1 || len(candidate.Manifest.Migrations) != 1 {
					t.Fatal("approval does not show exact SQL", candidate.Manifest)
				}
			}
			file := api("GET", "/api/superagent/projects/alpha/deployments/release-one/files?path=index.html", "fixture-owner", nil)
			check(file, 200)
			check(api("POST", "/api/superagent/projects/alpha/deployments/release-one/decision", "fixture-owner", map[string]any{"decision": "approve"}), 202)
			poll("actual service delivery", func() bool {
				readTasks()
				return len(tasks.Tasks[0].Completion) > 0 && string(tasks.Tasks[0].Completion) != "null"
			})
			if !strings.Contains(string(tasks.Tasks[0].Completion), "release-one") {
				t.Fatal("completion lacks resource evidence", string(tasks.Tasks[0].Completion))
			}
			if database != "" {
				if value := run("docker exec relay-dsh-backup-validation-20261103 psql -X -U postgres -d " + quote(database) + " -Atqc \"select version=1 and not dirty and (select count(*) from delivered)=1 from schema_migrations\""); value != "t" {
					t.Fatal("actual migration was not applied cleanly", value)
				}
			}
			data, _ := st.Load(ctx)
			if len(data.Tasks) != 0 || len(data.Agents) != 0 {
				t.Fatal("created a second Go task authority")
			}
			stopRuntime()
			e.Close()
			if body := run("curl --fail --silent --max-time 5 " + quote(resource.HealthURL)); !strings.Contains(body, "relay-release-check product") {
				t.Fatal("service did not outlive DSH/control request", body)
			}
			t.Log("real Go/DSH/SSH service delivery verified; worker UID nobody, publishing root, application www-data; control-host credential isolation remains a separate deployment check")
		})
	}
}

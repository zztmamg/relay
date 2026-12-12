package httpapi

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"relay/internal/execnode"
	"relay/internal/localconfig"
	"relay/internal/model"
)

//go:embed node-install.sh
var nodeInstallScript []byte

//go:embed node-bootstrap.sh
var nodeBootstrapScript string

type nodeArtifactManifest struct {
	HelperHash     string `json:"helperHash"`
	PTCHash        string `json:"ptcHash"`
	RipgrepVersion string `json:"ripgrepVersion"`
}

func (s *Server) nodeArtifacts() string {
	if s.cfg.NodeArtifactsDir != "" {
		return s.cfg.NodeArtifactsDir
	}
	return filepath.Join(s.cfg.WebDir, "node-artifacts")
}

func (s *Server) nodeManifest() (nodeArtifactManifest, error) {
	var manifest nodeArtifactManifest
	b, err := os.ReadFile(filepath.Join(s.nodeArtifacts(), "manifest.json"))
	if err != nil {
		return manifest, fmt.Errorf("节点安装包尚未发布")
	}
	if json.Unmarshal(b, &manifest) != nil || len(manifest.HelperHash) != 64 || len(manifest.PTCHash) != 64 {
		return manifest, fmt.Errorf("节点安装包信息无效")
	}
	return manifest, nil
}

func controlNodeAddress(ctx context.Context) (string, error) {
	address := strings.TrimSpace(os.Getenv("RELAY_NODE_CONTROL_ADDRESS"))
	if address == "" {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "tailscale", "ip", "-4").Output()
		if err != nil {
			return "", fmt.Errorf("控制主机的 Tailscale 未就绪")
		}
		address = strings.TrimSpace(string(out))
	}
	ip, err := netip.ParseAddr(address)
	if err != nil || !netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return "", fmt.Errorf("控制主机的 Tailscale 地址无效")
	}
	return address, nil
}

// Only package downloads and the narrowly scoped join exchange bypass the
// normal user session. A join code is never accepted by authenticate().
func (s *Server) nodeInstallation(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/install.sh" && r.Method == http.MethodGet {
		origin, err := url.Parse("https://" + r.Host)
		if err != nil || origin.Host != r.Host || origin.Hostname() == "" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
			writeError(w, 400, "安装地址无效")
			return true
		}
		quoted := "'" + strings.ReplaceAll(origin.String(), "'", "'\\''") + "'"
		script := strings.ReplaceAll(nodeBootstrapScript, "__RELAY_SERVER__", quoted)
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", fmt.Sprint(len(script)))
		_, _ = w.Write([]byte(script))
		return true
	}
	if r.URL.Path == "/api/node-install.sh" && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(nodeInstallScript)
		return true
	}
	if strings.HasPrefix(r.URL.Path, "/api/node-artifacts/") && r.Method == http.MethodGet {
		name := strings.TrimPrefix(r.URL.Path, "/api/node-artifacts/")
		allowed := map[string]bool{"manifest.json": true, "setup.mjs": true, "helper.mjs": true, "ptc.mjs": true,
			"dsh-packages.tgz": true, "native-linux-x64.tgz": true, "native-linux-arm64.tgz": true, "native-darwin-x64.tgz": true, "native-darwin-arm64.tgz": true,
			"relay-node-linux-amd64": true, "relay-node-linux-arm64": true, "relay-node-darwin-amd64": true, "relay-node-darwin-arm64": true,
			"relay-node-linux-amd64.gz": true, "relay-node-linux-arm64.gz": true, "relay-node-darwin-amd64.gz": true, "relay-node-darwin-arm64.gz": true, "LICENSE-DSH": true,
			"node-linux-x64.tar.gz": true, "node-linux-arm64.tar.gz": true, "node-darwin-x64.tar.gz": true, "node-darwin-arm64.tar.gz": true,
			"ripgrep-linux-x64.tgz": true, "ripgrep-linux-arm64.tgz": true, "ripgrep-darwin-x64.tgz": true, "ripgrep-darwin-arm64.tgz": true}
		if !allowed[name] {
			writeError(w, 404, "安装文件不存在")
			return true
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, filepath.Join(s.nodeArtifacts(), name))
		return true
	}
	if r.URL.Path != "/api/node-join/prepare" && r.URL.Path != "/api/node-join/complete" && r.URL.Path != "/api/node-join/failure" {
		return false
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return true
	}
	if s.cfg.Connections == nil || s.cfg.Superagent == nil {
		writeError(w, 503, "节点接入服务未配置")
		return true
	}
	code := strings.TrimPrefix(r.Header.Get("Authorization"), "NodeJoin ")
	if len(code) != 48 {
		writeError(w, 401, "接入凭据无效")
		return true
	}
	join, err := s.cfg.Connections.NodeJoinByCode(code)
	if err != nil {
		writeError(w, 401, err.Error())
		return true
	}
	if r.URL.Path == "/api/node-join/failure" {
		var failure struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&failure) != nil {
			writeError(w, 400, "错误信息无效")
			return true
		}
		// Cut by characters: installer messages are mostly Chinese.
		if r := []rune(failure.Error); len(r) > 500 {
			failure.Error = string(r[:500])
		}
		_ = s.cfg.Connections.SetNodeJoinState(code, "failed", failure.Error)
		writeJSON(w, 200, map[string]any{"ok": true})
		return true
	}
	manifest, err := s.nodeManifest()
	if err != nil {
		writeError(w, 503, err.Error())
		return true
	}
	issuer := join.CreatedBy
	if issuer == "" {
		issuer = join.OwnerID
	}
	role := join.CreatedRole
	if role == "" {
		role = "owner"
	}
	actor := model.Actor{}
	actors, _ := s.superagentAccess()
	for _, current := range actors {
		if current.ID == issuer && string(current.Role) == role {
			actor = current
			break
		}
	}
	if actor.ID == "" {
		writeError(w, 403, "接入命令所属用户已不可用，请重新生成")
		return true
	}
	if r.URL.Path == "/api/node-join/prepare" {
		var device localconfig.NodeJoinDevice
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&device) != nil || device.DeviceID == "" {
			writeError(w, 400, "安装程序已更新，请重新执行原接入命令")
			return true
		}
		address, err := controlNodeAddress(r.Context())
		if err != nil {
			writeError(w, 503, err.Error())
			return true
		}
		if device.Address == address {
			writeError(w, 409, "这是控制主机本身，请使用已有的控制主机节点")
			return true
		}
		raw, err := s.cfg.Superagent.Request(r.Context(), actor, http.MethodGet, "/v1/nodes/deployment", nil)
		if err != nil {
			writeError(w, 503, "节点接入服务暂不可用")
			return true
		}
		var deployment struct {
			SearchExecutable string `json:"searchExecutable"`
		}
		if json.Unmarshal(raw, &deployment) != nil || !filepath.IsAbs(deployment.SearchExecutable) {
			writeError(w, 503, "节点搜索工具路径不可用")
			return true
		}
		prepared, recheck, err := s.cfg.Connections.PrepareNodeJoin(code, device)
		if err != nil {
			writeError(w, 409, err.Error())
			return true
		}
		nodeID := prepared.NodeID
		if nodeID == "" {
			nodeID = prepared.ID
		}
		writeJSON(w, 200, map[string]any{"id": nodeID, "state": prepared.State, "recheck": recheck, "publicKey": prepared.PublicKey, "controlAddress": address, "searchExecutable": deployment.SearchExecutable, "ripgrepVersion": manifest.RipgrepVersion})
		return true
	}
	var device localconfig.NodeJoinDevice
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&device) != nil {
		writeError(w, 400, "设备资料无效")
		return true
	}
	control, err := controlNodeAddress(r.Context())
	if err != nil {
		writeError(w, 503, err.Error())
		return true
	}
	if device.Address == control {
		writeError(w, 409, "这是控制主机本身，请使用已有的控制主机节点")
		return true
	}
	node, runtimeNode, err := s.cfg.Connections.EnrollNode(code, device, manifest.HelperHash, manifest.PTCHash)
	if err == nil {
		info := (execnode.Client{Node: node}).Inspect(r.Context())
		if info.Status != "online" {
			err = fmt.Errorf("控制主机还不能通过 SSH 连接节点，请确认 Tailscale 网络访问规则及远程登录已允许；修复后重跑原命令")
		}
	}
	if err == nil {
		_, err = s.cfg.Superagent.Request(r.Context(), actor, http.MethodPut, "/v1/nodes/"+node.ID, runtimeNode)
		if err != nil {
			err = fmt.Errorf("节点的执行环境没有接通，请重新运行接入命令：%w", err)
		}
	}
	if err != nil {
		_ = s.cfg.Connections.SetNodeJoinState(code, "failed", err.Error())
		writeError(w, 409, err.Error())
		return true
	}
	if err := s.cfg.Connections.SetNodeJoinState(code, "ready", ""); err != nil {
		writeError(w, 500, "连接已接通，但接入状态保存失败，请重试")
		return true
	}
	writeJSON(w, 200, map[string]any{"id": node.ID, "name": node.DisplayName(), "ready": true})
	return true
}

func (s *Server) nodeEnrollment(w http.ResponseWriter, r *http.Request, actor model.Actor) bool {
	if r.URL.Path != "/api/nodes/enroll" && !strings.HasPrefix(r.URL.Path, "/api/nodes/enroll/") {
		return false
	}
	actor = s.e.CanonicalActor(actor)
	if s.cfg.Connections == nil || s.cfg.Superagent == nil {
		writeError(w, 503, "节点接入服务未配置")
		return true
	}
	if r.Method == http.MethodPost && r.URL.Path == "/api/nodes/enroll" {
		if _, err := s.nodeManifest(); err != nil {
			writeError(w, 503, err.Error())
			return true
		}
		if _, err := controlNodeAddress(r.Context()); err != nil {
			writeError(w, 503, err.Error())
			return true
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&input); err != nil && err != io.EOF {
			writeError(w, 400, "接入请求无效")
			return true
		}
		join, code, err := s.cfg.Connections.CreateNodeJoinFor(s.nodeAccess(actor), input.ID)
		if err != nil {
			status := http.StatusInternalServerError
			if strings.Contains(err.Error(), "无权") {
				status = http.StatusForbidden
			}
			writeError(w, status, err.Error())
			return true
		}
		writeJSON(w, 200, map[string]any{"id": join.ID, "code": code, "expiresAt": join.ExpiresAt, "state": join.State})
		return true
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/nodes/enroll/") {
		join, err := s.cfg.Connections.NodeJoinStatus(strings.TrimPrefix(r.URL.Path, "/api/nodes/enroll/"), actor.ID, actor.IsOwner())
		if err != nil {
			writeError(w, 404, err.Error())
			return true
		}
		state := join.State
		if state == "superseded" || state != "ready" && time.Now().After(join.ExpiresAt) {
			state = "expired"
		}
		writeJSON(w, 200, map[string]any{"id": join.ID, "nodeId": join.NodeID, "state": state, "error": join.Error, "expiresAt": join.ExpiresAt})
		return true
	}
	writeError(w, 405, "method not allowed")
	return true
}

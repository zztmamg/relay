package localconfig

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Join credentials authorize only one node installation, never the owner's API.
type NodeJoin struct {
	ID           string          `json:"id"`
	NodeID       string          `json:"node_id,omitempty"`
	OwnerID      string          `json:"owner_id"`
	CreatedBy    string          `json:"created_by,omitempty"`
	CreatedRole  string          `json:"created_role,omitempty"`
	Digest       string          `json:"digest"`
	PublicKey    string          `json:"public_key"`
	IdentityFile string          `json:"identity_file"`
	ExpiresAt    time.Time       `json:"expires_at"`
	State        string          `json:"state"`
	Error        string          `json:"error,omitempty"`
	Device       *NodeJoinDevice `json:"device,omitempty"`
}

func (j NodeJoin) nodeID() string {
	if j.NodeID != "" {
		return j.NodeID
	}
	return j.ID
}

type NodeJoinDevice struct {
	DeviceID string `json:"device_id"`
	Hostname string `json:"hostname"`
	Address  string `json:"address"`
	HostKey  string `json:"host_key"`
}

func joinDigest(code string) string {
	v := sha256.Sum256([]byte(code))
	return hex.EncodeToString(v[:])
}

func (s *Store) CreateNodeJoin(owner string, retry ...string) (NodeJoin, string, error) {
	id := ""
	if len(retry) > 0 {
		id = retry[0]
	}
	return s.CreateNodeJoinFor(NodeAccess{UserID: owner, DefaultOwnerID: owner}, id)
}

func (s *Store) CreateNodeJoinFor(access NodeAccess, retry string) (NodeJoin, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	owner := access.UserID
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		return NodeJoin{}, "", err
	}
	code := hex.EncodeToString(secret)
	id := "node-" + code[:20]
	var previous NodeJoin
	var existing Node
	if retry != "" {
		allowed := false
		for _, node := range s.data.Nodes {
			if node.ID == retry && access.CanManage(node) && (node.SetupState == "failed" || node.SetupState == "registering" || node.SetupState == "installing") {
				allowed = true
				existing = node
				owner = access.Owner(node)
			}
		}
		for _, pending := range s.data.NodeJoins {
			if (pending.ID == retry || pending.nodeID() == retry) && (pending.OwnerID == access.UserID || access.Admin) && pending.State != "ready" && pending.State != "superseded" {
				allowed = true
				previous = pending
				if existing.ID == "" {
					owner = pending.OwnerID
				}
			}
		}
		if !allowed || !identifier.MatchString(retry) {
			return NodeJoin{}, "", errors.New("无权继续此节点接入，或节点已接入完成")
		}
		id = retry
	}
	identity := filepath.Join(s.dir, "node-identities", id)
	if previous.IdentityFile != "" {
		identity = previous.IdentityFile
	}
	if existing.IdentityFile != "" {
		identity = existing.IdentityFile
	}
	var publicKey string
	created := false
	if b, err := os.ReadFile(identity); err == nil {
		signer, err := ssh.ParsePrivateKey(b)
		if err != nil {
			return NodeJoin{}, "", errors.New("原节点 SSH 密钥无法读取，未覆盖")
		}
		publicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	} else if !os.IsNotExist(err) {
		return NodeJoin{}, "", err
	} else {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return NodeJoin{}, "", err
		}
		signer, err := ssh.NewSignerFromKey(private)
		if err != nil {
			return NodeJoin{}, "", err
		}
		block, err := ssh.MarshalPrivateKey(private, "relay:"+id)
		if err != nil {
			return NodeJoin{}, "", err
		}
		if err := writePrivateBytes(identity, pem.EncodeToMemory(block)); err != nil {
			return NodeJoin{}, "", err
		}
		publicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
		created = true
	}
	join := NodeJoin{ID: id, NodeID: previous.NodeID, OwnerID: owner, CreatedBy: access.UserID, Digest: joinDigest(code), PublicKey: publicKey, IdentityFile: identity, ExpiresAt: time.Now().Add(30 * time.Minute), State: "pending", Device: previous.Device}
	join.CreatedRole = "member"
	if access.Admin {
		join.CreatedRole = "owner"
	}
	if existing.ID != "" {
		join.NodeID = existing.ID
		if existing.EnrollmentDevice != nil {
			join.Device = existing.EnrollmentDevice
		}
	}
	d := clone(s.data)
	kept := make([]NodeJoin, 0, len(d.NodeJoins)+1)
	for _, old := range d.NodeJoins {
		if old.ID != id && (retry == "" || old.nodeID() != join.nodeID()) && time.Now().Before(old.ExpiresAt) {
			kept = append(kept, old)
		}
	}
	if len(kept) >= 64 {
		if created {
			_ = os.Remove(identity)
		}
		return NodeJoin{}, "", errors.New("待接入命令过多，请等待旧命令过期")
	}
	d.NodeJoins = append(kept, join)
	if err := s.persistLocked(d); err != nil {
		if created {
			_ = os.Remove(identity)
		}
		return NodeJoin{}, "", err
	}
	s.data = d
	return join, code, nil
}

func (s *Store) joinIndexLocked(code string) (int, error) {
	digest := joinDigest(code)
	for i, join := range s.data.NodeJoins {
		if subtle.ConstantTimeCompare([]byte(join.Digest), []byte(digest)) == 1 && time.Now().Before(join.ExpiresAt) && join.State != "superseded" {
			return i, nil
		}
	}
	return -1, errors.New("接入命令无效或已过期，请在网页重新生成")
}

func (s *Store) NodeJoinByCode(code string) (NodeJoin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, err := s.joinIndexLocked(code)
	if err != nil {
		return NodeJoin{}, err
	}
	return clone(s.data.NodeJoins[i]), nil
}

func (s *Store) NodeJoinStatus(id, owner string, admin ...bool) (NodeJoin, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, join := range s.data.NodeJoins {
		if join.ID == id && (join.OwnerID == owner || len(admin) > 0 && admin[0]) {
			return clone(join), nil
		}
	}
	return NodeJoin{}, errors.New("接入记录不存在")
}

func (s *Store) SetNodeJoinState(code, state, message string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.joinIndexLocked(code)
	if err != nil {
		return err
	}
	d := clone(s.data)
	join := &d.NodeJoins[index]
	if state == "failed" && join.State == "ready" {
		return nil
	}
	join.State, join.Error = state, message
	for j := range d.Nodes {
		if d.Nodes[j].ID == join.nodeID() {
			d.Nodes[j].SetupState = state
			d.Nodes[j].SetupError = ""
			if state == "failed" {
				d.Nodes[j].SetupError = message
			}
		}
	}
	if err := s.persistLocked(d); err != nil {
		return err
	}
	s.data = d
	return nil
}

func validateJoinDevice(device *NodeJoinDevice) error {
	address, err := netip.ParseAddr(device.Address)
	if err != nil || !netip.MustParsePrefix("100.64.0.0/10").Contains(address) {
		return errors.New("节点须使用已连接的 Tailscale IPv4 地址")
	}
	if !identifier.MatchString(device.DeviceID) {
		return errors.New("设备身份无效")
	}
	if !nodeAlias.MatchString(device.Hostname) {
		return errors.New("节点名称只能使用字母、数字、下划线或连字符，不能含点号，最多 63 个字符；请重新运行接入命令并按提示填写名称")
	}
	key, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(device.HostKey))
	if err != nil || len(strings.TrimSpace(string(rest))) != 0 || key.Type() != ssh.KeyAlgoED25519 {
		return errors.New("SSH 主机公钥无效")
	}
	device.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	return nil
}

func managedHostAddresses(content []byte) map[string]string {
	addresses := map[string]string{}
	var aliases []string
	for _, line := range strings.Split(string(content), "\n") {
		line, _, _ = strings.Cut(line, "#")
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if strings.EqualFold(fields[0], "Host") {
			aliases = fields[1:]
		}
		if strings.EqualFold(fields[0], "HostName") {
			for _, alias := range aliases {
				if _, exists := addresses[alias]; !exists {
					addresses[alias] = strings.Trim(fields[1], `"`)
				}
			}
		}
	}
	return addresses
}

// Resolve the machine before installing its SSH key. A fresh command can
// continue the same owned machine without creating another product node.
func (s *Store) PrepareNodeJoin(code string, device NodeJoinDevice) (NodeJoin, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.joinIndexLocked(code)
	if err != nil {
		return NodeJoin{}, false, err
	}
	if err := validateJoinDevice(&device); err != nil {
		return NodeJoin{}, false, err
	}
	join := s.data.NodeJoins[index]
	if join.Device != nil && (join.Device.DeviceID != device.DeviceID || join.Device.HostKey != device.HostKey) {
		return NodeJoin{}, false, errors.New("此接入命令已绑定另一台设备，请重新生成")
	}
	content, err := os.ReadFile(s.data.NodeSSHConfig)
	if err != nil && !os.IsNotExist(err) {
		return NodeJoin{}, false, err
	}
	addresses := managedHostAddresses(content)
	recheck := false
	for _, node := range s.data.Nodes {
		host := node.SSHHost[strings.LastIndex(node.SSHHost, "@")+1:]
		sameAddress := host == device.Address || addresses[host] == device.Address
		bound := node.EnrollmentDevice
		if bound == nil {
			for _, old := range s.data.NodeJoins {
				if old.nodeID() == node.ID && old.Device != nil {
					bound = old.Device
					break
				}
			}
		}
		sameDevice := bound != nil && bound.DeviceID == device.DeviceID && bound.HostKey == device.HostKey
		// Older installations persisted the pinned host key but not the device
		// identity. Recovery still requires that key at the same SSH address.
		if bound == nil && sameAddress && node.IdentityFile != "" {
			known, readErr := os.ReadFile(node.IdentityFile + ".known_hosts")
			if readErr == nil {
				_, _, key, _, _, parseErr := ssh.ParseKnownHosts(known)
				sameDevice = parseErr == nil && strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))) == device.HostKey
			}
		}
		if node.ID != join.nodeID() && !sameDevice && !sameAddress {
			continue
		}
		if node.OwnerID != join.OwnerID || !sameDevice {
			return NodeJoin{}, false, errors.New("此地址已有节点，但设备身份或主机公钥不匹配，未覆盖原连接")
		}
		if join.NodeID != "" && join.NodeID != node.ID {
			return NodeJoin{}, false, errors.New("接入目标不一致，未修改原节点")
		}
		b, err := os.ReadFile(node.IdentityFile)
		if err != nil {
			return NodeJoin{}, false, errors.New("无法读取原节点 SSH 密钥，未替换原连接")
		}
		signer, err := ssh.ParsePrivateKey(b)
		if err != nil {
			return NodeJoin{}, false, errors.New("原节点 SSH 密钥无效，未替换原连接")
		}
		join.NodeID, join.IdentityFile = node.ID, node.IdentityFile
		join.PublicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
		recheck = node.SetupState == "ready" && sameAddress
	}
	join.Device, join.State, join.Error = &device, "installing", ""
	if recheck {
		join.State = "registering"
	}
	d := clone(s.data)
	for i := range d.NodeJoins {
		if i != index && d.NodeJoins[i].nodeID() == join.nodeID() {
			d.NodeJoins[i].State, d.NodeJoins[i].Error = "superseded", "已有新的接入命令，请使用最新命令"
		}
	}
	d.NodeJoins[index] = join
	for i := range d.Nodes {
		if d.Nodes[i].ID == join.nodeID() {
			d.Nodes[i].EnrollmentDevice = &device
			if !recheck {
				d.Nodes[i].SetupState = "installing"
			}
		}
	}
	if err := s.persistLocked(d); err != nil {
		return NodeJoin{}, false, err
	}
	s.data = d
	return join, recheck, nil
}

// Keep SSH, runtime configuration and the product node in one retryable save.
// The node reports its SSH host public key over the authenticated HTTPS join;
// no unauthenticated ssh-keyscan or disabled host-key checking is needed.
func (s *Store) EnrollNode(code string, device NodeJoinDevice, helperHash, ptcHash string) (Node, map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.joinIndexLocked(code)
	if err != nil {
		return Node{}, nil, err
	}
	join := s.data.NodeJoins[index]
	if err := validateJoinDevice(&device); err != nil {
		return Node{}, nil, err
	}
	if join.Device == nil || *join.Device != device {
		return Node{}, nil, errors.New("此接入命令已绑定另一台设备，请重新生成")
	}
	nodeID := join.nodeID()
	if !filepath.IsAbs(s.data.NodeSSHConfig) || !filepath.IsAbs(s.data.NodeRuntimeConfig) {
		return Node{}, nil, errors.New("控制端尚未设置受管 SSH／DSH 配置路径")
	}
	sshConfig, readErr := os.ReadFile(s.data.NodeSSHConfig)
	if readErr != nil && !os.IsNotExist(readErr) {
		return Node{}, nil, errors.New("无法读取受管 SSH 配置")
	}
	hostAddresses := managedHostAddresses(sshConfig)
	var original Node
	for _, existing := range s.data.Nodes {
		if existing.ID == nodeID {
			original = existing
		}
		host := existing.SSHHost
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
		if existing.ID != nodeID && (host == device.Address || hostAddresses[host] == device.Address) {
			return Node{}, nil, fmt.Errorf("此地址与节点 %s 冲突，请重新执行最新接入命令", existing.DisplayName())
		}
	}
	if original.ID != "" && original.SetupState == "ready" {
		b, err := os.ReadFile(s.data.NodeRuntimeConfig)
		if err != nil {
			return Node{}, nil, err
		}
		var config struct {
			Nodes []map[string]any `json:"nodes"`
		}
		if err := json.Unmarshal(b, &config); err != nil {
			return Node{}, nil, err
		}
		for _, runtimeNode := range config.Nodes {
			if runtimeNode["id"] == nodeID {
				return original, runtimeNode, nil
			}
		}
		return Node{}, nil, errors.New("节点缺少 DSH 配置，请重新执行接入命令修复")
	}
	alias := nodeID
	// Prefer the system hostname as the visible SSH alias, with a stable unique
	// identifier if another configured node already uses that hostname.
	if nodeAlias.MatchString(device.Hostname) {
		alias = device.Hostname
		for _, n := range s.data.Nodes {
			if n.ID != nodeID && (n.DisplayName() == alias || strings.TrimPrefix(n.SSHHost, "root@") == alias) {
				alias = nodeID
				break
			}
		}
		if address, exists := hostAddresses[alias]; exists && !(address == device.Address && strings.Contains(string(sshConfig), "# BEGIN relay-node "+nodeID)) {
			alias = nodeID
		}
	}
	if original.ID != "" {
		alias = strings.TrimPrefix(original.SSHHost, "root@")
	}
	known := join.IdentityFile + ".known_hosts"
	if err := writePrivateBytes(known, []byte(nodeID+" "+device.HostKey+"\n")); err != nil {
		return Node{}, nil, err
	}
	node := Node{ID: nodeID, OwnerID: join.OwnerID, Hostname: device.Hostname, SSHHost: "root@" + alias, IdentityFile: join.IdentityFile, Binary: "/opt/relay/node/bin/relay-node", ProjectRoot: "/opt/relay/projects", SetupState: "registering", EnrollmentDevice: &device,
		Name: original.Name, NameCustomized: original.NameCustomized, Port: original.Port}
	if original.ProjectRoot != "" {
		node.ProjectRoot = original.ProjectRoot
	}
	runtimeNode := map[string]any{"id": node.ID, "skillDirectories": []string{}, "mcp": []any{},
		"ssh": map[string]any{"host": node.SSHHost, "workspace": node.ProjectRoot, "helper": "/opt/relay/node/node_modules/@deepseek-ai/dsh-ssh/lib/helper.js", "helperHash": helperHash,
			"launch": map[string]any{"kind": "node-script", "node": "/opt/relay/node/bin/node", "bootstrapPath": "/opt/relay/node/node_modules/@deepseek-ai/dsh-ptc-runtime-node/lib/process.js", "bootstrapHash": ptcHash}},
		"ptc": map[string]any{"executable": "/opt/relay/node/bin/node", "bootstrapPath": "/opt/relay/node/node_modules/@deepseek-ai/dsh-ptc-runtime-node/lib/process.js"}}
	beforeSSH, err := os.ReadFile(s.data.NodeSSHConfig)
	if os.IsNotExist(err) {
		beforeSSH, err = nil, nil
	}
	if err != nil {
		return Node{}, nil, errors.New("无法读取受管 SSH 配置")
	}
	start, end := "# BEGIN relay-node "+nodeID, "# END relay-node "+nodeID
	content := string(beforeSSH)
	if a := strings.Index(content, start); a >= 0 {
		if b := strings.Index(content[a:], end); b >= 0 {
			content = content[:a] + content[a+b+len(end):]
		}
	}
	quote := func(v string) string {
		return `"` + strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), `"`, `\"`) + `"`
	}
	block := fmt.Sprintf("\n%s\nHost %s %s\n  HostName %s\n  User root\n  IdentityFile %s\n  IdentitiesOnly yes\n  HostKeyAlias %s\n  UserKnownHostsFile %s\n  StrictHostKeyChecking yes\n  ForwardAgent no\n%s\n", start, alias, nodeID, device.Address, quote(join.IdentityFile), nodeID, quote(known), end)
	beforeRuntime, err := os.ReadFile(s.data.NodeRuntimeConfig)
	if err != nil {
		return Node{}, nil, errors.New("无法读取 DSH 配置")
	}
	var runtimeConfig map[string]any
	if json.Unmarshal(beforeRuntime, &runtimeConfig) != nil {
		return Node{}, nil, errors.New("DSH 配置无效")
	}
	list, _ := runtimeConfig["nodes"].([]any)
	replaced := false
	for i, value := range list {
		if row, ok := value.(map[string]any); ok && row["id"] == node.ID {
			list[i] = runtimeNode
			replaced = true
		}
	}
	if !replaced {
		list = append(list, runtimeNode)
	}
	runtimeConfig["nodes"] = list
	afterRuntime, err := json.MarshalIndent(runtimeConfig, "", "  ")
	if err != nil {
		return Node{}, nil, err
	}
	d := clone(s.data)
	replaced = false
	for i, n := range d.Nodes {
		if n.ID == node.ID {
			d.Nodes[i] = node
			replaced = true
		}
	}
	if !replaced {
		d.Nodes = append(d.Nodes, node)
	}
	d.NodeJoins[index].Device, d.NodeJoins[index].State, d.NodeJoins[index].Error = &device, "registering", ""
	if err := writePrivateBytes(s.data.NodeSSHConfig, []byte(content+block)); err != nil {
		return Node{}, nil, err
	}
	if err := writePrivateBytes(s.data.NodeRuntimeConfig, append(afterRuntime, '\n')); err != nil {
		return Node{}, nil, errors.Join(err, writePrivateBytes(s.data.NodeSSHConfig, beforeSSH))
	}
	if err := s.persistLocked(d); err != nil {
		return Node{}, nil, errors.Join(err, writePrivateBytes(s.data.NodeSSHConfig, beforeSSH), writePrivateBytes(s.data.NodeRuntimeConfig, beforeRuntime))
	}
	s.data = d
	return node, runtimeNode, nil
}

// Removal only edits controller-owned connection files; an offline machine
// must never prevent its registration from being removed.
func (s *Store) DeleteNode(id, owner string, admin ...bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "local" || !identifier.MatchString(id) {
		return errors.New("控制主机不能删除")
	}
	var node Node
	for _, n := range s.data.Nodes {
		if n.ID == id {
			node = n
			break
		}
	}
	if node.ID == "" {
		return nil
	}
	if node.OwnerID != "" && node.OwnerID != owner && !(len(admin) > 0 && admin[0]) {
		return errors.New("只能删除本人的节点")
	}
	d := clone(s.data)
	nodes := make([]Node, 0, len(d.Nodes))
	for _, n := range d.Nodes {
		if n.ID != id {
			nodes = append(nodes, n)
		}
	}
	d.Nodes = nodes
	joins := make([]NodeJoin, 0, len(d.NodeJoins))
	for _, j := range d.NodeJoins {
		if j.nodeID() != id {
			joins = append(joins, j)
		}
	}
	d.NodeJoins = joins
	var beforeSSH, beforeRuntime []byte
	var err error
	if s.data.NodeSSHConfig != "" {
		beforeSSH, err = os.ReadFile(s.data.NodeSSHConfig)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if s.data.NodeRuntimeConfig != "" {
		beforeRuntime, err = os.ReadFile(s.data.NodeRuntimeConfig)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	content := string(beforeSSH)
	start, end := "# BEGIN relay-node "+id, "# END relay-node "+id
	if a := strings.Index(content, start); a >= 0 {
		b := strings.Index(content[a:], end)
		if b < 0 {
			return errors.New("节点 SSH 配置块不完整，未删除")
		}
		content = content[:a] + content[a+b+len(end):]
	}
	afterRuntime := beforeRuntime
	if len(beforeRuntime) > 0 {
		var config map[string]any
		if err := json.Unmarshal(beforeRuntime, &config); err != nil {
			return err
		}
		rows, _ := config["nodes"].([]any)
		kept := make([]any, 0, len(rows))
		for _, value := range rows {
			row, ok := value.(map[string]any)
			if !ok || row["id"] != id {
				kept = append(kept, value)
			}
		}
		config["nodes"] = kept
		afterRuntime, err = json.MarshalIndent(config, "", "  ")
		if err != nil {
			return err
		}
		afterRuntime = append(afterRuntime, '\n')
	}
	if len(beforeSSH) > 0 {
		if err := writePrivateBytes(s.data.NodeSSHConfig, []byte(content)); err != nil {
			return err
		}
	}
	if len(beforeRuntime) > 0 {
		if err := writePrivateBytes(s.data.NodeRuntimeConfig, afterRuntime); err != nil {
			if len(beforeSSH) > 0 {
				err = errors.Join(err, writePrivateBytes(s.data.NodeSSHConfig, beforeSSH))
			}
			return err
		}
	}
	if err := s.persistLocked(d); err != nil {
		if len(beforeSSH) > 0 {
			err = errors.Join(err, writePrivateBytes(s.data.NodeSSHConfig, beforeSSH))
		}
		if len(beforeRuntime) > 0 {
			err = errors.Join(err, writePrivateBytes(s.data.NodeRuntimeConfig, beforeRuntime))
		}
		return err
	}
	s.data = d
	return nil
}

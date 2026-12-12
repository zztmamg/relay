// Package localconfig owns local connection configuration. Secrets never enter
// the task database, activity log, or browser responses.
package localconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/tailscale/hujson"
)

type Node struct {
	OwnerID        string `json:"owner_id,omitempty"`
	ProjectRoot    string `json:"project_root,omitempty"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	NameCustomized bool   `json:"name_customized,omitempty"`
	Hostname       string `json:"hostname,omitempty"`
	SSHHost        string `json:"ssh_host"`
	Port           int    `json:"port,omitempty"`
	IdentityFile   string `json:"identity_file,omitempty"`
	Binary         string `json:"binary"`
	SetupState     string `json:"setup_state,omitempty"`
	// SetupError is why the last join attempt failed, as the installer
	// reported it; cleared when a later attempt makes progress.
	SetupError       string          `json:"setup_error,omitempty"`
	EnrollmentDevice *NodeJoinDevice `json:"enrollment_device,omitempty"`
}

type DingTalk struct {
	WebURL       string `json:"web_url,omitempty"`
	Revision     string `json:"revision,omitempty"`
	DWSProfile   string `json:"dws_profile,omitempty"`
	Enabled      bool   `json:"enabled"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	CorpID       string `json:"corp_id,omitempty"`
	OwnerIDs     string `json:"owner_ids,omitempty"`
	MemberIDs    string `json:"member_ids,omitempty"`
}

type Data struct {
	MCP               []MCPServer               `json:"mcp,omitempty"`
	MCPRevision       int64                     `json:"mcp_revision,omitempty"`
	Providers         map[string]map[string]any `json:"providers"`
	DingTalk          DingTalk                  `json:"dingtalk"`
	Nodes             []Node                    `json:"nodes"`
	LocalNodeName     string                    `json:"local_node_name,omitempty"`
	NodeSSHConfig     string                    `json:"node_ssh_config,omitempty"`
	NodeRuntimeConfig string                    `json:"node_runtime_config,omitempty"`
	NodeJoins         []NodeJoin                `json:"node_joins,omitempty"`
}

func localNodeName(name string) string {
	if name == "" {
		if host, err := os.Hostname(); err == nil && host != "" {
			return host
		}
		return "local"
	}
	return name
}

func (n Node) DisplayName() string {
	if n.NameCustomized && n.Name != "" {
		return n.Name
	}
	if n.Hostname != "" {
		return n.Hostname
	}
	return n.ID
}

type Store struct {
	mu   sync.Mutex
	dir  string
	data Data
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,79}$`)
var sshHost = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.@:-]{0,199}$`)

func Open(dir string) (*Store, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, data: Data{Providers: map[string]map[string]any{}, Nodes: []Node{}}}
	b, err := os.ReadFile(filepath.Join(dir, "connections.json"))
	if err == nil {
		if err := json.Unmarshal(b, &s.data); err != nil {
			return nil, errors.New("connection configuration is invalid")
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	} else {
		home, _ := os.UserHomeDir()
		if b, readErr := os.ReadFile(filepath.Join(home, ".pi", "agent", "models.json")); readErr == nil {
			b, readErr = hujson.Standardize(b)
			if readErr != nil {
				return nil, errors.New("local Pi model configuration is invalid JSONC")
			}
			if err := json.Unmarshal(b, &s.data); err != nil {
				return nil, errors.New("cannot import local Pi providers")
			}
		}
		s.data.DingTalk = DingTalk{Enabled: os.Getenv("RELAY_DINGTALK_CLIENT_ID") != "", ClientID: os.Getenv("RELAY_DINGTALK_CLIENT_ID"), ClientSecret: os.Getenv("RELAY_DINGTALK_CLIENT_SECRET"), CorpID: os.Getenv("RELAY_DINGTALK_CORP_ID"), OwnerIDs: os.Getenv("RELAY_DINGTALK_OWNER_IDS"), MemberIDs: os.Getenv("RELAY_DINGTALK_MEMBER_IDS")}
	}
	if s.data.Providers == nil {
		s.data.Providers = map[string]map[string]any{}
	}
	if err := s.persistLocked(s.data); err != nil {
		return nil, err
	}
	return s, nil
}

func WritePrivate(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateBytes(path, append(b, '\n'))
}

func writePrivateBytes(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func (s *Store) PiDir() string { return filepath.Join(s.dir, "pi") }

func (s *Store) persistLocked(d Data) error {
	// Readers only use the in-memory snapshot after both private files exist.
	providers := make(map[string]map[string]any, len(d.Providers))
	for id, p := range d.Providers {
		providers[id] = nativeProvider(p)
	}
	if err := WritePrivate(filepath.Join(s.PiDir(), "models.json"), map[string]any{"providers": providers}); err != nil {
		return err
	}
	return WritePrivate(filepath.Join(s.dir, "connections.json"), d)
}

func clone[T any](v T) T {
	b, _ := json.Marshal(v)
	var result T
	_ = json.Unmarshal(b, &result)
	return result
}

func publicModel(m map[string]any) map[string]any {
	r := map[string]any{}
	for _, k := range []string{"id", "name", "reasoning", "reasoningEfforts", "input", "contextWindow", "maxTokens", "api", "baseUrl", "compat", "thinkingLevelMap", "catalog"} {
		if v, ok := m[k]; ok {
			r[k] = v
		}
	}
	return r
}

func publicProvider(id string, p map[string]any) map[string]any {
	r := map[string]any{"id": id, "name": p["name"], "base_url": p["baseUrl"], "api": p["api"], "compat": p["compat"], "key_configured": p["apiKey"] != nil && p["apiKey"] != "", "models": []any{}}
	models := []any{}
	if list, ok := p["models"].([]any); ok {
		for _, v := range list {
			if m, ok := v.(map[string]any); ok {
				models = append(models, publicModel(m))
			}
		}
	}
	r["models"] = models
	return r
}

func (s *Store) Public() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.data.Providers))
	for id := range s.data.Providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	providers := []any{}
	for _, id := range ids {
		providers = append(providers, publicProvider(id, s.data.Providers[id]))
	}
	d := s.data.DingTalk
	configured := d.ClientSecret != ""
	d.ClientSecret = ""
	nodes := s.nodesLocked()
	for i := range nodes {
		nodes[i].EnrollmentDevice = nil
	}
	return clone(map[string]any{"providers": providers, "dingtalk": d, "dingtalk_secret_configured": configured, "nodes": nodes, "local_node_name": localNodeName(s.data.LocalNodeName), "mcp": s.mcpViewsLocked("")})
}

func validURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("Base URL must be an http(s) address without credentials, query or fragment")
	}
	return nil
}

func validAPI(api string) bool {
	return api == "openai-completions" || api == "openai-responses" || api == "anthropic-messages" || api == "google-generative-ai"
}

func (s *Store) SaveProvider(raw json.RawMessage) (any, error) {
	var in struct {
		ID      string           `json:"id"`
		Name    string           `json:"name"`
		BaseURL string           `json:"base_url"`
		API     string           `json:"api"`
		Key     *string          `json:"api_key"`
		Compat  map[string]any   `json:"compat"`
		Models  []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, errors.New("invalid provider")
	}
	if strings.TrimSpace(in.API) == "" {
		in.API = "openai-responses"
	}
	if !identifier.MatchString(in.ID) || !validAPI(in.API) {
		return nil, errors.New("choose a provider ID and supported API format")
	}
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if err := validURL(in.BaseURL); err != nil {
		return nil, err
	}
	if in.Key != nil && strings.HasPrefix(*in.Key, "!") {
		return nil, errors.New("API keys entered in the browser must be literal values")
	}
	seenModels := map[string]bool{}
	for _, m := range in.Models {
		id, _ := m["id"].(string)
		if strings.TrimSpace(id) == "" || len(id) > 300 || seenModels[id] {
			return nil, errors.New("model IDs must be non-empty and unique")
		}
		seenModels[id] = true
		if value, ok := m["catalog"]; ok {
			body, err := json.Marshal(value)
			var catalog CatalogMetadata
			if err != nil || json.Unmarshal(body, &catalog) != nil {
				return nil, errors.New("invalid model catalog metadata")
			}
			if _, err := time.Parse(time.RFC3339, catalog.FetchedAt); err != nil {
				return nil, errors.New("invalid model catalog timestamp")
			}
			m["catalog"] = normalizedCatalog(catalog)
		}
		if api, ok := m["api"].(string); ok && api != "" && !validAPI(api) {
			return nil, errors.New("unsupported model API format")
		}
		if base, ok := m["baseUrl"].(string); ok {
			if err := validURL(base); err != nil {
				return nil, err
			}
		}
		for _, k := range []string{"apiKey", "headers"} {
			if m[k] != nil {
				return nil, errors.New("store credentials on the provider, not individual models")
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := clone(s.data)
	p := d.Providers[in.ID]
	if p == nil {
		p = map[string]any{}
	}
	connectionChanged := p["baseUrl"] != in.BaseURL || p["api"] != in.API || (in.Key != nil && *in.Key != "" && p["apiKey"] != *in.Key)
	for _, m := range in.Models {
		base, _ := m["baseUrl"].(string)
		if connectionChanged || (base != "" && strings.TrimRight(base, "/") != in.BaseURL) {
			delete(m, "catalog")
		}
	}
	p["name"], p["baseUrl"], p["api"] = in.Name, in.BaseURL, in.API
	if in.Key != nil && *in.Key != "" {
		p["apiKey"] = *in.Key
	}
	if in.Compat != nil {
		p["compat"] = in.Compat
	}
	if in.Models != nil {
		b, _ := json.Marshal(in.Models)
		var list []any
		_ = json.Unmarshal(b, &list)
		p["models"] = list
	}
	if p["models"] == nil {
		p["models"] = []any{}
	}
	if connectionChanged {
		// Also invalidate stored declarations when the caller omitted models.
		if models, ok := p["models"].([]any); ok {
			for _, value := range models {
				if m, ok := value.(map[string]any); ok {
					delete(m, "catalog")
				}
			}
		}
	}
	d.Providers[in.ID] = p
	if err := s.persistLocked(d); err != nil {
		return nil, errors.New("could not save provider configuration")
	}
	s.data = d
	return publicProvider(in.ID, p), nil
}

func (s *Store) Provider(id string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.data.Providers[id]
	if !ok {
		return nil, errors.New("provider not found")
	}
	return clone(p), nil
}

func (s *Store) ModelConfig(spec string) (map[string]any, error) {
	id, model, ok := strings.Cut(spec, "/")
	if !ok {
		return nil, errors.New("select a provider/model before remote execution")
	}
	p, err := s.Provider(id)
	if err != nil {
		return nil, err
	}
	selected := []any{}
	if list, ok := p["models"].([]any); ok {
		for _, v := range list {
			m, ok := v.(map[string]any)
			if ok && m["id"] == model {
				selected = append(selected, m)
			}
		}
	}
	if len(selected) != 1 {
		return nil, errors.New("model is not registered in this provider")
	}
	p["models"] = selected
	if value, exists := p["apiKey"]; exists {
		resolved, err := literal(value)
		if err != nil {
			return nil, err
		}
		p["apiKey"] = resolved
	}
	if headers, ok := p["headers"].(map[string]any); ok {
		for name, value := range headers {
			resolved, err := literal(value)
			if err != nil {
				return nil, err
			}
			headers[name] = resolved
		}
	}
	return map[string]any{"providers": map[string]any{id: nativeProvider(p)}}, nil
}

func literal(value any) (string, error) {
	s, _ := value.(string)
	if strings.HasPrefix(s, "!") {
		return "", errors.New("command credentials cannot be resolved by the connection test; enter a literal API key")
	}
	if env, ok := os.LookupEnv(s); ok {
		return env, nil
	}
	return s, nil
}

func (s *Store) Discover(ctx context.Context, id string) (any, error) {
	p, err := s.Provider(id)
	if err != nil {
		return nil, err
	}
	base, _ := p["baseUrl"].(string)
	if err := validURL(base); err != nil {
		return nil, err
	}
	key, err := literal(p["apiKey"])
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimRight(base, "/") + "/models"
	api, _ := p["api"].(string)
	if api == "anthropic-messages" && !strings.HasSuffix(strings.TrimRight(base, "/"), "/v1") {
		endpoint = strings.TrimRight(base, "/") + "/v1/models"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid model list URL")
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		if api == "anthropic-messages" {
			req.Header.Set("x-api-key", key)
			req.Header.Set("anthropic-version", "2023-06-01")
		} else if api == "google-generative-ai" {
			req.Header.Set("x-goog-api-key", key)
		} else {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	if headers, ok := p["headers"].(map[string]any); ok {
		for k, v := range headers {
			value, err := literal(v)
			if err != nil {
				return nil, err
			}
			req.Header.Set(k, value)
		}
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("provider redirects are not allowed") }}
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("cannot reach model list endpoint; check the Base URL and network")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("model list returned HTTP %d; check the URL, key and API format, or add model IDs manually", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if err != nil {
		return nil, errors.New("读取上游模型列表失败，未更新列表")
	}
	if len(body) > 2<<20 {
		return nil, errors.New("上游模型列表超过 2 MiB，未更新列表")
	}
	return parseModelCatalog(body)
}

func (s *Store) DingTalk() DingTalk { s.mu.Lock(); defer s.mu.Unlock(); return s.data.DingTalk }

func (s *Store) SaveDingTalk(in DingTalk) error {
	in.ClientID = strings.TrimSpace(in.ClientID)
	in.ClientSecret = strings.TrimSpace(in.ClientSecret)
	in.CorpID = strings.TrimSpace(in.CorpID)
	in.WebURL = strings.TrimRight(strings.TrimSpace(in.WebURL), "/")
	if in.WebURL != "" {
		u, err := url.Parse(in.WebURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("工作台地址必须是有效的 HTTP(S) 地址")
		}
	}

	in.Revision = fmt.Sprintf("%d", time.Now().UnixNano())
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.data.DingTalk
	if in.ClientSecret == "" {
		in.ClientSecret = prev.ClientSecret
	}
	if in.WebURL == "" {
		in.WebURL = prev.WebURL
	}
	if in.CorpID == "" {
		in.CorpID = prev.CorpID
	}
	if in.DWSProfile == "" {
		in.DWSProfile = prev.DWSProfile
	}
	if in.OwnerIDs == "" {
		in.OwnerIDs = prev.OwnerIDs
	}
	if in.MemberIDs == "" {
		in.MemberIDs = prev.MemberIDs
	}
	if in.Enabled && (in.ClientID == "" || in.ClientSecret == "") {
		return errors.New("启用钉钉连接需要填写 Client ID 和 Client Secret")
	}
	d := clone(s.data)
	d.DingTalk = in
	if err := s.persistLocked(d); err != nil {
		return errors.New("could not save DingTalk configuration")
	}
	s.data = d
	return nil
}

func (s *Store) nodesLocked() []Node {
	nodes := clone(s.data.Nodes)
	for i := range nodes {
		nodes[i].Name = nodes[i].DisplayName()
	}
	return nodes
}

func (s *Store) Nodes() []Node { s.mu.Lock(); defer s.mu.Unlock(); return s.nodesLocked() }
func (s *Store) LocalNodeName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return localNodeName(s.data.LocalNodeName)
}

// RenameNode keeps a remote node name and its SSH alias in the same save operation.
func (s *Store) RenameNode(id, name string, access ...NodeAccess) error {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("名称须为 1 至 80 个字符，且不能包含控制字符")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := clone(s.data)
	remoteIndex := -1
	if id == "local" {
		if len(access) > 0 && !access[0].Admin {
			return errors.New("仅管理员可修改控制主机")
		}
		d.LocalNodeName = name
	} else {
		found := false
		for i := range d.Nodes {
			if d.Nodes[i].ID == id {
				if len(access) > 0 && !access[0].CanManage(d.Nodes[i]) {
					return errors.New("无权管理此节点")
				}
				d.Nodes[i].Name = name
				d.Nodes[i].NameCustomized = true
				remoteIndex = i
				found = true
				break
			}
		}
		if !found {
			return errors.New("节点不存在")
		}
	}
	if remoteIndex >= 0 {
		if err := s.persistNodeRenameLocked(d, remoteIndex); err != nil {
			return err
		}
	} else if err := s.persistLocked(d); err != nil {
		return errors.New("无法保存节点名称")
	}
	s.data = d
	return nil
}

// RememberNodeHostname retains the last observed system name for offline display.
func (s *Store) RememberNodeHostname(id, hostname string) error {
	if hostname == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, node := range s.data.Nodes {
		if node.ID != id {
			continue
		}
		if node.Hostname == hostname {
			return nil
		}
		d := clone(s.data)
		d.Nodes[i].Hostname = hostname
		if err := s.persistLocked(d); err != nil {
			return errors.New("无法保存系统主机名")
		}
		s.data = d
		return nil
	}
	return errors.New("节点不存在")
}

func (s *Store) Node(id string) (Node, error) {
	for _, n := range s.Nodes() {
		if n.ID == id {
			return n, nil
		}
	}
	return Node{}, errors.New("execution host is not registered")
}
func (s *Store) SaveNode(n Node, access ...NodeAccess) error {
	if n.ID == "local" || !identifier.MatchString(n.ID) || !sshHost.MatchString(n.SSHHost) || n.Port < 0 || n.Port > 65535 {
		return errors.New("invalid host ID, SSH address or port")
	}
	if n.Binary == "" {
		n.Binary = "/opt/relay/bin/relay-node"
	}
	if !strings.HasPrefix(n.Binary, "/") || strings.ContainsAny(n.Binary, "\n\r\x00") {
		return errors.New("node executable must be an absolute path")
	}
	if n.IdentityFile != "" && !filepath.IsAbs(n.IdentityFile) {
		return errors.New("SSH identity file must be an absolute local path")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n.Name = strings.TrimSpace(n.Name)
	if len([]rune(n.Name)) > 80 || strings.IndexFunc(n.Name, unicode.IsControl) >= 0 {
		return errors.New("名称最多 80 个字符，且不能包含控制字符")
	}
	n.NameCustomized = n.Name != ""
	n.SetupState, n.SetupError = "", ""
	n.EnrollmentDevice = nil
	n.Hostname = ""
	if len(access) > 0 {
		n.OwnerID = access[0].UserID
	}
	d := clone(s.data)
	found := false
	renameIndex := -1
	for i, x := range d.Nodes {
		if x.ID == n.ID {
			if len(access) > 0 {
				if !access[0].CanManage(x) {
					return errors.New("无权管理此节点")
				}
				if !access[0].Admin && (n.SSHHost != x.SSHHost || n.IdentityFile != x.IdentityFile) {
					return errors.New("SSH 地址与控制端密钥由接入命令维护，请重新接入以更新")
				}
				n.OwnerID = access[0].Owner(x)
			}
			n.SetupState = x.SetupState
			n.EnrollmentDevice = x.EnrollmentDevice
			n.Hostname = x.Hostname
			if n.Name == x.DisplayName() {
				n.NameCustomized = x.NameCustomized
			}
			if n.DisplayName() != x.DisplayName() {
				renameIndex = i
			}
			d.Nodes[i] = n
			found = true
		}
	}
	if !found {
		if len(access) > 0 && !access[0].Admin {
			return errors.New("请使用安装命令接入本人节点")
		}
		d.Nodes = append(d.Nodes, n)
	}
	var err error
	if renameIndex >= 0 {
		err = s.persistNodeRenameLocked(d, renameIndex)
	} else {
		err = s.persistLocked(d)
	}
	if err != nil {
		if renameIndex >= 0 {
			return err
		}
		return errors.New("could not save host")
	}
	s.data = d
	return nil
}

// BindDWSProfile compares the saved configuration under the same lock as the
// write. An OAuth completion must not overwrite edits made during authorization.
func (s *Store) BindDWSProfile(revision, expectedCorp, expectedProfile, corp, user string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.data.DingTalk
	if corp == "" || user == "" {
		return errors.New("授权账号信息不完整，未替换配置")
	}
	profile := corp + ":" + user
	if expectedCorp != "" && (c.CorpID != expectedCorp || corp != expectedCorp) {
		return errors.New("授权企业与机器人企业不一致，未替换配置")
	}
	if strings.TrimSpace(c.OwnerIDs) != "" {
		owner := false
		for _, id := range strings.Split(c.OwnerIDs, ",") {
			if strings.TrimSpace(id) == user {
				owner = true
			}
		}
		if !owner {
			return errors.New("授权账号不是已绑定的所有者，未替换配置")
		}
	}
	if expectedProfile != "" && expectedProfile != profile {
		return errors.New("授权账号与原账号不一致，未接管原操作")
	}
	if c.DWSProfile == profile && (c.CorpID == corp) {
		return nil
	}
	if c.Revision != revision || c.DWSProfile != expectedProfile {
		return errors.New("授权期间配置已修改，请重新授权")
	}
	d := clone(s.data)
	d.DingTalk.DWSProfile = profile
	if d.DingTalk.CorpID == "" {
		d.DingTalk.CorpID = corp
	}
	d.DingTalk.Revision = fmt.Sprintf("%d", time.Now().UnixNano())
	if err := s.persistLocked(d); err != nil {
		return errors.New("无法保存授权账号")
	}
	s.data = d
	return nil
}

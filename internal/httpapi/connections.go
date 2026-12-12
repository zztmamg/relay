package httpapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
	"sync"
	"time"

	"relay/internal/dingtalkops"
	"relay/internal/execnode"
	"relay/internal/localconfig"
	"relay/internal/model"
)

func (s *Server) connections(w http.ResponseWriter, r *http.Request, actor model.Actor) {
	actor = s.e.CanonicalActor(actor)
	if s.cfg.Connections == nil {
		writeError(w, 503, "connection management is not configured")
		return
	}
	if r.URL.Path == "/api/connections/dingtalk/project-group" {
		s.dingTalkProjectGroup(w, r, actor, dingtalkops.Run)
		return
	}
	if r.URL.Path == "/api/connections/dingtalk/dws-auth" || r.URL.Path == "/api/connections/dingtalk/dws-auth/cancel" {
		if !actor.IsOwner() {
			writeError(w, 403, "owner required")
			return
		}
		var job dingtalkops.AuthJob
		var err error
		host, _, splitErr := net.SplitHostPort(r.RemoteAddr)
		requestHost := r.URL.Hostname()
		if requestHost == "" {
			requestHost = r.Host
			if h, _, e := net.SplitHostPort(requestHost); e == nil {
				requestHost = h
			}
		}
		local := splitErr == nil && net.ParseIP(host).IsLoopback() &&
			(requestHost == "localhost" || requestHost == "127.0.0.1" || requestHost == "::1" || requestHost == "[::1]")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/connections/dingtalk/dws-auth":
			job = s.dwsAuth.Status(s.cfg.Connections)
		case r.Method == http.MethodPost && r.URL.Path == "/api/connections/dingtalk/dws-auth":
			if !local {
				writeError(w, 400, "请在运行 Relay 的电脑上通过 localhost 或 127.0.0.1 打开工作台，完成网页授权")
				return
			}

			job, err = s.dwsAuth.Start(s.cfg.Connections)
		case r.Method == http.MethodPost && r.URL.Path == "/api/connections/dingtalk/dws-auth/cancel":
			var in struct {
				ID string `json:"id"`
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil {
				writeError(w, 400, "authorization ID required")
				return
			}
			job, err = s.dwsAuth.Cancel(s.cfg.Connections, in.ID)
		default:
			writeError(w, 405, "method not allowed")
			return
		}
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		// Only the browser on the control host can complete the local callback.
		// Never send a challenge URL to another computer, even to the owner.
		if !local {
			job.URL = ""
		}
		job.Code, job.ExpectedCorp, job.ExpectedProfile, job.Revision = "", "", "", ""
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, struct {
			dingtalkops.AuthJob
			CanStart bool `json:"can_start"`
		}{job, local})
		return
	}
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case "/api/connections/dingtalk/operations":
			if !actor.IsOwner() {
				writeError(w, 403, "owner required")
				return
			}
			jobs, err := dingtalkops.ListJobs(s.cfg.Connections)
			if err != nil {
				writeError(w, 500, "cannot read group operation records")
				return
			}
			writeJSON(w, 200, map[string]any{"operations": jobs})
			return
		case "/api/connections/dingtalk/doctor":
			// Runs DWS and fetches an application token: owner only.
			if !actor.IsOwner() {
				writeError(w, 403, "只有平台所有者可以运行钉钉体检")
				return
			}
			report := dingtalkops.CheckedDoctor(r.Context(), s.cfg.Connections, dingtalkops.Run)
			appStatus, appDetail := "passed", "应用 accessToken 已验证；不代表所有业务权限均已授予"
			if _, err := dingtalkops.AppToken(r.Context(), s.cfg.Connections.DingTalk()); err != nil {
				appStatus = "failed"
				appDetail = err.Error()
				report.Ready = false
			}
			report.Checks = append(report.Checks, dingtalkops.Check{ID: "application_token", Status: appStatus, Detail: appDetail})
			state, _ := s.e.State(actor)
			status := "failed"
			detail := "Stream 尚未连接"
			if state.Health.IM.Connected {
				status = "passed"
				detail = "Stream 已连接"
			} else {
				report.Ready = false
			}
			report.Checks = append(report.Checks, dingtalkops.Check{ID: "stream", Status: status, Detail: detail})
			writeJSON(w, 200, report)
			return
		case "/api/connections":
			writeJSON(w, 200, s.connectionView(r.Context(), actor))
			return
		case "/api/connections/node/update":
			// Progress of a node's component update; only whoever manages the node.
			id := r.URL.Query().Get("id")
			node, nodeErr := s.cfg.Connections.Node(id)
			if nodeErr != nil || !s.nodeAccess(actor).CanManage(node) {
				writeError(w, 404, "节点不存在")
				return
			}
			job, found := s.nodeUpdates.get(id)
			writeJSON(w, 200, map[string]any{"update": job, "found": found})
			return
		case "/api/nodes":
			nodes, localVisible := s.visibleNodes(actor)
			access := s.nodeAccess(actor)
			inspect := func(node localconfig.Node) execnode.Info {
				return sharedNodeInfo(s.inspectNode(r.Context(), node), nodeDisplayName(node, false), access.CanManage(node))
			}
			localInfo := func() execnode.Info { return sharedNodeInfo(s.localNodeInfo(), "控制主机", access.Admin) }
			if id := r.URL.Query().Get("node"); id != "" {
				if id == "local" && localVisible {
					writeJSON(w, 200, map[string]any{"nodes": []execnode.Info{localInfo()}})
					return
				}
				for _, node := range nodes {
					if node.ID == id {
						info := inspect(node)
						writeJSON(w, 200, map[string]any{"nodes": []execnode.Info{info}})
						return
					}
				}
				writeError(w, 404, "node not found")
				return
			}
			infos := make([]execnode.Info, len(nodes))
			var wg sync.WaitGroup
			for i, n := range nodes {
				wg.Add(1)
				go func(i int, n localconfig.Node) {
					defer wg.Done()
					infos[i] = inspect(n)
				}(i, n)
			}
			wg.Wait()
			if localVisible {
				infos = append([]execnode.Info{localInfo()}, infos...)
			}
			writeJSON(w, 200, map[string]any{"nodes": infos})
			return
		}
		writeError(w, 404, "route not found")
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	nodeMutation := r.URL.Path == "/api/connections/node" || r.URL.Path == "/api/connections/node/name" || r.URL.Path == "/api/connections/node/delete" || r.URL.Path == "/api/connections/node/update"
	if !actor.IsOwner() && !nodeMutation {
		writeError(w, 403, "only the workspace owner may change connections")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeError(w, 400, "invalid JSON")
		return
	}
	var result any = map[string]any{"ok": true}
	var err error
	access := s.nodeAccess(actor)
	switch r.URL.Path {
	case "/api/connections/dingtalk/reconcile":
		var in struct {
			ID             string `json:"id"`
			ConversationID string `json:"conversation_id"`
			Received       bool   `json:"received"`
			NotCompleted   bool   `json:"not_completed"`
		}
		if json.Unmarshal(raw, &in) != nil {
			writeError(w, 400, "invalid reconciliation input")
			return
		}
		result, err = dingtalkops.ReconcileGroup(r.Context(), s.cfg.Connections, dingtalkops.Run, in.ID, in.ConversationID, in.Received, in.NotCompleted)
	case "/api/connections/dingtalk/resume":
		var in struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &in) != nil {
			writeError(w, 400, "operation ID required")
			return
		}
		var job dingtalkops.Job
		job, err = dingtalkops.LoadJob(s.cfg.Connections, in.ID)
		if err == nil {
			if strings.HasPrefix(job.ID, "prj-") {
				result, err = s.e.Execute(r.Context(), actor, model.Command{Type: "project.group.provision", Payload: map[string]any{"project_id": job.ID}})
			} else if job.Transport == "app" {
				// Manual retry still requires the current project binding or a bound DM owner/member.
				c := s.cfg.Connections.DingTalk()
				valid := false
				if job.RecipientID != "" {
					for _, id := range strings.Split(c.OwnerIDs+","+c.MemberIDs, ",") {
						if strings.TrimSpace(id) == job.RecipientID {
							valid = true
						}
					}
					if !valid {
						_, valid = s.e.LinkedActor("dingtalk", job.CorpID, c.ClientID, "dingtalk:"+job.RecipientID)
					}
				} else {
					state, _ := s.e.State(actor)
					for _, binding := range state.GroupBindings {
						if (c.CorpID == "" || binding.CorpID == c.CorpID) && binding.AccountID == c.ClientID && binding.ConversationID == job.ConversationID {
							valid = true
						}
					}
				}
				if !valid {
					writeError(w, 400, "通知目标已解绑，不能继续发送")
					return
				}
				err = dingtalkops.SendRobotOnce(r.Context(), s.cfg.Connections, job.ID, job.ConversationID, job.RecipientID, job.Text)
			} else if job.UserID == "" {
				err = dingtalkops.SendOnce(r.Context(), s.cfg.Connections, dingtalkops.Run, job.ID, job.ConversationID, job.Text)
			} else {
				result, err = dingtalkops.CreateGroup(r.Context(), s.cfg.Connections, dingtalkops.Run, job.ID, job.Name, job.UserID, job.Text)
			}
		}
	case "/api/connections/dingtalk/test":
		c := s.cfg.Connections.DingTalk()
		parts := strings.Split(c.DWSProfile, ":")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" || (c.CorpID != "" && parts[0] != c.CorpID) || c.Revision == "" {
			writeError(w, 400, "请先完成当前组织的 DWS 授权配置")
			return
		}
		if strings.TrimSpace(c.OwnerIDs) != "" {
			authorized := false
			for _, id := range strings.Split(c.OwnerIDs, ",") {
				if strings.TrimSpace(id) == parts[1] {
					authorized = true
				}
			}
			if !authorized {
				writeError(w, 403, "连接测试需要已绑定的所有者授权账号")
				return
			}
		}
		result, err = dingtalkops.CreateGroup(r.Context(), s.cfg.Connections, dingtalkops.Run, "doctor-"+c.Revision, "Relay · 连接测试", parts[1], "Relay 钉钉连接测试：建群与机器人入群已完成。这是授权测试群，不会创建开发任务。")
	case "/api/connections/provider":
		result, err = s.cfg.Connections.SaveProvider(raw)
	case "/api/connections/models":
		var in struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &in) != nil {
			writeError(w, 400, "provider ID is required")
			return
		}
		result, err = s.cfg.Connections.Discover(r.Context(), in.ID)
	case "/api/connections/dingtalk":
		var in localconfig.DingTalk
		if json.Unmarshal(raw, &in) != nil {
			writeError(w, 400, "invalid DingTalk configuration")
			return
		}
		if in.WebURL == "" {
			in.WebURL = inferRequestWebURL(r)
		}
		err = s.cfg.Connections.SaveDingTalk(in)
		if err == nil && s.cfg.OnDingTalk != nil {
			err = s.cfg.OnDingTalk(s.cfg.Connections.DingTalk())
		}
	case "/api/connections/node":
		var in localconfig.Node
		if json.Unmarshal(raw, &in) != nil {
			writeError(w, 400, "invalid host configuration")
			return
		}
		if old, readErr := s.cfg.Connections.Node(in.ID); readErr == nil && !access.CanManage(old) {
			writeError(w, 403, "无权管理此节点")
			return
		}
		err = s.cfg.Connections.SaveNode(in, access)
	case "/api/connections/node/delete":
		var in struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &in) != nil || in.ID == "" || in.ID == "local" {
			writeError(w, 400, "请选择要删除的远程节点")
			return
		}
		node, nodeErr := s.cfg.Connections.Node(in.ID)
		if nodeErr != nil {
			writeJSON(w, 200, result)
			return
		}
		if !access.CanManage(node) {
			writeError(w, 403, "无权管理此节点")
			return
		}
		if reason := s.e.NodeRemovalBlocker(in.ID); reason != "" {
			writeError(w, 409, reason)
			return
		}
		if s.cfg.Superagent != nil {
			_, err = s.cfg.Superagent.Request(r.Context(), actor, http.MethodDelete, "/v1/nodes/"+in.ID, nil)
			if err != nil {
				writeError(w, 409, "节点执行环境暂不能移除："+err.Error())
				return
			}
		}
		err = s.cfg.Connections.DeleteNode(in.ID, actor.ID, access.Admin)
	case "/api/connections/node/update":
		var in struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &in) != nil || in.ID == "" || in.ID == "local" {
			writeError(w, 400, "请选择要更新的远程节点")
			return
		}
		node, nodeErr := s.cfg.Connections.Node(in.ID)
		if nodeErr != nil {
			writeError(w, 404, "节点不存在")
			return
		}
		if !access.CanManage(node) {
			writeError(w, 403, "无权管理此节点")
			return
		}
		// Replaces the Relay program on the node with the one this control
		// host ships. It runs in the background; GET
		// /api/connections/node/update?id=… reports how it is going.
		// The node fetches the program from this site, the address it was
		// joined through.
		job, _ := s.nodeUpdates.start(node, s.nodeArtifacts(), "https://"+r.Host)
		result = map[string]any{"ok": true, "update": job}
	case "/api/connections/node/name":
		var in struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &in) != nil {
			writeError(w, 400, "invalid node name")
			return
		}
		if in.ID == "local" && !access.Admin {
			writeError(w, 403, "仅管理员可修改控制主机")
			return
		}
		if in.ID != "local" {
			node, readErr := s.cfg.Connections.Node(in.ID)
			if readErr != nil {
				writeError(w, 404, "节点不存在")
				return
			}
			if !access.CanManage(node) {
				writeError(w, 403, "无权管理此节点")
				return
			}
		}
		err = s.cfg.Connections.RenameNode(in.ID, in.Name, access)
		if err == nil && in.ID != "local" {
			if node, nodeErr := s.cfg.Connections.Node(in.ID); nodeErr == nil {
				result = map[string]any{"ok": true, "node": node}
			}
		}
	default:
		writeError(w, 404, "route not found")
		return
	}
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, result)
}

func (s *Server) inspectNode(ctx context.Context, node localconfig.Node) execnode.Info {
	info := (execnode.Client{Node: node}).Inspect(ctx)
	if info.Status == "online" {
		if err := s.cfg.Connections.RememberNodeHostname(node.ID, info.Hostname); err != nil {
			info.Error = "已读取系统主机名，但暂未能保存，请稍后重试。"
		}
	}
	if current, err := s.cfg.Connections.Node(node.ID); err == nil {
		if info.Hostname != "" {
			current.Hostname = info.Hostname
		} else {
			info.Hostname = current.Hostname
		}
		info.Name = current.DisplayName()
	}
	return info
}

func (s *Server) localNodeInfo() execnode.Info {
	host, _ := os.Hostname()
	u, _ := user.Current()
	name := "unknown"
	if u != nil {
		name = u.Username
	}
	_, gitErr := exec.LookPath("git")
	sandbox := "codex"
	if runtime.GOOS == "linux" {
		sandbox = "bwrap"
	}
	_, sandboxErr := exec.LookPath(sandbox)
	localName := host
	if s.cfg.Connections != nil {
		localName = s.cfg.Connections.LocalNodeName()
	}
	local := execnode.Info{WriteScopes: true, ID: "local", Name: localName, Hostname: host, OS: runtime.GOOS, Arch: runtime.GOARCH, Status: "online", User: name, CPUs: runtime.NumCPU(), Git: gitErr == nil, Sandbox: sandboxErr == nil, ObservedAt: time.Now().UTC()}
	if s.cfg.Nodes != nil {
		local.Pi = s.cfg.Nodes.Health()
	}
	return local
}

func inferRequestWebURL(r *http.Request) string {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if u, err := url.Parse(origin); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && !isLoopbackHost(u.Hostname()) {
			return u.Scheme + "://" + u.Host
		}
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return ""
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	if u, err := url.Parse(scheme + "://" + host); err == nil && u.Host != "" && !isLoopbackHost(u.Hostname()) {
		return u.Scheme + "://" + u.Host
	}
	return ""
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "" || h == "localhost" || h == "127.0.0.1" || h == "::1" || strings.HasSuffix(h, ".localhost")
}

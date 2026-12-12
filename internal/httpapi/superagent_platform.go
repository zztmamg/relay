package httpapi

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"relay/internal/engine"
	"relay/internal/im"
	"relay/internal/model"
	"relay/internal/superagent"
	"relay/internal/wikifs"
)

// ServeSuperagentPlatform exposes host-only product capabilities to DSH. This
// listener is never mounted under the browser API and requires a private UDS.
func (s *Server) ServeSuperagentPlatform(socket string) (func(), error) {
	if !filepath.IsAbs(socket) {
		return nil, errors.New("Super-agent platform socket must be absolute")
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		return nil, err
	}
	if err := superagent.PreparePrivateSocket(socket); err != nil {
		return nil, err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	server := &http.Server{Handler: http.HandlerFunc(s.superagentPlatform), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second}
	go func() { _ = server.Serve(listener) }()
	return func() { _ = server.Close() }, nil
}

func (s *Server) superagentPlatform(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost && r.URL.Path == "/v1/node-access/draft" {
		var in engine.NodeAccessDraft
		if !productBody(w, r, &in) {
			return
		}
		actors, _ := s.superagentAccess()
		for _, actor := range actors {
			if actor.ID != in.RequesterID {
				continue
			}
			value, err := s.e.DraftNodeAccess(r.Context(), in)
			if err != nil {
				s.productResult(w, nil, err)
				return
			}
			writeJSON(w, 200, map[string]any{"id": value.ID, "state": value.State, "connected": false})
			return
		}
		writeError(w, 404, "原交办人已不可用，未发送申请")
		return
	}
	if r.URL.Path == "/v1/workspace-projects" {
		s.workspaceProjects(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/v1/session-updates" {
		var in struct {
			Updates []sessionUpdate `json:"updates"`
		}
		if !productBody(w, r, &in) {
			return
		}
		if len(in.Updates) > 100 {
			writeError(w, 400, "too many session updates")
			return
		}
		for _, update := range in.Updates {
			if update.ConversationID == "" || update.SessionID == "" || len(update.ConversationID) > 300 || len(update.SessionID) > 300 {
				writeError(w, 400, "invalid session update")
				return
			}
		}
		s.sessionUpdates.publish(in.Updates)
		writeJSON(w, 200, map[string]bool{"received": true})
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/v1/runtime-resources" {
		var in struct {
			ProjectID string `json:"projectId"`
			ChangeID  string `json:"changeId"`
		}
		if !productBody(w, r, &in) {
			return
		}
		err := s.publishRuntimeResources(in.ProjectID, in.ChangeID)
		s.productResult(w, map[string]any{"received": err == nil}, err)
		return
	}
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/source-reply/") {
		project := strings.TrimPrefix(r.URL.Path, "/v1/source-reply/")
		var message superagent.SourceReply
		if project == "" || strings.Contains(project, "/") || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&message) != nil ||
			message.ID == "" || message.Text == "" || message.Channel.Source != "relay" || message.Channel.Address["entry"] != "im" || message.Channel.Address["inputId"] == "" {
			writeError(w, 400, "无效的来源回复")
			return
		}
		if s.cfg.SourceReply == nil {
			writeJSON(w, 200, map[string]string{"status": "waiting"})
			return
		}
		status, err := s.cfg.SourceReply(r.Context(), project, message)
		if err != nil {
			writeError(w, 503, "原消息渠道暂时无法投递")
			return
		}
		writeJSON(w, 200, map[string]string{"status": status})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/project-tools/") {
		s.superagentProjectTools(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/deployments/") {
		s.deploymentPlatform(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/v1/access" {
		actors, projects := s.superagentAccess()
		identities := []map[string]string{}
		for _, actor := range actors {
			identities = append(identities, map[string]string{"id": actor.ID, "role": string(actor.Role)})
		}
		byActor := map[string][]string{}
		for _, actor := range actors {
			ids := []string{}
			for _, project := range s.e.ProductProjects(actor) {
				ids = append(ids, project.ID)
			}
			byActor[actor.ID] = ids
		}
		nodeOwners := []map[string]string{{"id": "local", "ownerId": s.nodeAccess(model.Actor{}).DefaultOwnerID}}
		if s.cfg.Connections != nil {
			for _, node := range s.cfg.Connections.Nodes() {
				nodeOwners = append(nodeOwners, map[string]string{"id": node.ID, "ownerId": s.nodeAccess(model.Actor{}).Owner(node)})
			}
		}
		writeJSON(w, 200, map[string]any{"actors": identities, "projects": projects, "projectsByActor": byActor, "nodeShares": s.e.RuntimeNodeShares(), "nodeOwners": nodeOwners})
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/v1/node-share-settlement" {
		var in struct {
			NodeID    string `json:"nodeId"`
			ProjectID string `json:"projectId"`
			RequestID string `json:"requestId"`
			State     string `json:"state"`
			Reason    string `json:"reason"`
		}
		if !productBody(w, r, &in) {
			return
		}
		if in.State != "draining" && in.State != "withdrawn" {
			writeError(w, 400, "无效收尾状态")
			return
		}
		err := s.e.UpdateShareSettlement(r.Context(), in.NodeID, in.ProjectID, in.RequestID, in.State, in.Reason)
		state := ""
		for _, share := range s.e.RuntimeNodeShares() {
			if share.NodeID == in.NodeID && share.ProjectID == in.ProjectID {
				state = share.State
				break
			}
		}
		s.productResult(w, map[string]any{"recorded": err == nil, "state": state}, err)
		return
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/discussions/") {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/discussions/"), "/")
		if len(parts) != 2 {
			writeError(w, 404, "讨论不存在")
			return
		}
		// Private runtime tool: the project is bound by its tool registration.
		var result any
		var err error
		if r.URL.Query().Get("part") == "source_messages" {
			result, err = s.e.ProjectTaskMessageSource(parts[0], parts[1], queryInt(r, "after", 0), queryInt(r, "limit", 50))
		} else {
			result, err = s.e.ProjectDiscussionSource(parts[0], parts[1], queryInt(r, "after", 0), queryInt(r, "limit", 50), queryInt(r, "through", 0))
		}
		if err != nil {
			writeEngineError(w, err)
			return
		}
		writeJSON(w, 200, result)
		return
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/project-resources/") {
		project := strings.TrimPrefix(r.URL.Path, "/v1/project-resources/")
		if project == "" || strings.Contains(project, "/") {
			writeError(w, 404, "项目不存在")
			return
		}
		v, err := s.e.ProjectResourceSource(project)
		s.productResult(w, v, err)
		return
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/wiki/") {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/wiki/"), "/")
		if len(parts) != 2 || parts[0] == "" {
			writeError(w, 404, "接口不存在")
			return
		}
		// For agents that do not run on the Wiki's node. Read-only: it cannot
		// write pages, undo changes or file anyone's private messages.
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		result, err := s.e.WikiForAgents(r.Context(), parts[0], wikifs.Call{Operation: parts[1], Query: r.URL.Query().Get("query"), Path: r.URL.Query().Get("path"), Limit: limit})
		if err != nil {
			writeEngineError(w, err)
			return
		}
		writeJSON(w, 200, result)
		return
	}
	if s.cfg.Connections == nil {
		writeError(w, 503, "平台连接配置不可用")
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		writeJSON(w, 200, map[string]any{"providers": s.cfg.Connections.SuperagentModels()})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/model-credential":
		credential, err := s.cfg.Connections.ProviderCredential(r.URL.Query().Get("provider"))
		if err != nil {
			writeError(w, 400, "无法解析此供应商凭据")
			return
		}
		writeJSON(w, 200, map[string]string{"value": credential})
	default:
		writeError(w, 404, "平台接口不存在")
	}
}

func (s *Server) superagentAccess() ([]model.Actor, []string) {
	origins := []model.Actor{}
	if s.cfg.OwnerToken != "" {
		origins = append(origins, model.Actor{ID: s.cfg.OwnerID, Channel: "web", Role: model.RoleOwner})
	}
	if s.cfg.MemberToken != "" {
		origins = append(origins, model.Actor{ID: s.cfg.MemberID, Channel: "web", Role: model.RoleMember})
	}
	if s.cfg.Connections != nil {
		cfg := s.cfg.Connections.DingTalk()
		if cfg.Enabled {
			for _, actor := range im.BindActors(cfg.OwnerIDs, cfg.MemberIDs) {
				actor.Channel, actor.OriginID, actor.CorpID, actor.AccountID = "dingtalk", actor.ID, cfg.CorpID, cfg.ClientID
				origins = append(origins, actor)
			}
		}
	}
	return s.e.SuperagentAccess(origins)
}

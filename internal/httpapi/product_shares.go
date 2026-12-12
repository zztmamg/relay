package httpapi

import (
	"net/http"
	"relay/internal/model"
)

type projectNodeView struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Primary     bool             `json:"primary"`
	Owned       bool             `json:"owned"`
	Manageable  bool             `json:"manageable"`
	Ready       bool             `json:"ready"`
	ChatAllowed bool             `json:"chatAllowed"`
	Share       *model.NodeShare `json:"share,omitempty"`
}

// Project membership grants visibility of its shared nodes, not the private
// SSH configuration or access to other owners' unshared machines.
func (s *Server) productProjectNodes(w http.ResponseWriter, r *http.Request, actor model.Actor, id string) {
	actor = s.e.CanonicalActor(actor)
	var project model.Project
	for _, p := range s.e.ProductProjects(actor) {
		if p.ID == id {
			project = p
			break
		}
	}
	if project.ID == "" {
		writeError(w, 404, "项目不存在")
		return
	}
	if s.cfg.Connections == nil {
		writeError(w, 503, "节点配置暂不可读取")
		return
	}
	primary := project.NodeID
	if primary == "" {
		primary = "local"
	}
	shares := map[string]model.NodeShare{}
	for _, share := range s.e.NodeShares(actor, "") {
		if share.ProjectID == id {
			shares[share.NodeID] = share
		}
	}
	nodes := []projectNodeView{}
	seen := map[string]bool{}
	appendNode := func(nodeID, name, owner string, ready bool) {
		share, shared := shares[nodeID]
		owned := owner == actor.ID
		isPrimary := nodeID == primary
		manage := owned || actor.IsOwner()
		if !manage && !isPrimary && (!shared || share.State == "withdrawn") {
			return
		}
		row := projectNodeView{ID: nodeID, Name: name, Owned: owned, Manageable: manage, Primary: isPrimary, Ready: ready}
		// resolveChatContext imports a legacy primary binding only when a
		// chat is created. A read must not create or reactivate a share.
		row.ChatAllowed = owned || nodeID == "local" && actor.IsOwner()
		if !owned && nodeID != "local" && owner != "" && projectReferencesNode(project, nodeID) {
			row.ChatAllowed = !shared && isPrimary || shared && share.State == "active" && !share.RequireApproval
		}
		if shared {
			row.Share = &share
		}
		nodes = append(nodes, row)
		seen[nodeID] = true
	}
	configured, _ := s.visibleNodes(actor)
	ready := s.registeredNodes(r.Context(), actor, configured)
	access := s.nodeAccess(actor)
	localName := "控制主机"
	if access.Admin {
		localName = s.cfg.Connections.LocalNodeName()
	}
	appendNode("local", localName, access.DefaultOwnerID, ready["local"])
	for _, node := range configured {
		appendNode(node.ID, nodeDisplayName(node, access.CanManage(node)), access.Owner(node), ready[node.ID])
	}
	for nodeID, share := range shares {
		if !seen[nodeID] && share.State != "withdrawn" {
			appendNode(nodeID, nodeID, share.OwnerID, false)
		}
	}
	if !seen[primary] {
		appendNode(primary, primary, "", false)
	}
	writeJSON(w, 200, map[string]any{"nodes": nodes})
}

func (s *Server) nodeOwner(node string) (string, bool) {
	if node == "local" {
		return s.nodeAccess(model.Actor{}).DefaultOwnerID, true
	}
	if s.cfg.Connections == nil {
		return "", false
	}
	n, err := s.cfg.Connections.Node(node)
	if err != nil {
		return "", false
	}
	if n.OwnerID != "" {
		return n.OwnerID, true
	}
	return s.nodeAccess(model.Actor{}).DefaultOwnerID, true
}

func (s *Server) productNodeShares(w http.ResponseWriter, r *http.Request, actor model.Actor, p []string) {
	actor = s.e.CanonicalActor(actor)
	if len(p) == 3 && r.Method == "GET" {
		writeJSON(w, 200, map[string]any{"shares": s.e.NodeShares(actor, p[1])})
		return
	}
	if len(p) == 4 && r.Method == "PUT" || len(p) == 5 && p[4] == "withdraw" && r.Method == "POST" {
		owner, ok := s.nodeOwner(p[1])
		if !ok {
			writeError(w, 404, "节点不存在")
			return
		}
		if r.Method == http.MethodPut && p[1] != "local" {
			node, err := s.cfg.Connections.Node(p[1])
			if err != nil || node.SetupState != "" && node.SetupState != "ready" {
				writeError(w, 409, "节点尚未接入完成")
				return
			}
		}
		var in struct {
			ExpectedVersion int  `json:"expectedVersion"`
			RequireApproval bool `json:"requireApproval"`
		}
		if !productBody(w, r, &in) {
			return
		}
		v, err := s.e.SaveNodeShareMode(r.Context(), actor, p[1], p[3], owner, in.ExpectedVersion, len(p) == 5, in.RequireApproval)
		s.productResult(w, v, err)
		return
	}
	writeError(w, 404, "接口不存在")
}

func (s *Server) productLeave(w http.ResponseWriter, r *http.Request, actor model.Actor, project string) {
	if err := s.importProjectShares(r, actor, project); err != nil {
		s.productResult(w, nil, err)
		return
	}
	actors, _ := s.superagentAccess()
	ids := []string{}
	for _, a := range actors {
		ids = append(ids, a.ID)
	}
	v, err := s.e.LeaveProject(r.Context(), actor, project, s.cfg.OwnerID, ids)
	s.productResult(w, map[string]any{"left": err == nil, "shares": v}, err)
}

func (s *Server) importProjectShares(r *http.Request, actor model.Actor, project string) error {
	owners := map[string]string{}
	for _, p := range s.e.ProductProjects(actor) {
		if p.ID != project {
			continue
		}
		node := p.NodeID
		if node == "" {
			node = "local"
		}
		if owner, ok := s.nodeOwner(node); ok {
			owners[node] = owner
		}
		// Resource references are editable by project admins. They do not
		// authorize sharing someone else's node; only the node owner can do
		// that through SaveNodeShare. Retain the original primary binding.
	}
	return s.e.ImportProjectShares(r.Context(), project, owners)
}

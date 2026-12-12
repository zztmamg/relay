package httpapi

import (
	"relay/internal/localconfig"
	"relay/internal/model"
)

func (s *Server) nodeAccess(actor model.Actor) localconfig.NodeAccess {
	actor = s.e.CanonicalActor(actor)
	admin := s.e.CanonicalActor(model.Actor{ID: s.cfg.OwnerID, Channel: "web", Role: model.RoleOwner})
	return localconfig.NodeAccess{UserID: actor.ID, Admin: actor.IsOwner(), DefaultOwnerID: admin.ID}
}

func (s *Server) visibleNodes(actor model.Actor) ([]localconfig.Node, bool) {
	access := s.nodeAccess(actor)
	visible := map[string]bool{}
	for _, project := range s.e.ProductProjects(actor) {
		id := project.NodeID
		if id == "" {
			id = "local"
		}
		visible[id] = true
	}
	for _, share := range s.e.NodeShares(actor, "") {
		if share.State != "withdrawn" {
			visible[share.NodeID] = true
		}
	}
	nodes := []localconfig.Node{}
	for _, node := range s.cfg.Connections.Nodes() {
		if access.CanManage(node) || visible[node.ID] {
			nodes = append(nodes, node)
		}
	}
	return nodes, access.Admin || visible["local"]
}

func (s *Server) connectionView(actor model.Actor) map[string]any {
	view := s.cfg.Connections.Public()
	access := s.nodeAccess(actor)
	nodes, localVisible := s.visibleNodes(actor)
	type nodeView struct {
		localconfig.Node
		CanManage bool `json:"can_manage"`
	}
	rows := []nodeView{}
	for _, node := range nodes {
		manage := access.CanManage(node)
		node.OwnerID, node.EnrollmentDevice = access.Owner(node), nil
		if !manage {
			node.IdentityFile = ""
		}
		rows = append(rows, nodeView{Node: node, CanManage: manage})
	}
	view["nodes"] = rows
	// Members see which providers and models exist, not where they point or
	// how DingTalk and project tools are set up.
	if !actor.IsOwner() {
		if providers, ok := view["providers"].([]any); ok {
			for _, p := range providers {
				if provider, ok := p.(map[string]any); ok {
					delete(provider, "base_url")
					delete(provider, "compat")
				}
			}
		}
		view["dingtalk"] = map[string]any{"enabled": false}
		delete(view, "mcp")
	}
	view["local_node_visible"], view["local_node_manageable"] = localVisible, access.Admin
	view["local_node_owner_id"] = access.DefaultOwnerID
	return view
}

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"relay/internal/execnode"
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

// Registration says the running DSH has the matching preset. This is separate
// from enrollment state and the explicit SSH connectivity check.
func (s *Server) registeredNodes(ctx context.Context, actor model.Actor, nodes []localconfig.Node) map[string]bool {
	if s.cfg.Superagent == nil {
		return nil
	}
	expected := make([]map[string]string, 0, len(nodes))
	for _, node := range nodes {
		if node.SetupState == "" || node.SetupState == "ready" {
			expected = append(expected, map[string]string{"id": node.ID, "host": node.SSHHost})
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := s.cfg.Superagent.Request(ctx, actor, http.MethodPost, "/v1/node-readiness", expected)
	var status struct {
		Registered []string `json:"registered"`
	}
	if err != nil || json.Unmarshal(raw, &status) != nil {
		return nil
	}
	ready := make(map[string]bool, len(status.Registered))
	for _, id := range status.Registered {
		ready[id] = true
	}
	return ready
}

func nodeDisplayName(node localconfig.Node, manage bool) string {
	if !manage && !node.NameCustomized {
		return node.ID
	}
	return node.DisplayName()
}

// Keep hostnames, local accounts and private runtime diagnostics in the
// manager view. Project members need the shared label and connection status.
func sharedNodeInfo(info execnode.Info, name string, manage bool) execnode.Info {
	if manage {
		return info
	}
	return execnode.Info{ID: info.ID, Name: name, Status: info.Status, ObservedAt: info.ObservedAt,
		ComponentVersion: info.ComponentVersion, AvailableComponentVersion: info.AvailableComponentVersion,
		ComponentOutdated: info.ComponentOutdated}
}

func (s *Server) connectionView(ctx context.Context, actor model.Actor) map[string]any {
	view := s.cfg.Connections.Public()
	access := s.nodeAccess(actor)
	nodes, localVisible := s.visibleNodes(actor)
	ready := s.registeredNodes(ctx, actor, nodes)
	workNode := s.e.DefaultNode(actor)
	workReady := workNode == "local" && access.Admin && ready["local"]
	type nodeView struct {
		localconfig.Node
		CanManage    bool `json:"can_manage"`
		RuntimeReady bool `json:"runtime_ready"`
	}
	rows := []nodeView{}
	for _, node := range nodes {
		manage := access.CanManage(node)
		node.OwnerID, node.EnrollmentDevice = access.Owner(node), nil
		if !manage {
			node = localconfig.Node{ID: node.ID, Name: nodeDisplayName(node, false), OwnerID: node.OwnerID, SetupState: node.SetupState}
		}
		if workNode == node.ID && node.OwnerID == access.UserID {
			workReady = ready[node.ID]
		}
		rows = append(rows, nodeView{Node: node, CanManage: manage, RuntimeReady: ready[node.ID]})
	}
	view["nodes"] = rows
	view["work_node"], view["work_node_ready"] = workNode, workReady
	view["local_node_ready"] = localVisible && ready["local"]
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
		view["local_node_name"] = "控制主机"
		view["dingtalk_secret_configured"] = false
	}
	view["local_node_visible"], view["local_node_manageable"] = localVisible, access.Admin
	view["local_node_owner_id"] = access.DefaultOwnerID
	return view
}

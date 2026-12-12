package localconfig

// Role and identity come from the authenticated API, never the node form.
type NodeAccess struct {
	UserID         string
	DefaultOwnerID string
	Admin          bool
}

func (a NodeAccess) Owner(node Node) string {
	if node.OwnerID != "" {
		return node.OwnerID
	}
	return a.DefaultOwnerID
}

func (a NodeAccess) CanManage(node Node) bool {
	return a.Admin || a.UserID != "" && a.Owner(node) == a.UserID
}

func (s *Store) AssignLegacyNodeOwners(owner string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := clone(s.data)
	changed := false
	for i := range d.Nodes {
		if d.Nodes[i].OwnerID == "" {
			d.Nodes[i].OwnerID = owner
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := s.persistLocked(d); err != nil {
		return err
	}
	s.data = d
	return nil
}

package syncer

// Node is a folder in the mailbox tree.
type Node struct {
	GraphID  string
	ParentID string
	Excluded bool  // system folder (junk, deleted items, drafts, outbox) or inside one
	Selected *bool // explicit user choice; nil = inherit from parent
}

// Effective returns, per folder ID, whether the folder is synchronized.
// System folders are never synchronized. Without an explicit choice a folder
// inherits from its parent; top-level folders default to "synchronize".
func Effective(nodes []Node) map[string]bool {
	byID := make(map[string]*Node, len(nodes))
	for i := range nodes {
		byID[nodes[i].GraphID] = &nodes[i]
	}
	memo := make(map[string]bool, len(nodes))
	var eff func(n *Node, depth int) bool
	eff = func(n *Node, depth int) bool {
		if v, ok := memo[n.GraphID]; ok {
			return v
		}
		var v bool
		switch {
		case n.Excluded:
			v = false
		case n.Selected != nil:
			v = *n.Selected
		default:
			v = true
			if p, ok := byID[n.ParentID]; ok && depth < 64 {
				v = eff(p, depth+1)
			}
		}
		memo[n.GraphID] = v
		return v
	}
	out := make(map[string]bool, len(nodes))
	for i := range nodes {
		out[nodes[i].GraphID] = eff(&nodes[i], 0)
	}
	return out
}

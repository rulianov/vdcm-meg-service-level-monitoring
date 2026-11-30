package path

// AncestorsOf returns the id of the node and of everything upstream of it in the graph: the elements whose signal
// reaches the node, following the edges (FromEntity to ToEntity, block ids included) backwards. The node itself is in
// the result. It is the definition of "the chain" of a backup service (docs/PROPOSAL_BACKUP_SERVICE.md): the drawing
// of the backup chain inside the protected service's path and the incident engine's derived positions both use it,
// so they cannot disagree. An unknown node gives a set holding only the node.
func AncestorsOf(g Graph, nodeID string) map[string]bool {
	from := map[string][]string{}
	for _, e := range g.Edges {
		from[e.ToEntity] = append(from[e.ToEntity], e.FromEntity)
	}
	seen := map[string]bool{nodeID: true}
	queue := []string{nodeID}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, f := range from[id] {
			if !seen[f] {
				seen[f] = true
				queue = append(queue, f)
			}
		}
	}
	return seen
}

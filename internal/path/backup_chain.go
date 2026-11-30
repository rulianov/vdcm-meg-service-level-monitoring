package path

// The chain of a backup service inside the path of the service it protects (docs/PROPOSAL_BACKUP_SERVICE.md section 4).
// A backup service is a different service (another programme) whose stream feeds the backup input B of the main's
// device. The main's stored path stops at B ("unresolved upstream"); the backup service's own stored path has the whole
// way to B. This file cuts that path to what leads to B and puts it into the picture of the main, upstream of the hop
// that holds B. Like the merge of a merged service it is read-time only: nothing here is stored, and neither graph
// changes.

// MaxBackupChains is the most backup chains one picture draws; the others are counted, not drawn (owner decision:
// a channel may have up to 7 TS backups and 8 service backups, and five chains is what a picture can hold).
const MaxBackupChains = 5

// backupChain is the stored path of a backup service and where it hangs on the main.
type backupChain struct {
	ID    string
	Graph Graph
	// Via are the backup inputs (entity IDs) of the main's devices that this service feeds, in order of the backup index.
	Via []string
	// Active is true while the device takes the backup input. A chain that is not active is on standby: its elements are
	// drawn inactive, with the health, alarm counts and root causes their own service gave them.
	Active bool
}

// cutChain keeps of g only what leads to the backup input: the elements that are ancestors of it (AncestorsOf), in the
// stages before the one that holds it. The hop that holds the input, and the receive-only end stage with it, are not part
// of the chain: the main's picture has that hop already. The edge into the input stays, so the chain joins it. Only the
// inputs on the first via's stage count (twin devices of one stage have the same upstream); last is the index of the
// last stage of the cut, in the numbering of g. The reason is not empty when nothing of g leads to the input.
func cutChain(g Graph, vias []string) (cut Graph, last int, reason string) {
	at := map[string]int{}
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, n := range h.Inputs {
				at[n.Entity.EntityID] = st.Index
			}
		}
	}
	stage, used := 0, map[string]bool{}
	for _, v := range vias {
		k, ok := at[v]
		if !ok || (len(used) > 0 && k != stage) {
			continue
		}
		stage = k
		used[v] = true
	}
	if len(used) == 0 {
		return Graph{}, 0, "its path does not hold the backup input"
	}
	keep := map[string]bool{}
	for v := range used {
		for id := range AncestorsOf(g, v) {
			keep[id] = true
		}
	}
	present := map[string]bool{} // what the cut draws: nodes and blocks, and the backup inputs the edges end at
	for v := range used {
		present[v] = true
	}
	cut = Graph{Stages: []Stage{}, Edges: []Edge{}, Unresolved: []Unresolved{}}
	for _, st := range g.Stages {
		if st.ReceiveOnly || st.Index >= stage {
			continue
		}
		var hops []Hop
		for _, h := range st.Hops {
			if c, ok := cutHop(h, keep); ok {
				hops = append(hops, c)
				for _, ns := range [][]Node{c.Inputs, c.Outputs} {
					for _, n := range ns {
						present[n.Entity.EntityID] = true
					}
				}
				for _, b := range c.Blocks {
					present[b.ID] = true
				}
			}
		}
		if len(hops) == 0 {
			continue
		}
		c := Stage{Index: st.Index, Redundancy: st.Redundancy, HAGroup: st.HAGroup, Hops: hops}
		if len(hops) < 2 && c.Redundancy == RedPair {
			c.Redundancy, c.HAGroup = RedNone, nil // the other leg of the pair is not on the chain
		}
		cut.Stages = append(cut.Stages, c)
		last = st.Index
	}
	if len(cut.Stages) == 0 {
		return Graph{}, 0, "no stream of its path leads to the backup input"
	}
	for _, e := range g.Edges {
		if present[e.FromEntity] && present[e.ToEntity] {
			cut.Edges = append(cut.Edges, e)
		}
	}
	for _, x := range g.Unresolved {
		if present[x.Entity] && x.Stage < stage && !used[x.Entity] {
			cut.Unresolved = append(cut.Unresolved, x)
		}
	}
	return cut, last, ""
}

// cutHop keeps the inputs, outputs, blocks and lanes of a hop that are in keep. A hop with nothing left is dropped. The
// health of the hop is that of what is left, so the problem of another branch of the backup service does not colour
// the chain; a health that the elements do not explain (an unreachable device) stays.
func cutHop(h Hop, keep map[string]bool) (Hop, bool) {
	if h.ReceiveOnly {
		return Hop{}, false
	}
	c := h
	c.Inputs = keepNodes(h.Inputs, keep)
	c.Outputs = keepNodes(h.Outputs, keep)
	// The redundancy groups of the backup service's own devices are not part of the chain: it is drawn as the plain
	// way the stream takes to the backup input (a leg that is cut away must not be drawn by a group).
	c.Groups = nil
	c.Blocks = []Block{}
	for _, b := range h.Blocks {
		if keep[b.ID] {
			c.Blocks = append(c.Blocks, b)
		}
	}
	if len(c.Inputs)+len(c.Outputs)+len(c.Blocks) == 0 {
		return Hop{}, false
	}
	c.Lanes = nil
	for _, l := range h.Lanes {
		outs, blocks := keepIDs(l.Outputs, keep), keepIDs(l.Blocks, keep)
		if len(outs)+len(blocks) == 0 {
			continue
		}
		l.Inputs, l.Outputs, l.Blocks, l.Packagers = keepIDs(l.Inputs, keep), outs, blocks, keepIDs(l.Packagers, keep)
		l.Groups = nil
		l.Summary = recount(l.Summary, len(outs))
		c.Lanes = append(c.Lanes, l)
	}
	all, kept := HealthOK, HealthOK
	for _, n := range h.Inputs {
		all = worse(all, n.Health)
	}
	for _, n := range h.Outputs {
		all = worse(all, n.Health)
	}
	for _, b := range h.Blocks {
		all = worse(all, b.Health)
	}
	for _, n := range c.Inputs {
		kept = worse(kept, n.Health)
	}
	for _, n := range c.Outputs {
		kept = worse(kept, n.Health)
	}
	for _, b := range c.Blocks {
		kept = worse(kept, b.Health)
	}
	if healthRank(h.Health) < healthRank(all) {
		kept = worse(kept, h.Health)
	}
	c.Health = kept
	return c, true
}

func keepNodes(list []Node, keep map[string]bool) []Node {
	out := []Node{}
	for _, n := range list {
		if keep[n.Entity.EntityID] {
			n.Groups = nil // the groups are not drawn in a chain (cutHop)
			out = append(out, n)
		}
	}
	return out
}

func keepIDs(list []string, keep map[string]bool) []string {
	out := []string{}
	for _, id := range list {
		if keep[id] {
			out = append(out, id)
		}
	}
	return out
}

// standby marks every hop, node and edge of g as not active: the chain of a backup that is not on air is drawn as a
// standby, whatever its own activity says. Health, alarm counts and root causes are left as they are.
func standby(g *Graph) {
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			h := &g.Stages[si].Hops[hi]
			h.Active = false
			for i := range h.Inputs {
				h.Inputs[i].Active = false
			}
			for i := range h.Outputs {
				h.Outputs[i].Active = false
			}
		}
	}
	for i := range g.Edges {
		g.Edges[i].Active = false
	}
}

// addChain cuts the chain and merges it into the picture, upstream of the hop that holds its backup input. It returns
// the backup input it hangs on, or the reason the chain was left out (nothing is changed in that case).
func (u *unionBuilder) addChain(index int, c backupChain) (string, string) {
	if len(c.Graph.Stages) == 0 {
		return "", "it has no path yet"
	}
	// The backup input in the picture: the first of the vias the picture holds; the others count when they sit on the
	// same stage (the twin devices of a pair).
	var vias []string
	anchor := 0
	for _, v := range c.Via {
		at, ok := u.entityAt[v]
		if !ok || (len(vias) > 0 && at.stage != anchor) {
			continue
		}
		anchor = at.stage
		vias = append(vias, v)
	}
	if len(vias) == 0 {
		return "", "the path of the service it backs up does not hold its backup input"
	}
	cut, last, reason := cutChain(clone(c.Graph), vias)
	if reason != "" {
		return "", reason
	}
	if !c.Active {
		standby(&cut)
	}
	// The last stage of the chain sits one stage before the hop of the backup input; a longer chain than the picture
	// has room for before it moves the whole picture (graph numbers the stages again from 1).
	shift := anchor - 1 - last
	if reason := u.addAt(index, c.ID, cut, &shift); reason != "" {
		return "", reason
	}
	// The input is no longer fed by something unknown: the chain is that something.
	isVia := map[string]bool{}
	for _, v := range vias {
		isVia[v] = true
	}
	for id, x := range u.unres {
		if x.Reason == ReasonUnmatched && isVia[x.Entity] {
			delete(u.unres, id)
		}
	}
	return vias[0], ""
}

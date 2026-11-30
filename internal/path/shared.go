package path

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
)

// The path of a merged service (internal/servicegroup): services that read the same input service are separate
// services (own processing, own outputs, own health), but they are one service to the operator, and one input
// physically fans out into all of their branches: a pass-through output, a descrambler, decoders. Each service's stored
// path shows only its own branches. This file merges the paths of the members, on demand, into one graph so the
// operator sees the whole service in one picture.
//
// The merge never computes anything about a service. It takes the graphs the path engine already built, one per
// service, and joins the elements that are the same entity. Every element of the result says in Services which
// services own it, and keeps the health, alarm count and root cause its own service's build gave it. Nothing here is
// stored; no incident, SLA or report reads it.

// MaxSharedServices is the most services one merged-service graph draws. More members are counted, not drawn: the
// worst ones stay, so an alarming branch is never the one left out.
const MaxSharedServices = 8

// sharedPart is the graph of one service that goes into the merge.
type sharedPart struct {
	ID    string
	Graph Graph
}

// Skipped is a service that shares the input but whose graph could not be placed into the picture without guessing.
type Skipped struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// clone copies a graph (every slice, map and pointer) through its JSON form, which is also how it is stored.
func clone(g Graph) Graph {
	b, err := json.Marshal(g)
	if err != nil {
		return g
	}
	var out Graph
	if json.Unmarshal(b, &out) != nil {
		return g
	}
	if out.Stages == nil {
		out.Stages = []Stage{}
	}
	if out.Edges == nil {
		out.Edges = []Edge{}
	}
	if out.Unresolved == nil {
		out.Unresolved = []Unresolved{}
	}
	return out
}

// Union merges the graphs of the services into one. parts[0] is the anchor and keeps its place (and its
// stage numbers); the others join in the given order, each as soon as it shares an input or output with the picture: a
// part that shares nothing with the parts before it may share with one after it (two devices of a pair, one programme
// on each, both fed like a third that runs on both), so it is tried again after every part that joins. A part that
// cannot be aligned with the picture in the end is left out and listed in the second result with the reason.
func Union(parts []sharedPart) (Graph, []Skipped) {
	g, skipped, _ := UnionWithBackups(parts, nil)
	return g, skipped
}

// UnionWithBackups is Union followed by the chains of backup services (backup_chain.go): each chain is cut, placed
// before the stage of the main's backup input and merged into the picture. A chain that cannot be placed is left out and
// listed with the others in the second result, and changes nothing. The third result names, for every chain that is
// drawn, the backup input it hangs on.
func UnionWithBackups(parts []sharedPart, chains []backupChain) (Graph, []Skipped, map[string]string) {
	if len(parts) == 0 {
		return Graph{Stages: []Stage{}, Edges: []Edge{}, Unresolved: []Unresolved{}}, nil, nil
	}
	u := &unionBuilder{hops: map[hopID]*Hop{}, stageOf: map[int]*Stage{}, edges: map[string]*Edge{}, unres: map[string]*Unresolved{},
		entityAt: map[string]hopID{}, blocks: map[string]*Block{}, members: map[string]map[string]bool{}}
	var skipped []Skipped
	graphs := make([]Graph, len(parts))
	var tail Stage
	for i, p := range parts {
		g := clone(p.Graph)
		// The receive-only end stage is not a branch of the shared input: only the viewed service's own is shown, as
		// the end stage of the picture; the others' are left out together with the edges that lead to them.
		t, gone := splitReceivers(&g)
		if i == 0 {
			tail = t
		} else {
			dropEdgesTo(&g, gone)
			dropUnresolved(&g, gone)
		}
		graphs[i] = g
	}
	// The next part to join is always the first one, in the given order, that can: a part left out is tried again after each
	// part that joins. add changes nothing when it refuses, but it is handed a copy (it renumbers the stages it is given).
	left := make([]int, len(parts))
	for i := range left {
		left[i] = i
	}
	why := map[int]string{}
	for joined := true; joined; {
		joined = false
		for k, i := range left {
			reason := u.add(i, parts[i].ID, clone(graphs[i]))
			if reason != "" {
				why[i] = reason
				continue
			}
			left, joined = append(left[:k:k], left[k+1:]...), true
			break
		}
	}
	for _, i := range left {
		skipped = append(skipped, Skipped{ID: parts[i].ID, Reason: why[i]})
	}
	if len(tail.Hops) > 0 { // the anchor always joins: it is the first part tried on an empty picture
		u.stamp(&Graph{Stages: []Stage{tail}}, parts[0].ID)
		u.tail = &tail
	}
	via := map[string]string{}
	for i, c := range chains {
		v, reason := u.addChain(len(parts)+i, c)
		if reason != "" {
			skipped = append(skipped, Skipped{ID: c.ID, Reason: reason})
			continue
		}
		via[c.ID] = v
	}
	return u.graph(), skipped, via
}

// splitReceivers takes the receive-only end stage out of g and returns it with the entity IDs of its inputs.
func splitReceivers(g *Graph) (Stage, map[string]bool) {
	var tail Stage
	gone := map[string]bool{}
	kept := g.Stages[:0:0]
	for _, st := range g.Stages {
		if !st.ReceiveOnly {
			kept = append(kept, st)
			continue
		}
		tail = st
		for _, h := range st.Hops {
			for _, n := range h.Inputs {
				gone[n.Entity.EntityID] = true
			}
		}
	}
	g.Stages = kept
	return tail, gone
}

// dropUnresolved removes the markers that hang on one of the entities.
func dropUnresolved(g *Graph, ids map[string]bool) {
	kept := g.Unresolved[:0:0]
	for _, x := range g.Unresolved {
		if !ids[x.Entity] {
			kept = append(kept, x)
		}
	}
	g.Unresolved = kept
}

// dropEdgesTo removes the edges that end at one of the entities.
func dropEdgesTo(g *Graph, ids map[string]bool) {
	if len(ids) == 0 {
		return
	}
	kept := g.Edges[:0:0]
	for _, e := range g.Edges {
		if !ids[e.ToEntity] && !ids[e.FromEntity] {
			kept = append(kept, e)
		}
	}
	g.Edges = kept
}

type hopID struct {
	stage int
	vdcm  string
}

type unionBuilder struct {
	hops     map[hopID]*Hop
	stageOf  map[int]*Stage
	edges    map[string]*Edge
	unres    map[string]*Unresolved
	entityAt map[string]hopID // input and output entity -> its hop
	blocks   map[string]*Block
	// members are, by HA group id, the devices some service puts in that group (mergeStage).
	members map[string]map[string]bool
	added   int
	// tail is the receive-only end stage of the viewed service, appended after the last stage.
	tail *Stage
	// loops are the loopbacks of the services added, by id, and parts the ids of those services (loopback.go).
	loops map[string]*Loopback
	parts map[string]bool
}

// add merges one service. It returns "" or the reason the service was left out; nothing is changed in that case.
func (u *unionBuilder) add(index int, id string, g Graph) string {
	return u.addAt(index, id, g, nil)
}

// addAt is add with the stage shift decided by the caller instead of found by align: the stages of g are moved by
// *force. A backup chain shares no entity with the picture, so align could not place it. The entities g does share with
// the picture must still be where the picture has them.
func (u *unionBuilder) addAt(index int, id string, g Graph, force *int) string {
	delta := 0
	if force != nil {
		delta = *force
		if reason := u.fits(g, delta); reason != "" {
			return reason
		}
	} else if u.added > 0 {
		var reason string
		delta, reason = u.align(g)
		if reason != "" {
			return reason
		}
	}
	// Re-number the stages of g, and check the hops that will be merged can be.
	for si := range g.Stages {
		g.Stages[si].Index += delta
	}
	for ui := range g.Unresolved {
		g.Unresolved[ui].Stage += delta
	}
	if u.added > 0 {
		for _, st := range g.Stages {
			for _, h := range st.Hops {
				if cur := u.hops[hopID{st.Index, h.VDCM.ID}]; cur != nil && (len(cur.Lanes) == 0 || len(h.Lanes) == 0) {
					return "its outputs on " + h.VDCM.Name + " are not traced to branches, so they cannot be placed next to the others"
				}
			}
		}
	}
	u.stamp(&g, id)
	if u.added > 0 {
		u.rename(&g, index)
	}
	for _, st := range g.Stages {
		u.mergeStage(st)
		for _, h := range st.Hops {
			u.mergeHop(st, h)
		}
	}
	for _, e := range g.Edges {
		u.mergeEdge(e)
	}
	for _, x := range g.Unresolved {
		if _, ok := u.unres[x.ID]; !ok {
			x := x
			u.unres[x.ID] = &x
		}
	}
	if u.parts == nil {
		u.parts, u.loops = map[string]bool{}, map[string]*Loopback{}
	}
	u.parts[id] = true
	for _, x := range g.Loopbacks {
		if _, ok := u.loops[x.ID]; !ok {
			x := x
			u.loops[x.ID] = &x
		}
	}
	u.added++
	return ""
}

// loopbacks is the loopbacks of the picture, by id: the side is what the picture holds, and the services are those not in it.
func (u *unionBuilder) loopbacks() []Loopback {
	var out []Loopback
	for _, x := range u.loops {
		lb := *x
		_, o := u.entityAt[lb.Output.EntityID]
		_, i := u.entityAt[lb.Input.EntityID]
		switch {
		case o && i:
			lb.Side = LoopbackBoth
		case o:
			lb.Side = LoopbackOutput
		case i:
			lb.Side = LoopbackInput
		default:
			continue
		}
		var far []ServiceRef
		for _, s := range lb.Services {
			if !u.parts[s.ID] {
				far = append(far, s)
			}
		}
		lb.Services = far
		if lb.Side == LoopbackBoth {
			lb.Services = nil
		}
		out = append(out, lb)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// align finds the stage shift that puts the hops of g next to the hops that already hold the same entities. A shared
// entity on another device, or two different shifts, mean the paths disagree about where the input is: no guess.
func (u *unionBuilder) align(g Graph) (int, string) {
	delta, set, shared := 0, false, false
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, n := range append(append([]Node(nil), h.Inputs...), h.Outputs...) {
				at, ok := u.entityAt[n.Entity.EntityID]
				if !ok {
					continue
				}
				shared = true
				if at.vdcm != h.VDCM.ID {
					return 0, "it places a shared entity on another device"
				}
				d := at.stage - st.Index
				if set && d != delta {
					return 0, "its stages are laid out differently from the others"
				}
				delta, set = d, true
			}
		}
	}
	if !shared {
		return 0, "it has no input or output in common with the others on the path"
	}
	return delta, ""
}

// fits checks that the entities g shares with the picture sit on the same device and, once g is shifted by delta, on the
// same stage.
func (u *unionBuilder) fits(g Graph, delta int) string {
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, n := range append(append([]Node(nil), h.Inputs...), h.Outputs...) {
				at, ok := u.entityAt[n.Entity.EntityID]
				switch {
				case !ok:
				case at.vdcm != h.VDCM.ID:
					return "it places a shared entity on another device"
				case at.stage != st.Index+delta:
					return "its stages are laid out differently from the others"
				}
			}
		}
	}
	return ""
}

// stamp marks every element of g as owned by the service.
func (u *unionBuilder) stamp(g *Graph, id string) {
	own := []string{id}
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			h := &g.Stages[si].Hops[hi]
			h.Services = own
			for i := range h.Inputs {
				h.Inputs[i].Services = own
			}
			for i := range h.Outputs {
				h.Outputs[i].Services = own
			}
			for i := range h.Blocks {
				h.Blocks[i].Services = own
			}
			for i := range h.Lanes {
				h.Lanes[i].Services = own
			}
		}
	}
	for i := range g.Edges {
		g.Edges[i].Services = own
	}
}

func sameBlock(a, b *Block) bool {
	return a.Type == b.Type && a.Label == b.Label && a.Lane == b.Lane && reflect.DeepEqual(a.Detail, b.Detail)
}

func overlaps(a, b []string) bool {
	for _, x := range a {
		if contains(b, x) {
			return true
		}
	}
	return false
}

func sameElems(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	return reflect.DeepEqual(x, y)
}

// blockSig is what a block says, apart from its ID (an ID is derived from whichever member of the hop sorts first).
func blockSig(b *Block) string {
	d, _ := json.Marshal(b.Detail)
	return b.Type + "|" + b.Label + "|" + string(d)
}

// rename makes the blocks and lanes of g fit the picture. A lane that has the same ID as one already there and the
// same chain of blocks (same type, label and detail) is the same branch: the blocks take the IDs of the ones that are
// there, and the outputs join the lane. A lane with the same ID but another chain (one converts to UDP, the other to
// SRT) is kept apart under an ID of its own, together with its blocks, so that nothing is merged into a branch
// neither service described. A block with the same ID and other content is renamed too (the service's index is
// appended to the ID).
func (u *unionBuilder) rename(g *Graph, index int) {
	suffix := "~" + itoa(index)
	blockID := map[string]string{}           // a block of g -> the ID it has in the picture
	laneIDs := map[hopID]map[string]string{} // per hop: a lane of g -> the ID it has in the picture
	hopOf := map[string]hopID{}              // an input, output or block of g -> its hop, for the lane of an edge
	for si := range g.Stages {
		st := &g.Stages[si]
		for hi := range st.Hops {
			h := &st.Hops[hi]
			cur := u.hops[hopID{st.Index, h.VDCM.ID}]
			laneID := map[string]string{}
			laneIDs[hopID{st.Index, h.VDCM.ID}] = laneID
			for _, ns := range [][]Node{h.Inputs, h.Outputs} {
				for _, n := range ns {
					hopOf[n.Entity.EntityID] = hopID{st.Index, h.VDCM.ID}
				}
			}
			for _, b := range h.Blocks {
				hopOf[b.ID] = hopID{st.Index, h.VDCM.ID}
			}
			if cur == nil {
				continue
			}
			mine := map[string]*Block{}
			for i := range h.Blocks {
				mine[h.Blocks[i].ID] = &h.Blocks[i]
			}
			for _, l := range h.Lanes {
				var c *Lane
				if isPassthroughLane(l.ID) {
					// The pass-through of an input is named after it, and a service that has one such lane names it
					// plainly: the lane that shares an input is the same branch, whatever its name.
					for i := range cur.Lanes {
						if c == nil && cur.Lanes[i].Kind == l.Kind && isPassthroughLane(cur.Lanes[i].ID) && overlaps(cur.Lanes[i].Inputs, l.Inputs) {
							c = &cur.Lanes[i]
						}
					}
				}
				for i := range cur.Lanes {
					if c == nil && cur.Lanes[i].ID == l.ID {
						c = &cur.Lanes[i]
					}
				}
				if c == nil {
					continue
				}
				theirs := append(append([]string(nil), c.Blocks...), c.Packagers...)
				ours := append(append([]string(nil), l.Blocks...), l.Packagers...)
				used := map[string]bool{}
				alias := map[string]string{}
				ok := c.Kind == l.Kind && len(theirs) == len(ours)
				// Pass-through lanes are one branch only when they share an input: the pass-through of one input is
				// not the pass-through of another (a device that plays two files to two outputs has two branches,
				// whichever services own them).
				if ok && isPassthroughLane(l.ID) && !overlaps(c.Inputs, l.Inputs) {
					ok = false
				}
				for _, id := range ours {
					if !ok {
						break
					}
					b := mine[id]
					found := false
					for _, tid := range theirs {
						if tb := u.blocks[tid]; b != nil && tb != nil && !used[tid] && blockSig(tb) == blockSig(b) {
							used[tid], alias[id], found = true, tid, true
							break
						}
					}
					ok = found
				}
				if ok {
					for from, to := range alias {
						blockID[from] = to
					}
					if c.ID != l.ID {
						laneID[l.ID] = c.ID
					}
					continue
				}
				laneID[l.ID] = l.ID + suffix
				for _, id := range ours {
					blockID[id] = id + suffix
				}
			}
		}
	}
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			for _, b := range g.Stages[si].Hops[hi].Blocks {
				if _, done := blockID[b.ID]; done {
					continue
				}
				if cur, ok := u.blocks[b.ID]; ok && !sameBlock(cur, &b) {
					blockID[b.ID] = b.ID + suffix
				}
			}
		}
	}
	renamed := len(blockID) > 0
	for _, m := range laneIDs {
		renamed = renamed || len(m) > 0
	}
	if !renamed {
		return
	}
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			h := &g.Stages[si].Hops[hi]
			laneID := laneIDs[hopID{g.Stages[si].Index, h.VDCM.ID}]
			for i := range h.Blocks {
				b := &h.Blocks[i]
				b.ID = mapOr(blockID, b.ID)
				b.Lane = mapOr(laneID, b.Lane)
				b.AffectedBy = mapOr(blockID, b.AffectedBy)
			}
			for _, ns := range [][]Node{h.Inputs, h.Outputs} {
				for i := range ns {
					n := &ns[i]
					n.AffectedBy = mapOr(blockID, n.AffectedBy)
					if n.Origin != nil {
						n.Origin.Lane = mapOr(laneID, n.Origin.Lane)
						for k := range n.Origin.Packagers {
							n.Origin.Packagers[k] = mapOr(blockID, n.Origin.Packagers[k])
						}
					}
				}
			}
			for i := range h.Groups {
				h.Groups[i].Lane = mapOr(laneID, h.Groups[i].Lane)
			}
			for i := range h.Lanes {
				l := &h.Lanes[i]
				l.ID = mapOr(laneID, l.ID)
				for k := range l.Blocks {
					l.Blocks[k] = mapOr(blockID, l.Blocks[k])
				}
				for k := range l.Packagers {
					l.Packagers[k] = mapOr(blockID, l.Packagers[k])
				}
			}
		}
	}
	for i := range g.Edges {
		e := &g.Edges[i]
		from, to := mapOr(blockID, e.FromEntity), mapOr(blockID, e.ToEntity)
		if (from != e.FromEntity || to != e.ToEntity) && strings.HasPrefix(e.ID, "d:") {
			e.ID = "d:" + from + ">" + to
		}
		if e.Lane != "" {
			hk, ok := hopOf[e.FromEntity]
			if !ok {
				hk = hopOf[e.ToEntity]
			}
			e.Lane = mapOr(laneIDs[hk], e.Lane)
		}
		e.FromEntity, e.ToEntity = from, to
	}
}

func mapOr(m map[string]string, k string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return k
}

func addUnique(list []string, add ...string) []string {
	for _, s := range add {
		if !contains(list, s) {
			list = append(list, s)
		}
	}
	return list
}

// stageSays ranks what a stage says about its redundancy: a pair or a pool says more than none, an HA group more than no group.
func stageSays(st Stage) int {
	n := 0
	if st.Redundancy != RedNone {
		n += 2
	}
	if st.HAGroup != nil {
		n++
	}
	return n
}

// mergeStage joins what a stage of g says about its redundancy into the stage of the picture with the same index. The stage
// that says the most speaks, whichever service joined first: the pair of a service that runs on both devices of an Active /
// Active pair over the stage of a service that runs on one of them. The devices each service puts in the HA group are
// collected, so that the picture can tell the devices of the group from a device next to them (graph).
func (u *unionBuilder) mergeStage(st Stage) {
	s := u.stageOf[st.Index]
	switch {
	case s == nil:
		s = &Stage{Index: st.Index, Redundancy: st.Redundancy, HAGroup: copyGroupRef(st.HAGroup), Hops: []Hop{}}
		u.stageOf[st.Index] = s
	case stageSays(st) > stageSays(*s):
		s.Redundancy, s.HAGroup = st.Redundancy, copyGroupRef(st.HAGroup)
	}
	if st.HAGroup == nil {
		return
	}
	in := u.members[st.HAGroup.ID]
	if in == nil {
		in = map[string]bool{}
		u.members[st.HAGroup.ID] = in
	}
	if st.HAGroup.Devices != nil {
		for _, d := range st.HAGroup.Devices {
			in[d] = true
		}
		return
	}
	for _, h := range st.Hops { // no list: every device of the stage is in the group
		in[h.VDCM.ID] = true
	}
}

func copyGroupRef(g *GroupRef) *GroupRef {
	if g == nil {
		return nil
	}
	c := *g
	c.Devices = append([]string(nil), g.Devices...)
	if g.Devices == nil {
		c.Devices = nil
	}
	return &c
}

// mergeHop puts a hop of g into the picture, joining the hop of the same device and stage when there is one.
func (u *unionBuilder) mergeHop(st Stage, h Hop) {
	key := hopID{st.Index, h.VDCM.ID}
	cur := u.hops[key]
	if cur == nil {
		hc := h
		u.hops[key] = &hc
		for _, n := range h.Inputs {
			u.entityAt[n.Entity.EntityID] = key
		}
		for _, n := range h.Outputs {
			u.entityAt[n.Entity.EntityID] = key
		}
		for i := range hc.Blocks {
			u.blocks[hc.Blocks[i].ID] = &hc.Blocks[i]
		}
		return
	}
	cur.Services = addUnique(cur.Services, h.Services...)
	cur.Health = worse(cur.Health, h.Health)
	cur.Active = cur.Active || h.Active
	cur.Inputs = mergeNodes(cur.Inputs, h.Inputs)
	cur.Outputs = mergeNodes(cur.Outputs, h.Outputs)
	cur.Groups = mergeGroups(cur.Groups, h.Groups)
	for _, n := range h.Inputs {
		u.entityAt[n.Entity.EntityID] = key
	}
	for _, n := range h.Outputs {
		u.entityAt[n.Entity.EntityID] = key
	}
	var fresh []Block
	for _, b := range h.Blocks {
		have, ok := u.blocks[b.ID]
		if !ok {
			fresh = append(fresh, b)
			continue
		}
		have.Services = addUnique(have.Services, b.Services...)
		have.Health = worse(have.Health, b.Health)
		have.AlarmCount = max(have.AlarmCount, b.AlarmCount)
		have.RootCause = have.RootCause || b.RootCause
		if have.AffectedBy == "" {
			have.AffectedBy = b.AffectedBy
		}
	}
	cur.Blocks = append(cur.Blocks, fresh...)
	// The pointers may have moved with the slice: index again.
	for i := range cur.Blocks {
		u.blocks[cur.Blocks[i].ID] = &cur.Blocks[i]
	}
	placed := map[string]bool{}
	for _, l := range cur.Lanes {
		for _, o := range l.Outputs {
			placed[o] = true
		}
	}
	for _, l := range h.Lanes {
		merged := false
		for i := range cur.Lanes {
			c := &cur.Lanes[i]
			if c.ID != l.ID {
				continue
			}
			merged = true
			c.Services = addUnique(c.Services, l.Services...)
			c.Groups = addUnique(c.Groups, l.Groups...)
			c.Inputs = addUnique(c.Inputs, l.Inputs...)
			for _, o := range l.Outputs {
				if !placed[o] {
					c.Outputs = append(c.Outputs, o)
					placed[o] = true
				}
			}
			for _, p := range l.Unrouted {
				if !hasProfile(c.Unrouted, p.ID) {
					c.Unrouted = append(c.Unrouted, p)
				}
			}
			c.Summary = recount(c.Summary, len(c.Outputs))
		}
		if !merged {
			l.Outputs = filterOut(l.Outputs, placed)
			for _, o := range l.Outputs {
				placed[o] = true
			}
			cur.Lanes = append(cur.Lanes, l)
		}
	}
}

func hasProfile(list []ProfileRef, id string) bool {
	for _, p := range list {
		if p.ID == id {
			return true
		}
	}
	return false
}

func filterOut(list []string, drop map[string]bool) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		if !drop[s] {
			out = append(out, s)
		}
	}
	return out
}

// recount replaces the leading output count of a lane summary ("2 outputs · 1 rung") with the merged count.
func recount(summary string, n int) string {
	head, rest, _ := strings.Cut(summary, " · ")
	if !strings.HasSuffix(head, " output") && !strings.HasSuffix(head, " outputs") && head != "no outputs routed" {
		return summary
	}
	count := plural(n, "output", "outputs")
	if n == 0 {
		count = "no outputs routed"
	}
	if rest == "" {
		return count
	}
	return count + " · " + rest
}

// mergeNodes joins nodes of one entity: the worse health, the larger alarm count, the root cause if either says so.
func mergeNodes(cur, add []Node) []Node {
	for _, n := range add {
		found := false
		for i := range cur {
			c := &cur[i]
			if c.Entity.EntityID != n.Entity.EntityID {
				continue
			}
			found = true
			c.Services = addUnique(c.Services, n.Services...)
			c.Health = worse(c.Health, n.Health)
			c.AlarmCount = max(c.AlarmCount, n.AlarmCount)
			c.RootCause = c.RootCause || n.RootCause
			c.Active = c.Active || n.Active
			c.Groups = addUnique(c.Groups, n.Groups...)
			if len(c.Splice) == 0 {
				c.Splice = n.Splice
			}
			if c.AffectedBy == "" {
				c.AffectedBy = n.AffectedBy
			}
			if c.Bitrate == nil {
				c.Bitrate = n.Bitrate
			}
		}
		if !found {
			cur = append(cur, n)
		}
	}
	return cur
}

// mergeGroups joins the groups of two hops of one device: a group of the same id is the same group (the owner is one
// entity), so the first is kept.
func mergeGroups(cur, add []RGroup) []RGroup {
	for _, g := range add {
		found := false
		for _, c := range cur {
			found = found || c.ID == g.ID
		}
		if !found {
			cur = append(cur, g)
		}
	}
	return cur
}

func (u *unionBuilder) mergeEdge(e Edge) {
	if have, ok := u.edges[e.ID]; ok {
		have.Services = addUnique(have.Services, e.Services...)
		have.Health = worse(have.Health, e.Health)
		have.Active = have.Active || e.Active
		return
	}
	u.edges[e.ID] = &e
}

// laneRankOf orders lanes as the path engine does: pass-through, descrambled, processing services, the rest.
func laneRankOf(l Lane) int {
	switch l.Kind {
	case OriginPassthrough:
		return 0
	case OriginDescrambled:
		return 1
	case OriginUnknown:
		return 3
	}
	return 2
}

// graph writes the picture out: stages numbered from 1 without gaps, lanes in the engine's order.
func (u *unionBuilder) graph() Graph {
	var idx []int
	for i := range u.stageOf {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	rank := map[int]int{}
	for n, i := range idx {
		rank[i] = n + 1
	}
	legRank := map[string]int{LegMain: 0, LegPool: 1, LegBackup: 2}
	g := Graph{Stages: []Stage{}, Edges: []Edge{}, Unresolved: []Unresolved{}}
	for _, i := range idx {
		st := *u.stageOf[i]
		st.Index = rank[i]
		var hops []Hop
		for k, h := range u.hops {
			if k.stage == i {
				sort.SliceStable(h.Lanes, func(a, b int) bool {
					x, y := h.Lanes[a], h.Lanes[b]
					if laneRankOf(x) != laneRankOf(y) {
						return laneRankOf(x) < laneRankOf(y)
					}
					if x.Label != y.Label {
						return x.Label < y.Label
					}
					return x.ID < y.ID
				})
				hops = append(hops, *h)
			}
		}
		sort.SliceStable(hops, func(a, b int) bool {
			x, y := hops[a], hops[b]
			if legRank[x.Leg] != legRank[y.Leg] {
				return legRank[x.Leg] < legRank[y.Leg]
			}
			if x.VDCM.Name != y.VDCM.Name {
				return x.VDCM.Name < y.VDCM.Name
			}
			return x.VDCM.ID < y.VDCM.ID
		})
		st.Hops = hops
		if st.HAGroup != nil {
			// As Build does: the devices of the group are listed only when the stage also holds a device that is not in it.
			gr := copyGroupRef(st.HAGroup)
			var in []string
			name := map[string]string{}
			outsider := false
			for _, h := range hops {
				if u.members[gr.ID][h.VDCM.ID] {
					in = append(in, h.VDCM.ID)
					name[h.VDCM.ID] = h.VDCM.Name
				} else {
					outsider = true
				}
			}
			gr.Devices = nil
			if outsider {
				sort.Slice(in, func(i, j int) bool { return name[in[i]]+"\x00"+in[i] < name[in[j]]+"\x00"+in[j] })
				gr.Devices = in
			}
			st.HAGroup = gr
		}
		g.Stages = append(g.Stages, st)
	}
	if u.tail != nil {
		st := *u.tail
		st.Index = len(g.Stages) + 1
		g.Stages = append(g.Stages, st)
	}
	for _, e := range u.edges {
		g.Edges = append(g.Edges, *e)
	}
	sort.Slice(g.Edges, func(a, b int) bool { return g.Edges[a].ID < g.Edges[b].ID })
	for _, x := range u.unres {
		x := *x
		if r, ok := rank[x.Stage]; ok {
			x.Stage = r
		} else if u.tail != nil { // a marker on an input of the end stage
			x.Stage = len(g.Stages)
		}
		g.Unresolved = append(g.Unresolved, x)
	}
	sort.Slice(g.Unresolved, func(a, b int) bool { return g.Unresolved[a].ID < g.Unresolved[b].ID })
	g.Schema = schemaOf(g.Stages)
	g.Loopbacks = u.loopbacks()
	return g
}

// Branches counts the branches of a graph: the lanes of its hops, and one for a hop that has no lanes.
func Branches(g Graph) int {
	n := 0
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			if h.ReceiveOnly {
				continue
			}
			if len(h.Lanes) == 0 {
				n++
			} else {
				n += len(h.Lanes)
			}
		}
	}
	return n
}

// graphKey says what a path holds in the words of the devices: per stage, the devices with their leg, the kind, label and
// protocol of every input and output, and the blocks. No id is in it (an id is made by the installation), so two installations
// that watch the same devices give the same key, and two services with the same name can still be told apart.
func graphKey(g Graph) string {
	var stages []string
	for _, st := range g.Stages {
		var hops []string
		for _, h := range st.Hops {
			var parts []string
			for _, n := range h.Inputs {
				parts = append(parts, "in "+n.Entity.Kind+" "+n.Entity.Label+" "+n.Entity.Protocol)
			}
			for _, b := range h.Blocks {
				parts = append(parts, "block "+b.Type+" "+b.Label)
			}
			for _, n := range h.Outputs {
				parts = append(parts, "out "+n.Entity.Kind+" "+n.Entity.Label+" "+n.Entity.Protocol)
			}
			sort.Strings(parts)
			hops = append(hops, h.VDCM.Name+" "+h.Leg+": "+strings.Join(parts, ", "))
		}
		sort.Strings(hops)
		stages = append(stages, itoa(st.Index)+"{"+strings.Join(hops, "; ")+"}")
	}
	return strings.Join(stages, " ")
}

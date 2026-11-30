package path

// Path v3 in the builder (docs/REDUNDANCY_REBUILD.md A.8, docs/REDUNDANCY_DELTAS.md 2.7 and 6.3 "WP4").
//
// In model groups the redundancy groups of Input.RGroups replace what the in-device edges said about the legs of an
// input (inputLegs): a group is a set of chains (a root, a main, an alternate, a virtual alternate or a merged
// service, with the backups that hang on it by Parent), one entity may be a leg of several groups with different roles,
// and each group is drawn once, on the hop and in the lane of its owner. The legacy model never comes here: with
// Input.Model other than "groups" Build is exactly what it was.
//
// What is topology and what is not: RLeg.Active is the carrying leg of the chain on the program root as the device
// states it (redgroup.ActiveLegs with the REST statement counted as fresh and the "in backup" gauge as the legacy rule
// read it), with the hop's own activity applied. It is part of the hash. The live state of the group (RGroup.State) is
// never built here: the serving store evaluates it (state.go) and TopologyHash leaves it out.
//
// An input_url group (redgroup.Level.Evaluated is false) is drawn as a passive list of the configured URLs: the device
// states no active URL, so every leg has Active false, the serving store gives it no state, and Name of each leg is the
// URL as the adapter may show it (masked).

import (
	"fmt"
	"sort"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/service"
)

// UpstreamInService, UpstreamExternal and UpstreamNone are the values of RLeg.Upstream.
const (
	UpstreamInService = "in_service"
	UpstreamExternal  = "external"
	UpstreamNone      = "none"
)

// VirtualAlternateName is the RLeg.Name of a virtual alternate (it has no input to name).
const VirtualAlternateName = "virtual alternate"

// SchemaV3 is Graph.Schema of a graph that holds at least one RGroup.
const SchemaV3 = 3

// nodeLeg is what the groups say about an input node (a source): its role and whether it carries, at leg level,
// before the hop's own activity is applied. They come from the first group (in group order) the node is a leg of.
type nodeLeg = leg

// groupDraft is a group while the path is assembled.
type groupDraft struct {
	g     redgroup.Group
	owner string // the node or block the group protects (carrier of the owner entity)
	hop   *hopDraft
	rg    RGroup
}

// levelRank orders the groups of a hop: the input levels first, then the processing, then the output ones.
func levelRank(l redgroup.Level) int {
	switch l {
	case redgroup.LevelInputTS:
		return 0
	case redgroup.LevelInputMerge:
		return 1
	case redgroup.LevelInputURL:
		return 2
	case redgroup.LevelSvcAlternate:
		return 3
	case redgroup.LevelOutAlternate:
		return 4
	case redgroup.LevelOutMerge:
		return 5
	}
	return 6
}

// groupsMode reports whether Build runs in model groups.
func (b *builder) groupsMode() bool { return b.in.Model == appsettings.ModelGroups }

// epoch is the observation time given to a group that has none (a hand-built group, a test): the REST statement of
// such a group counts as fresh.
var epoch = time.Unix(1, 0).UTC()

// carrierID is the node or block that shows the owner entity of a group: a source for an input group, the processing
// service block for an alternate group, the output TS of an output service, the output TS itself for dual streaming.
// "" when the owner is not a member of the service (or its output TS is not).
func (b *builder) carrierID(owner string) string {
	m := b.members[owner]
	if m == nil {
		return ""
	}
	switch m.Kind {
	case vdcm.KindOutputService:
		return b.parentOf(owner, vdcm.KindOutputTS)
	case vdcm.KindSource, vdcm.KindProcessingService, vdcm.KindOutputTS, vdcm.KindOutputLTTS, vdcm.KindDecodeOutput:
		return owner
	}
	return ""
}

// legNode says which node of the path draws a leg: the source for a source or an input service (Via is then the input
// service), the processing service block for a profile (Via is the profile), the endpoint itself for anything else.
// A virtual leg has none. An endpoint that is not a member of the service is named as it is.
func (b *builder) legNode(l redgroup.Leg) (entity, via string) {
	if l.Role == redgroup.RoleVirtual || l.EntityID == "" {
		return "", ""
	}
	m := b.members[l.EntityID]
	if m == nil {
		return l.EntityID, ""
	}
	switch m.Kind {
	case vdcm.KindInputService:
		if src := b.parentOf(m.ID, vdcm.KindSource); src != "" {
			return src, m.ID
		}
	case vdcm.KindProfile:
		if p := b.parentOf(m.ID, vdcm.KindProcessingService); p != "" {
			return p, m.ID
		}
	}
	return m.ID, ""
}

// carrying returns the positions of g that carry the stream, as the device states it. The REST statement counts as
// fresh whatever its age (a path that changed every time a poll was late would write a version each time); the live
// freshness rules are applied to the state the serving store evaluates. The "in backup" gauge counts the way the
// legacy rule read it: only when it says "in backup" (a fresher statement than the stored flag).
func (b *builder) carrying(g redgroup.Group) map[int]bool {
	if g.ObservedAt.IsZero() {
		g.ObservedAt = epoch
	}
	f := redgroup.GroupFacts{Now: g.ObservedAt, Group: g}
	var gauge map[string]float64
	var key string
	switch g.Level {
	case redgroup.LevelInputTS:
		for _, l := range g.Legs {
			if l.Role == redgroup.RoleMain && l.EntityID != "" {
				gauge, key = b.in.Flags[l.EntityID], "Input_InBackup"
				break
			}
		}
	case redgroup.LevelOutAlternate:
		gauge, key = b.in.Flags[g.OwnerEntityID], "Output_InBackup"
	}
	if gauge != nil && gauge[key] == 1 {
		t := true
		f.InBackup, f.InBackupAt = &t, g.ObservedAt.Add(time.Nanosecond)
	}
	out := map[int]bool{}
	for _, p := range redgroup.ActiveLegs(g, f).Pos {
		out[p] = true
	}
	return out
}

// planGroups reads the groups of the input: which of them belong to this service (their owner is a member), the hop of
// each, the carrying legs, and the role and activity every input node gets from the first group it is a leg of. It
// runs after the hops and their legs are known and before the hops are filled.
func (b *builder) planGroups(hops []*hopDraft) {
	b.nodeLeg = map[string]nodeLeg{}
	b.nodeGroups = map[string][]string{}
	hopOf := map[string]*hopDraft{}
	for _, h := range hops {
		for _, id := range h.members {
			hopOf[id] = h
		}
	}
	groups := append([]redgroup.Group(nil), b.in.RGroups...)
	for i := range groups {
		if groups[i].ID == "" {
			groups[i].ID = redgroup.GroupID(groups[i].OwnerEntityID, groups[i].Level)
		}
	}
	// "The first group it is a leg of" is first by what the device says (the owner entity, builder.key): a group id is made from an
	// entity id, so an order by it would give a leg of two groups another role or activity in another installation.
	sort.SliceStable(groups, func(i, j int) bool {
		if levelRank(groups[i].Level) != levelRank(groups[j].Level) {
			return levelRank(groups[i].Level) < levelRank(groups[j].Level)
		}
		if a, c := b.key(groups[i].OwnerEntityID), b.key(groups[j].OwnerEntityID); a != c {
			return a < c
		}
		return groups[i].ID < groups[j].ID
	})
	seen := map[string]bool{}
	for _, g := range groups {
		if seen[g.ID] || len(g.Legs) == 0 {
			continue
		}
		carrier := b.carrierID(g.OwnerEntityID)
		if carrier == "" || hopOf[carrier] == nil {
			continue
		}
		seen[g.ID] = true
		d := &groupDraft{g: g, owner: carrier, hop: hopOf[carrier]}
		carry := b.carrying(g)
		d.rg = RGroup{ID: g.ID, Level: g.Level, Selection: g.Selection, Policy: copyPolicy(g.Policy), Owner: carrier,
			Legs: make([]RLeg, 0, len(g.Legs))}
		for i, l := range g.Legs {
			node, via := b.legNode(l)
			rl := RLeg{Entity: node, Via: via, Sub: l.Sub, Role: string(l.Role), Index: l.Index, Name: l.Name,
				Active: carry[i] && d.hop.active, Upstream: UpstreamNone}
			if !g.Level.Evaluated() {
				rl.Active = false // an input_url group: the device does not say which URL carries, so no leg does
			}
			if l.Parent != nil {
				p := *l.Parent
				rl.Parent = &p
			}
			if l.Role == redgroup.RoleVirtual {
				rl.Name = VirtualAlternateName
			}
			d.rg.Legs = append(d.rg.Legs, rl)
			if m := b.members[node]; m != nil && m.Kind == vdcm.KindSource {
				if _, ok := b.nodeLeg[node]; !ok {
					b.nodeLeg[node] = nodeLeg{role: string(l.Role), active: carry[i]}
				}
				b.nodeGroups[node] = appendIDs(b.nodeGroups[node], g.ID)
			}
		}
		b.drafts = append(b.drafts, d)
	}
}

func copyPolicy(p redgroup.Policy) redgroup.Policy {
	if p.DelayMainToBackupS != nil {
		v := *p.DelayMainToBackupS
		p.DelayMainToBackupS = &v
	}
	if p.DelayBackupToMainS != nil {
		v := *p.DelayBackupToMainS
		p.DelayBackupToMainS = &v
	}
	return p
}

// groupLegs is inputLegs in model groups: the role and the activity of every source of the hop come from the groups.
// A source that is a leg of no group is its own main input and carries; a source the service holds only as a leg
// (role "leg") whose group is not part of the path stands by.
func (b *builder) groupLegs(h *hopDraft) map[string]leg {
	legs := map[string]leg{}
	for _, id := range h.members {
		m := b.members[id]
		if m.Kind != vdcm.KindSource {
			continue
		}
		switch l, ok := b.nodeLeg[id]; {
		case ok:
			legs[id] = l
		case m.Role == service.RoleLeg:
			legs[id] = leg{RoleBackup, false}
		default:
			legs[id] = leg{RoleMain, true}
		}
	}
	return legs
}

// isLegInput reports whether the source is held by the service only as a leg of a group the path draws; a link into
// it from outside the service is the standby sender, not an unresolved input.
func (b *builder) isLegInput(id string) bool {
	m := b.members[id]
	if m == nil || m.Role != service.RoleLeg {
		return false
	}
	return len(b.nodeGroups[id]) > 0
}

// upstreamOf is RLeg.Upstream and Candidates of the node a leg is drawn by: a link from a member of the service makes
// it in_service, a link only from outside makes it external (the candidates are the senders), no link none.
func (b *builder) upstreamOf(node string) (string, []Candidate) {
	m := b.members[node]
	if m == nil || m.Kind != vdcm.KindSource {
		return UpstreamNone, nil
	}
	var outside []Candidate
	for _, l := range b.linksTo[node] {
		if l.Status == "rejected" {
			continue
		}
		if b.members[l.From] != nil {
			if l.Status == "ambiguous" && !l.Provisional {
				continue
			}
			return UpstreamInService, nil
		}
		outside = append(outside, b.candidate(l))
	}
	if len(outside) > 0 {
		return UpstreamExternal, outside
	}
	return UpstreamNone, nil
}

// attachGroups puts every group on the hop and in the lane of its owner, fills the upstream of its legs, and makes
// sure the sources the legs of an input or processing group name are inputs of the lane (a leg the edges did not
// reach). It runs after fillHop.
func (b *builder) attachGroups(items *itemSet) {
	byHop := map[*hopDraft][]*groupDraft{}
	for _, d := range b.drafts {
		for i := range d.rg.Legs {
			rl := &d.rg.Legs[i]
			if up, cands := b.upstreamOf(rl.Entity); up != UpstreamNone {
				rl.Upstream, rl.Candidates = up, cands
			}
		}
		d.rg.Lane = b.laneOfGroup(d, items)
		byHop[d.hop] = append(byHop[d.hop], d)
	}
	for h, ds := range byHop {
		for _, d := range ds {
			h.hop.Groups = append(h.hop.Groups, d.rg)
		}
		for _, d := range ds {
			if d.rg.Lane == "" {
				continue
			}
			for i := range h.hop.Lanes {
				l := &h.hop.Lanes[i]
				if l.ID != d.rg.Lane {
					continue
				}
				l.Groups = append(l.Groups, d.rg.ID)
				if d.g.Level == redgroup.LevelOutAlternate || d.g.Level == redgroup.LevelOutMerge {
					// An output alternate feeds the output, not the chain of the lane (the way legSources treats a
					// processed output): its legs are not wired into the lane.
					continue
				}
				for _, rl := range d.rg.Legs {
					if rl.Role == string(redgroup.RoleVirtual) || !isInputOf(h, rl.Entity) || contains(l.Inputs, rl.Entity) {
						continue
					}
					l.Inputs = append(l.Inputs, rl.Entity)
				}
				sortByInputs(l.Inputs, h)
			}
		}
	}
}

// isInputOf reports whether the id is an input node of the hop.
func isInputOf(h *hopDraft, id string) bool {
	for _, n := range h.hop.Inputs {
		if n.Entity.EntityID == id {
			return true
		}
	}
	return false
}

// sortByInputs puts a list of input ids in the order of the hop's inputs.
func sortByInputs(ids []string, h *hopDraft) {
	pos := map[string]int{}
	for i, n := range h.hop.Inputs {
		pos[n.Entity.EntityID] = i
	}
	sort.SliceStable(ids, func(i, j int) bool { return pos[ids[i]] < pos[ids[j]] })
}

// laneOfGroup is the lane the group is shown in: the first lane that holds its owner. "" for a hop without lanes.
func (b *builder) laneOfGroup(d *groupDraft, items *itemSet) string {
	h := d.hop
	if h.plan == nil || len(h.hop.Lanes) == 0 {
		return ""
	}
	switch d.g.Level {
	case redgroup.LevelInputTS, redgroup.LevelInputMerge, redgroup.LevelInputURL:
		for _, l := range h.hop.Lanes {
			if contains(l.Inputs, d.owner) {
				return l.ID
			}
		}
		for _, l := range h.hop.Lanes { // an input no lane names yet: a leg of the group is
			for _, rl := range d.rg.Legs {
				if rl.Entity != "" && contains(l.Inputs, rl.Entity) {
					return l.ID
				}
			}
		}
	case redgroup.LevelSvcAlternate:
		for _, l := range h.hop.Lanes {
			if contains(l.Blocks, d.owner) {
				return l.ID
			}
		}
	default: // out_alternate, out_merge: the lane of the output
		if it := items.byID[d.owner]; it != nil && it.node != nil && it.node.Origin != nil {
			return it.node.Origin.Lane
		}
	}
	return ""
}

// schemaOf is the Graph.Schema of a graph: SchemaV3 when any hop holds a group.
func schemaOf(stages []Stage) int {
	for _, st := range stages {
		for _, h := range st.Hops {
			if len(h.Groups) > 0 {
				return SchemaV3
			}
		}
	}
	return 0
}

// BuildGroups is Build in model groups with the safety net the store needs: a panic of the builder (an unforeseen
// shape of a group) is an error instead of a crashed engine.
func BuildGroups(in Input) (g Graph, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &BuildError{Service: in.ServiceID, Panic: r}
		}
	}()
	in.Model = appsettings.ModelGroups
	return Build(in), nil
}

// BuildError is a failure of the groups builder.
type BuildError struct {
	Service string
	Panic   any
}

func (e *BuildError) Error() string {
	return fmt.Sprintf("path: building the groups graph of service %s failed: %v", e.Service, e.Panic)
}

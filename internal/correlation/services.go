package correlation

import (
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// Guard rails (docs/ARCHITECTURE.md §7.3): a component larger than this is
// split at its weakest link and flagged.
const (
	DefaultMaxEntities = 200
	// DefaultMaxSegments stands for 12 stages with a main and a backup leg.
	DefaultMaxSegments = 24
	// DefaultMaxReceivers is how many receive-only inputs (sources) one service lists; the rest are counted in
	// XService.ReceiversOmitted.
	DefaultMaxReceivers = 16
)

// Edge weights, strongest first.
const (
	weightOverride = 1.0
	weightSync     = 0.95
	weightTwin     = 0.90
)

// Override is an operator statement about services (table correlation_override).
type Override struct {
	ID        string
	Type      string // "same_service", "never_merge", "different_programme" or "one_programme" (service.Override*)
	EntityIDs []string
	// ServiceName is the name the operator gave to the service of a one-programme override ("" for none): nameServices puts it on the
	// service that holds the entities.
	ServiceName string
}

// Limits are the guard rails; zero values mean the defaults.
type Limits struct{ MaxEntities, MaxSegments, MaxReceivers int }

func (l Limits) receivers() int {
	if l.MaxReceivers > 0 {
		return l.MaxReceivers
	}
	return DefaultMaxReceivers
}

func (l Limits) entities() int {
	if l.MaxEntities > 0 {
		return l.MaxEntities
	}
	return DefaultMaxEntities
}

func (l Limits) segments() int {
	if l.MaxSegments > 0 {
		return l.MaxSegments
	}
	return DefaultMaxSegments
}

// ServiceInput is what ComputeServices reads.
type ServiceInput struct {
	Devices   []Device
	Entities  []Entity
	Edges     []Edge
	Links     []Link
	Eff       map[string][]EKey
	Overrides []Override
	Limits    Limits
	// Model is the redundancy_model setting. Only "groups" (anchorModelGroups) changes the result: the services are
	// formed from the carry graph (service.Options{CarryOnly}), a link into a leg input is matched against the
	// programme of the leg's owner (legjoin.go) and the anchor of a service across segments is the new one. "",
	// "legacy" and "shadow" are today's behaviour, byte for byte.
	Model string
	// Stored are the stored services; only their membership is read, by the sticky same-programme rule of the leg
	// join (sameProgrammeSticky: an upstream output service that is already a member of the service of the owner
	// stays the same programme while the SID is equal). nil means none.
	Stored []ExistingService
	// NoNameTwin switches the name twin (nametwin.go) off.
	NoNameTwin bool
	// NoProgrammeSplit and NoFallbackNames switch the programme split and the fallback names of the single-device builder off
	// (docs/DESIGN_PROGRAMME_LEVEL.md); the zero value leaves them on.
	NoProgrammeSplit, NoFallbackNames bool
	// NoSafePairing restores the pairing of the services of a linked stream by any matching name or service id, shared or generic (the kill
	// switch redundancy_model.genericNameJoinOff, docs/DESIGN_PROGRAMME_LEVEL.md section 8, P1).
	NoSafePairing bool
	// sticky says whether the stored services already hold a pair (a stored service has the output service and the input service as members):
	// the stricter pairing only prevents NEW pairs (stickyPairing). Set by ComputeServices and Explain from Stored; nil: nothing is held.
	sticky func(o, i svcRef) bool
}

// pairServices pairs the services of a linked stream by the rule the switch selects.
func pairServices(in ServiceInput, outs, ins []svcRef) [][2]int {
	p, _, _ := pairServicesDetail(in, outs, ins)
	return p
}

// StickyPair is a pair that the safe pairing would not make today and that stays because a stored service already holds both ends.
type StickyPair struct {
	Out, In int
	Fate    string
	Value   string
}

// pairServicesDetail is pairServices that also says what was refused and what was kept because it was already so.
//
// The safe rule (matchServicesSafe) refuses a pairing that rests on a generic, shared or repeated name or service id. An established join must not
// split because the evidence became merely generic (a second service with the same name appeared on one side): a pair that the OLD rule makes and
// that a stored service already holds, with both ends as members, is kept. The new rule only prevents new pairings. A real change of name or
// service id that contradicts the stored pair is not an old-rule pair any more and may split, like the other sticky rules.
func pairServicesDetail(in ServiceInput, outs, ins []svcRef) (pairs [][2]int, refused []Refusal, kept []StickyPair) {
	if in.NoSafePairing {
		return matchServices(outs, ins), nil, nil
	}
	pairs, refused = matchServicesSafe(outs, ins)
	if in.sticky == nil {
		return pairs, refused, nil
	}
	usedO, usedI := map[int]bool{}, map[int]bool{}
	for _, p := range pairs {
		usedO[p[0]], usedI[p[1]] = true, true
	}
	for _, p := range matchServices(outs, ins) {
		if usedO[p[0]] || usedI[p[1]] || !in.sticky(outs[p[0]], ins[p[1]]) {
			continue
		}
		usedO[p[0]], usedI[p[1]] = true, true
		pairs = append(pairs, p)
		sp := StickyPair{Out: p[0], In: p[1], Fate: "stored_pair"}
		for _, rf := range refused {
			if rf.Out == p[0] && rf.In == p[1] {
				sp.Fate, sp.Value = rf.Fate, rf.Value
			}
		}
		kept = append(kept, sp)
	}
	if len(kept) > 0 {
		sort.Slice(pairs, func(a, b int) bool {
			return pairs[a][0] < pairs[b][0] || (pairs[a][0] == pairs[b][0] && pairs[a][1] < pairs[b][1])
		})
		var left []Refusal
		for _, rf := range refused {
			if !(usedO[rf.Out] && usedI[rf.In]) { // a service the stored pairing left without a partner is still reported
				left = append(left, rf)
			}
		}
		refused = left
	}
	return pairs, refused, kept
}

// stickyPairing builds ExistingService-based memory for pairServicesDetail: a pair is held when one stored service has both the output service
// of the sending side (svcRef.ent) and the input service of the receiving side (svcRef.node) among its members, neither a leg nor a receiver.
func stickyPairing(stored []ExistingService) func(o, i svcRef) bool {
	if len(stored) == 0 {
		return nil
	}
	held := map[string][]int{}
	for j, st := range stored {
		for id, role := range st.Members {
			if role != service.RoleLeg && role != service.RoleReceiver {
				held[id] = append(held[id], j)
			}
		}
	}
	return func(o, i svcRef) bool {
		if o.ent == "" || i.node == "" {
			return false
		}
		for _, a := range held[o.ent] {
			for _, b := range held[i.node] {
				if a == b {
					return true
				}
			}
		}
		return false
	}
}

func (in ServiceInput) groups() bool { return in.Model == anchorModelGroups }

// XService is a service across devices: one or several single-device
// services joined by links and twin edges.
type XService struct {
	// Anchor identifies the service across runs: the segment key of a service
	// on one vDCM ("<vdcm id>:<anchor>"), or "xd:" and the key of its origin.
	Anchor string
	// LegacyAnchor is the anchor the legacy formula gives the same service ("xd:" and the key of its first segment):
	// Reconcile matches a stored service by either (identity.go, WP8). Set for every service across segments (in the
	// legacy model it equals Anchor) and, in the groups model, for a single segment too, so that a stored service the
	// legacy rule formed across segments keeps its identity in the piece that holds its first segment. Empty for a single
	// segment in the legacy model.
	LegacyAnchor string
	Name         string
	ChannelID    string
	Functions    []string
	// Members maps entity ID to role.
	Members map[string]string
	// Segments are the single-device services it is made of.
	Segments []string
	VDCMs    []string
	// Stages is the number of stages from the origin to the last delivery.
	Stages int
	// Twins is the number of twin edges inside the service (HA legs).
	Twins int
	// NameTwins is how many of those twin edges are name twins (nametwin.go): two services of a pair that the name and the
	// input joined. They are the same programme by construction, so Reconcile does not veto a forward over a name that
	// differs only in case, or that an operator wrote.
	NameTwins int
	// Review marks a service that came out of splitting an oversized component.
	Review bool
	// Receivers is the number of receive-only inputs (sources) listed in Members with role
	// service.RoleReceiver; ReceiversOmitted counts those the cap left out.
	Receivers        int
	ReceiversOmitted int
}

// ServiceResult is what ComputeServices produces.
type ServiceResult struct {
	Services []XService
	// Oversized describes the components that were split.
	Oversized []string
	// Warnings are links that could not be stitched into services.
	Warnings []string
	// Programmes are the verdicts of the leg join (groups model only), for redstore.SetProgramme.
	Programmes []LegProgramme
	// OverrideResults is what became of each programme override (different_programme, one_programme), by override ID
	// (docs/DESIGN_PROGRAMME_LEVEL.md section 8, P4). Empty without such overrides.
	OverrideResults map[string]OverrideResult
}

type segment struct {
	key     string
	vdcmID  string
	comp    service.Component
	members map[string]string
	// legs maps the entities that are legs of this segment's service (role service.RoleLeg, groups model only) to
	// the kind of edge that made them one. A leg is a pseudo-segment member: it is no carry member, so segsOf does
	// not list it, and a link into it is handled by the leg join.
	legs map[string]string
}

type sedge struct {
	a, b   int // chain edges run from a (upstream) to b (downstream)
	weight float64
	kind   string // "chain", "twin", "override"
}

type svcRef struct {
	seg   int
	sid   int
	names []string
	whole bool   // a whole transport stream or packager: no service inside to match
	id    string // the entity of an input service (receivers.go); empty otherwise
	// ent is the entity the reference stands for on the sending side: the output service of an output TS, the whole
	// stream (loop-through TS, packager) or, for a programme of a split loop-through, its input service (wholets.go).
	// The leg join asks whether it is already a member of the stored service (sameProgrammeSticky).
	ent string
	// node is, for an input service of the receiving side, its entity (pairServicesDetail asks whether a stored service holds it with the
	// output service of the sending side). Empty for the sending side and for a whole stream.
	node string
	// also are further segments the referenced input service sits in: an input service that several programmes share (the programme split,
	// docs/DESIGN_PROGRAMME_LEVEL.md) is read by the chain of every one of them, so what feeds it feeds all of them.
	also []int
}

// ComputeServices builds the services across devices from the single-device
// services and the links (docs/ARCHITECTURE.md §7.3 steps 4-6).
func ComputeServices(in ServiceInput) ServiceResult {
	var res ServiceResult
	segs, segsOf, byID, verdicts := buildSegmentsV(in)
	res.OverrideResults = mergeOverrideVerdicts(verdicts)
	// The remarks of the single-device builder (a packager that unions several programmes; groups model only) are
	// warnings of the run, with the device they are on.
	seenWarn := map[string]bool{}
	for _, sg := range segs {
		for _, w := range sg.comp.Warnings {
			if w = sg.vdcmID + ": " + w; !seenWarn[w] {
				seenWarn[w] = true
				res.Warnings = append(res.Warnings, w)
			}
		}
	}
	children := map[string][]string{}
	for _, e := range in.Edges {
		if e.Kind == vdcm.EdgeContains {
			children[e.From] = append(children[e.From], e.To)
		}
	}
	for k := range children {
		sort.Strings(children[k])
	}

	tsb := newTSGroups(in.Entities, in.Edges)
	groups := in.groups()
	var lj *legJoin
	if groups {
		lj = newLegJoin(in, segs, children, byID)
	}
	var edges []sedge
	in.sticky = stickyPairing(in.Stored)
	// Step 4: services inside linked streams.
	for _, l := range in.Links {
		if l.Status == StatusRejected || (l.Status == StatusAmbiguous && !l.Explanation.Provisional) {
			continue
		}
		o, i := byID[l.From], byID[l.To]
		if o == nil || i == nil {
			continue
		}
		outs := outServicesFor(o, children, segsOf, byID, groups)
		ins := inServices(i, children, segsOf, byID)
		pairs := pairServices(in, outs, ins)
		// Step 4a: the input is one of a TS-backup group; the programme also reaches the segments of the others.
		viaGroup := tsb.groupSegments(outs, i, children, segsOf, byID)
		// Step 4a generalised (groups model): the input is a leg of a redundancy group; an upstream service of the
		// programme of the leg's owner joins the owner's service, any other programme stays a service of its own.
		var viaLeg map[int][]int
		if lj != nil {
			viaLeg = lj.join(outs, i, &res)
		}
		if len(pairs) == 0 && len(outs) > 0 && len(ins) > 0 && len(viaGroup) == 0 && len(viaLeg) == 0 {
			res.Warnings = append(res.Warnings, "link "+l.From+" -> "+l.To+": no service of the stream could be matched")
		}
		for _, p := range pairs {
			if outs[p[0]].seg != ins[p[1]].seg {
				edges = append(edges, sedge{a: outs[p[0]].seg, b: ins[p[1]].seg, weight: l.Confidence, kind: "chain"})
			}
			for _, sg := range ins[p[1]].also {
				if outs[p[0]].seg != sg {
					edges = append(edges, sedge{a: outs[p[0]].seg, b: sg, weight: l.Confidence, kind: "chain"})
				}
			}
		}
		for o := range outs {
			for _, sg := range viaGroup[o] {
				if outs[o].seg != sg {
					edges = append(edges, sedge{a: outs[o].seg, b: sg, weight: l.Confidence, kind: "chain"})
				}
			}
			for _, sg := range viaLeg[o] {
				if outs[o].seg != sg {
					edges = append(edges, sedge{a: outs[o].seg, b: sg, weight: l.Confidence, kind: "chain"})
				}
			}
		}
	}
	// Step 5: twin edges inside HA groups.
	twins := twinEdges(in, segs, segsOf, byID)
	edges = append(edges, twins...)
	// Overrides.
	oe, never := overrideEdges(in.Overrides, segsOf, byID, lj)
	edges = append(edges, oe...)
	// Step 5, name twin (nametwin.go): the same name and the same input on the two devices of a pair. The other keys win, so it
	// reads the twin edges they found and the edges of the operator's same_service overrides (the operator's word is stronger than
	// a guess from names).
	if !in.NoNameTwin {
		edges = append(edges, nameTwins(in, segs, byID, append(append([]sedge(nil), twins...), oe...)).Edges...)
	}
	sort.SliceStable(edges, func(i, j int) bool {
		if edges[i].weight != edges[j].weight {
			return edges[i].weight > edges[j].weight
		}
		if edges[i].a != edges[j].a {
			return edges[i].a < edges[j].a
		}
		return edges[i].b < edges[j].b
	})

	// Step 6: connected components.
	lim := in.Limits
	d := newDSU(segs, never)
	for _, e := range edges {
		d.union(e.a, e.b, nil)
	}
	comps := d.groups()
	groupOf := make([]int, len(segs))
	for gi, g := range comps {
		for _, i := range g {
			groupOf[i] = gi
		}
	}
	edgesOf := make([][]sedge, len(comps)) // edges inside each component, strongest first
	for _, e := range edges {
		if groupOf[e.a] == groupOf[e.b] {
			edgesOf[groupOf[e.a]] = append(edgesOf[groupOf[e.a]], e)
		}
	}
	type piece struct {
		segs  []int
		edges []sedge
	}
	var final []piece
	review := map[int]bool{}
	for gi, g := range comps {
		if exceeds(segs, g, lim) {
			res.Oversized = append(res.Oversized, describeGroup(segs, g))
			for _, sub := range splitGroup(segs, g, edgesOf[gi], never, lim) {
				review[sub[0]] = true
				final = append(final, piece{sub, edgesOf[gi]})
			}
			continue
		}
		final = append(final, piece{g, edgesOf[gi]})
	}

	pieceOf := make([]int, len(segs))
	for pi, p := range final {
		x := buildXService(segs, p.segs, p.edges, in.Model)
		x.Review = review[p.segs[0]]
		res.Services = append(res.Services, x)
		for _, i := range p.segs {
			pieceOf[i] = pi
		}
	}
	attachReceivers(in, &res, pieceOf, segsOf, byID, children)
	nameServices(in.Overrides, &res)
	sort.Slice(res.Programmes, func(i, j int) bool {
		a, b := res.Programmes[i], res.Programmes[j]
		if k := compareStrings(a.Legs, b.Legs); k != 0 {
			return k < 0
		}
		return compareStrings(a.Owners, b.Owners) < 0
	})
	sort.Slice(res.Services, func(i, j int) bool { return res.Services[i].Anchor < res.Services[j].Anchor })
	return res
}

// overrideEdges turns the operator's overrides into edges (same_service) and sets of entities that must not merge (never_merge).
func overrideEdges(overrides []Override, segsOf map[string][]int, byID map[string]*Entity, lj *legJoin) (edges []sedge, never []map[string]bool) {
	for _, o := range overrides {
		switch o.Type {
		case "same_service":
			var s []int
			for _, id := range o.EntityIDs {
				e := byID[id]
				if e == nil {
					continue
				}
				switch {
				case isServiceLevel(e.Kind) && len(segsOf[id]) > 0:
					s = append(s, segsOf[id][0])
				case len(segsOf[id]) == 0 && lj != nil:
					// A leg input is in no carry segment: the override means the service it is a leg of.
					s = append(s, lj.legSegs[id]...)
				default:
					s = append(s, segsOf[id]...)
				}
			}
			for k := 1; k < len(s); k++ {
				if s[0] != s[k] {
					edges = append(edges, sedge{a: s[0], b: s[k], weight: weightOverride, kind: "override"})
				}
			}
		case "never_merge":
			set := map[string]bool{}
			for _, id := range o.EntityIDs {
				set[id] = true
			}
			never = append(never, set)
		}
	}
	return edges, never
}

func compareStrings(a, b []string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return len(a) - len(b)
}

func isServiceLevel(k vdcm.Kind) bool {
	switch k {
	case vdcm.KindInputService, vdcm.KindProcessingService, vdcm.KindProfile, vdcm.KindOutputService,
		vdcm.KindDecodeOutput, vdcm.KindPackager:
		return true
	}
	return false
}

// buildSegments runs the single-device builder on every device.
func buildSegments(in ServiceInput) ([]*segment, map[string][]int, map[string]*Entity) {
	segs, segsOf, byID, _ := buildSegmentsV(in)
	return segs, segsOf, byID
}

// buildSegmentsV is buildSegments that also returns the verdicts of the programme overrides, by device.
func buildSegmentsV(in ServiceInput) ([]*segment, map[string][]int, map[string]*Entity, map[string][]service.OverrideVerdict) {
	byID := make(map[string]*Entity, len(in.Entities))
	perDev := map[string][]int{}
	for i := range in.Entities {
		e := &in.Entities[i]
		byID[e.ID] = e
		perDev[e.VDCMID] = append(perDev[e.VDCMID], i)
	}
	edgesOf := map[string][]vdcm.Edge{}
	for _, e := range in.Edges {
		f, t := byID[e.From], byID[e.To]
		if f == nil || t == nil || f.VDCMID != t.VDCMID {
			continue
		}
		edgesOf[f.VDCMID] = append(edgesOf[f.VDCMID], vdcm.Edge{From: f.Ref(), To: t.Ref(), Kind: e.Kind})
	}
	devs := make([]string, 0, len(in.Devices))
	known := map[string]bool{}
	for _, d := range in.Devices {
		devs = append(devs, d.ID)
		known[d.ID] = true
	}
	sort.Strings(devs)

	var segs []*segment
	segsOf := map[string][]int{}
	verdicts := map[string][]service.OverrideVerdict{}
	for _, dev := range devs {
		idx := perDev[dev]
		if len(idx) == 0 {
			continue
		}
		ids := make(map[vdcm.Ref]string, len(idx))
		ents := make([]vdcm.Entity, 0, len(idx))
		for _, i := range idx {
			e := in.Entities[i]
			ents = append(ents, vdcm.Entity{Kind: e.Kind, NativeID: e.NativeID, SwRef: e.SwRef, Name: e.Name, Protocol: e.Protocol, Attrs: e.Attrs})
			ids[e.Ref()] = e.ID
		}
		// Groups model: the carry graph only. A leg is a member of the segment of its owner but no carry member, so
		// segsOf (what a link can pair with) lists the carry segments only; the legs are on segment.legs.
		opt := service.Options{CarryOnly: in.groups(), SplitLoopThrough: in.groups(), SplitProgrammes: !in.NoProgrammeSplit, FallbackNames: !in.NoFallbackNames,
			Overrides: programmeOverridesOf(in.Overrides, dev, byID)}
		comps, vs := service.BuildDetailed(ents, edgesOf[dev], opt)
		if len(vs) > 0 {
			verdicts[dev] = vs
		}
		for _, c := range comps {
			s := &segment{key: dev + ":" + c.Anchor, vdcmID: dev, comp: c, members: map[string]string{}}
			for ref, role := range c.Members {
				if id, ok := ids[ref]; ok {
					s.members[id] = role
					if role != service.RoleLeg {
						segsOf[id] = append(segsOf[id], len(segs))
					}
				}
			}
			for ref, kind := range c.Legs {
				if id, ok := ids[ref]; ok {
					if s.legs == nil {
						s.legs = map[string]string{}
					}
					s.legs[id] = kind
				}
			}
			segs = append(segs, s)
		}
	}
	return segs, segsOf, byID, verdicts
}

// outServices lists the services leaving through an output endpoint.
func outServices(o *Entity, children map[string][]string, segsOf map[string][]int, byID map[string]*Entity) []svcRef {
	var out []svcRef
	if o.Kind == vdcm.KindOutputTS {
		for _, c := range children[o.ID] {
			ce := byID[c]
			if ce == nil || ce.Kind != vdcm.KindOutputService || len(segsOf[c]) == 0 {
				continue
			}
			out = append(out, svcRef{seg: segsOf[c][0], sid: ce.intAttr("sid"), names: foldNames(ce.Name), ent: c})
		}
		return out
	}
	for _, s := range segsOf[o.ID] {
		out = append(out, svcRef{seg: s, names: foldNames(o.Name), whole: true, ent: o.ID})
	}
	return out
}

// outServicesFor is outServices for a model: in the groups model a whole transport stream (a loop-through MPTS) is
// listed by ltsRefs (wholets.go, WP13: one reference per programme when the stream carries several; it lists
// everything else as outServices does), the legacy model and every output TS by outServices itself, so that the
// legacy listing stays byte for byte what it was.
func outServicesFor(o *Entity, children map[string][]string, segsOf map[string][]int, byID map[string]*Entity, groups bool) []svcRef {
	if groups && o.Kind != vdcm.KindOutputTS {
		return ltsRefs(o, children, segsOf, byID, true)
	}
	return outServices(o, children, segsOf, byID)
}

// inServices lists the services entering through an input endpoint.
func inServices(i *Entity, children map[string][]string, segsOf map[string][]int, byID map[string]*Entity) []svcRef {
	var out []svcRef
	if i.Kind != vdcm.KindSource {
		return nil
	}
	for _, c := range children[i.ID] {
		ce := byID[c]
		if ce == nil || ce.Kind != vdcm.KindInputService || len(segsOf[c]) == 0 {
			continue
		}
		r := svcRef{seg: segsOf[c][0], sid: ce.intAttr("serviceId"), node: c,
			names: foldNames(ce.Name, ce.attr("serviceSystemName"), ce.attr("serviceUserName"))}
		if len(segsOf[c]) > 1 {
			r.also = append(r.also, segsOf[c][1:]...)
		}
		out = append(out, r)
	}
	return out
}

func foldNames(names ...string) []string {
	var out []string
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" && !contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// matchServices pairs the services of a linked stream: a single service on
// each side matches regardless; otherwise by service ID, then by name
// (docs/ARCHITECTURE.md §7.3 step 4). A whole transport stream (loop-through
// or packager) matches only a single service. This is the pairing as it always
// was; matchServicesSafe is the one the engine uses unless the switch is off.
func matchServices(outs, ins []svcRef) [][2]int {
	pairs, _ := matchServicesOpt(outs, ins, false)
	return pairs
}

// Refusals of the safe pairing (Explain: why two services of a linked stream were left unpaired).
const (
	FateGenericName  = "generic_name"  // the only thing that matched is a name that says nothing ("Program 3847", "Service 1")
	FateSharedName   = "shared_name"   // the matching name belongs to several services of the stream, on either side
	FateDuplicateSID = "duplicate_sid" // the matching service id belongs to several services of the stream, on either side
)

// Refusal says why a pair that the old rule would have made was not made.
type Refusal struct {
	Out, In int    // indexes into the two lists
	Fate    string // one of the Fate constants above
	Value   string // the service id or the name
}

// matchServicesSafe is matchServices with the guards of docs/DESIGN_PROGRAMME_LEVEL.md section 8 (P1): a service id pairs two services only when it
// is unique among the services of the stream on both sides, and a name only when it is not generic ("Program", "Service 7", empty) and not shared
// by several services on either side. What cannot be paired that way stays unpaired: a wrong pairing joins different programmes into one service,
// an unpaired programme is only a service that is not (yet) joined, and Explain says why. One service on each side still matches regardless: that
// is no guess.
func matchServicesSafe(outs, ins []svcRef) ([][2]int, []Refusal) {
	return matchServicesOpt(outs, ins, true)
}

func matchServicesOpt(outs, ins []svcRef, safe bool) ([][2]int, []Refusal) {
	if len(outs) == 1 && len(ins) == 1 {
		return [][2]int{{0, 0}}, nil
	}
	sidCount := func(refs []svcRef, sid int) (n int) {
		for _, r := range refs {
			if r.sid == sid {
				n++
			}
		}
		return n
	}
	nameCount := func(refs []svcRef, name string) (n int) {
		for _, r := range refs {
			if contains(r.names, name) {
				n++
			}
		}
		return n
	}
	usedOut := make([]bool, len(outs))
	usedIn := make([]bool, len(ins))
	var pairs [][2]int
	var refused []Refusal
	seen := map[[2]int]bool{}
	refuse := func(o, i int, fate, v string) {
		if k := [2]int{o, i}; !seen[k] {
			seen[k] = true
			refused = append(refused, Refusal{o, i, fate, v})
		}
	}
	for pass := 0; pass < 2; pass++ {
		for i, in := range ins {
			if usedIn[i] {
				continue
			}
			for o, out := range outs {
				if usedOut[o] || out.whole {
					continue
				}
				ok := false
				if pass == 0 {
					ok = in.sid > 0 && in.sid == out.sid
					if ok && safe && (sidCount(outs, in.sid) > 1 || sidCount(ins, in.sid) > 1) {
						refuse(o, i, FateDuplicateSID, itoa(in.sid))
						ok = false
					}
				} else {
					for _, n := range in.names {
						if !contains(out.names, n) {
							continue
						}
						if safe {
							if service.IsGenericName(n) {
								refuse(o, i, FateGenericName, n)
								continue
							}
							if nameCount(outs, n) > 1 || nameCount(ins, n) > 1 {
								refuse(o, i, FateSharedName, n)
								continue
							}
						}
						ok = true
					}
				}
				if ok {
					usedOut[o], usedIn[i] = true, true
					pairs = append(pairs, [2]int{o, i})
					break
				}
			}
		}
	}
	// A refusal that a later pass or another pair made good is no refusal.
	var out []Refusal
	for _, r := range refused {
		if !usedOut[r.Out] && !usedIn[r.In] {
			out = append(out, r)
		}
	}
	return pairs, out
}

// twinEdges finds the same service on the vDCMs of one HA group: same sync
// ID, or the same channel ID, or the same input key and service ID.
func twinEdges(in ServiceInput, segs []*segment, segsOf map[string][]int, byID map[string]*Entity) []sedge {
	group := map[string]string{}
	for _, d := range in.Devices {
		if d.HAGroup != "" {
			group[d.ID] = d.HAGroup
		}
	}
	srcIdx := map[string]*Entity{}
	for i := range in.Entities {
		if e := &in.Entities[i]; e.Kind == vdcm.KindSource && group[e.VDCMID] != "" {
			srcIdx[e.VDCMID+"\x00"+e.NativeID] = e
		}
	}
	type facts struct {
		sync, chans, inKeys map[string]bool
	}
	fs := make([]facts, len(segs))
	for i, s := range segs {
		if group[s.vdcmID] == "" {
			continue
		}
		f := facts{sync: map[string]bool{}, chans: map[string]bool{}, inKeys: map[string]bool{}}
		for id := range s.members {
			e := byID[id]
			if e == nil {
				continue
			}
			for _, k := range in.Eff[id] {
				switch k.Type {
				case string(vdcm.KeySyncID):
					f.sync[k.Value] = true
				case string(vdcm.KeyChannelID):
					v, _, _ := strings.Cut(k.Value, "#")
					f.chans[v] = true
				}
			}
			if e.Kind != vdcm.KindInputService {
				continue
			}
			sid := e.intAttr("serviceId")
			src := srcIdx[segs[i].vdcmID+"\x00"+e.attr("sourceId")]
			if src == nil || sid <= 0 {
				continue
			}
			for _, k := range in.Eff[src.ID] {
				if k.Direction == DirIn && k.Use != UseTwin && k.Type != string(vdcm.KeyChannelID) {
					f.inKeys[k.Type+"|"+k.Value+"|"+itoa(sid)] = true
				}
			}
		}
		fs[i] = f
	}
	// Segments of one device that share a member (the programme split: the input service and its source TS are members of every programme
	// that reads them) are siblings: they are counted once for a channel, and a sibling is twinned only with the segment of the same programme
	// on the other device, so that an HA pair that fans the same input out into two programmes is two two-device services, not four
	// services or one (docs/DESIGN_PROGRAMME_LEVEL.md section 3, an internal note that is not part of this repository S2).
	cluster := siblingClusters(segs)
	siblings := map[int]bool{}
	clusterSize := map[int]int{}
	for i := range segs {
		clusterSize[cluster[i]]++
	}
	for i := range segs {
		siblings[i] = clusterSize[cluster[i]] > 1
	}
	// How many segments per device carry a channel: a channel shared by
	// several services of one device cannot tell the twin.
	chanCount := map[string]int{}
	counted := map[string]bool{}
	for i, s := range segs {
		for c := range fs[i].chans {
			k := s.vdcmID + "\x00" + c
			if siblings[i] {
				ck := k + "\x00" + itoa(cluster[i])
				if counted[ck] {
					continue
				}
				counted[ck] = true
			}
			chanCount[k]++
		}
	}
	programme := func(i int) string { return service.FoldName(segs[i].comp.Name) }
	// Only segments of the same HA group can be twins, so compare each one with the later members of its own group
	// (in index order, as the full pairwise scan did) instead of with every segment: that scan was quadratic in the
	// number of services, 23,000 segments at the S-LOAD scale, and took seconds of every correlation run.
	byGroup := map[string][]int{}
	for i, s := range segs {
		if g := group[s.vdcmID]; g != "" {
			byGroup[g] = append(byGroup[g], i)
		}
	}
	var out []sedge
	for a := 0; a < len(segs); a++ {
		ga := group[segs[a].vdcmID]
		if ga == "" {
			continue
		}
		later := byGroup[ga]
		later = later[sort.SearchInts(later, a+1):]
		for _, b := range later {
			if segs[a].vdcmID == segs[b].vdcmID {
				continue
			}
			w := 0.0
			if shares(fs[a].sync, fs[b].sync, nil) {
				w = weightSync
			} else if shares(fs[a].inKeys, fs[b].inKeys, nil) {
				w = weightTwin
			} else if shares(fs[a].chans, fs[b].chans, func(c string) bool {
				return chanCount[segs[a].vdcmID+"\x00"+c] == 1 && chanCount[segs[b].vdcmID+"\x00"+c] == 1
			}) {
				w = weightTwin
			}
			if w > 0 && (siblings[a] || siblings[b]) && (programme(a) == "" || programme(a) != programme(b)) {
				continue // a sibling is the twin of the programme of its own name only
			}
			if w > 0 {
				out = append(out, sedge{a: a, b: b, weight: w, kind: "twin"})
			}
		}
	}
	return out
}

// siblingClusters numbers the groups of segments of one device that share an input service (the programme split). A segment alone is its own cluster.
func siblingClusters(segs []*segment) []int {
	parent := make([]int, len(segs))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	holder := map[string]int{} // device + member -> first segment
	for i, s := range segs {
		if strings.HasPrefix(s.comp.Anchor, "ltts:") {
			continue // loop-through components list the input services of their source: that is not a programme split
		}
		for id, role := range s.members {
			if role != service.RoleInput { // only a shared input service makes siblings (a shared source TS is the normal MPTS)
				continue
			}
			k := s.vdcmID + "\x00" + id
			if j, ok := holder[k]; ok {
				if a, b := find(i), find(j); a != b {
					parent[b] = a
				}
			} else {
				holder[k] = i
			}
		}
	}
	out := make([]int, len(segs))
	for i := range segs {
		out[i] = find(i)
	}
	return out
}

func shares(a, b map[string]bool, ok func(string) bool) bool {
	for k := range a {
		if b[k] && (ok == nil || ok(k)) {
			return true
		}
	}
	return false
}

// ---- connected components with never_merge --------------------------------

type dsu struct {
	parent []int
	// never[k] is the entity set of a never_merge override; ovIn[root][k] is
	// the set of those entities that lie in the root's segments.
	never []map[string]bool
	ovIn  []map[int]map[string]bool
	segs  []*segment
}

func newDSU(segs []*segment, never []map[string]bool) *dsu {
	d := &dsu{parent: make([]int, len(segs)), never: never, ovIn: make([]map[int]map[string]bool, len(segs)), segs: segs}
	for i, s := range segs {
		d.parent[i] = i
		for k, set := range never {
			for id := range s.members {
				if set[id] {
					if d.ovIn[i] == nil {
						d.ovIn[i] = map[int]map[string]bool{}
					}
					if d.ovIn[i][k] == nil {
						d.ovIn[i][k] = map[string]bool{}
					}
					d.ovIn[i][k][id] = true
				}
			}
		}
	}
	return d
}

func (d *dsu) find(x int) int {
	for d.parent[x] != x {
		d.parent[x] = d.parent[d.parent[x]]
		x = d.parent[x]
	}
	return x
}

// conflicts reports whether joining two roots would put two different
// entities of one never_merge override into one service.
func (d *dsu) conflicts(ra, rb int) bool {
	for k, ea := range d.ovIn[ra] {
		for x := range ea {
			for y := range d.ovIn[rb][k] {
				if x != y {
					return true
				}
			}
		}
	}
	return false
}

// union joins two segments unless a never_merge override forbids it.
func (d *dsu) union(a, b int, _ any) bool {
	ra, rb := d.find(a), d.find(b)
	if ra == rb {
		return true
	}
	if d.conflicts(ra, rb) {
		return false
	}
	d.parent[ra] = rb
	for k, set := range d.ovIn[ra] {
		if d.ovIn[rb] == nil {
			d.ovIn[rb] = map[int]map[string]bool{}
		}
		if d.ovIn[rb][k] == nil {
			d.ovIn[rb][k] = map[string]bool{}
		}
		for id := range set {
			d.ovIn[rb][k][id] = true
		}
	}
	d.ovIn[ra] = nil
	return true
}

// groups returns the components, each sorted, ordered by their first segment.
func (d *dsu) groups() [][]int {
	m := map[int][]int{}
	for i := range d.parent {
		r := d.find(i)
		m[r] = append(m[r], i)
	}
	var out [][]int
	for _, g := range m {
		sort.Ints(g)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

func entityCount(segs []*segment, g []int) int {
	set := map[string]bool{}
	for _, i := range g {
		for id := range segs[i].members {
			set[id] = true
		}
	}
	return len(set)
}

func exceeds(segs []*segment, g []int, lim Limits) bool {
	return len(g) > lim.segments() || entityCount(segs, g) > lim.entities()
}

func describeGroup(segs []*segment, g []int) string {
	return itoa(len(g)) + " services on " + itoa(len(vdcmsOf(segs, g))) + " devices, first " + segs[g[0]].key
}

func vdcmsOf(segs []*segment, g []int) []string {
	set := map[string]bool{}
	for _, i := range g {
		set[segs[i].vdcmID] = true
	}
	return sortedKeys(set)
}

// splitGroup re-joins an oversized component from its strongest edges while
// the pieces stay within the limits, so that it breaks at the weakest links.
func splitGroup(segs []*segment, g []int, edges []sedge, never []map[string]bool, lim Limits) [][]int {
	in := map[int]bool{}
	for _, i := range g {
		in[i] = true
	}
	d := newDSU(segs, never)
	size := map[int]int{}
	ents := map[int]map[string]bool{}
	for _, i := range g {
		size[i] = 1
		ents[i] = map[string]bool{}
		for id := range segs[i].members {
			ents[i][id] = true
		}
	}
	for _, e := range edges { // already sorted strongest first
		if !in[e.a] || !in[e.b] {
			continue
		}
		ra, rb := d.find(e.a), d.find(e.b)
		if ra == rb || size[ra]+size[rb] > lim.segments() {
			continue
		}
		merged := map[string]bool{}
		for id := range ents[ra] {
			merged[id] = true
		}
		for id := range ents[rb] {
			merged[id] = true
		}
		if len(merged) > lim.entities() {
			continue
		}
		if d.union(e.a, e.b, nil) {
			root := d.find(e.a)
			size[root], ents[root] = size[ra]+size[rb], merged
		}
	}
	var out [][]int
	for _, grp := range d.groups() {
		if in[grp[0]] {
			out = append(out, grp)
		}
	}
	return out
}

// buildXService assembles one service from its segments.
func buildXService(segs []*segment, g []int, edges []sedge, model string) XService {
	x := XService{Members: map[string]string{}}
	in := map[int]bool{}
	for _, i := range g {
		in[i] = true
	}
	stage := stages(g, in, edges)
	order := append([]int(nil), g...)
	sort.Slice(order, func(a, b int) bool {
		if stage[order[a]] != stage[order[b]] {
			return stage[order[a]] < stage[order[b]]
		}
		return segs[order[a]].key < segs[order[b]].key
	})
	for _, i := range order {
		x.Segments = append(x.Segments, segs[i].key)
		for id, role := range segs[i].members {
			if cur, ok := x.Members[id]; ok {
				role = service.JoinRole(cur, role) // a carry role in any segment beats being a leg in another
			}
			x.Members[id] = role
		}
	}
	x.VDCMs = vdcmsOf(segs, g)
	maxStage := 0
	for _, i := range g {
		if stage[i] > maxStage {
			maxStage = stage[i]
		}
	}
	x.Stages = maxStage + 1
	for _, e := range edges {
		if e.kind == "twin" && in[e.a] && in[e.b] {
			x.Twins++
			if e.weight == weightNameTwin {
				x.NameTwins++
			}
		}
	}
	if len(g) == 1 {
		s := segs[g[0]]
		x.Anchor, x.Name, x.ChannelID, x.Functions = s.key, s.comp.Name, s.comp.ChannelID, s.comp.Functions
		if model == anchorModelGroups {
			// A stored service that was formed across segments by the legacy rule keeps its identity in this one.
			x.LegacyAnchor = legacyAnchorOf(segs, order)
		}
		return x
	}
	x.Anchor = anchorOfModel(segs, order, stage, model)
	x.LegacyAnchor = legacyAnchorOf(segs, order)
	// Name: the service at the last stage's output; with several the first by key.
	for _, i := range order {
		if stage[i] == maxStage {
			x.Name = segs[i].comp.Name
			break
		}
	}
	for _, i := range order {
		if c := segs[i].comp.ChannelID; c != "" {
			x.ChannelID = c
			break
		}
	}
	fn := map[string]bool{}
	for _, i := range g {
		for _, f := range segs[i].comp.Functions {
			fn[f] = true
		}
	}
	if len(fn) > 1 {
		delete(fn, "passthrough")
	}
	x.Functions = sortedKeys(fn)
	return x
}

// stages numbers the segments of a component: the longest distance from an
// origin along chain edges; twins share a stage.
func stages(g []int, in map[int]bool, edges []sedge) map[int]int {
	st := map[int]int{}
	for range g {
		changed := false
		for _, e := range edges {
			if !in[e.a] || !in[e.b] {
				continue
			}
			switch e.kind {
			case "chain":
				if st[e.a]+1 > st[e.b] && st[e.a]+1 < len(g) {
					st[e.b], changed = st[e.a]+1, true
				}
			case "twin":
				m := st[e.a]
				if st[e.b] > m {
					m = st[e.b]
				}
				if st[e.a] != m || st[e.b] != m {
					st[e.a], st[e.b], changed = m, m, true
				}
			}
		}
		if !changed {
			break
		}
	}
	return st
}

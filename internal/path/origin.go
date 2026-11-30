package path

import (
	"math"
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Origin and lanes: where does each output of a hop come from?
//
// A service such as "novax" can carry a pass-through output and the rungs of
// an ABR ladder at once. The inventory says which is which in its in-device
// edges: an output service is `routes`-fed by an input service (pass-through),
// by a profile of a processing service (one rung) or by a processing service.
// The builder follows the main route of every output and groups the outputs
// into lanes: one for the pass-through route and one per processing service.
// Blocks and edges are then drawn per lane, so a pass-through output is never
// wired to the ABR block (docs/UI_DESIGN.md §4.3).
//
// Only the main route decides the lane. Alternate, backup and merge legs of an
// output service are counted (Origin.Alternates); their input services are
// still inputs of the lane, as they are for the processing service.
//
// Pass-through outputs are not all one lane. The routing edges say which input
// service feeds which output service, so the builder groups the pass-through
// outputs by what they share: the outputs that are routed from the same input
// (or from inputs that one output also uses, such as an input and its backup
// TS) form one lane, and an input that feeds other outputs only is a lane of
// its own. A device that plays two TS files to two outputs therefore has two
// pass-through lanes, each with its own input, chain and output, not one lane
// that joins every input to every output. A hop with one such group keeps the
// plain ID "lane:passthrough"; with several, the lane is named after its first
// input ("lane:passthrough:<entity id>"). An output TS built from services of
// several inputs is one lane with those inputs, and says so (Origin.Feeders).
//
// When no output of a hop can be traced (an inventory without routing edges,
// as old ones are), the hop has no lanes and keeps the flat chain of blocks.
// Outputs that cannot be traced in a hop that has lanes go to the lane
// "Other" (kind unknown), wired from the inputs the other lanes do not use.

const (
	laneIDPassthrough = "lane:passthrough"
	laneIDDescrambled = "lane:descrambled"
	laneIDOther       = "lane:other"
	laneIDProcPrefix  = "lane:proc:"
)

// lanePlan is what lanes() derives for a hop: everything fillHop,
// applyAlarms and deviceEdges need.
type lanePlan struct {
	lanes  []Lane
	blocks []Block
	origin map[string]*Origin
	// fed lists, by lane, every output the lane feeds, including mixed
	// outputs that are listed in another lane; packFed the packagers.
	fed     map[string][]string
	packFed map[string][]string
}

// feed is the main route of one output service (or the routing of a
// loop-through or decode output) resolved to its lane.
type feed struct {
	lane    string
	kind    string
	proc    string // processing service ID
	profile string // profile entity ID
	srcs    []string
	// main is the source behind the main route (the input service that carries the output service), "".
	main string
}

// isPassthroughLane reports whether id is a pass-through lane: the plain one or one named after its input.
func isPassthroughLane(id string) bool {
	return id == laneIDPassthrough || strings.HasPrefix(id, laneIDPassthrough+":")
}

func laneRank(id string) int {
	switch {
	case isPassthroughLane(id):
		return 0
	case id == laneIDDescrambled:
		return 1
	case id == laneIDOther:
		return 3
	}
	return 2
}

func isDescrambled(m *Member) bool {
	return attrStr(m.Attrs, "origin") == OriginDescrambled || attrStr(m.Attrs, "upstreamKind") == OriginDescrambled
}

// legSources lists the sources behind the input services that feed to with
// a leg edge (processes for a processing service, routes/alternate/backup/
// merge for an output service).
func (b *builder) legSources(to string, kinds ...vdcm.EdgeKind) []string {
	var out []string
	for _, e := range b.into[to] {
		ok := false
		for _, k := range kinds {
			ok = ok || e.Kind == k
		}
		if !ok || b.members[e.From].Kind != vdcm.KindInputService {
			continue
		}
		if src := b.parentOf(e.From, vdcm.KindSource); src != "" {
			out = appendIDs(out, src)
		}
	}
	return out
}

func appendIDs(list []string, ids ...string) []string {
	for _, id := range ids {
		found := false
		for _, v := range list {
			found = found || v == id
		}
		if !found {
			list = append(list, id)
		}
	}
	return list
}

func (b *builder) procFeed(proc, profile string, srcs []string) feed {
	kind := OriginProcessed
	if processingType(b.members[proc]) == BlockDecode {
		kind = OriginDecoded
	}
	return feed{lane: laneIDProcPrefix + proc, kind: kind, proc: proc, profile: profile, srcs: srcs}
}

// serviceFeed resolves the main route of an output service. alts counts its
// other routes.
func (b *builder) serviceFeed(svc string) (feed, int) {
	var main []DeviceEdge
	alts := 0
	for _, e := range b.into[svc] {
		switch e.Kind {
		case vdcm.EdgeRoutes:
			main = append(main, e)
		case vdcm.EdgeAlternate, vdcm.EdgeBackup, vdcm.EdgeMerge:
			alts++
		}
	}
	unknown := feed{lane: laneIDOther, kind: OriginUnknown}
	if len(main) == 0 {
		return unknown, alts
	}
	alts += len(main) - 1
	from := b.members[main[0].From]
	switch from.Kind {
	case vdcm.KindInputService:
		srcs := b.legSources(svc, vdcm.EdgeRoutes, vdcm.EdgeAlternate, vdcm.EdgeBackup, vdcm.EdgeMerge)
		main := b.parentOf(from.ID, vdcm.KindSource)
		if isDescrambled(b.members[svc]) {
			return feed{lane: laneIDDescrambled, kind: OriginDescrambled, srcs: srcs, main: main}, alts
		}
		return feed{lane: laneIDPassthrough, kind: OriginPassthrough, srcs: srcs, main: main}, alts
	case vdcm.KindProfile:
		if proc := b.parentOf(from.ID, vdcm.KindProcessingService); proc != "" {
			return b.procFeed(proc, from.ID, nil), alts
		}
	case vdcm.KindProcessingService:
		return b.procFeed(from.ID, "", nil), alts
	}
	return unknown, alts
}

// outputFeeds resolves the feeds of an output node: one per output service of
// an output TS (an MPTS has several), the routing of a loop-through TS or the
// decode processing behind a decode output.
func (b *builder) outputFeeds(m *Member) ([]feed, int) {
	var fs []feed
	alts := 0
	switch m.Kind {
	case vdcm.KindOutputTS:
		for _, svc := range b.childrenOf(m.ID, vdcm.KindOutputService) {
			f, a := b.serviceFeed(svc)
			fs, alts = append(fs, f), alts+a
		}
	case vdcm.KindOutputLTTS:
		for _, e := range b.into[m.ID] {
			if e.Kind == vdcm.EdgeTSRoutes && b.members[e.From].Kind == vdcm.KindSource {
				fs = append(fs, feed{lane: laneIDPassthrough, kind: OriginPassthrough, srcs: []string{e.From}, main: e.From})
			}
		}
	case vdcm.KindDecodeOutput:
		for _, e := range b.into[m.ID] {
			if e.Kind == vdcm.EdgeProcesses && b.members[e.From].Kind == vdcm.KindProcessingService {
				fs = append(fs, b.procFeed(e.From, "", nil))
			}
		}
	}
	if len(fs) == 0 {
		fs = []feed{{lane: laneIDOther, kind: OriginUnknown}}
	}
	return fs, alts
}

// profileRef describes a profile entity for display.
func (b *builder) profileRef(id string) ProfileRef {
	m := b.members[id]
	p := ProfileRef{ID: id, Name: m.Name, Width: attrInt(m.Attrs, "hResolution"), Height: attrInt(m.Attrs, "vResolution"),
		FrameRate: attrStr(m.Attrs, "frameRate"), Kbps: attrInt(m.Attrs, "esRateKbps"), Codec: attrStr(m.Attrs, "codec")}
	switch {
	case p.Height > 0:
		p.Label = itoa(p.Height) + "p" + p.FrameRate
		if p.Kbps > 0 {
			p.Label += " @ " + rateLabel(p.Kbps)
		}
	case attrStr(m.Attrs, "ladder") != "":
		p.Label = attrStr(m.Attrs, "ladder")
	default:
		p.Label = m.Name
	}
	return p
}

// rateLabel is a bit rate in kb/s as "6 Mb/s", "4.5 Mb/s" or "800 kb/s".
func rateLabel(kbps int) string {
	if kbps >= 1000 {
		return strconv.FormatFloat(math.Round(float64(kbps)/10)/100, 'f', -1, 64) + " Mb/s"
	}
	return itoa(kbps) + " kb/s"
}

// profileLess orders the rungs of a ladder: tallest, then fastest first.
func profileLess(a, b ProfileRef) bool {
	if a.Height != b.Height {
		return a.Height > b.Height
	}
	if a.Kbps != b.Kbps {
		return a.Kbps > b.Kbps
	}
	return a.ID < b.ID
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return itoa(n) + " " + many
}

type laneDraft struct {
	id, kind, name string
	proc           string
	srcs           []string
	outputs        []string // listed in this lane
	fed            []string
	packagers      []string
	packBlocks     []string
	blocks         []Block // the chain, in order
	conv           bool
	order          int
}

// traced is what outputFeeds found for one output.
type traced struct {
	feeds []feed
	alts  int
}

// withTSBackups adds the backup TSs behind the main sources: a main TS and its backups are one input.
func (b *builder) withTSBackups(srcs []string) []string {
	out := append([]string(nil), srcs...)
	for _, s := range srcs {
		for _, e := range b.out[s] {
			if e.Kind == vdcm.EdgeTSBackup {
				out = appendIDs(out, e.To)
			}
		}
	}
	return out
}

// splitPassthrough gives the pass-through feeds of a hop their lanes. Outputs that share an input (the same source, or
// a source and the backup TSs behind it, or one output TS with services of both) are one lane; an input that feeds other
// outputs only is another. The inventory knows the pairing: every output service is routed from one input service.
// Outputs whose inputs are unknown stay together in the plain lane. The feeds are changed in place.
func (b *builder) splitPassthrough(h *hopDraft, trace map[string]traced) {
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		if p, ok := parent[x]; ok && p != x {
			r := find(p)
			parent[x] = r
			return r
		}
		parent[x] = x
		return x
	}
	srcsOf := map[string][]string{} // output -> every source behind its pass-through feeds
	for _, n := range h.hop.Outputs {
		id := n.Entity.EntityID
		var srcs []string
		for _, f := range trace[id].feeds {
			if f.lane == laneIDPassthrough {
				srcs = appendIDs(srcs, b.withTSBackups(f.srcs)...)
			}
		}
		srcsOf[id] = srcs
		for i, s := range srcs {
			if i == 0 {
				find(s)
				continue
			}
			if a, c := find(srcs[0]), find(s); a != c {
				parent[c] = a
			}
		}
	}
	// A group is named by the smallest source ID in it, so that the name does not depend on the order of the outputs. The name is a
	// handle that stays the same from one version to the next (an installation keeps its ids); what is drawn never follows it (lanes).
	key := map[string]string{}
	for s := range parent {
		r := find(s)
		if k, ok := key[r]; !ok || s < k {
			key[r] = s
		}
	}
	groups := map[string]bool{}
	for _, n := range h.hop.Outputs {
		id := n.Entity.EntityID
		if len(srcsOf[id]) == 0 {
			if hasFeedIn(trace[id].feeds, laneIDPassthrough) {
				groups[""] = true
			}
			continue
		}
		groups[key[find(srcsOf[id][0])]] = true
	}
	if len(groups) <= 1 {
		return
	}
	for _, n := range h.hop.Outputs {
		id := n.Entity.EntityID
		lane := laneIDPassthrough
		if len(srcsOf[id]) > 0 {
			lane += ":" + key[find(srcsOf[id][0])]
		}
		fs := trace[id].feeds
		for i := range fs {
			if fs[i].lane == laneIDPassthrough {
				fs[i].lane = lane
			}
		}
	}
}

// feeders lists the inputs of the hop whose main routes carry the services of one output, when there are at least two:
// the output TS is built from services of several inputs, a multiplex. One input (or none known) is left out: the lane
// already says it.
func (b *builder) feeders(h *hopDraft, fs []feed) []string {
	mains := map[string]bool{}
	for _, f := range fs {
		if f.main != "" {
			mains[f.main] = true
		}
	}
	if len(mains) < 2 {
		return nil
	}
	var out []string
	for _, n := range h.hop.Inputs {
		if mains[n.Entity.EntityID] {
			out = append(out, n.Entity.EntityID)
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

func hasFeedIn(fs []feed, lane string) bool {
	for _, f := range fs {
		if f.lane == lane {
			return true
		}
	}
	return false
}

// lanes derives the lanes of a hop and stores the plan on it (blocks, edges
// and the health of derived blocks follow the plan). It returns nil, and
// leaves the hop to the flat chain, when no output can be traced.
func (b *builder) lanes(h *hopDraft) []Lane {
	h.plan = nil
	trace := map[string]traced{}
	resolved := false
	for _, n := range h.hop.Outputs {
		fs, alts := b.outputFeeds(b.members[n.Entity.EntityID])
		trace[n.Entity.EntityID] = traced{fs, alts}
		for _, f := range fs {
			resolved = resolved || f.kind != OriginUnknown
		}
	}
	if !resolved {
		return nil
	}
	b.splitPassthrough(h, trace)

	drafts := map[string]*laneDraft{}
	draft := func(id, kind, name, proc string) *laneDraft {
		d := drafts[id]
		if d == nil {
			d = &laneDraft{id: id, kind: kind, name: name, proc: proc}
			drafts[id] = d
		}
		return d
	}
	// Every processing service of the hop has a lane, even one that feeds no
	// output: its block and its unrouted rungs are worth showing.
	for _, id := range h.members {
		if m := b.members[id]; m.Kind == vdcm.KindProcessingService {
			f := b.procFeed(id, "", nil)
			draft(f.lane, f.kind, m.Name, id)
		}
	}
	first := map[string]string{} // lane -> the first of the sources that feed it, by builder.key
	for _, n := range h.hop.Outputs {
		for _, f := range trace[n.Entity.EntityID].feeds {
			for _, src := range f.srcs {
				if k, ok := first[f.lane]; !ok || b.key(src) < k {
					first[f.lane] = b.key(src)
				}
			}
			switch {
			case isPassthroughLane(f.lane):
				draft(f.lane, OriginPassthrough, "", "")
			case f.lane == laneIDDescrambled:
				draft(f.lane, OriginDescrambled, "", "")
			case f.lane == laneIDOther:
				draft(f.lane, OriginUnknown, "", "")
			default:
				draft(f.lane, f.kind, b.members[f.proc].Name, f.proc)
			}
		}
	}
	ordered := make([]*laneDraft, 0, len(drafts))
	for _, d := range drafts {
		ordered = append(ordered, d)
	}
	sort.Slice(ordered, func(i, j int) bool {
		x, y := ordered[i], ordered[j]
		if laneRank(x.id) != laneRank(y.id) {
			return laneRank(x.id) < laneRank(y.id)
		}
		if x.name != y.name {
			return x.name < y.name
		}
		// Among equals, by what the device says: the first source of the lane, else its processing service. A lane id is made
		// from an entity id, so an order by it would differ between installations.
		if a, c := first[x.id]+"\x00"+b.key(x.proc), first[y.id]+"\x00"+b.key(y.proc); a != c {
			return a < c
		}
		return x.id < y.id
	})
	for i, d := range ordered {
		d.order = i
	}

	// Origin of each output, and the lane it is listed in.
	origin := map[string]*Origin{}
	profiles := map[string]ProfileRef{}
	profileOf := func(id string) ProfileRef {
		p, ok := profiles[id]
		if !ok {
			p = b.profileRef(id)
			profiles[id] = p
		}
		return p
	}
	feedLanes := map[string][]*laneDraft{} // output -> lanes that feed it, in lane order
	for _, n := range h.hop.Outputs {
		id := n.Entity.EntityID
		t := trace[id]
		var ls []*laneDraft
		for _, f := range t.feeds {
			d := drafts[f.lane]
			dup := false
			for _, x := range ls {
				dup = dup || x == d
			}
			if !dup {
				ls = append(ls, d)
			}
		}
		sort.Slice(ls, func(i, j int) bool { return ls[i].order < ls[j].order })
		feedLanes[id] = ls
		alts := t.alts
		if b.groupsMode() {
			alts = 0 // the groups say what the other routes are
		}
		o := &Origin{Kind: ls[0].kind, Lane: ls[0].id, Alternates: alts}
		if len(ls) > 1 {
			o.Kind = OriginMixed
		} else if prof := t.feeds[0].profile; prof != "" {
			same := true
			for _, f := range t.feeds {
				same = same && f.profile == prof
			}
			if same {
				p := profileOf(prof)
				o.Profile = &p
			}
		}
		o.Feeders = b.feeders(h, t.feeds)
		origin[id] = o
		for _, d := range ls {
			d.fed = append(d.fed, id)
		}
		ls[0].outputs = append(ls[0].outputs, id)
	}

	// Inputs of each lane.
	inputProto := map[string]string{}
	for _, n := range h.hop.Inputs {
		inputProto[n.Entity.EntityID] = n.Entity.Protocol
	}
	laneSrcs := map[string][]string{}
	for _, n := range h.hop.Outputs {
		for _, f := range trace[n.Entity.EntityID].feeds {
			laneSrcs[f.lane] = appendIDs(laneSrcs[f.lane], f.srcs...)
		}
	}
	for _, d := range ordered {
		srcs := laneSrcs[d.id]
		if d.proc != "" {
			srcs = appendIDs(srcs, b.legSources(d.proc, vdcm.EdgeProcesses, vdcm.EdgeAlternate, vdcm.EdgeBackup, vdcm.EdgeMerge)...)
		}
		for _, s := range srcs { // a main TS and the backup TSs behind it
			for _, e := range b.out[s] {
				if e.Kind == vdcm.EdgeTSBackup {
					srcs = appendIDs(srcs, e.To)
				}
			}
		}
		d.srcs = srcs
	}
	used := map[string]bool{}
	for _, d := range ordered {
		if d.id != laneIDOther {
			for _, s := range d.srcs {
				used[s] = true
			}
		}
	}
	if d := drafts[laneIDOther]; d != nil { // inputs nobody else uses, else all of them
		d.srcs = nil
		for _, n := range h.hop.Inputs {
			if !used[n.Entity.EntityID] {
				d.srcs = append(d.srcs, n.Entity.EntityID)
			}
		}
		if len(d.srcs) == 0 {
			for _, n := range h.hop.Inputs {
				d.srcs = append(d.srcs, n.Entity.EntityID)
			}
		}
	}

	// Protocol conversion applies to pass-through outputs: by the hint on
	// their services, or, without hints, by comparing the transports.
	for _, d := range ordered {
		if !isPassthroughLane(d.id) {
			continue
		}
		var inProto, outProto []string
		for _, s := range d.srcs {
			inProto = appendUnique(inProto, inputProto[s])
		}
		for _, id := range d.outputs {
			if origin[id].Kind != OriginPassthrough {
				continue
			}
			m := b.members[id]
			conv := false
			hinted := false
			for _, svc := range b.childrenOf(id, vdcm.KindOutputService) {
				for _, s := range attrStrings(b.members[svc].Attrs, "blocks") {
					if hintType(s) != "" {
						hinted = true
					}
					conv = conv || s == BlockProtoConv
				}
			}
			if !hinted {
				conv = m.Protocol != "" && len(inProto) > 0 && !contains(inProto, m.Protocol)
			}
			if conv {
				origin[id].Converted = true
				d.conv = true
				outProto = appendUnique(outProto, m.Protocol)
			}
		}
		d.blocks = append(d.blocks, b.derivedBlock(h, d.id, BlockPassthrough, "Passthrough", map[string]any{}))
		if d.conv {
			label := "Protocol conversion"
			if len(inProto) > 0 && len(outProto) > 0 {
				label += " " + strings.Join(inProto, "+") + " → " + strings.Join(outProto, "+")
			}
			d.blocks = append(d.blocks, b.derivedBlock(h, d.id, BlockProtoConv, label,
				map[string]any{"from": orEmpty(inProto), "to": orEmpty(outProto)}))
		}
	}
	if d := drafts[laneIDDescrambled]; d != nil {
		d.blocks = append(d.blocks, b.derivedBlock(h, laneIDDescrambled, BlockDescramble, typeLabel(BlockDescramble), map[string]any{}))
	}
	for _, d := range ordered {
		if d.proc != "" {
			bl := b.processingBlock(b.members[d.proc], processingType(b.members[d.proc]))
			bl.Lane = d.id
			d.blocks = append(d.blocks, bl)
		}
	}

	// Packagers sit in the lane of the TS they package.
	var packs []Block
	packLane := map[string]string{}
	for _, id := range h.members {
		m := b.members[id]
		if m.Kind != vdcm.KindPackager {
			continue
		}
		var ls []*laneDraft
		var packaged []string
		for _, e := range b.out[id] {
			if e.Kind != vdcm.EdgePackages {
				continue
			}
			for _, d := range feedLanes[e.To] {
				ls = appendLane(ls, d)
			}
			if origin[e.To] != nil {
				packaged = append(packaged, e.To)
			}
		}
		if len(ls) == 0 { // a packager that names no TS reads processed output
			for _, d := range ordered {
				if d.proc != "" {
					ls = []*laneDraft{d}
					break
				}
			}
			if len(ls) == 0 {
				ls = []*laneDraft{ordered[0]}
			}
		}
		sort.Slice(ls, func(i, j int) bool { return ls[i].order < ls[j].order })
		bl := b.packagerBlock(h, m)
		bl.Lane = ls[0].id
		for _, ts := range packaged {
			origin[ts].Packagers = append(origin[ts].Packagers, bl.ID)
		}
		packs = append(packs, bl)
		packLane[bl.ID] = ls[0].id
		for _, d := range ls {
			d.packBlocks = append(d.packBlocks, bl.ID)
		}
		ls[0].packagers = append(ls[0].packagers, bl.ID)
	}

	plan := &lanePlan{origin: origin, fed: map[string][]string{}, packFed: map[string][]string{}}
	for _, d := range ordered {
		sort.SliceStable(d.blocks, func(i, j int) bool { return blockRank[d.blocks[i].Type] < blockRank[d.blocks[j].Type] })
		plan.blocks = append(plan.blocks, d.blocks...)
		for _, p := range packs {
			if packLane[p.ID] == d.id {
				plan.blocks = append(plan.blocks, p)
			}
		}
		plan.fed[d.id] = d.fed
		plan.packFed[d.id] = d.packBlocks

		l := Lane{ID: d.id, Kind: d.kind, Inputs: []string{}, Blocks: []string{}, Outputs: []string{}, Packagers: orEmpty(d.packagers)}
		for _, n := range h.hop.Inputs {
			if contains(d.srcs, n.Entity.EntityID) {
				l.Inputs = append(l.Inputs, n.Entity.EntityID)
			}
		}
		for _, bl := range d.blocks {
			l.Blocks = append(l.Blocks, bl.ID)
		}
		outs := append([]string(nil), d.outputs...)
		sort.SliceStable(outs, func(i, j int) bool {
			pi, pj := origin[outs[i]].Profile, origin[outs[j]].Profile
			switch {
			case pi != nil && pj != nil && pi.ID != pj.ID:
				return profileLess(*pi, *pj)
			case (pi == nil) != (pj == nil):
				return pi != nil
			}
			return false
		})
		l.Outputs = append(l.Outputs, outs...)
		b.describeLane(&l, d)
		plan.lanes = append(plan.lanes, l)
	}
	h.plan = plan
	return plan.lanes
}

func appendLane(ls []*laneDraft, d *laneDraft) []*laneDraft {
	for _, x := range ls {
		if x == d {
			return ls
		}
	}
	return append(ls, d)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// derivedBlock makes a block that is a property of the routing. A pass-through lane named after its input
// ("lane:passthrough:<entity id>") puts the same name on its blocks, so that every lane of a hop has blocks of its own.
func (b *builder) derivedBlock(h *hopDraft, lane, t, label string, detail map[string]any) Block {
	suffix := ""
	if isPassthroughLane(lane) {
		suffix = strings.TrimPrefix(lane, laneIDPassthrough)
	}
	return Block{ID: "blk:" + t + ":" + h.handle() + suffix, Type: t, Label: label, Health: HealthOK, Detail: detail, Lane: lane}
}

// describeLane fills the label, the summary and the unrouted rungs.
func (b *builder) describeLane(l *Lane, d *laneDraft) {
	parts := []string{}
	switch {
	case d.proc != "":
		l.Label = typeLabel(processingType(b.members[d.proc]))
		if len(d.blocks) > 0 {
			l.Label = d.blocks[0].Label
		}
		if d.name != "" {
			l.Label += " · " + d.name
		}
	case isPassthroughLane(d.id):
		l.Label = "Pass-through"
	case d.id == laneIDDescrambled:
		l.Label = "Descrambled"
	default:
		l.Label = "Other"
	}
	if len(d.fed) == 0 {
		parts = append(parts, "no outputs routed")
	} else {
		parts = append(parts, plural(len(d.fed), "output", "outputs"))
	}
	if d.proc != "" {
		var all, routed = b.childrenOf(d.proc, vdcm.KindProfile), map[string]bool{}
		for _, p := range all {
			for _, e := range b.out[p] {
				if e.Kind == vdcm.EdgeRoutes && b.members[e.To].Kind == vdcm.KindOutputService {
					routed[p] = true
				}
			}
		}
		for _, p := range all {
			if !routed[p] {
				l.Unrouted = append(l.Unrouted, b.profileRef(p))
			}
		}
		sort.Slice(l.Unrouted, func(i, j int) bool { return profileLess(l.Unrouted[i], l.Unrouted[j]) })
		if len(all) > 0 {
			parts = append(parts, plural(len(all), "rung", "rungs"))
		}
		if n := len(l.Unrouted); n > 0 {
			parts = append(parts, plural(n, "unrouted rung", "unrouted rungs"))
		}
	}
	if d.conv {
		parts = append(parts, "protocol conversion")
	}
	l.Summary = strings.Join(parts, " · ")
}

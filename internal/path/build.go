package path

import (
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/netendpoint"
	"vdcm-monitor/internal/service"
)

// builder holds the indexes Build works with.
type builder struct {
	in      Input
	members map[string]*Member
	ids     []string // member IDs, sorted
	dev     map[string]*Device
	group   map[string]*Group
	// out[from] and into[to] are the in-device edges between members.
	out, into map[string][]DeviceEdge
	alarms    map[string][]Alarm
	linksTo   map[string][]Link
	outside   map[string]*Member
	// Model groups only (groups.go): the groups of the path, and what they say about each input node.
	drafts     []*groupDraft
	nodeLeg    map[string]nodeLeg
	nodeGroups map[string][]string
}

// segment is a connected set of members on one vDCM: the part of the service
// that one device runs from its input to its outputs.
type segment struct {
	key    string // smallest member ID
	vdcm   string
	member []string
	stage  int
	// receiver is set when every member has role service.RoleReceiver: the part of the service that only
	// receives its stream on this device.
	receiver bool
}

// hopDraft is a hop while it is being assembled.
type hopDraft struct {
	vdcm    string
	stage   int
	members []string // sorted
	leg     string
	active  bool
	hop     Hop
	// legActive is the activity of each input at leg level, by entity ID,
	// before the hop's own activity is applied.
	legActive map[string]bool
	// extra is the health given by alarms that no node or block shows.
	extra string
	// plan is the lane plan (origin.go); nil when the hop keeps the flat chain.
	plan *lanePlan
	// receiver marks a receive-only hop (its segments are receivers).
	receiver bool
}

// Build computes the path of one service. It is deterministic: the same
// Input, in whatever order its slices are, gives the same Graph.
func Build(in Input) Graph {
	b := newBuilder(in)
	g := Graph{Stages: []Stage{}, Edges: []Edge{}, Unresolved: []Unresolved{}}
	if len(b.ids) == 0 {
		return g
	}
	segs, segOf := b.segments()
	usable := b.usableLinks()
	b.assignStages(segs, segOf, usable)
	hops := b.hops(segs)
	b.assignLegs(hops)
	if b.groupsMode() {
		b.planGroups(hops)
	}

	items := &itemSet{byID: map[string]*item{}}
	for _, h := range hops {
		b.fillHop(h, items)
	}
	if b.groupsMode() {
		b.attachGroups(items)
	}
	b.sourceBackupLegs(hops, usable)
	b.applyAlarms(hops, items)

	var edges []Edge
	for _, h := range hops {
		edges = append(edges, b.deviceEdges(h, items)...)
	}
	hopOf := map[string]*hopDraft{}
	for _, h := range hops {
		for _, id := range h.members {
			hopOf[id] = h
		}
	}
	for _, l := range b.in.Links {
		if e, ok := b.linkEdge(l, items, hopOf); ok {
			edges = append(edges, e)
		}
	}
	sort.Slice(edges, func(i, j int) bool { return edges[i].ID < edges[j].ID })
	b.finishEdges(edges, items)
	markRootCauses(items, edges)
	for _, h := range hops {
		finishHop(h, items)
	}

	g.Edges = edges
	g.ReceiversOmitted = b.in.ReceiversOmitted
	g.Stages = b.stages(hops)
	g.Schema = schemaOf(g.Stages)
	g.Unresolved = b.unresolved(hops, hopOf)
	if g.Edges == nil {
		g.Edges = []Edge{}
	}
	return g
}

func newBuilder(in Input) *builder {
	b := &builder{
		in: in, members: map[string]*Member{}, dev: map[string]*Device{}, group: map[string]*Group{},
		out: map[string][]DeviceEdge{}, into: map[string][]DeviceEdge{}, alarms: map[string][]Alarm{},
		linksTo: map[string][]Link{}, outside: map[string]*Member{},
	}
	for i := range in.Members {
		m := &b.in.Members[i]
		b.members[m.ID] = m
	}
	for id := range b.members {
		b.ids = append(b.ids, id)
	}
	sort.Slice(b.ids, func(i, j int) bool { return b.less(b.ids[i], b.ids[j]) })
	for i := range b.in.Outside {
		m := &b.in.Outside[i]
		b.outside[m.ID] = m
	}
	for i := range b.in.Devices {
		d := &b.in.Devices[i]
		b.dev[d.ID] = d
	}
	for i := range b.in.Groups {
		g := &b.in.Groups[i]
		b.group[g.ID] = g
	}
	sort.Slice(b.in.Edges, func(i, j int) bool {
		x, y := b.in.Edges[i], b.in.Edges[j]
		if x.From != y.From {
			return x.From < y.From
		}
		if x.To != y.To {
			return x.To < y.To
		}
		return x.Kind < y.Kind
	})
	for _, e := range b.in.Edges {
		f, t := b.members[e.From], b.members[e.To]
		if f == nil || t == nil || f.VDCMID != t.VDCMID {
			continue
		}
		b.out[e.From] = append(b.out[e.From], e)
		b.into[e.To] = append(b.into[e.To], e)
	}
	sort.Slice(b.in.Links, func(i, j int) bool {
		x, y := b.in.Links[i], b.in.Links[j]
		if x.To != y.To {
			return x.To < y.To
		}
		return x.From < y.From
	})
	for _, l := range b.in.Links {
		b.linksTo[l.To] = append(b.linksTo[l.To], l)
	}
	for _, a := range in.Alarms {
		a.ReceiveOnly = a.ReceiveOnly || b.isReceiver(a.EntityID)
		b.alarms[a.EntityID] = append(b.alarms[a.EntityID], a)
	}
	return b
}

// isReceiver reports whether the member is a receive-only input of the service.
// key orders an entity by what its device says about it: its sw_ref (the device's own numbering), then its native id (the id
// the device gave it). The entity id comes last only to break a tie the device data cannot: it is made by the installation, so an
// order by it would differ between two installations that watch the same devices
// (an internal note that is not part of this repository). An id that is no entity of the input is its own key.
func (b *builder) key(id string) string {
	m := b.members[id]
	if m == nil {
		m = b.outside[id]
	}
	if m == nil {
		return id
	}
	return m.SwRef + "\x00" + m.NativeID + "\x00" + id
}

// less is the order of two entities (key).
func (b *builder) less(x, y string) bool { return b.key(x) < b.key(y) }

// handle names the derived blocks of the hop: its smallest member id. It is a handle, not an order: it stays the same from one path
// version to the next in an installation, and nothing that is drawn follows it.
func (h *hopDraft) handle() string {
	m := h.members[0]
	for _, id := range h.members {
		m = min(m, id)
	}
	return m
}

func (b *builder) isReceiver(id string) bool {
	m := b.members[id]
	return m != nil && m.Role == service.RoleReceiver
}

func (b *builder) vdcmName(id string) string {
	if d := b.dev[id]; d != nil && d.Name != "" {
		return d.Name
	}
	return id
}

// ---- segments and stages ----------------------------------------------------

type dsu map[string]string

func (d dsu) find(x string) string {
	for d[x] != x {
		d[x] = d[d[x]]
		x = d[x]
	}
	return x
}

func (d dsu) union(a, b string) {
	ra, rb := d.find(a), d.find(b)
	if ra == rb {
		return
	}
	if rb < ra { // the smaller ID stays the root, so keys do not depend on edge order
		ra, rb = rb, ra
	}
	d[rb] = ra
}

// segments joins the members of each vDCM along the in-device edges. The
// members of one service never include a second service's entities, so a
// source shared by two services (an MPTS) does not join them here.
func (b *builder) segments() ([]*segment, map[string]*segment) {
	d := dsu{}
	for _, id := range b.ids {
		d[id] = id
	}
	for _, id := range b.ids {
		for _, e := range b.out[id] {
			d.union(e.From, e.To)
		}
	}
	byRoot := map[string]*segment{}
	var segs []*segment
	segOf := map[string]*segment{}
	for _, id := range b.ids {
		r := d.find(id)
		s := byRoot[r]
		if s == nil {
			s = &segment{key: r, vdcm: b.members[id].VDCMID}
			byRoot[r] = s
			segs = append(segs, s)
		}
		s.member = append(s.member, id)
		segOf[id] = s
	}
	for _, s := range segs {
		s.receiver = true
		for _, id := range s.member {
			if !b.isReceiver(id) {
				s.receiver = false
				break
			}
		}
	}
	sort.Slice(segs, func(i, j int) bool { return segs[i].key < segs[j].key })
	return segs, segOf
}

// usableLinks lists the links the path draws as a connection: both ends are
// members, and the link is neither rejected nor an ambiguous alternative
// the correlation did not use.
func (b *builder) usableLinks() []Link {
	var out []Link
	for _, l := range b.in.Links {
		if b.members[l.From] == nil || b.members[l.To] == nil {
			continue
		}
		if l.Status == "rejected" {
			continue
		}
		if l.Status == "ambiguous" && !l.Provisional {
			continue
		}
		out = append(out, l)
	}
	return out
}

// assignStages numbers the segments like the correlation engine does
// (docs/ARCHITECTURE.md §7.3 step 8): the longest distance from an origin along
// links, with twins (segments on different vDCMs of one HA group that no link
// joins) sharing a stage. Stage numbers start at 1 and have no gaps. The
// receive-only segments (receive.go) take no part in it: they are never the
// origin of a chain and force nothing downstream, and all of them sit in one
// end stage after the last stage of the others. A loopback whose two ends are both in the path (loopback.go) is no link: the
// segment of the input that takes the output back sits at the stage of the output's segment (or later, when a link says so), so
// that the device keeps one card and the return adds no stage; it is never an origin of its own.
func (b *builder) assignStages(segs []*segment, segOf map[string]*segment, usable []Link) {
	type pair struct{ a, b *segment }
	var chain, twin, loop []pair
	for _, f := range b.in.Loopbacks {
		so, si := segOf[f.Output.ID], segOf[f.Input.ID]
		if so == nil || si == nil || so == si || so.vdcm != si.vdcm || so.receiver || si.receiver {
			continue
		}
		loop = append(loop, pair{so, si})
	}
	linked := map[[2]string]bool{}
	for _, l := range usable {
		fa, ta := segOf[l.From], segOf[l.To]
		if fa == nil || ta == nil || fa == ta || fa.receiver || ta.receiver {
			continue
		}
		chain = append(chain, pair{fa, ta})
		linked[[2]string{fa.key, ta.key}], linked[[2]string{ta.key, fa.key}] = true, true
	}
	for i, x := range segs {
		gx := b.dev[x.vdcm]
		if gx == nil || gx.GroupID == "" || x.receiver {
			continue
		}
		for _, y := range segs[i+1:] {
			gy := b.dev[y.vdcm]
			if y.receiver || gy == nil || y.vdcm == x.vdcm || gy.GroupID != gx.GroupID || linked[[2]string{x.key, y.key}] {
				continue
			}
			twin = append(twin, pair{x, y})
		}
	}
	for range segs {
		changed := false
		for _, e := range chain {
			if e.a.stage+1 > e.b.stage && e.a.stage+1 < len(segs) {
				e.b.stage, changed = e.a.stage+1, true
			}
		}
		for _, e := range loop {
			if e.a.stage > e.b.stage {
				e.b.stage, changed = e.a.stage, true
			}
		}
		for _, e := range twin {
			m := e.a.stage
			if e.b.stage > m {
				m = e.b.stage
			}
			if e.a.stage != m || e.b.stage != m {
				e.a.stage, e.b.stage, changed = m, m, true
			}
		}
		if !changed {
			break
		}
	}
	seen := map[int]bool{}
	var vals []int
	for _, s := range segs {
		if s.receiver {
			continue
		}
		if !seen[s.stage] {
			seen[s.stage] = true
			vals = append(vals, s.stage)
		}
	}
	sort.Ints(vals)
	rank := map[int]int{}
	for i, v := range vals {
		rank[v] = i + 1
	}
	for _, s := range segs {
		s.stage = rank[s.stage]
		if s.receiver {
			s.stage = len(vals) + 1
		}
	}
}

// hops groups the segments by vDCM and stage.
func (b *builder) hops(segs []*segment) []*hopDraft {
	type key struct {
		vdcm  string
		stage int
	}
	byKey := map[key]*hopDraft{}
	var out []*hopDraft
	for _, s := range segs {
		k := key{s.vdcm, s.stage}
		h := byKey[k]
		if h == nil {
			h = &hopDraft{vdcm: s.vdcm, stage: s.stage, legActive: map[string]bool{}, receiver: s.receiver}
			byKey[k] = h
			out = append(out, h)
		}
		h.members = append(h.members, s.member...)
	}
	for _, h := range out {
		sort.Slice(h.members, func(i, j int) bool { return b.less(h.members[i], h.members[j]) })
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].stage != out[j].stage {
			return out[i].stage < out[j].stage
		}
		return b.less(out[i].members[0], out[j].members[0])
	})
	return out
}

// ---- legs -------------------------------------------------------------------

func legOf(d *Device) string {
	if d == nil {
		return LegMain
	}
	switch d.Role {
	case "backup", "spare":
		return LegBackup
	case "member":
		return LegPool
	}
	return LegMain
}

// assignLegs decides the leg and the activity of each hop from the HA facts
// of its device (docs/ARCHITECTURE.md §7.4, "Device (pair or pool)"):
//
//   - a device outside any HA group and not declared main/backup/spare is its
//     own main leg and active;
//   - among the hops of one group at one stage, those whose device reports
//     itself active (node_active, reachable) are active;
//   - if none reports so, the main legs are taken as active, unless a main
//     reports itself inactive;
//   - a LiveLive pair runs both legs at once, so every reachable one is active;
//   - devices declared main and backup (vdcm.ha_role) but not put in an HA
//     group are judged the same way when one stage holds exactly one main and
//     one backup of them (an implicit pair: both were declared, and the
//     service reaches both). Any other declared device outside a group is
//     standby only when it reports itself so.
func (b *builder) assignLegs(hops []*hopDraft) {
	type gk struct {
		stage int
		group string
	}
	groups := map[gk][]*hopDraft{}
	loose := map[int][]*hopDraft{} // declared, ungrouped hops by stage
	for _, h := range hops {
		d := b.dev[h.vdcm]
		h.leg = legOf(d)
		if !b.grouped(d) {
			h.active = true
			if declared(d) {
				loose[h.stage] = append(loose[h.stage], h)
			}
			continue
		}
		k := gk{h.stage, d.GroupID}
		groups[k] = append(groups[k], h)
	}
	for _, hs := range groups {
		b.settle(hs)
	}
	for _, hs := range loose {
		if implicitPair(b, hs) {
			b.settle(hs)
			continue
		}
		for _, h := range hs {
			d := b.dev[h.vdcm]
			h.active = !(d.Reachable && d.NodeActive != nil && !*d.NodeActive)
		}
	}
}

// activeActive reports whether the group is a pair that runs active/active (ha_group.mode). Only a pair has the
// mode; a pool never does, whatever the group says.
func activeActive(g *Group) bool { return g != nil && g.Type == "pair" && g.Mode == HAModeActiveActive }

// activeActiveHops reports whether hops of one stage that belong to one group make an active/active pair: the group
// runs that mode and the stage holds two or more of its hops (the pair is a hop pair, not a lone device).
func (b *builder) activeActiveHops(hs []*hopDraft) bool {
	if len(hs) < 2 {
		return false
	}
	g := b.group[b.dev[hs[0].vdcm].GroupID]
	return activeActive(g)
}

// grouped reports whether the device belongs to a known HA group.
func (b *builder) grouped(d *Device) bool {
	return d != nil && d.GroupID != "" && b.group[d.GroupID] != nil
}

// declared reports whether the operator declared the device a main, a backup
// or a spare (vdcm.ha_role), with or without an HA group.
func declared(d *Device) bool {
	return d != nil && (d.Role == "main" || d.Role == "backup" || d.Role == "spare")
}

// implicitPair reports whether the hops (declared devices outside an HA
// group, one stage) are one main and one backup or spare on two devices.
func implicitPair(b *builder, hs []*hopDraft) bool {
	if len(hs) != 2 || hs[0].vdcm == hs[1].vdcm {
		return false
	}
	mains := 0
	for _, h := range hs {
		if b.dev[h.vdcm].Role == "main" {
			mains++
		}
	}
	return mains == 1
}

// settle decides which of the hops of one pair or group at one stage are
// active, from what their devices report.
func (b *builder) settle(hs []*hopDraft) {
	if b.activeActiveHops(hs) {
		// Both devices of an active/active pair carry the service whatever node_active says: the operator said so.
		// A device that cannot be reached is the only one that does not.
		for _, h := range hs {
			h.active = b.dev[h.vdcm].Reachable
		}
		return
	}
	liveLive, claimed := false, 0
	for _, h := range hs {
		d := b.dev[h.vdcm]
		if d.HARole == "LiveLive" {
			liveLive = true
		}
		if d.Reachable && d.NodeActive != nil && *d.NodeActive {
			claimed++
		}
	}
	for _, h := range hs {
		d := b.dev[h.vdcm]
		switch {
		case liveLive:
			h.active = d.Reachable
		case claimed > 0:
			h.active = d.Reachable && d.NodeActive != nil && *d.NodeActive
		default:
			h.active = h.leg == LegMain && !(d.Reachable && d.NodeActive != nil && !*d.NodeActive)
		}
	}
}

// sourceBackupLegs gives the leg `backup` to a hop that is the backup SOURCE of the stage after it: two senders of one
// programme feed a device whose inputs are a main and a TS backup (docs/ARCHITECTURE.md §7.3 step 4a, §7.4). The
// stage then holds two hops, and the one whose outputs reach only backup-role inputs while another hop of the stage
// reaches a main-role input is the backup. It only fills the gap of a device that says nothing about itself: a
// device in an HA group, or declared main/backup/spare (vdcm.ha_role), keeps the leg that says. The activity of the
// hop is not touched (the device reports it), so a backup source that is merely running is a hot standby.
func (b *builder) sourceBackupLegs(hops []*hopDraft, usable []Link) {
	hopOf := map[string]*hopDraft{}
	roleOf := map[string]string{} // input entity -> role
	for _, h := range hops {
		for _, id := range h.members {
			hopOf[id] = h
		}
		for _, n := range h.hop.Inputs {
			roleOf[n.Entity.EntityID] = n.Role
		}
	}
	type feeds struct{ main, backup int }
	got := map[*hopDraft]*feeds{}
	for _, l := range usable {
		f, t := hopOf[l.From], hopOf[l.To]
		if f == nil || t == nil || f == t || f.receiver || t.receiver {
			continue
		}
		fd := got[f]
		if fd == nil {
			fd = &feeds{}
			got[f] = fd
		}
		if roleOf[l.To] == RoleBackup {
			fd.backup++
		} else {
			fd.main++
		}
	}
	for _, h := range hops {
		fd := got[h]
		if fd == nil || fd.main > 0 || fd.backup == 0 || h.leg != LegMain {
			continue
		}
		if d := b.dev[h.vdcm]; b.grouped(d) || declared(d) {
			continue
		}
		for _, o := range hops {
			if o != h && o.stage == h.stage && o.vdcm != h.vdcm && got[o] != nil && got[o].main > 0 {
				h.leg, h.hop.Leg = LegBackup, LegBackup
				break
			}
		}
	}
}

func (b *builder) stages(hops []*hopDraft) []Stage {
	byStage := map[int][]*hopDraft{}
	var idx []int
	for _, h := range hops {
		if _, ok := byStage[h.stage]; !ok {
			idx = append(idx, h.stage)
		}
		byStage[h.stage] = append(byStage[h.stage], h)
	}
	sort.Ints(idx)
	legRank := map[string]int{LegMain: 0, LegPool: 1, LegBackup: 2}
	out := make([]Stage, 0, len(idx))
	for _, i := range idx {
		hs := byStage[i]
		sort.SliceStable(hs, func(a, c int) bool {
			if legRank[hs[a].leg] != legRank[hs[c].leg] {
				return legRank[hs[a].leg] < legRank[hs[c].leg]
			}
			if hs[a].hop.VDCM.Name != hs[c].hop.VDCM.Name {
				return hs[a].hop.VDCM.Name < hs[c].hop.VDCM.Name
			}
			return hs[a].vdcm < hs[c].vdcm
		})
		st := Stage{Index: i, Redundancy: RedNone, Hops: []Hop{}}
		st.ReceiveOnly = len(hs) > 0
		for _, h := range hs {
			st.ReceiveOnly = st.ReceiveOnly && h.receiver
		}
		count := map[string]int{}
		for _, h := range hs {
			if d := b.dev[h.vdcm]; d != nil && d.GroupID != "" && b.group[d.GroupID] != nil {
				count[d.GroupID]++
			}
		}
		var gids []string
		for g := range count {
			gids = append(gids, g)
		}
		// The group with the most hops of the stage speaks for it, then the group's name: never the id alone, which differs from one
		// installation to the next for the same devices (an internal note that is not part of this repository).
		sort.Slice(gids, func(a, c int) bool {
			x, y := gids[a], gids[c]
			if count[x] != count[y] {
				return count[x] > count[y]
			}
			if b.group[x].Name != b.group[y].Name {
				return b.group[x].Name < b.group[y].Name
			}
			return x < y
		})
		if len(gids) > 0 {
			g := b.group[gids[0]]
			st.HAGroup = &GroupRef{ID: g.ID, Name: g.Name, Type: g.Type, Spares: g.Spares, SpareTotal: g.SpareTotal}
			// A stage can hold a device that is not in the group (a sibling fed by the same output): the picture must not give it the
			// group's badge. Only then are the devices of the group listed, so a stage of group members alone keeps its content hash.
			var members []string
			outsider := false
			for _, h := range hs {
				if d := b.dev[h.vdcm]; d != nil && d.GroupID == g.ID {
					members = append(members, h.vdcm)
				} else {
					outsider = true
				}
			}
			if outsider {
				sort.Slice(members, func(i, j int) bool { // by name: the ids differ between installations
					return b.vdcmName(members[i])+"\x00"+members[i] < b.vdcmName(members[j])+"\x00"+members[j]
				})
				st.HAGroup.Devices = members
			}
			switch {
			case g.Type == "pool":
				st.Redundancy = RedPool
			case count[g.ID] >= 2:
				st.Redundancy = RedPair
			}
			// An Active / Active pair has no backup device, also for a service that only one of its two devices carries: without the
			// mode, the hop of such a service on the pair's "backup" device read as a service on its backup (ON BACKUP, PROTECTED).
			if activeActive(g) {
				st.HAGroup.Mode = HAModeActiveActive
			}
		}
		if st.Redundancy == RedNone {
			var loose []*hopDraft
			for _, h := range hs {
				if d := b.dev[h.vdcm]; !b.grouped(d) && declared(d) {
					loose = append(loose, h)
				}
			}
			if implicitPair(b, loose) {
				st.Redundancy = RedPair
			}
		}
		for _, h := range hs {
			st.Hops = append(st.Hops, h.hop)
		}
		out = append(out, st)
	}
	return out
}

// ---- labels -----------------------------------------------------------------

func attrStr(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func attrStrings(m map[string]any, key string) []string {
	switch v := m[key].(type) {
	case []string:
		return v
	case []any:
		var out []string
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func attrInt(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

// address is how operators name an endpoint: group:port of a multicast
// stream, :port of an SRT listener, or the name where there is no address.
func address(m *Member) string {
	if a := attrStr(m.Attrs, "metricTS"); a != "" {
		return a
	}
	if ip, port := attrStr(m.Attrs, "targetIp"), attrInt(m.Attrs, "targetUdp"); ip != "" && port > 0 {
		return ip + ":" + itoa(port)
	}
	if u := attrStr(m.Attrs, "destinationUrl"); u != "" {
		return u
	}
	return m.Name
}

// endpointLabel is the EntityRef label of an input or output: "IN
// 233.31.1.11:50000", "OUT SRT listener :34003".
func endpointLabel(m *Member, dir string) string {
	a := address(m)
	if m.Protocol != "" && m.Protocol != "UDP" {
		p := m.Protocol
		if mode := strings.ToLower(attrStr(m.Attrs, "mode")); mode != "" {
			p += " " + mode
		}
		a = strings.TrimSpace(p + " " + a)
	}
	return strings.TrimSpace(dir + " " + a)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	n := len(buf)
	for i > 0 {
		n--
		buf[n] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		n--
		buf[n] = '-'
	}
	return string(buf[n:])
}

func (b *builder) ref(m *Member) EntityRef { return entityRef(m, b.vdcmName(m.VDCMID)) }

// entityRef is the EntityRef of a member on the device of that name.
func entityRef(m *Member, vdcmName string) EntityRef {
	label := m.Name
	switch m.Kind {
	case vdcm.KindSource:
		label = endpointLabel(m, "IN")
	case vdcm.KindOutputTS, vdcm.KindOutputLTTS, vdcm.KindDecodeOutput:
		label = endpointLabel(m, "OUT")
	case vdcm.KindPackager:
		label = "PKG " + m.Name
	}
	return EntityRef{EntityID: m.ID, VDCMID: m.VDCMID, VDCMName: vdcmName, Kind: string(m.Kind), Label: label, Protocol: m.Protocol,
		Endpoint: netendpoint.View(string(m.Kind), m.Protocol, m.Attrs)}
}

// ---- health -----------------------------------------------------------------

func healthRank(h string) int {
	switch h {
	case HealthAlarm:
		return 0
	case HealthWarning:
		return 1
	case HealthUnknown:
		return 2
	case "MAINTENANCE":
		return 3
	}
	return 4
}

func worse(a, b string) string {
	if healthRank(b) < healthRank(a) {
		return b
	}
	return a
}

// lossFamily is the set of alarm categories that can be the root of other
// alarms (docs/ARCHITECTURE.md §8.4 step 1, without vDCM-unreachable).
func lossFamily(category string) bool {
	switch category {
	case "loss", "av", "equipment":
		return true
	}
	return false
}

// alarmHealth is the worst health the alarms give, by the rule of service
// health (service.AlarmHealth).
func alarmHealth(as []Alarm) (string, int, bool) {
	h, loss := HealthOK, false
	for _, a := range as {
		ah := service.AlarmHealth(a.Category, a.Severity)
		if a.ReceiveOnly && ah == HealthAlarm {
			ah = HealthWarning // a receiver warns the service at most
		}
		h = worse(h, ah)
		if lossFamily(a.Category) {
			loss = true
		}
	}
	return h, len(as), loss
}

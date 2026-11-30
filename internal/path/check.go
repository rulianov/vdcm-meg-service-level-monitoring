package path

import (
	"fmt"
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// The path check (docs/DESIGN_PATH_PAIR_ROBUST.md section 9). A stored path is whatever the stored links say; the check asks
// whether what it says can be true. It runs on every built graph, in every model, and does two things: it removes from the
// *drawing* the links that the evidence cannot carry (so a pair is drawn side by side, not as a chain), and it writes what it
// found into Graph.Diagnostics, which the API serves, the Path tab shows and the monitor alarm path_inconsistent follows. The
// correlation rules are meant to make every finding impossible; the check is the second wall.

// Diagnostic codes.
const (
	DiagLinkSameGroupLabel = "link_same_group_label" // a link between two devices of one HA group that only a label supports: ignored
	DiagPairSplit          = "pair_split"            // two devices of one pair at different stages with no wire between them
	DiagActiveActiveBackup = "active_active_on_backup"
	DiagLinkCycle          = "link_cycle"       // devices linked both ways
	DiagStageGap           = "stage_gap"        // stage numbers that are not 1..n
	DiagLinkIntoOrigin     = "link_into_origin" // a link into the TS file (or tuner) input of a device: nothing can feed it; left out of the drawing
	DiagLinkLabelLoop      = "link_label_loop"  // a link that only a label supports and that closes a loop of devices: left out of the drawing
)

// Diagnostic is one finding of the path check.
type Diagnostic struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
	// Devices names the vDCM ids concerned, sorted.
	Devices []string `json:"devices,omitempty"`
}

// Checked builds the graph of in with build (Build or BuildGroups) under the path check: the links the evidence cannot carry
// are taken out of the input first, the graph is checked after, and everything found is in Graph.Diagnostics. The loopbacks of
// the drawn inputs and outputs are named last (loopback.go); they change nothing else.
func Checked(in Input, build func(Input) (Graph, error)) (Graph, error) {
	clean, diags := dropUnprovenLinks(in)
	g, err := build(clean)
	if err != nil {
		return g, err
	}
	g.Diagnostics = append(diags, checkGraph(clean, g)...)
	sort.SliceStable(g.Diagnostics, func(i, j int) bool {
		a, b := g.Diagnostics[i], g.Diagnostics[j]
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		return a.Detail < b.Detail
	})
	if len(g.Diagnostics) == 0 {
		g.Diagnostics = nil
	}
	g.Loopbacks = loopbacksOf(clean, g)
	return g, nil
}

// BuildChecked is Checked over the legacy builder.
func BuildChecked(in Input) Graph {
	g, _ := Checked(in, func(i Input) (Graph, error) { return Build(i), nil })
	return g
}

// dropUnprovenLinks removes from the drawing the links that the evidence cannot carry and no operator pinned: between two devices
// of one HA group with a label alone (link_same_group_label), into the TS file or tuner input of a device (link_into_origin),
// and by a label alone inside a loop of devices (link_label_loop). Each step works on what the one before it left.
func dropUnprovenLinks(in Input) (Input, []Diagnostic) {
	if len(in.Links) == 0 {
		return in, nil
	}
	in, d1 := dropSameGroupLabels(in)
	in, d2 := dropLinksIntoOrigins(in)
	in, d3 := dropLabelLoops(in)
	return in, append(append(d1, d2...), d3...)
}

// dropSameGroupLabels removes the links between two devices of one HA group that no wire supports and no operator pinned.
func dropSameGroupLabels(in Input) (Input, []Diagnostic) {
	members := map[string]*Member{}
	for i := range in.Members {
		members[in.Members[i].ID] = &in.Members[i]
	}
	dev := map[string]*Device{}
	for i := range in.Devices {
		dev[in.Devices[i].ID] = &in.Devices[i]
	}
	grp := map[string]*Group{}
	for i := range in.Groups {
		grp[in.Groups[i].ID] = &in.Groups[i]
	}
	var kept []Link
	var diags []Diagnostic
	for _, l := range in.Links {
		f, t := members[l.From], members[l.To]
		if f == nil || t == nil || l.Status == "pinned" || !l.Label {
			kept = append(kept, l)
			continue
		}
		df, dt := dev[f.VDCMID], dev[t.VDCMID]
		if df == nil || dt == nil || df.ID == dt.ID || df.GroupID == "" || df.GroupID != dt.GroupID {
			kept = append(kept, l)
			continue
		}
		name := df.GroupID
		if g := grp[df.GroupID]; g != nil && g.Name != "" {
			name = g.Name
		}
		diags = append(diags, Diagnostic{Code: DiagLinkSameGroupLabel,
			Detail: fmt.Sprintf("The link from %s (%s) to %s (%s) was ignored: both devices are in the HA group %s and only a channel ID joins them, which says they carry the same service, not that one feeds the other.",
				memberLabel(f), devName(df), memberLabel(t), devName(dt), name),
			Devices: sortedPair(df, dt)})
	}
	if len(diags) == 0 {
		return in, nil
	}
	out := in
	out.Links = kept
	return out, diags
}

// memberLabel names an entity for a sentence: its name, else its address, else its kind.
func memberLabel(m *Member) string {
	if m.Name != "" {
		return m.Name
	}
	if a, _ := m.Attrs["metricTS"].(string); a != "" {
		return a
	}
	return string(m.Kind)
}

func devName(d *Device) string {
	if d.Name != "" {
		return d.Name
	}
	return d.ID
}

// byDevice orders device ids by the name of the device, then the id: a list a person reads (and the text of a diagnostic) must not
// follow the ids an installation made (an internal note that is not part of this repository).
func byDevice(ids []string, dev map[string]*Device) {
	key := func(id string) string {
		if d := dev[id]; d != nil {
			return devName(d) + "\x00" + id
		}
		return id + "\x00" + id
	}
	sort.SliceStable(ids, func(i, j int) bool { return key(ids[i]) < key(ids[j]) })
}

// pairByName is the two devices in the order of their names.
func pairByName(a, b *Device) (*Device, *Device) {
	if devName(b)+"\x00"+b.ID < devName(a)+"\x00"+a.ID {
		return b, a
	}
	return a, b
}

// sortedPair is the ids of the two devices in the order of their names.
func sortedPair(a, b *Device) []string {
	a, b = pairByName(a, b)
	return []string{a.ID, b.ID}
}

// checkGraph looks at a built graph.
func checkGraph(in Input, g Graph) []Diagnostic {
	var out []Diagnostic
	grp := map[string]*Group{}
	for i := range in.Groups {
		grp[in.Groups[i].ID] = &in.Groups[i]
	}
	dev := map[string]*Device{}
	for i := range in.Devices {
		dev[in.Devices[i].ID] = &in.Devices[i]
	}
	type hopAt struct {
		stage, hop int
		vdcm       string
	}
	ent := map[string]hopAt{} // entity -> the hop whose node it is
	var hops []hopAt
	for si, st := range g.Stages {
		if st.Index != si+1 {
			var ids []string
			for _, h := range st.Hops {
				ids = append(ids, h.VDCM.ID)
			}
			byDevice(ids, dev)
			out = append(out, Diagnostic{Code: DiagStageGap, Detail: fmt.Sprintf("stage %d has index %d: the stage numbers are not 1..n", si+1, st.Index), Devices: ids})
		}
		for hi, h := range st.Hops {
			at := hopAt{si, hi, h.VDCM.ID}
			hops = append(hops, at)
			for _, ns := range [][]Node{h.Inputs, h.Outputs} {
				for _, n := range ns {
					ent[n.Entity.EntityID] = at
				}
			}
		}
	}
	// Edges between devices: the proven connections.
	between := map[[2]string]bool{}
	for _, e := range g.Edges {
		if !strings.HasPrefix(e.ID, "x:") {
			continue
		}
		f, t := ent[e.FromEntity], ent[e.ToEntity]
		if f.vdcm != "" && t.vdcm != "" && f.vdcm != t.vdcm {
			between[[2]string{f.vdcm, t.vdcm}] = true
		}
	}
	for k := range between {
		if k[0] < k[1] && between[[2]string{k[1], k[0]}] {
			a, b := dev[k[0]], dev[k[1]]
			if a != nil && b != nil {
				a, b = pairByName(a, b)
				out = append(out, Diagnostic{Code: DiagLinkCycle,
					Detail: fmt.Sprintf("%s and %s are linked to each other both ways: one cannot feed the other and be fed by it.", devName(a), devName(b)), Devices: sortedPair(a, b)})
			}
		}
	}
	// A loop of three or more devices (a feeds b feeds c feeds a): the stage numbers of such a picture do not mean anything.
	adj, nodes := map[string][]string{}, map[string]bool{}
	for k := range between {
		adj[k[0]] = append(adj[k[0]], k[1])
		nodes[k[0]], nodes[k[1]] = true, true
	}
	loops := sccGroups(adj, nodes)
	groups := map[int][]string{}
	for d, g := range loops {
		groups[g] = append(groups[g], d)
	}
	var gids []int
	for g := range groups {
		gids = append(gids, g)
	}
	sort.Ints(gids)
	for _, g := range gids {
		ids := groups[g]
		if len(ids) < 3 {
			continue // two devices are reported above
		}
		byDevice(ids, dev)
		var names []string
		for _, id := range ids {
			if d := dev[id]; d != nil {
				names = append(names, devName(d))
			} else {
				names = append(names, id)
			}
		}
		out = append(out, Diagnostic{Code: DiagLinkCycle,
			Detail:  fmt.Sprintf("%s are linked in a loop: each one is fed, through the others, by itself.", strings.Join(names, ", ")),
			Devices: ids})
	}
	// Two devices of one pair at different stages need a wire between them.
	for i, a := range hops {
		for _, b := range hops[i+1:] {
			da, db := dev[a.vdcm], dev[b.vdcm]
			if da == nil || db == nil || da.ID == db.ID || da.GroupID == "" || da.GroupID != db.GroupID || a.stage == b.stage {
				continue
			}
			gr := grp[da.GroupID]
			if gr == nil || gr.Type != "pair" || between[[2]string{da.ID, db.ID}] || between[[2]string{db.ID, da.ID}] {
				continue
			}
			out = append(out, Diagnostic{Code: DiagPairSplit,
				Detail:  fmt.Sprintf("%s and %s are the two devices of the pair %s but sit at stages %d and %d with no connection between them.", devName(da), devName(db), gr.Name, g.Stages[a.stage].Index, g.Stages[b.stage].Index),
				Devices: sortedPair(da, db)})
		}
	}
	// An active/active pair whose two devices are on the service never shows its backup leg as the thing that carries.
	aaDevs := map[string]map[string]bool{}
	for _, h := range hops {
		d := dev[h.vdcm]
		if d == nil || d.GroupID == "" {
			continue
		}
		if gr := grp[d.GroupID]; activeActive(gr) {
			if aaDevs[gr.ID] == nil {
				aaDevs[gr.ID] = map[string]bool{}
			}
			aaDevs[gr.ID][d.ID] = true
		}
	}
	for _, r := range ProtectionReasons(g, "failover") {
		if r.Kind != ReasonBackupLeg {
			continue
		}
		h := g.Stages[r.Stage].Hops[r.Hop]
		d := dev[h.VDCM.ID]
		if d != nil && d.GroupID != "" && len(aaDevs[d.GroupID]) >= 2 {
			out = append(out, Diagnostic{Code: DiagActiveActiveBackup,
				Detail: fmt.Sprintf("%s is the backup leg of an active/active pair whose two devices are on this service, yet it is drawn as running on backup.", devName(d)), Devices: []string{d.ID}})
		}
	}
	return out
}

// originOnly reports whether the member is an input that only a file or a tuner can feed (vdcm.OriginOnlySource).
func originOnly(m *Member) bool {
	return m != nil && m.Kind == vdcm.KindSource && vdcm.OriginOnlySource(m.Protocol, attrStr(m.Attrs, "inputType"))
}

// dropLinksIntoOrigins removes the links whose input is the TS file (or tuner) input of a device: a file has no upstream, and the
// channel ID it shares with the chain it starts is the label of that chain. The correlation never stores such a link now; the check
// keeps a path that was stored by an older engine drawable (an internal note that is not part of this repository).
func dropLinksIntoOrigins(in Input) (Input, []Diagnostic) {
	members := map[string]*Member{}
	for i := range in.Members {
		members[in.Members[i].ID] = &in.Members[i]
	}
	dev := map[string]*Device{}
	for i := range in.Devices {
		dev[in.Devices[i].ID] = &in.Devices[i]
	}
	var kept []Link
	var diags []Diagnostic
	for _, l := range in.Links {
		f, t := members[l.From], members[l.To]
		if f == nil || !originOnly(t) || l.Status == "pinned" {
			kept = append(kept, l)
			continue
		}
		df, dt := dev[f.VDCMID], dev[t.VDCMID]
		fn, tn := f.VDCMID, t.VDCMID
		var ids []string
		if df != nil {
			fn, ids = devName(df), append(ids, df.ID)
		}
		if dt != nil {
			tn, ids = devName(dt), append(ids, dt.ID)
		}
		byDevice(ids, dev)
		diags = append(diags, Diagnostic{Code: DiagLinkIntoOrigin,
			Detail: fmt.Sprintf("The link from %s (%s) to %s (%s) was ignored: that input plays a file or reads a tuner, so no other device can feed it; the channel ID they share is the label of the chain it starts.",
				memberLabel(f), fn, memberLabel(t), tn),
			Devices: ids})
	}
	if len(diags) == 0 {
		return in, nil
	}
	out := in
	out.Links = kept
	return out, diags
}

// deviceLoops returns, for the links the drawing would use, the strongly connected groups of devices with two or more devices: the
// devices that are in a loop. A link is in a loop when both its ends are in one group.
func deviceLoops(links []Link, members map[string]*Member) map[string]int {
	adj := map[string][]string{}
	nodes := map[string]bool{}
	for _, l := range links {
		f, t := members[l.From], members[l.To]
		if f == nil || t == nil || f.VDCMID == t.VDCMID || l.Status == "rejected" || (l.Status == "ambiguous" && !l.Provisional) {
			continue
		}
		adj[f.VDCMID] = append(adj[f.VDCMID], t.VDCMID)
		nodes[f.VDCMID], nodes[t.VDCMID] = true, true
	}
	return sccGroups(adj, nodes)
}

// sccGroups numbers the strongly connected components (Tarjan) that hold two or more nodes, from 1 in the order of their smallest node;
// a node in no such component is not in the result. Deterministic: nodes and neighbours are visited in sorted order.
func sccGroups(adj map[string][]string, nodes map[string]bool) map[string]int {
	var order []string
	for n := range nodes {
		order = append(order, n)
		sort.Strings(adj[n])
	}
	sort.Strings(order)
	index, low := map[string]int{}, map[string]int{}
	on := map[string]bool{}
	var stack []string
	next := 0
	var comps [][]string
	var strong func(v string)
	strong = func(v string) {
		index[v], low[v] = next, next
		next++
		stack = append(stack, v)
		on[v] = true
		for _, w := range adj[v] {
			if _, seen := index[w]; !seen {
				strong(w)
				if low[w] < low[v] {
					low[v] = low[w]
				}
			} else if on[w] && index[w] < low[v] {
				low[v] = index[w]
			}
		}
		if low[v] == index[v] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				on[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			if len(comp) > 1 {
				sort.Strings(comp)
				comps = append(comps, comp)
			}
		}
	}
	for _, v := range order {
		if _, seen := index[v]; !seen {
			strong(v)
		}
	}
	sort.Slice(comps, func(i, j int) bool { return comps[i][0] < comps[j][0] })
	out := map[string]int{}
	for i, c := range comps {
		for _, n := range c {
			out[n] = i + 1
		}
	}
	return out
}

// dropLabelLoops removes the links that only a label supports (Link.Label) and that sit inside a loop of devices, unless an operator pinned
// them: a programme does not feed itself, and a label cannot say which way a link runs. A loop that wires make is left as it is and reported
// by checkGraph.
func dropLabelLoops(in Input) (Input, []Diagnostic) {
	members := map[string]*Member{}
	for i := range in.Members {
		members[in.Members[i].ID] = &in.Members[i]
	}
	loops := deviceLoops(in.Links, members)
	if len(loops) == 0 {
		return in, nil
	}
	dev := map[string]*Device{}
	for i := range in.Devices {
		dev[in.Devices[i].ID] = &in.Devices[i]
	}
	var kept []Link
	var diags []Diagnostic
	for _, l := range in.Links {
		f, t := members[l.From], members[l.To]
		if f == nil || t == nil || !l.Label || l.Status == "pinned" || l.Status == "rejected" || loops[f.VDCMID] == 0 || loops[f.VDCMID] != loops[t.VDCMID] {
			kept = append(kept, l)
			continue
		}
		var names, ids []string
		for id, g := range loops {
			if g == loops[f.VDCMID] {
				ids = append(ids, id)
			}
		}
		byDevice(ids, dev)
		for _, id := range ids {
			if d := dev[id]; d != nil {
				names = append(names, devName(d))
			} else {
				names = append(names, id)
			}
		}
		fn, tn := f.VDCMID, t.VDCMID
		if d := dev[f.VDCMID]; d != nil {
			fn = devName(d)
		}
		if d := dev[t.VDCMID]; d != nil {
			tn = devName(d)
		}
		diags = append(diags, Diagnostic{Code: DiagLinkLabelLoop,
			Detail: fmt.Sprintf("The link from %s (%s) to %s (%s) was ignored: it closes a loop of devices (%s) and only a channel ID supports it, which says the two ends carry the same programme, not that one feeds the other.",
				memberLabel(f), fn, memberLabel(t), tn, strings.Join(names, ", ")),
			Devices: ids})
	}
	if len(diags) == 0 {
		return in, nil
	}
	out := in
	out.Links = kept
	return out, diags
}

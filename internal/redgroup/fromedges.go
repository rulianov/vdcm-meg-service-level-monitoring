// Owner: WP1.
package redgroup

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// EntityRow is the part of an entity row FromEdges needs.
type EntityRow struct {
	ID, VDCMID, Kind, NativeID string
	Attrs                      map[string]any
}

// EdgeRow is the part of an entity_edge row FromEdges needs.
type EdgeRow struct {
	From, To, Kind string
	Active         *bool
	Attrs          map[string]any
}

// FromEdges derives groups from entity_edge alone (policy delays unknown). It is the fallback for the first
// minutes after a deploy, for the dry run, and for a device with no stored groups. From and To of an edge, and the
// ids in the result, are entity ids (uuid); RawID is the entity's native id.
//
// What it can rebuild: input_ts (ts_backup edges), svc_alternate and out_alternate (processes, routes, alternate,
// backup and merge edges), and input_merge and out_merge (the hitlessMerge and dualStreaming attributes of a source
// and of an output TS). The result equals the adapter's groups on the same inventory except for what an edge does not
// keep: policy delays, virtual legs (no entity, no edge), merged legs of a processing service (the adapter makes no
// merge edge there), input_url (no edge, no attribute), a RawID that differs from
// the native id (a descrambled alternate), and the order of sibling backups under one parent and of merged legs (the
// edges are unordered; they are sorted by entity id). Entry Index is alternateSourceId (the device's array position
// when the two agree, as they do in practice).
//
// Edges that contradict each other make no group: a routes edge into an output service from an entity other than the one the
// service's upstreamId names is skipped, and an owner whose roots repeat an alternateSourceId gets no group.
//
// The output is sorted by (Level, OwnerEntityID). A group with fewer than two legs is never returned.
func FromEdges(ents []EntityRow, edges []EdgeRow, now time.Time) []Group {
	byID := make(map[string]EntityRow, len(ents))
	for _, e := range ents {
		byID[e.ID] = e
	}
	var out []Group
	out = append(out, tsGroups(byID, edges, now)...)
	out = append(out, alternateGroups(byID, edges, now)...)
	out = append(out, mergeGroups(ents, now)...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Level != out[j].Level {
			return out[i].Level < out[j].Level
		}
		return out[i].OwnerEntityID < out[j].OwnerEntityID
	})
	return out
}

// ---- attribute helpers (attrs come back from JSON: numbers are float64) -------------------------------------------------

func attrString(m map[string]any, k string) string {
	switch v := m[k].(type) {
	case string:
		return strings.TrimSpace(v)
	}
	return ""
}

func attrInt(m map[string]any, k string) (int, bool) {
	switch v := m[k].(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case int32:
		return int(v), true
	case float64:
		return int(v), true
	case float32:
		return int(v), true
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n, true
		}
	}
	return 0, false
}

func attrBool(m map[string]any, k string) bool {
	switch v := m[k].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(v, "true")
	}
	return false
}

func intPtr(v int) *int { return &v }

func boolPtr(v bool) *bool { return &v }

func stateText(a *bool) string {
	switch {
	case a == nil:
		return ""
	case *a:
		return "Active"
	}
	return "Inactive"
}

// ---- input_ts ----------------------------------------------------------------------------------------------------------

func tsGroups(byID map[string]EntityRow, edges []EdgeRow, now time.Time) []Group {
	type bk struct {
		to     EntityRow
		idx    int
		hasIdx bool
		active *bool
		mode   string
		act    string
	}
	perMain := map[string][]bk{}
	var mains []string
	for _, e := range edges {
		if e.Kind != "ts_backup" {
			continue
		}
		to, ok := byID[e.To]
		if _, mok := byID[e.From]; !ok || !mok || to.NativeID == "" {
			continue
		}
		b := bk{to: to, active: e.Active, mode: attrString(e.Attrs, "mode"), act: attrString(e.Attrs, "activation")}
		b.idx, b.hasIdx = attrInt(e.Attrs, "index")
		if _, seen := perMain[e.From]; !seen {
			mains = append(mains, e.From)
		}
		perMain[e.From] = append(perMain[e.From], b)
	}
	var out []Group
	for _, mid := range mains {
		main := byID[mid]
		if main.NativeID == "" {
			continue
		}
		bs := perMain[mid]
		sort.SliceStable(bs, func(i, j int) bool {
			if bs[i].hasIdx != bs[j].hasIdx {
				return bs[i].hasIdx
			}
			if bs[i].idx != bs[j].idx {
				return bs[i].idx < bs[j].idx
			}
			return bs[i].to.ID < bs[j].to.ID
		})
		var pol Policy
		known, anyActive := true, false
		for _, b := range bs {
			pol.Mode = firstNonEmpty(pol.Mode, b.mode)
			pol.Activation = firstNonEmpty(pol.Activation, b.act)
			if b.active == nil {
				known = false
			} else if *b.active {
				anyActive = true
			}
		}
		pol.Mode = firstNonEmpty(pol.Mode, attrString(main.Attrs, "tsBackupMode"))
		g := Group{ID: GroupID(mid, LevelInputTS), VDCMID: main.VDCMID, OwnerEntityID: mid, Level: LevelInputTS,
			Selection: SelectionSelect, Policy: pol, ObservedAt: now}
		mainLeg := Leg{EntityID: mid, RawID: main.NativeID, Role: RoleMain}
		if known {
			mainLeg.Active = boolPtr(!anyActive)
		}
		g.Legs = append(g.Legs, mainLeg)
		for i, b := range bs {
			idx := b.idx
			if !b.hasIdx {
				idx = i + 1
			}
			g.Legs = append(g.Legs, Leg{EntityID: b.to.ID, RawID: b.to.NativeID, Role: RoleBackup, Index: idx,
				Parent: intPtr(0), Active: b.active})
		}
		out = append(out, g)
	}
	return out
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---- svc_alternate and out_alternate ---------------------------------------------------------------------------------------

// altLeg is one edge into an owner, with the facts the leg needs.
type altLeg struct {
	from   EntityRow
	kind   string // main | alternate | merged | backup
	altID  int    // alternateSourceId, -1 none
	hasAlt bool
	name   string
	active *bool
	of     string // backup: native id of the leg it backs up
	merged bool   // backup: of a merged service
}

type altOwner struct {
	ent  EntityRow
	legs []altLeg
}

func alternateGroups(byID map[string]EntityRow, edges []EdgeRow, now time.Time) []Group {
	owners := map[string]*altOwner{}
	var order []string
	for _, e := range edges {
		to, ok := byID[e.To]
		from, fok := byID[e.From]
		if !ok || !fok || from.NativeID == "" {
			continue
		}
		var kind string
		switch e.Kind {
		case "processes":
			if to.Kind != "processing_service" {
				continue
			}
			kind = "main"
		case "routes":
			if to.Kind != "output_service" {
				continue
			}
			// The device's own routing names the routed upstream (attrs.upstreamId, written together with this edge). A routes
			// edge from any other entity is a leftover of an earlier routing (a processing service the device replaced and the
			// monitor could not yet forget): it is not a leg. Without the attribute nothing is known and nothing is skipped.
			if up := attrString(to.Attrs, "upstreamId"); up != "" && up != from.NativeID {
				continue
			}
			kind = "main"
		case "alternate":
			kind = "alternate"
		case "merge":
			kind = "merged"
		case "backup":
			kind = "backup"
		default:
			continue
		}
		if to.Kind != "processing_service" && to.Kind != "output_service" {
			continue
		}
		l := altLeg{from: from, kind: kind, name: attrString(e.Attrs, "alternateSourceName"), active: e.Active}
		if v, has := attrInt(e.Attrs, "alternateSourceId"); has {
			l.hasAlt, l.altID = true, v
		} else {
			l.altID = -1
		}
		if l.altID < 0 {
			l.altID = -1
		}
		if kind == "main" && !l.hasAlt {
			// A routed or configured input that BulkAlternates does not list is not a leg of the group.
			continue
		}
		if kind == "backup" {
			l.of, l.merged = attrString(e.Attrs, "of"), attrBool(e.Attrs, "merged")
		}
		o, seen := owners[e.To]
		if !seen {
			o = &altOwner{ent: to}
			owners[e.To] = o
			order = append(order, e.To)
		}
		o.legs = append(o.legs, l)
	}
	var out []Group
	for _, id := range order {
		if contradicting(owners[id]) {
			continue
		}
		if g, ok := assembleAlternate(id, owners[id], now); ok {
			out = append(out, g)
		}
	}
	return out
}

// contradicting reports that two or more roots (main or alternate) of one owner carry the same alternateSourceId. The device
// gives every alternate source of an output or processing service its own id, so edges that repeat one are not one picture:
// stale and current edges are mixed. No group is better than a false one.
func contradicting(o *altOwner) bool {
	seen := map[int]bool{}
	for _, l := range o.legs {
		if (l.kind != "main" && l.kind != "alternate") || l.altID < 0 {
			continue
		}
		if seen[l.altID] {
			return true
		}
		seen[l.altID] = true
	}
	return false
}

func assembleAlternate(ownerID string, o *altOwner, now time.Time) (Group, bool) {
	var roots, merged, backups []altLeg
	for _, l := range o.legs {
		switch l.kind {
		case "main", "alternate":
			roots = append(roots, l)
		case "merged":
			merged = append(merged, l)
		case "backup":
			backups = append(backups, l)
		}
	}
	byOrder := func(s []altLeg) {
		sort.SliceStable(s, func(i, j int) bool {
			if s[i].altID != s[j].altID {
				return s[i].altID < s[j].altID
			}
			return s[i].from.ID < s[j].from.ID
		})
	}
	byOrder(roots)
	byOrder(merged)
	sort.SliceStable(backups, func(i, j int) bool { return backups[i].from.ID < backups[j].from.ID })
	if len(roots) == 0 {
		return Group{}, false
	}
	// The main is the leg the device routes; without one the first entry takes the role.
	mainAt := -1
	for i, r := range roots {
		if r.kind == "main" {
			mainAt = i
			break
		}
	}
	if mainAt < 0 {
		mainAt = 0
	}
	level := LevelOutAlternate
	pol := Policy{}
	if o.ent.Kind == "processing_service" {
		level = LevelSvcAlternate
		pol.Mode = attrString(o.ent.Attrs, "serviceBackupMode")
	} else if len(backups) > 0 {
		// The output service's own serviceBackup mode (the adapter sets the attribute only when the device said it); alternates
		// alone are program switching and have no mode.
		pol.Mode = attrString(o.ent.Attrs, "serviceBackupMode")
	}
	g := Group{ID: GroupID(ownerID, level), VDCMID: o.ent.VDCMID, OwnerEntityID: ownerID, Level: level,
		Selection: SelectionSelect, Policy: pol, ObservedAt: now}
	alt := func(l altLeg) *int {
		if l.altID < 0 {
			return nil
		}
		return intPtr(l.altID)
	}
	used := make([]bool, len(backups))
	takeBackups := func(of string, isMerged bool, parent int, altID int) {
		n := 0
		for i, b := range backups {
			if used[i] || b.merged != isMerged || b.of != of {
				continue
			}
			used[i] = true
			n++
			var a *int
			if altID >= 0 {
				a = intPtr(altID)
			}
			g.Legs = append(g.Legs, Leg{EntityID: b.from.ID, RawID: b.from.NativeID, Role: RoleBackup, Index: n,
				Parent: intPtr(parent), AlternateID: a, Active: b.active, State: stateText(b.active)})
		}
	}
	emit := func(r altLeg, idx int, role Role) {
		pos := len(g.Legs)
		g.Legs = append(g.Legs, Leg{EntityID: r.from.ID, RawID: r.from.NativeID, Role: role, Index: idx, AlternateID: alt(r),
			Name: r.name, Active: r.active, State: stateText(r.active)})
		takeBackups(r.from.NativeID, false, pos, r.altID)
		k := 0
		for _, m := range merged {
			if m.altID != r.altID {
				continue
			}
			mpos := len(g.Legs)
			g.Legs = append(g.Legs, Leg{EntityID: m.from.ID, RawID: m.from.NativeID, Role: RoleMerged, Index: k, AlternateID: alt(m)})
			k++
			takeBackups(m.from.NativeID, true, mpos, m.altID)
		}
	}
	entryIndex := func(r altLeg, ordinal int) int {
		if r.altID >= 0 {
			return r.altID
		}
		return ordinal
	}
	emit(roots[mainAt], entryIndex(roots[mainAt], mainAt), RoleMain)
	for i, r := range roots {
		if i != mainAt {
			emit(r, entryIndex(r, i), RoleAlternate)
		}
	}
	return g, len(g.Legs) >= 2
}

// ---- input_merge and out_merge ---------------------------------------------------------------------------------------------

func mergeGroups(ents []EntityRow, now time.Time) []Group {
	var out []Group
	for _, e := range ents {
		var level Level
		switch e.Kind {
		case "source":
			if !hitlessOn(attrString(e.Attrs, "inputType"), attrString(e.Attrs, "hitlessMerge")) {
				continue
			}
			level = LevelInputMerge
		case "output_ts":
			if !strings.EqualFold(attrString(e.Attrs, "dualStreaming"), "Enabled") {
				continue
			}
			level = LevelOutMerge
		default:
			continue
		}
		out = append(out, Group{ID: GroupID(e.ID, level), VDCMID: e.VDCMID, OwnerEntityID: e.ID, Level: level,
			Selection: SelectionMerge, ObservedAt: now, Legs: []Leg{
				{EntityID: e.ID, RawID: e.NativeID, Role: RoleMain},
				{EntityID: e.ID, RawID: e.NativeID, Sub: "backup_socket", Role: RoleBackup, Index: 1, Parent: intPtr(0)},
			}})
	}
	return out
}

// hitlessOn: SRT and RIST say "Enabled"; XGRESS says the mode of hitlessMerge, on for any mode but Disabled.
func hitlessOn(inputType, v string) bool {
	if strings.EqualFold(inputType, "XGRESS") {
		return v != "" && !strings.EqualFold(v, "Disabled")
	}
	return strings.EqualFold(v, "Enabled")
}

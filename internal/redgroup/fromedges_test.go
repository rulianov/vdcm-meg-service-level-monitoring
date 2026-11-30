package redgroup

import (
	"reflect"
	"testing"
	"time"
)

var feNow = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

func feEnt(id, kind string, attrs map[string]any) EntityRow {
	return EntityRow{ID: id, VDCMID: "v", Kind: kind, NativeID: "n-" + id, Attrs: attrs}
}

func feBool(b bool) *bool { return &b }

func TestFromEdgesNothingGivesNil(t *testing.T) {
	if got := FromEdges(nil, nil, feNow); len(got) != 0 {
		t.Errorf("got %v", got)
	}
	// Edges that make no group: a lone routed input, a decode output, an edge to an unknown entity.
	ents := []EntityRow{feEnt("is", "input_service", nil), feEnt("os", "output_service", nil), feEnt("p", "processing_service", nil), feEnt("d", "decode_output", nil)}
	edges := []EdgeRow{
		{From: "is", To: "os", Kind: "routes", Active: feBool(true), Attrs: map[string]any{"alternateSourceId": 0.0}},
		{From: "p", To: "d", Kind: "processes"},
		{From: "is", To: "ghost", Kind: "alternate"},
		{From: "ghost", To: "p", Kind: "backup"},
	}
	if got := FromEdges(ents, edges, feNow); len(got) != 0 {
		t.Errorf("got %+v", got)
	}
}

func TestFromEdgesTSBackup(t *testing.T) {
	ents := []EntityRow{feEnt("m", "source", nil), feEnt("b1", "source", nil), feEnt("b2", "source", nil), feEnt("b3", "source", nil)}
	// Edges come back unordered and with float indexes; the third backup is active.
	edges := []EdgeRow{
		{From: "m", To: "b3", Kind: "ts_backup", Active: feBool(true), Attrs: map[string]any{"index": 3.0, "mode": "Mixed", "activation": "Auto"}},
		{From: "m", To: "b1", Kind: "ts_backup", Active: feBool(false), Attrs: map[string]any{"index": 1.0, "mode": "Mixed", "activation": "Auto"}},
		{From: "m", To: "b2", Kind: "ts_backup", Active: feBool(false), Attrs: map[string]any{"index": 2.0, "mode": "Mixed", "activation": "Auto"}},
	}
	got := FromEdges(ents, edges, feNow)
	if len(got) != 1 {
		t.Fatalf("%d groups", len(got))
	}
	g := got[0]
	if g.ID != "m:input_ts" || g.VDCMID != "v" || g.OwnerEntityID != "m" || g.Level != LevelInputTS || g.Selection != SelectionSelect || !g.ObservedAt.Equal(feNow) {
		t.Errorf("group %+v", g)
	}
	if g.Policy.Mode != "Mixed" || g.Policy.Activation != "Auto" || g.Policy.DelayMainToBackupS != nil || g.Policy.DelayBackupToMainS != nil {
		t.Errorf("policy %+v (delays are unknown)", g.Policy)
	}
	zero := 0
	want := []Leg{
		{EntityID: "m", RawID: "n-m", Role: RoleMain, Active: feBool(false)},
		{EntityID: "b1", RawID: "n-b1", Role: RoleBackup, Index: 1, Parent: &zero, Active: feBool(false)},
		{EntityID: "b2", RawID: "n-b2", Role: RoleBackup, Index: 2, Parent: &zero, Active: feBool(false)},
		{EntityID: "b3", RawID: "n-b3", Role: RoleBackup, Index: 3, Parent: &zero, Active: feBool(true)},
	}
	if !reflect.DeepEqual(g.Legs, want) {
		t.Errorf("legs %+v", g.Legs)
	}
	// An edge that does not state its activity: the main states nothing either.
	edges[0].Active = nil
	g = FromEdges(ents, edges, feNow)[0]
	if g.Legs[0].Active != nil || g.Legs[3].Active != nil {
		t.Errorf("legs %+v", g.Legs)
	}
	// No mode on the edge: the main source's own attribute.
	for i := range edges {
		edges[i].Attrs = map[string]any{"index": float64(i + 1)}
	}
	ents[0].Attrs = map[string]any{"tsBackupMode": "Floating"}
	if g = FromEdges(ents, edges, feNow)[0]; g.Policy.Mode != "Floating" {
		t.Errorf("policy %+v", g.Policy)
	}
}

func TestFromEdgesAlternatesBackupsAndMerged(t *testing.T) {
	ents := []EntityRow{
		feEnt("o", "output_service", nil), feEnt("p", "processing_service", map[string]any{"serviceBackupMode": "NonRevertive"}),
		feEnt("a", "input_service", nil), feEnt("b", "input_service", nil), feEnt("c", "input_service", nil), feEnt("m", "input_service", nil),
		feEnt("mb", "input_service", nil), feEnt("x", "input_service", nil), feEnt("y", "input_service", nil),
	}
	f := func(v any) map[string]any { return map[string]any{"alternateSourceId": v} }
	edges := []EdgeRow{
		{From: "x", To: "o", Kind: "alternate", Active: feBool(false), Attrs: f(1.0)},
		{From: "mb", To: "o", Kind: "backup", Active: feBool(false), Attrs: map[string]any{"of": "n-m", "merged": true}},
		{From: "c", To: "o", Kind: "backup", Active: feBool(true), Attrs: map[string]any{"of": "n-a", "alternateSourceId": 0.0}},
		{From: "m", To: "o", Kind: "merge", Attrs: f(0.0)},
		{From: "b", To: "o", Kind: "backup", Active: feBool(false), Attrs: map[string]any{"of": "n-a", "alternateSourceId": 0.0}},
		{From: "a", To: "o", Kind: "routes", Active: feBool(true), Attrs: map[string]any{"alternateSourceId": 0.0, "alternateSourceName": "Alt 0", "via": "input"}},
		// The same entities feed the processing service: it is another owner, level svc_alternate.
		{From: "y", To: "p", Kind: "processes", Active: feBool(true), Attrs: map[string]any{"alternateSourceId": 0.0, "role": "main"}},
		{From: "b", To: "p", Kind: "backup", Active: feBool(false), Attrs: map[string]any{"of": "n-y", "alternateSourceId": 0.0}},
	}
	got := FromEdges(ents, edges, feNow)
	if len(got) != 2 || got[0].Level != LevelOutAlternate || got[1].Level != LevelSvcAlternate {
		t.Fatalf("groups %+v", got)
	}
	out := got[0]
	type row struct {
		id   string
		role Role
		idx  int
		par  int // -1 none
	}
	var rows []row
	for _, l := range out.Legs {
		p := -1
		if l.Parent != nil {
			p = *l.Parent
		}
		rows = append(rows, row{l.EntityID, l.Role, l.Index, p})
	}
	want := []row{{"a", RoleMain, 0, -1}, {"b", RoleBackup, 1, 0}, {"c", RoleBackup, 2, 0}, {"m", RoleMerged, 0, -1}, {"mb", RoleBackup, 1, 3}, {"x", RoleAlternate, 1, -1}}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("out legs %v\nwant %v", rows, want)
	}
	if out.Legs[0].Name != "Alt 0" || out.Legs[0].State != "Active" || out.Legs[3].Active != nil || *out.Legs[2].AlternateID != 0 || *out.Legs[5].AlternateID != 1 {
		t.Errorf("legs %+v", out.Legs)
	}
	if out.Policy != (Policy{}) {
		t.Errorf("out_alternate without the output service's serviceBackupMode attr has no policy: %+v", out.Policy)
	}
	if got[1].Policy.Mode != "NonRevertive" || len(got[1].Legs) != 2 || got[1].Legs[1].Role != RoleBackup || *got[1].Legs[1].Parent != 0 {
		t.Errorf("svc group %+v", got[1])
	}
}

func TestFromEdgesMainIsNotALegWithoutAnAlternateEntry(t *testing.T) {
	// A routing the device lists in no BulkAlternates entry has no alternateSourceId: it is not a leg. The first
	// alternate then takes the main role, as the adapter does when the routed upstream is not among the entries.
	ents := []EntityRow{feEnt("o", "output_service", nil), feEnt("r", "input_service", nil), feEnt("a", "input_service", nil), feEnt("b", "input_service", nil)}
	edges := []EdgeRow{
		{From: "r", To: "o", Kind: "routes", Attrs: map[string]any{"via": "input"}},
		{From: "a", To: "o", Kind: "alternate", Active: feBool(true), Attrs: map[string]any{"alternateSourceId": 0.0}},
		{From: "b", To: "o", Kind: "alternate", Active: feBool(false), Attrs: map[string]any{"alternateSourceId": 1.0}},
	}
	g := FromEdges(ents, edges, feNow)
	if len(g) != 1 || len(g[0].Legs) != 2 || g[0].Legs[0].EntityID != "a" || g[0].Legs[0].Role != RoleMain || g[0].Legs[1].Role != RoleAlternate {
		t.Errorf("groups %+v", g)
	}
}

func TestFromEdgesMergeGroupsFromAttributes(t *testing.T) {
	ents := []EntityRow{
		feEnt("srt", "source", map[string]any{"inputType": "SRT", "hitlessMerge": "Enabled"}),
		feEnt("srt-off", "source", map[string]any{"inputType": "SRT", "hitlessMerge": "Disabled"}),
		feEnt("x", "source", map[string]any{"inputType": "XGRESS", "hitlessMerge": "SameIP_UDP"}),
		feEnt("x-off", "source", map[string]any{"inputType": "XGRESS", "hitlessMerge": "Disabled"}),
		feEnt("ts", "output_ts", map[string]any{"dualStreaming": "Enabled"}),
		feEnt("ts-off", "output_ts", map[string]any{"dualStreaming": "Disabled"}),
		feEnt("lt", "output_ltts", map[string]any{"dualStreaming": "Enabled"}),
	}
	got := FromEdges(ents, nil, feNow)
	var ids []string
	for _, g := range got {
		ids = append(ids, string(g.Level)+" "+g.OwnerEntityID)
		if g.Selection != SelectionMerge || len(g.Legs) != 2 || g.Legs[1].Sub != "backup_socket" || g.Legs[1].Role != RoleBackup || *g.Legs[1].Parent != 0 ||
			g.Legs[0].Role != RoleMain || g.Legs[0].EntityID != g.OwnerEntityID || g.Legs[1].EntityID != g.OwnerEntityID {
			t.Errorf("group %+v", g)
		}
	}
	want := []string{"input_merge srt", "input_merge x", "out_merge ts"}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("groups %v, want %v", ids, want)
	}
}

func TestFromEdgesIsDeterministicAndSorted(t *testing.T) {
	ents := []EntityRow{feEnt("m2", "source", nil), feEnt("m1", "source", nil), feEnt("b", "source", nil), feEnt("c", "source", nil),
		feEnt("ts", "output_ts", map[string]any{"dualStreaming": "Enabled"})}
	edges := []EdgeRow{
		{From: "m2", To: "c", Kind: "ts_backup", Attrs: map[string]any{"index": 1}},
		{From: "m1", To: "b", Kind: "ts_backup", Attrs: map[string]any{"index": int64(1)}},
	}
	a := FromEdges(ents, edges, feNow)
	b := FromEdges(ents, []EdgeRow{edges[1], edges[0]}, feNow)
	if !reflect.DeepEqual(a, b) {
		t.Error("order of edges changes the result")
	}
	if len(a) != 3 || a[0].OwnerEntityID != "m1" || a[1].OwnerEntityID != "m2" || a[2].Level != LevelOutMerge {
		t.Errorf("order %+v", a)
	}
	for _, g := range a {
		if len(g.Legs) < 2 {
			t.Errorf("group with %d legs", len(g.Legs))
		}
	}
}

// The output service's own serviceBackupMode attribute is the mode of its out_alternate group, and only when the group has a
// backup (alternates alone are program switching). The processing service's mode is its own and never crosses over.
func TestFromEdgesOutputServiceBackupMode(t *testing.T) {
	ents := func(out map[string]any) []EntityRow {
		return []EntityRow{feEnt("o", "output_service", out), feEnt("p", "processing_service", map[string]any{"serviceBackupMode": "NonRevertive"}),
			feEnt("a", "input_service", nil), feEnt("b", "input_service", nil), feEnt("x", "input_service", nil)}
	}
	main := EdgeRow{From: "a", To: "o", Kind: "routes", Active: feBool(true), Attrs: map[string]any{"alternateSourceId": 0.0}}
	backup := EdgeRow{From: "b", To: "o", Kind: "backup", Active: feBool(false), Attrs: map[string]any{"of": "n-a", "alternateSourceId": 0.0}}
	alt := EdgeRow{From: "x", To: "o", Kind: "alternate", Active: feBool(false), Attrs: map[string]any{"alternateSourceId": 1.0}}

	got := FromEdges(ents(map[string]any{"serviceBackupMode": "Revertive"}), []EdgeRow{main, backup}, feNow)
	if len(got) != 1 || got[0].Level != LevelOutAlternate || got[0].Policy.Mode != "Revertive" || got[0].Policy.Activation != "" {
		t.Errorf("with a backup: %+v", got)
	}
	got = FromEdges(ents(map[string]any{"serviceBackupMode": "Revertive"}), []EdgeRow{main, alt}, feNow)
	if len(got) != 1 || got[0].Policy != (Policy{}) {
		t.Errorf("alternates only must have no mode: %+v", got)
	}
	got = FromEdges(ents(nil), []EdgeRow{main, backup}, feNow)
	if len(got) != 1 || got[0].Policy != (Policy{}) {
		t.Errorf("attribute absent: the mode is unknown: %+v", got)
	}
}

// wxyzFixture is the stale-processing shape of 2026-11-17 (WXYZ NET50): the device replaced a transcode twice, the old
// GUIDs of a processing service whose list cannot be read were never forgotten, so three processing services route into the
// one output service, all with alternateSourceId 0. The device's own routing names p3 (attrs.upstreamId of the output
// service). upstream is that attribute; "" leaves it out (an older stored row).
func wxyzFixture(upstream string) ([]EntityRow, []EdgeRow) {
	procAttrs := map[string]any{"family": "linear_transcode", "detailUnavailable": true, "processingType": "Transcoding"}
	osAttrs := map[string]any{"upstreamKind": "processed", "upstreamEntityKind": "processing_service", "outputTsId": "n-ots"}
	if upstream != "" {
		osAttrs["upstreamId"] = upstream
	}
	ents := []EntityRow{
		feEnt("src", "source", nil), feEnt("is", "input_service", nil),
		feEnt("p1", "processing_service", procAttrs), feEnt("p2", "processing_service", procAttrs), feEnt("p3", "processing_service", procAttrs),
		feEnt("ots", "output_ts", nil), feEnt("os", "output_service", osAttrs),
	}
	edges := []EdgeRow{
		{From: "src", To: "is", Kind: "contains"},
		{From: "ots", To: "os", Kind: "contains"},
	}
	for _, p := range []string{"p1", "p2", "p3"} {
		edges = append(edges,
			EdgeRow{From: "is", To: p, Kind: "processes", Active: feBool(true), Attrs: map[string]any{"role": "main", "alternateSourceId": 0.0}},
			EdgeRow{From: p, To: "os", Kind: "routes", Active: feBool(true),
				Attrs: map[string]any{"via": "processed", "role": "main", "alternateSourceId": 0.0, "alternateSourceName": "Alt 0"}})
	}
	return ents, edges
}

// Fixture A. Three stale processing services route into one output service, all with alternateSourceId 0; the output
// service's upstreamId names p3. Before WP3 this gave one out_alternate group (main p1 by sort order, alternates p2 and p3).
// Now a routes edge from a service the device does not route is skipped (rule 1), one root is left, no group.
func TestFromEdgesStaleRoutesAreNotLegs(t *testing.T) {
	ents, edges := wxyzFixture("n-p3")
	if got := FromEdges(ents, edges, feNow); len(got) != 0 {
		t.Fatalf("stale routes edges made groups: %+v", got)
	}
	// Order of the edges does not matter.
	for i, j := 0, len(edges)-1; i < j; i, j = i+1, j-1 {
		edges[i], edges[j] = edges[j], edges[i]
	}
	if got := FromEdges(ents, edges, feNow); len(got) != 0 {
		t.Fatalf("reversed: %+v", got)
	}
}

// The same data without upstreamId (an older row): rule 1 does nothing; rule 2 sees three roots with the same id and gives no
// group at all, rather than a false one.
func TestFromEdgesContradictingIdsGiveNoGroup(t *testing.T) {
	ents, edges := wxyzFixture("")
	if got := FromEdges(ents, edges, feNow); len(got) != 0 {
		t.Fatalf("contradicting ids made groups: %+v", got)
	}
	// Two routes edges with the same id and an upstreamId that names neither: both skipped.
	ents, edges = wxyzFixture("n-gone")
	if got := FromEdges(ents, edges, feNow); len(got) != 0 {
		t.Fatalf("upstream names none of the edges: %+v", got)
	}
	// A real alternate that shares the id with the main is contradicting too (ids are unique per owner).
	ents2 := []EntityRow{feEnt("o", "output_service", map[string]any{"upstreamId": "n-a"}), feEnt("a", "input_service", nil), feEnt("x", "input_service", nil)}
	edges2 := []EdgeRow{
		{From: "a", To: "o", Kind: "routes", Attrs: map[string]any{"alternateSourceId": 0.0}},
		{From: "x", To: "o", Kind: "alternate", Attrs: map[string]any{"alternateSourceId": 0.0}},
	}
	if got := FromEdges(ents2, edges2, feNow); len(got) != 0 {
		t.Fatalf("same id on main and alternate: %+v", got)
	}
}

// A genuine pair is unchanged: the routed leg (id 0, owner's upstreamId names it) and an alternate with id 1. Stale routes
// edges next to them are dropped, the pair stays; the processing service's own input edges are not touched by rule 1.
func TestFromEdgesGenuinePairIsUnchanged(t *testing.T) {
	mk := func(upstream map[string]any, extra ...EdgeRow) []Group {
		ents := []EntityRow{feEnt("o", "output_service", upstream), feEnt("a", "input_service", nil), feEnt("x", "input_service", nil),
			feEnt("old", "input_service", nil)}
		edges := []EdgeRow{
			{From: "x", To: "o", Kind: "alternate", Active: feBool(false), Attrs: map[string]any{"alternateSourceId": 1.0, "alternateSourceName": "Alt 1"}},
			{From: "a", To: "o", Kind: "routes", Active: feBool(true), Attrs: map[string]any{"alternateSourceId": 0.0, "alternateSourceName": "Alt 0", "via": "input"}},
		}
		return FromEdges(ents, append(edges, extra...), feNow)
	}
	base := mk(nil)
	if len(base) != 1 || len(base[0].Legs) != 2 || base[0].Legs[0].EntityID != "a" || base[0].Legs[0].Role != RoleMain ||
		base[0].Legs[1].EntityID != "x" || base[0].Legs[1].Role != RoleAlternate {
		t.Fatalf("owner without attrs: %+v", base)
	}
	if got := mk(map[string]any{"upstreamId": "n-a", "upstreamKind": "input"}); !reflect.DeepEqual(got, base) {
		t.Errorf("matching upstreamId changes the result:\n%+v\n%+v", got, base)
	}
	if got := mk(map[string]any{"upstreamId": "  "}); !reflect.DeepEqual(got, base) {
		t.Errorf("blank upstreamId changes the result:\n%+v\n%+v", got, base)
	}
	stale := EdgeRow{From: "old", To: "o", Kind: "routes", Active: feBool(true), Attrs: map[string]any{"alternateSourceId": 0.0, "via": "input"}}
	if got := mk(map[string]any{"upstreamId": "n-a"}, stale); !reflect.DeepEqual(got, base) {
		t.Errorf("a stale routes edge next to a genuine pair changes the result:\n%+v\n%+v", got, base)
	}
	// The routing moved from a to x: the adapter now writes a routes edge from x (id 1) and an alternate edge from a (id 0); the
	// old routes edge from a is stale and skipped. x is the main, a the alternate.
	ents := []EntityRow{feEnt("o", "output_service", map[string]any{"upstreamId": "n-x"}), feEnt("a", "input_service", nil), feEnt("x", "input_service", nil)}
	edges := []EdgeRow{
		{From: "a", To: "o", Kind: "routes", Active: feBool(true), Attrs: map[string]any{"alternateSourceId": 0.0, "via": "input"}},
		{From: "a", To: "o", Kind: "alternate", Active: feBool(false), Attrs: map[string]any{"alternateSourceId": 0.0}},
		{From: "x", To: "o", Kind: "routes", Active: feBool(true), Attrs: map[string]any{"alternateSourceId": 1.0, "via": "input"}},
	}
	moved := FromEdges(ents, edges, feNow)
	if len(moved) != 1 || len(moved[0].Legs) != 2 || moved[0].Legs[0].EntityID != "x" || moved[0].Legs[0].Role != RoleMain ||
		moved[0].Legs[1].EntityID != "a" || moved[0].Legs[1].Role != RoleAlternate {
		t.Errorf("moved routing: %+v", moved)
	}
}

package discovery

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func ent(kind vdcm.Kind, id, name string) vdcm.Entity {
	return vdcm.Entity{Kind: kind, NativeID: id, Name: name, SwRef: "1-0-" + id + "--",
		Attrs: map[string]any{"interface": "Data1", "port": 50000}}
}

func stored(e vdcm.Entity) StoredEntity {
	return StoredEntity{ID: "db-" + e.NativeID, Ref: e.Ref(), Name: e.Name, SwRef: e.SwRef, Protocol: e.Protocol,
		ContentHash: ContentHash(e), Attrs: e.Attrs}
}

func TestUnchangedInventoryPlansNothing(t *testing.T) {
	a, b := ent(vdcm.KindSource, "1", "a"), ent(vdcm.KindOutputTS, "2", "b")
	plan := PlanEntities([]StoredEntity{stored(a), stored(b)}, vdcm.Inventory{Entities: []vdcm.Entity{a, b}})
	if !plan.Empty() || plan.Unchanged != 2 {
		t.Fatalf("an unchanged inventory must write nothing: %+v", plan)
	}
}

func TestNewAndChangedEntities(t *testing.T) {
	a, b := ent(vdcm.KindSource, "1", "a"), ent(vdcm.KindOutputTS, "2", "b")
	prev := []StoredEntity{stored(a)}
	changed := a
	changed.Name = "renamed"
	changed.Attrs = map[string]any{"interface": "Data1", "port": 50001}
	plan := PlanEntities(prev, vdcm.Inventory{Entities: []vdcm.Entity{changed, b}})
	if len(plan.Add) != 1 || plan.Add[0].Entity.NativeID != "2" {
		t.Fatalf("add: %+v", plan.Add)
	}
	if len(plan.Update) != 1 || plan.Update[0].ID != "db-1" {
		t.Fatalf("update: %+v", plan.Update)
	}
	got := map[string]bool{}
	for _, c := range plan.Update[0].Changes {
		got[c.Field] = true
	}
	if !got["name"] || !got["attrs.port"] || got["attrs.interface"] {
		t.Fatalf("the diff must name exactly the changed fields: %+v", plan.Update[0].Changes)
	}
}

func TestEntityRemovedOnlyAfterTwoSuccessfulDiscoveries(t *testing.T) {
	a := ent(vdcm.KindSource, "1", "a")
	s := stored(a)
	inv := vdcm.Inventory{} // the entity is gone

	first := PlanEntities([]StoredEntity{s}, inv)
	if len(first.MarkMissing) != 1 || len(first.Remove) != 0 {
		t.Fatalf("first absence only marks: %+v", first)
	}
	s.MissingCycles = 1
	second := PlanEntities([]StoredEntity{s}, inv)
	if len(second.Remove) != 1 || len(second.MarkMissing) != 0 {
		t.Fatalf("second absence removes: %+v", second)
	}
}

func TestReappearingEntityResetsTheMissingCounter(t *testing.T) {
	a := ent(vdcm.KindSource, "1", "a")
	s := stored(a)
	s.MissingCycles = 1
	plan := PlanEntities([]StoredEntity{s}, vdcm.Inventory{Entities: []vdcm.Entity{a}})
	if len(plan.ResetMissing) != 1 || len(plan.Remove) != 0 {
		t.Fatalf("%+v", plan)
	}
}

func TestRemovedEntityComesBack(t *testing.T) {
	a := ent(vdcm.KindSource, "1", "a")
	s := stored(a)
	s.Removed = true
	plan := PlanEntities([]StoredEntity{s}, vdcm.Inventory{Entities: []vdcm.Entity{a}})
	if len(plan.Update) != 1 || !plan.Update[0].Revived || len(plan.Add) != 0 {
		t.Fatalf("a removed entity that returns is revived under its old id: %+v", plan)
	}
}

func TestFailedKindsAreNeverTouched(t *testing.T) {
	proc := ent(vdcm.KindProcessingService, "p", "proc")
	src := ent(vdcm.KindSource, "s", "src")
	prev := []StoredEntity{stored(proc), stored(src)}
	prev[0].MissingCycles = 5 // would be removed if the list had been read
	inv := vdcm.Inventory{FailedKinds: []vdcm.Kind{vdcm.KindProcessingService}}
	plan := PlanEntities(prev, inv)
	for _, r := range plan.Remove {
		if r.Ref.Kind == vdcm.KindProcessingService {
			t.Fatal("an entity of a failed kind was removed")
		}
	}
	for _, id := range plan.MarkMissing {
		if id == "db-p" {
			t.Fatal("an entity of a failed kind was marked missing")
		}
	}
	if len(plan.Remove) != 0 && plan.Remove[0].Ref.Kind != vdcm.KindSource {
		t.Fatalf("%+v", plan.Remove)
	}
}

func TestHashIsStableAndSensitive(t *testing.T) {
	a := ent(vdcm.KindSource, "1", "a")
	b := ent(vdcm.KindSource, "1", "a")
	b.Raw = []byte(`{"anything":"else"}`) // the raw payload does not take part
	if ContentHash(a) != ContentHash(b) {
		t.Fatal("the hash must ignore Raw")
	}
	a.Keys = []vdcm.Key{{Type: vdcm.KeyUDP, Value: "udp:1:2"}, {Type: vdcm.KeyChannelID, Value: "x"}}
	b.Keys = []vdcm.Key{{Type: vdcm.KeyChannelID, Value: "x"}, {Type: vdcm.KeyUDP, Value: "udp:1:2"}}
	if ContentHash(a) != ContentHash(b) {
		t.Fatal("key order must not matter")
	}
	b.Keys[0].Value = "y"
	if ContentHash(a) == ContentHash(b) {
		t.Fatal("a changed key must change the hash")
	}
	c := ent(vdcm.KindSource, "1", "a")
	d := ent(vdcm.KindSource, "1", "a")
	d.Attrs["port"] = 50001
	if ContentHash(c) == ContentHash(d) {
		t.Fatal("a changed attribute must change the hash")
	}
}

func ref(k vdcm.Kind, id string) vdcm.Ref { return vdcm.Ref{Kind: k, NativeID: id} }

func TestEdgePlan(t *testing.T) {
	yes, no := true, false
	s, is, ots := ref(vdcm.KindSource, "s"), ref(vdcm.KindInputService, "i"), ref(vdcm.KindOutputTS, "o")
	known := map[vdcm.Ref]bool{s: true, is: true, ots: true}
	prev := []StoredEdge{
		{From: s, To: is, Kind: vdcm.EdgeContains},
		{From: is, To: ots, Kind: vdcm.EdgeRoutes, Active: &yes},
		{From: s, To: ots, Kind: vdcm.EdgeTSRoutes},
	}
	inv := vdcm.Inventory{Edges: []vdcm.Edge{
		{From: s, To: is, Kind: vdcm.EdgeContains},                                // same
		{From: is, To: ots, Kind: vdcm.EdgeRoutes, Active: &no},                   // active flipped
		{From: ots, To: s, Kind: vdcm.EdgePackages},                               // new
		{From: ots, To: ref(vdcm.KindPackager, "ghost"), Kind: vdcm.EdgePackages}, // unknown endpoint: dropped
	}}
	plan := PlanEdges(prev, inv, known, nil)
	if plan.Same != 1 || len(plan.Update) != 1 || len(plan.Add) != 1 || len(plan.Remove) != 1 {
		t.Fatalf("%+v", plan)
	}
	if plan.Remove[0].Kind != vdcm.EdgeTSRoutes {
		t.Fatalf("the vanished edge should be removed: %+v", plan.Remove)
	}
}

func TestEdgesOfFailedKindsAreKept(t *testing.T) {
	is, proc := ref(vdcm.KindInputService, "i"), ref(vdcm.KindProcessingService, "p")
	prev := []StoredEdge{{From: is, To: proc, Kind: vdcm.EdgeProcesses}}
	inv := vdcm.Inventory{FailedKinds: []vdcm.Kind{vdcm.KindProcessingService}}
	if plan := PlanEdges(prev, inv, map[vdcm.Ref]bool{is: true, proc: true}, nil); len(plan.Remove) != 0 {
		t.Fatalf("edges touching a failed kind must survive: %+v", plan.Remove)
	}
}

// swapShape is the lab shape of 2026-11-14: an input service routes to an output service, whose output TS it contains;
// the device then replaces the output by one under new native ids (same names). The old output pair is absent.
func swapShape() (isvc, oldO, oldTS, newO, newTS vdcm.Entity, prev []StoredEntity, prevEdges []StoredEdge, inv vdcm.Inventory) {
	isvc = ent(vdcm.KindInputService, "i", "WXYZ")
	oldO, oldTS = ent(vdcm.KindOutputService, "oA", "WXYZ"), ent(vdcm.KindOutputTS, "tA", "UDP")
	newO, newTS = ent(vdcm.KindOutputService, "oB", "WXYZ"), ent(vdcm.KindOutputTS, "tB", "UDP")
	prev = []StoredEntity{stored(isvc), stored(oldO), stored(oldTS)}
	prevEdges = []StoredEdge{{From: isvc.Ref(), To: oldO.Ref(), Kind: vdcm.EdgeRoutes}, {From: oldTS.Ref(), To: oldO.Ref(), Kind: vdcm.EdgeContains}}
	inv = vdcm.Inventory{Entities: []vdcm.Entity{isvc, newO, newTS}, Edges: []vdcm.Edge{
		{From: isvc.Ref(), To: newO.Ref(), Kind: vdcm.EdgeRoutes}, {From: newTS.Ref(), To: newO.Ref(), Kind: vdcm.EdgeContains}}}
	return
}

func knownAfter(plan EntityPlan, prev []StoredEntity, inv vdcm.Inventory) map[vdcm.Ref]bool {
	known := map[vdcm.Ref]bool{}
	for _, s := range prev { // what Apply keeps in ids: every stored entity that is not removed, then the new ones
		known[s.Ref] = true
	}
	for _, s := range plan.Remove {
		delete(known, s.Ref)
	}
	for _, n := range plan.Add {
		known[n.Entity.Ref()] = true
	}
	return known
}

// Regression (lab, 2026-11-14 19:29): the old output of a replaced pair was only marked missing but lost its edges at
// once, so the still-live entity was an isolated node and the engine made a transient service of it. The grace period of
// RemoveAfterMissing covers the edges: they are kept until the entity is removed.
func TestMarkedMissingEntityKeepsItsEdges(t *testing.T) {
	_, oldO, oldTS, newO, newTS, prev, prevEdges, inv := swapShape()
	plan := PlanEntities(prev, inv)
	if len(plan.MarkMissing) != 2 || len(plan.Remove) != 0 {
		t.Fatalf("the first absence only marks: %+v", plan)
	}
	held := MarkedMissingRefs(prev, plan)
	if len(held) != 2 || !held[oldO.Ref()] || !held[oldTS.Ref()] {
		t.Fatalf("the marked entities are the old output pair: %v", held)
	}
	ep := PlanEdges(prevEdges, inv, knownAfter(plan, prev, inv), held)
	if len(ep.Remove) != 0 {
		t.Fatalf("a marked-missing entity keeps its edges until it is removed: %+v", ep.Remove)
	}
	if len(ep.Add) != 2 {
		t.Fatalf("the new output's edges are added as ever: %+v", ep.Add)
	}
	for _, e := range ep.Add {
		if e.To != newO.Ref() {
			t.Fatalf("%+v (twin %v)", e, newTS.Ref())
		}
	}
}

func TestRemovedEntityLosesItsEdges(t *testing.T) {
	_, oldO, oldTS, _, _, prev, prevEdges, inv := swapShape()
	for i := range prev {
		if prev[i].Ref == oldO.Ref() || prev[i].Ref == oldTS.Ref() {
			prev[i].MissingCycles = 1
		}
	}
	plan := PlanEntities(prev, inv)
	if len(plan.Remove) != 2 || len(plan.MarkMissing) != 0 {
		t.Fatalf("the second absence removes: %+v", plan)
	}
	held := MarkedMissingRefs(prev, plan)
	if len(held) != 0 {
		t.Fatalf("a removed entity is not held: %v", held)
	}
	// Apply deletes the edges of a removed entity with it; the plan must not keep them in its own right either.
	ep := PlanEdges(prevEdges, inv, knownAfter(plan, prev, inv), held)
	if len(ep.Remove) != 2 {
		t.Fatalf("nothing keeps the edges of a removed entity: %+v", ep.Remove)
	}
}

func TestVanishedEdgeOfPresentEntitiesIsRemovedAtOnce(t *testing.T) {
	// A is absent (only marked missing); B and C are present and their edge is no longer reported.
	a, b, c := ent(vdcm.KindOutputService, "a", "A"), ent(vdcm.KindInputService, "b", "B"), ent(vdcm.KindOutputTS, "c", "C")
	prev := []StoredEntity{stored(a), stored(b), stored(c)}
	prevEdges := []StoredEdge{
		{From: b.Ref(), To: a.Ref(), Kind: vdcm.EdgeRoutes},
		{From: c.Ref(), To: a.Ref(), Kind: vdcm.EdgeContains},
		{From: b.Ref(), To: c.Ref(), Kind: vdcm.EdgeProcesses},
	}
	inv := vdcm.Inventory{Entities: []vdcm.Entity{b, c}}
	plan := PlanEntities(prev, inv)
	held := MarkedMissingRefs(prev, plan)
	ep := PlanEdges(prevEdges, inv, knownAfter(plan, prev, inv), held)
	if len(ep.Remove) != 1 || ep.Remove[0].From != b.Ref() || ep.Remove[0].To != c.Ref() {
		t.Fatalf("only the edge between the present entities goes at once: %+v", ep.Remove)
	}
}

func TestRevivedEntityEdgesFollowTheInventory(t *testing.T) {
	// The old output was marked missing last cycle (MissingCycles 1) and is reported again now: it is no longer held,
	// so an edge it lost while it was away is removed, one it still has stays.
	isvc, oldO, oldTS, _, _, prev, prevEdges, _ := swapShape()
	for i := range prev {
		if prev[i].Ref == oldO.Ref() || prev[i].Ref == oldTS.Ref() {
			prev[i].MissingCycles = 1
		}
	}
	inv := vdcm.Inventory{Entities: []vdcm.Entity{isvc, oldO, oldTS},
		Edges: []vdcm.Edge{{From: oldTS.Ref(), To: oldO.Ref(), Kind: vdcm.EdgeContains}}} // the routes edge did not come back
	plan := PlanEntities(prev, inv)
	if len(plan.MarkMissing) != 0 || len(plan.ResetMissing) != 2 {
		t.Fatalf("the entities are back: %+v", plan)
	}
	held := MarkedMissingRefs(prev, plan)
	if len(held) != 0 {
		t.Fatalf("a returned entity is not held: %v", held)
	}
	ep := PlanEdges(prevEdges, inv, knownAfter(plan, prev, inv), held)
	if ep.Same != 1 || len(ep.Remove) != 1 || ep.Remove[0].Kind != vdcm.EdgeRoutes {
		t.Fatalf("%+v", ep)
	}
}

func TestEdgeOfAHeldEntityIsStillUpdatedWhenReported(t *testing.T) {
	// The snapshot repeats an edge whose endpoint is held (the entity itself is not in the list): the edge takes the
	// new attributes as any reported edge does, and an edge the snapshot does not repeat is kept.
	yes, no := true, false
	s, is, ots := ref(vdcm.KindSource, "s"), ref(vdcm.KindInputService, "i"), ref(vdcm.KindOutputTS, "o")
	known := map[vdcm.Ref]bool{s: true, is: true, ots: true}
	held := map[vdcm.Ref]bool{ots: true}
	prev := []StoredEdge{
		{From: is, To: ots, Kind: vdcm.EdgeRoutes, Active: &yes},
		{From: s, To: ots, Kind: vdcm.EdgeTSRoutes},
		{From: s, To: is, Kind: vdcm.EdgeContains},
	}
	inv := vdcm.Inventory{Edges: []vdcm.Edge{{From: is, To: ots, Kind: vdcm.EdgeRoutes, Active: &no}}}
	ep := PlanEdges(prev, inv, known, held)
	if len(ep.Update) != 1 || ep.Update[0].Kind != vdcm.EdgeRoutes {
		t.Fatalf("a reported edge of a held entity is updated: %+v", ep)
	}
	if len(ep.Remove) != 1 || ep.Remove[0].Kind != vdcm.EdgeContains {
		t.Fatalf("held edges are kept, the vanished edge of two present entities is not: %+v", ep.Remove)
	}
}

func TestEntitiesOfAFailedFamilyAreNeverTouched(t *testing.T) {
	dec := ent(vdcm.KindProcessingService, "d", "decoder")
	dec.Attrs = map[string]any{"family": "decode"}
	abr := ent(vdcm.KindProcessingService, "a", "abr")
	abr.Attrs = map[string]any{"family": "abr"}
	prev := []StoredEntity{stored(dec), stored(abr)}
	prev[0].MissingCycles, prev[1].MissingCycles = 5, 5
	// The DecodeServices list answered 403, the others were read and show no ABR service any more.
	plan := PlanEntities(prev, vdcm.Inventory{FailedFamilies: []string{"decode"}})
	if len(plan.Remove) != 1 || plan.Remove[0].Ref.NativeID != "a" {
		t.Fatalf("only the ABR service (family read successfully) may be removed: %+v", plan.Remove)
	}
	if len(plan.MarkMissing) != 0 {
		t.Fatalf("%+v", plan.MarkMissing)
	}
}

// srtOut is an SRT listener output with or without the derived endpoint.
func srtOut(port int, withEndpoint bool) vdcm.Entity {
	e := ent(vdcm.KindOutputTS, "o1", "SRT :26001")
	e.Protocol = "SRT"
	e.Attrs = map[string]any{"mode": "Listener", "receptionPort": port, "metricTS": ":26001"}
	if withEndpoint {
		e.Attrs["netEndpoint"] = map[string]any{"mode": "listener", "port": port}
		e.Attrs["netAddress"] = ":" + itoa(port)
	}
	return e
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// The first inventory after the release that adds the endpoint rewrites every SRT and RIST entity. That is an update of
// the stored entity (the path is recomputed) and not a change of the device: no change is listed and it is Quiet.
func TestDerivedAttrsAreNotAChange(t *testing.T) {
	old, now := srtOut(34003, false), srtOut(34003, true)
	plan := PlanEntities([]StoredEntity{stored(old)}, vdcm.Inventory{Entities: []vdcm.Entity{now}})
	if len(plan.Update) != 1 || plan.Unchanged != 0 {
		t.Fatalf("the stored entity must be updated: %+v", plan)
	}
	u := plan.Update[0]
	if len(u.Changes) != 0 || !u.Quiet || u.Hash == ContentHash(old) {
		t.Fatalf("changes %+v quiet %v: only the derived attributes differ", u.Changes, u.Quiet)
	}
	// and back (a rollback of the release): the same.
	plan = PlanEntities([]StoredEntity{stored(now)}, vdcm.Inventory{Entities: []vdcm.Entity{old}})
	if len(plan.Update) != 1 || len(plan.Update[0].Changes) != 0 || !plan.Update[0].Quiet {
		t.Fatalf("removing the derived attributes: %+v", plan.Update)
	}
}

// A real change lists what the operator changed and not the derived value that follows from it.
func TestChangeOfThePortDoesNotListTheEndpoint(t *testing.T) {
	old, now := srtOut(34003, true), srtOut(34004, true)
	plan := PlanEntities([]StoredEntity{stored(old)}, vdcm.Inventory{Entities: []vdcm.Entity{now}})
	if len(plan.Update) != 1 || plan.Update[0].Quiet {
		t.Fatalf("%+v", plan.Update)
	}
	var fields []string
	for _, c := range plan.Update[0].Changes {
		fields = append(fields, c.Field)
	}
	if len(fields) != 1 || fields[0] != "attrs.receptionPort" {
		t.Fatalf("changes %v, want only attrs.receptionPort", fields)
	}
	// A name change that arrives together with the endpoint is a change, not quiet.
	renamed := srtOut(34003, true)
	renamed.Name = "renamed"
	plan = PlanEntities([]StoredEntity{stored(srtOut(34003, false))}, vdcm.Inventory{Entities: []vdcm.Entity{renamed}})
	if len(plan.Update) != 1 || plan.Update[0].Quiet || len(plan.Update[0].Changes) != 1 || plan.Update[0].Changes[0].Field != "name" {
		t.Fatalf("%+v", plan.Update)
	}
}

// An update that changes a correlation key and nothing derived is as loud as it always was.
func TestKeyOnlyUpdateIsNotQuiet(t *testing.T) {
	old, now := srtOut(34003, true), srtOut(34003, true)
	now.Keys = []vdcm.Key{{Type: vdcm.KeySRT, Value: "srt:10.0.0.9:34003", Direction: vdcm.DirOut}}
	plan := PlanEntities([]StoredEntity{stored(old)}, vdcm.Inventory{Entities: []vdcm.Entity{now}})
	if len(plan.Update) != 1 || plan.Update[0].Quiet {
		t.Fatalf("%+v", plan.Update)
	}
}

// procEnt is a processing service of the given family (Attrs["family"], as the adapter writes it).
func procEnt(id, family string) vdcm.Entity {
	e := ent(vdcm.KindProcessingService, id, "WXYZ NET50")
	e.Attrs = map[string]any{"family": family, "processingType": "Transcoding", "detailUnavailable": true}
	return e
}

// replacedTranscode is fixture B of an internal note that is not part of this repository: the device replaced its transcode p1 by
// p2 (a new GUID), the list of processing services fails (500), BulkAlternates, read in full, names only p2.
func replacedTranscode(family string) (p1, p2 vdcm.Entity, prev []StoredEntity, prevEdges []StoredEdge, inv vdcm.Inventory) {
	is, os, ots := ent(vdcm.KindInputService, "is", "WXYZ NET50"), ent(vdcm.KindOutputService, "os", "WXYZ NET50 SRT"), ent(vdcm.KindOutputTS, "ots", "SRT")
	p1, p2 = procEnt("p1", family), procEnt("p2", family)
	prev = []StoredEntity{stored(is), stored(p1), stored(p2), stored(os), stored(ots)}
	prevEdges = []StoredEdge{
		{From: is.Ref(), To: p1.Ref(), Kind: vdcm.EdgeProcesses}, {From: p1.Ref(), To: os.Ref(), Kind: vdcm.EdgeRoutes},
		{From: is.Ref(), To: p2.Ref(), Kind: vdcm.EdgeProcesses}, {From: p2.Ref(), To: os.Ref(), Kind: vdcm.EdgeRoutes},
		{From: ots.Ref(), To: os.Ref(), Kind: vdcm.EdgeContains}}
	inv = vdcm.Inventory{
		Entities: []vdcm.Entity{is, p2, os, ots},
		Edges: []vdcm.Edge{{From: is.Ref(), To: p2.Ref(), Kind: vdcm.EdgeProcesses}, {From: p2.Ref(), To: os.Ref(), Kind: vdcm.EdgeRoutes},
			{From: ots.Ref(), To: os.Ref(), Kind: vdcm.EdgeContains}},
		ProcessingCensus: map[string]bool{"p2": true}}
	return
}

// The lab case (WXYZ NET50 on xCoder-03): the processing list fails, but BulkAlternates, read in full, no longer names the old
// GUID. It follows the normal grace: marked missing at the first absence (edges held), removed at the second.
func TestCensusAgesOutAStaleProcessingServiceUnderAFailedKind(t *testing.T) {
	_, _, prev, prevEdges, inv := replacedTranscode("linear_transcode")
	inv.FailedKinds = []vdcm.Kind{vdcm.KindProcessingService}
	first := PlanEntities(prev, inv)
	if len(first.MarkMissing) != 1 || first.MarkMissing[0] != "db-p1" || len(first.Remove) != 0 || len(first.Add) != 0 {
		t.Fatalf("first absence only marks the stale service: %+v", first)
	}
	held := MarkedMissingRefs(prev, first)
	ep := PlanEdges(prevEdges, inv, knownAfter(first, prev, inv), held)
	if len(ep.Remove) != 0 {
		t.Fatalf("the stale service keeps its edges during the grace: %+v", ep.Remove)
	}
	prev[1].MissingCycles = 1
	second := PlanEntities(prev, inv)
	if len(second.Remove) != 1 || second.Remove[0].Ref.NativeID != "p1" || len(second.MarkMissing) != 0 || len(second.Add) != 0 {
		t.Fatalf("second absence removes the stale service: %+v", second)
	}
}

func TestCensusAgesOutAStaleProcessingServiceOfAFailedFamily(t *testing.T) {
	_, _, prev, _, inv := replacedTranscode("linear_transcode")
	inv.FailedFamilies = []string{"linear_transcode"} // the shared kind itself is not in FailedKinds
	first := PlanEntities(prev, inv)
	if len(first.MarkMissing) != 1 || first.MarkMissing[0] != "db-p1" || len(first.Remove) != 0 {
		t.Fatalf("%+v", first)
	}
	prev[1].MissingCycles = 1
	if second := PlanEntities(prev, inv); len(second.Remove) != 1 || second.Remove[0].Ref.NativeID != "p1" {
		t.Fatalf("%+v", second)
	}
}

// Without a census (nil: the list failed, was partly read or empty) nothing is concluded, exactly as before.
func TestNoCensusLeavesAFailedKindAlone(t *testing.T) {
	_, _, prev, _, inv := replacedTranscode("linear_transcode")
	inv.ProcessingCensus = nil
	for _, c := range []vdcm.Inventory{
		{Entities: inv.Entities, FailedKinds: []vdcm.Kind{vdcm.KindProcessingService}},
		{Entities: inv.Entities, FailedFamilies: []string{"linear_transcode"}},
	} {
		prev[1].MissingCycles = 5
		if plan := PlanEntities(prev, c); len(plan.Remove) != 0 || len(plan.MarkMissing) != 0 {
			t.Fatalf("no census, no conclusion: %+v", plan)
		}
	}
}

// A processing service that the census lists is never touched, present in the snapshot's entities or not.
func TestCensusKeepsAListedProcessingService(t *testing.T) {
	_, _, prev, _, inv := replacedTranscode("linear_transcode")
	inv.FailedKinds = []vdcm.Kind{vdcm.KindProcessingService}
	inv.ProcessingCensus = map[string]bool{"p1": true, "p2": true}
	prev[1].MissingCycles = 5
	if plan := PlanEntities(prev, inv); len(plan.Remove) != 0 || len(plan.MarkMissing) != 0 {
		t.Fatalf("a service the device lists is not absent: %+v", plan)
	}
}

// The census says something about processing services only: an output service that is absent while its list failed is not touched.
func TestCensusDoesNotTouchOtherKinds(t *testing.T) {
	_, _, prev, _, inv := replacedTranscode("linear_transcode")
	inv.FailedKinds = []vdcm.Kind{vdcm.KindProcessingService, vdcm.KindOutputService, vdcm.KindInputService}
	inv.Entities = []vdcm.Entity{inv.Entities[1]} // only p2 left: is, os, ots absent
	for i := range prev {
		prev[i].MissingCycles = 5
	}
	plan := PlanEntities(prev, inv)
	for _, s := range plan.Remove {
		if s.Ref.Kind == vdcm.KindOutputService || s.Ref.Kind == vdcm.KindInputService {
			t.Fatalf("an entity of a failed non-processing kind was removed: %+v", plan.Remove)
		}
	}
	for _, id := range plan.MarkMissing {
		if id == "db-os" || id == "db-is" {
			t.Fatalf("an entity of a failed non-processing kind was marked missing: %v", plan.MarkMissing)
		}
	}
}

// The first release restricts the census rule to the linear transcode, linear encode and ABR families: a stale decode service
// (and an ABR encode one, or one of unknown family) under a census is still never touched while its list failed.
func TestCensusRuleIsRestrictedToItsFamilies(t *testing.T) {
	for _, tc := range []struct {
		family string
		aged   bool
	}{
		{"linear_transcode", true}, {"linear_encode", true}, {"abr", true},
		{"decode", false}, {"abr_encode", false}, {"", false},
	} {
		cases := []vdcm.Inventory{{FailedKinds: []vdcm.Kind{vdcm.KindProcessingService}}}
		if tc.family != "" { // an unnamed family cannot be reported as failed
			cases = append(cases, vdcm.Inventory{FailedFamilies: []string{tc.family}})
		}
		for _, failed := range cases {
			_, _, prev, _, inv := replacedTranscode(tc.family)
			prev[1].MissingCycles = 1
			failed.Entities, failed.ProcessingCensus = inv.Entities, inv.ProcessingCensus
			plan := PlanEntities(prev, failed)
			if tc.aged {
				if len(plan.Remove) != 1 || plan.Remove[0].Ref.NativeID != "p1" {
					t.Fatalf("family %q: the stale service must age out: %+v", tc.family, plan)
				}
			} else if len(plan.Remove) != 0 || len(plan.MarkMissing) != 0 {
				t.Fatalf("family %q: a stale service outside the census families must not be touched: %+v", tc.family, plan)
			}
		}
	}
}

// With the list read successfully the census changes nothing: the normal rule already ages the service out.
func TestCensusIsHarmlessWhenTheListWasRead(t *testing.T) {
	_, _, prev, _, inv := replacedTranscode("decode")
	if plan := PlanEntities(prev, inv); len(plan.MarkMissing) != 1 || len(plan.Remove) != 0 {
		t.Fatalf("%+v", plan)
	}
}

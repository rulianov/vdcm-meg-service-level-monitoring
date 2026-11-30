//go:build integration

package correlation

import (
	"reflect"
	"sort"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Regression (lab, 2026-11-14 19:29): an output service that a device replaced (new native ids, same name and
// destination) was marked missing, but its edges were deleted at once, so the still-live entity was an isolated node and
// the engine made a one-member service of it; the Syncer retired it a discovery later (129 such services in three days).
// The grace of discovery.RemoveAfterMissing now covers the edges: an entity that is only marked missing keeps them until
// it is removed. These tests run the whole pipeline, as the monitor does (Apply, Syncer, engine), on the lab shape: a
// service across two devices (the Source device sends the programme, xCoder 01 takes it) with two outputs on xCoder 01,
// an SRT one that never changes and the UDP one of the case.

// edgeGraceXC is xCoder 01: the input TS feeds the input service WXYZ; the SRT output (OS, TS) is stable; the UDP output
// has the native ids of generation gen (the device re-creates it when its interface is changed). withUDP false leaves it out.
func edgeGraceXC(r *rig, gen string, withUDP bool) labInv {
	srcE := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "XS", Name: "in WXYZ", Protocol: "UDP", Attrs: map[string]any{},
		Keys: uk(vdcm.DirIn, r.group(5), "")}
	isvc := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "XI", Name: "WXYZ", Attrs: map[string]any{"serviceId": 1, "sourceId": "XS", "serviceSystemName": "WXYZ"}}
	oS := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "OS", Name: "WXYZ", Attrs: map[string]any{"sid": 1}}
	tS := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "TS", Name: "SRT :26000", Protocol: "SRT", Attrs: map[string]any{}}
	inv := labInv{
		es: []vdcm.Entity{srcE, isvc, oS, tS},
		ed: []vdcm.Edge{{From: srcE.Ref(), To: isvc.Ref(), Kind: vdcm.EdgeContains},
			{From: isvc.Ref(), To: oS.Ref(), Kind: vdcm.EdgeRoutes}, {From: tS.Ref(), To: oS.Ref(), Kind: vdcm.EdgeContains}},
	}
	if withUDP {
		oU := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "OU" + gen, Name: "WXYZ", Attrs: map[string]any{"sid": 1, "interface": "Data" + gen}}
		tU := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "TU" + gen, Name: "UDP 192.168.1.9:49410", Protocol: "UDP", Attrs: map[string]any{"interface": "Data" + gen},
			Keys: uk(vdcm.DirOut, "192.168.1.9", "10.0.0.2")}
		inv.es = append(inv.es, oU, tU)
		inv.ed = append(inv.ed, vdcm.Edge{From: isvc.Ref(), To: oU.Ref(), Kind: vdcm.EdgeRoutes}, vdcm.Edge{From: tU.Ref(), To: oU.Ref(), Kind: vdcm.EdgeContains})
	}
	return inv
}

// edgeGraceFixture is the settled lab shape with the operator's data on the service that holds xCoder 01's input service.
type edgeGraceFixture struct {
	r      *rig
	src    labInv
	parent string            // the service that holds the whole programme
	live   map[string]string // live services of the two devices before the change
	tags   []string
	mask   string
	win    string
	sil    string
}

func newEdgeGraceFixture(t *testing.T) *edgeGraceFixture {
	t.Helper()
	r := newRig(t).groupsRig()
	f := &edgeGraceFixture{r: r}
	chainInv(&f.src, "W", "WXYZ", 1, uk(vdcm.DirOut, r.group(5), "10.0.0.1"))
	xc := edgeGraceXC(r, "3", true)
	r.cycle(f.src, xc)
	r.cycle(f.src, xc)
	f.parent = r.holder("xc", "XI")
	f.live = r.liveServices()
	if len(f.live) != 1 || f.parent == "" || r.holder("src", "OW") != f.parent || r.holder("xc", "OU3") != f.parent || r.holder("xc", "OS") != f.parent {
		t.Fatalf("the programme is not one service holding both outputs:\n%s", r.trace())
	}
	// The operator's work on that service: a tag, a mask, a maintenance window and a silence.
	if err := r.pool.QueryRow(r.ctx, `UPDATE service SET tags = ARRAY['vip'] WHERE id=$1::uuid RETURNING tags`, f.parent).Scan(&f.tags); err != nil {
		t.Fatal(err)
	}
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO alarm_mask (scope_kind, service_id, alarm_name, reason, created_by) VALUES ('service', $1::uuid, 'x', 'test', 't') RETURNING id::text`, f.parent).Scan(&f.mask); err != nil {
		t.Fatal(err)
	}
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO maintenance_window (scope, starts_at, ends_at, created_by) VALUES (jsonb_build_object('serviceIds', jsonb_build_array($1::text)), now() - interval '1 day', now() + interval '1 day', 't') RETURNING id::text`, f.parent).Scan(&f.win); err != nil {
		t.Fatal(err)
	}
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO silence (matcher, ends_at, created_by) VALUES (jsonb_build_object('serviceId', $1::text), now() + interval '1 day', 't') RETURNING id::text`, f.parent).Scan(&f.sil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM alarm_mask WHERE id=$1::uuid`, f.mask)
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM maintenance_window WHERE id=$1::uuid`, f.win)
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM silence WHERE id=$1::uuid`, f.sil)
	})
	return f
}

// cycle runs one inventory of xCoder 01 (the Source device is unchanged) and fails when anything was created or retired.
func (f *edgeGraceFixture) cycle(t *testing.T, step string, xc labInv) {
	t.Helper()
	created, retired := f.r.cycle(f.src, xc)
	if created != 0 || retired != 0 {
		t.Fatalf("%s: created %d and retired %d services:\n%s", step, created, retired, f.r.trace())
	}
	f.same(t, step)
}

// same checks what must never move: the set of live services, the parent's tags, and the operator's mask, window and
// silence, all still on the parent.
func (f *edgeGraceFixture) same(t *testing.T, step string) {
	t.Helper()
	r := f.r
	if got := r.liveServices(); !reflect.DeepEqual(got, f.live) {
		t.Fatalf("%s: live services %v, were %v", step, got, f.live)
	}
	var tags []string
	var retired bool
	if err := r.pool.QueryRow(r.ctx, `SELECT tags, retired_at IS NOT NULL FROM service WHERE id=$1::uuid`, f.parent).Scan(&tags, &retired); err != nil {
		t.Fatal(err)
	}
	if retired || !reflect.DeepEqual(tags, f.tags) {
		t.Fatalf("%s: the parent's tags %v retired=%v, were %v", step, tags, retired, f.tags)
	}
	for _, q := range []struct{ what, sql, id string }{
		{"mask", `SELECT service_id::text FROM alarm_mask WHERE id=$1::uuid`, f.mask},
		{"window", `SELECT scope->'serviceIds'->>0 FROM maintenance_window WHERE id=$1::uuid`, f.win},
		{"silence", `SELECT matcher->>'serviceId' FROM silence WHERE id=$1::uuid`, f.sil},
	} {
		var on string
		if err := r.pool.QueryRow(r.ctx, q.sql, q.id).Scan(&on); err != nil {
			t.Fatal(err)
		}
		if on != f.parent {
			t.Fatalf("%s: the %s is on %s, not on the parent %s", step, q.what, on, f.parent)
		}
	}
}

func (f *edgeGraceFixture) members(t *testing.T) (n int) {
	t.Helper()
	return f.r.count(`SELECT count(*) FROM service_member WHERE service_id=$1::uuid`, f.parent)
}

// liveEntities lists the native ids of the live entities of xCoder 01, sorted.
func (f *edgeGraceFixture) liveEntities(t *testing.T) []string {
	t.Helper()
	rows, err := f.r.pool.Query(f.r.ctx, `SELECT native_id FROM entity WHERE vdcm_id=$1::uuid AND removed_at IS NULL ORDER BY native_id`, f.r.ids["xc"])
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// edgesOf counts the stored edges that touch the entities of xCoder 01 with these native ids.
func (f *edgeGraceFixture) edgesOf(t *testing.T, natives ...string) int {
	t.Helper()
	return f.r.count(`SELECT count(*) FROM entity_edge d JOIN entity a ON a.id=d.from_entity JOIN entity b ON b.id=d.to_entity
		WHERE a.vdcm_id=$1::uuid AND (a.native_id = ANY($2) OR b.native_id = ANY($2))`, f.r.ids["xc"], natives)
}

// The device replaces the UDP output by one with new native ids. The old pair is absent for two discoveries: it is only
// marked missing in the first, keeping its edges, so it stays in the programme's service next to its twin; the second
// removes it with its edges. No service is created or retired.
func TestSwappedOutputCreatesNoTransientService(t *testing.T) {
	f := newEdgeGraceFixture(t)
	before := f.members(t)
	swapped := edgeGraceXC(f.r, "2", true)

	f.cycle(t, "first discovery after the swap", swapped)
	if got := f.members(t); got != before+2 {
		t.Fatalf("grace cycle: the parent holds %d members, want the old pair and its twin: %d", got, before+2)
	}
	if f.r.holder("xc", "OU3") != f.parent || f.r.holder("xc", "OU2") != f.parent || f.r.holder("xc", "TU3") != f.parent || f.r.holder("xc", "TU2") != f.parent {
		t.Fatalf("grace cycle: both twins belong to the programme's service:\n%s", f.r.trace())
	}
	if n := f.edgesOf(t, "OU3", "TU3"); n != 2 {
		t.Fatalf("grace cycle: the marked-missing output keeps its two edges: %d", n)
	}

	f.cycle(t, "second discovery after the swap", swapped)
	if got := f.members(t); got != before {
		t.Fatalf("after the removal the parent holds %d members, want %d", got, before)
	}
	if n := f.edgesOf(t, "OU3", "TU3"); n != 0 {
		t.Fatalf("the removed output's edges went with it: %d", n)
	}
	if f.r.holder("xc", "OU3") != "" || f.r.holder("xc", "OU2") != f.parent {
		t.Fatalf("the old output is gone, the new one stays:\n%s", f.r.trace())
	}

	f.cycle(t, "third discovery after the swap", swapped)
	if got, want := f.liveEntities(t), []string{"OS", "OU2", "TS", "TU2", "XI", "XS"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("live entities of xCoder 01: %v, want exactly the new set %v", got, want)
	}
	if got := f.members(t); got != before {
		t.Fatalf("the parent holds %d members, want %d", got, before)
	}
}

// One poll omits the UDP output (a list that was read without an error but did not have it); the next has it again. The
// output keeps its edges and its place in the service throughout, and is not removed.
func TestOnePollOmissionOfAnOutputCreatesNoTransientService(t *testing.T) {
	f := newEdgeGraceFixture(t)
	before := f.members(t)
	edges := f.edgesOf(t, "OU3", "TU3")
	if edges != 2 {
		t.Fatalf("edges of the UDP output before: %d", edges)
	}
	var entityIDs string
	idsQ := `SELECT string_agg(id::text, ',' ORDER BY id) FROM entity WHERE vdcm_id=$1::uuid AND removed_at IS NULL`
	if err := f.r.pool.QueryRow(f.r.ctx, idsQ, f.r.ids["xc"]).Scan(&entityIDs); err != nil {
		t.Fatal(err)
	}

	f.cycle(t, "poll without the output", edgeGraceXC(f.r, "3", false))
	if got := f.members(t); got != before {
		t.Fatalf("omitted for one poll: the parent holds %d members, want %d", got, before)
	}
	if n := f.edgesOf(t, "OU3", "TU3"); n != edges {
		t.Fatalf("omitted for one poll: the output's edges are %d, want %d", n, edges)
	}
	if f.r.holder("xc", "OU3") != f.parent {
		t.Fatalf("omitted for one poll: the output left the service:\n%s", f.r.trace())
	}

	full := edgeGraceXC(f.r, "3", true)
	f.cycle(t, "poll with the output again", full)
	f.cycle(t, "next poll", full)
	if got := f.members(t); got != before {
		t.Fatalf("the parent holds %d members, want %d", got, before)
	}
	if n := f.edgesOf(t, "OU3", "TU3"); n != edges {
		t.Fatalf("the output's edges are %d, want %d", n, edges)
	}
	var now string
	if err := f.r.pool.QueryRow(f.r.ctx, idsQ, f.r.ids["xc"]).Scan(&now); err != nil {
		t.Fatal(err)
	}
	if now != entityIDs {
		t.Fatalf("the entities were not the same rows (removed and revived)")
	}
	if n := f.r.count(`SELECT count(*) FROM entity WHERE vdcm_id=$1::uuid AND missing_cycles > 0`, f.r.ids["xc"]); n != 0 {
		t.Fatalf("%d entities are still counted missing", n)
	}
}

// The UDP output is deleted on the device and nothing replaces it. It stays in the service for the grace cycle, then
// leaves it: the service ends without the deleted output, not as a service of its own.
func TestDeletedOutputLeavesItsServiceAfterTheGraceCycle(t *testing.T) {
	f := newEdgeGraceFixture(t)
	before := f.members(t)
	gone := edgeGraceXC(f.r, "3", false)

	f.cycle(t, "first discovery without the output", gone)
	if got := f.members(t); got != before {
		t.Fatalf("grace cycle: the parent holds %d members, want %d (the output is only marked missing)", got, before)
	}
	if n := f.edgesOf(t, "OU3", "TU3"); n != 2 {
		t.Fatalf("grace cycle: the marked-missing output keeps its two edges: %d", n)
	}

	f.cycle(t, "second discovery without the output", gone)
	if got := f.members(t); got != before-2 {
		t.Fatalf("the parent holds %d members, want %d without the deleted output pair", got, before-2)
	}
	if f.r.holder("xc", "OU3") != "" || f.r.holder("xc", "TU3") != "" || f.r.roleOf(f.parent, "xc", "OU3") != "" {
		t.Fatalf("the deleted output is still in a service:\n%s", f.r.trace())
	}
	if f.r.holder("xc", "OS") != f.parent {
		t.Fatalf("the other output stays:\n%s", f.r.trace())
	}
	if n := f.edgesOf(t, "OU3", "TU3"); n != 0 {
		t.Fatalf("the removed output's edges went with it: %d", n)
	}

	f.cycle(t, "third discovery without the output", gone)
	if got, want := f.liveEntities(t), []string{"OS", "TS", "XI", "XS"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("live entities of xCoder 01: %v, want %v", got, want)
	}
}

// The engine's retirement closes the open state_interval of the service with GREATEST(retirement, from_at), as the
// Syncer's does: an interval that starts after the engine took its time (a health refresh in between) never ends before
// it starts.
func TestEngineStateIntervalCloseNeverEndsBeforeItStarts(t *testing.T) {
	r := newRig(t).groupsRig()
	src, xc := fiestaLab(r, "FIESTA")
	r.applyInv("src", src) // one row per device service, the engine has not joined them yet
	r.applyInv("xc", xc)
	from := r.clk.Now().Add(time.Hour)
	rows, err := r.pool.Query(r.ctx, `SELECT DISTINCT s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text = ANY($1)`, []string{r.ids["src"], r.ids["xc"]})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		r.exec(`INSERT INTO state_interval (subject_type, subject_id, state, from_at) VALUES ('service', $1::uuid, 'OK', $2)`, id, from)
	}
	t.Cleanup(func() {
		r.exec(`DELETE FROM state_interval WHERE subject_type='service' AND subject_id = ANY($1::uuid[])`, ids)
	})
	if res := r.run(); res.ServicesRetired == 0 {
		t.Fatalf("the engine retired nothing: %+v", res)
	}
	if n := r.count(`SELECT count(*) FROM state_interval i JOIN service s ON s.id=i.subject_id WHERE i.subject_id = ANY($1::uuid[]) AND s.retired_at IS NOT NULL`, ids); n == 0 {
		t.Fatal("no retired service among those with an interval")
	}
	if n := r.count(`SELECT count(*) FROM state_interval i JOIN service s ON s.id=i.subject_id WHERE i.subject_id = ANY($1::uuid[]) AND s.retired_at IS NOT NULL
		AND (i.to_at IS NULL OR i.to_at < i.from_at)`, ids); n != 0 {
		t.Fatalf("%d intervals of retired services are open or end before they start", n)
	}
}

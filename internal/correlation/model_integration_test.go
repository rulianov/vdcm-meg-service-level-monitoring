//go:build integration

package correlation

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redstore"
	"vdcm-monitor/internal/service"
)

// lab shape on two devices, as an inventory the discovery applier stores (groups included).
type labInv struct {
	es []vdcm.Entity
	ed []vdcm.Edge
	gs []vdcm.Group
}

func (r *rig) applyInv(name string, inv labInv) {
	r.t.Helper()
	r.clk.Advance(60e9)
	devMu.Lock()
	dev := devInfo[r.ids[name]]
	devMu.Unlock()
	if _, err := r.app.Apply(r.ctx, r.ids[name], vdcm.Inventory{Entities: inv.es, Edges: inv.ed, Groups: inv.gs, GroupsComplete: inv.gs != nil}, dev); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.syn.Sync(r.ctx, r.ids[name]); err != nil {
		r.t.Fatal(err)
	}
}

func chainInv(inv *labInv, id, name string, sid int, out []vdcm.Key) {
	src := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S" + id, Name: "in " + name, Attrs: map[string]any{}}
	isvc := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I" + id, Name: name, Attrs: map[string]any{"serviceId": sid, "sourceId": src.NativeID, "serviceSystemName": name}}
	osvc := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O" + id, Name: name, Attrs: map[string]any{"sid": sid}}
	ots := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T" + id, Name: "out " + name, Keys: out, Attrs: map[string]any{}}
	inv.es = append(inv.es, src, isvc, osvc, ots)
	inv.ed = append(inv.ed,
		vdcm.Edge{From: src.Ref(), To: isvc.Ref(), Kind: vdcm.EdgeContains},
		vdcm.Edge{From: ots.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeContains},
		vdcm.Edge{From: isvc.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeRoutes})
}

func ref(k vdcm.Kind, n string) vdcm.Ref { return vdcm.Ref{Kind: k, NativeID: n} }

// The Gold Plaza on device xc and its senders on device src: main A, TS backup B (Nova), the backup service Jackpot of the
// processing service, Soccer as the alternate of the output service and as a service of its own.
func goldPlazaInv(r *rig) (src, xc labInv) {
	for i, n := range []string{"The Gold Plaza", "Jackpot", "Soccer", "Nova Tournament"} {
		chainInv(&src, string(rune('a'+i)), n, 1, uk(vdcm.DirOut, r.group(40+i), "172.16.1.1"))
	}
	in := func(id, name string, group int, extra map[string]any) vdcm.Entity {
		attrs := map[string]any{}
		for k, v := range extra {
			attrs[k] = v
		}
		return vdcm.Entity{Kind: vdcm.KindSource, NativeID: "X" + id, Name: "in " + name, Keys: uk(vdcm.DirIn, r.group(group), ""), Attrs: attrs}
	}
	is := func(id, name string) vdcm.Entity {
		return vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "XI" + id, Name: name, Attrs: map[string]any{"serviceId": 1, "sourceId": "X" + id, "serviceSystemName": name}}
	}
	a, b, j, s := in("A", "A", 40, nil), in("B", "B", 43, map[string]any{"backupOf": "XA"}), in("J", "J", 41, nil), in("S", "S", 42, nil)
	isA, isJ, isS := is("A", "The Gold Plaza"), is("J", "Jackpot"), is("S", "Soccer")
	proc := vdcm.Entity{Kind: vdcm.KindProcessingService, NativeID: "PGP", Name: "The Gold Plaza", Attrs: map[string]any{}}
	oGP := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "OGP", Name: "The Gold Plaza", Attrs: map[string]any{"sid": 1}}
	tGP := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "TGP", Name: "SRT :26007", Attrs: map[string]any{}}
	oSoc := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "OSOC", Name: "Soccer", Attrs: map[string]any{"sid": 2}}
	tSoc := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "TSOC", Name: "UDP :1", Attrs: map[string]any{}}
	xc.es = []vdcm.Entity{a, b, j, s, isA, isJ, isS, proc, oGP, tGP, oSoc, tSoc}
	e := func(from, to vdcm.Entity, k vdcm.EdgeKind) vdcm.Edge {
		return vdcm.Edge{From: from.Ref(), To: to.Ref(), Kind: k}
	}
	xc.ed = []vdcm.Edge{e(a, isA, vdcm.EdgeContains), e(j, isJ, vdcm.EdgeContains), e(s, isS, vdcm.EdgeContains),
		e(a, b, vdcm.EdgeTSBackup), e(isA, proc, vdcm.EdgeProcesses), e(proc, oGP, vdcm.EdgeRoutes), e(tGP, oGP, vdcm.EdgeContains),
		e(isJ, proc, vdcm.EdgeBackup), e(isS, oGP, vdcm.EdgeAlternate), e(isS, oSoc, vdcm.EdgeRoutes), e(tSoc, oSoc, vdcm.EdgeContains)}
	xc.gs = []vdcm.Group{
		{Owner: a.Ref(), Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect, Legs: []vdcm.GroupLeg{
			{Entity: a.Ref(), RawID: "ra", Role: redgroup.RoleMain, Parent: -1, AlternateID: -1},
			{Entity: b.Ref(), RawID: "rb", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: -1}}},
		{Owner: proc.Ref(), Level: redgroup.LevelSvcAlternate, Selection: redgroup.SelectionSelect, Legs: []vdcm.GroupLeg{
			{Entity: isA.Ref(), RawID: "ria", Role: redgroup.RoleMain, Parent: -1, AlternateID: -1},
			{Entity: isJ.Ref(), RawID: "rij", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: -1}}},
		{Owner: oGP.Ref(), Level: redgroup.LevelOutAlternate, Selection: redgroup.SelectionSelect, Legs: []vdcm.GroupLeg{
			{Entity: proc.Ref(), RawID: "rp", Role: redgroup.RoleMain, Parent: -1, AlternateID: -1},
			{Entity: isS.Ref(), RawID: "ris", Role: redgroup.RoleAlternate, Index: 1, Parent: 0, AlternateID: -1}}},
	}
	return src, xc
}

func (r *rig) relationRows() []string {
	rels, err := service.LoadBackupRelations(r.ctx, r.pool)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, x := range rels {
		var m, b string
		_ = r.pool.QueryRow(r.ctx, `SELECT name FROM service WHERE id::text=$1`, x.MainID).Scan(&m)
		_ = r.pool.QueryRow(r.ctx, `SELECT name FROM service WHERE id::text=$1`, x.BackupID).Scan(&b)
		var ev string
		_ = r.pool.QueryRow(r.ctx, `SELECT vdcm_id::text FROM entity WHERE id::text=$1`, x.MainEntity).Scan(&ev)
		if ev == r.ids["xc"] {
			out = append(out, m+">"+b+":"+x.Kind+":"+x.LegRole)
		}
	}
	sort.Strings(out)
	return out
}

func (r *rig) setModel(m string) {
	r.eng.Model = func(context.Context) string { return m }
	r.syn.Model = r.eng.Model
}

func (r *rig) servicesOn(dev string) map[string][]string { // service name -> devices
	rows, err := r.pool.Query(r.ctx, `SELECT s.name, array_agg(DISTINCT v.name ORDER BY v.name) FROM service s JOIN service_member m ON m.service_id=s.id
		JOIN entity e ON e.id=m.entity_id JOIN vdcm v ON v.id=e.vdcm_id WHERE s.retired_at IS NULL AND s.id IN (
		  SELECT m2.service_id FROM service_member m2 JOIN entity e2 ON e2.id=m2.entity_id WHERE e2.vdcm_id::text=$1) GROUP BY s.id, s.name`, r.ids[dev])
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var n string
		var d []string
		_ = rows.Scan(&n, &d)
		out[n] = d
	}
	return out
}

// Legacy: one wide service. The flip to groups (the stored lump is the legacy result): The Gold Plaza keeps its identity,
// Jackpot and Soccer are created, Nova stays, the legs are legs, the verdicts are stored, the relations are derived by SQL
// and equal the in-memory derivation, and a run with nothing new writes nothing. Back to legacy restores the lump.
func TestEngineGroupsModelSplitsTheGoldPlaza(t *testing.T) {
	r := newRig(t)
	r.device("src", "172.16.1.1")
	r.device("xc", "172.16.2.1")
	src, xc := goldPlazaInv(r)
	r.applyInv("src", src)
	r.applyInv("xc", xc)

	r.setModel("legacy")
	r.run()
	before := r.servicesOn("xc")
	if len(before) != 2 { // the wide service and Nova
		t.Fatalf("legacy services on xc: %v", before)
	}
	var gp string
	if err := r.pool.QueryRow(r.ctx, `SELECT s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text=$1 AND e.native_id='OGP'`, r.ids["xc"]).Scan(&gp); err != nil {
		t.Fatal(err)
	}
	if rows := r.relationRows(); !reflect.DeepEqual(rows, []string{"The Gold Plaza>Nova Tournament:ts_backup:backup"}) {
		t.Fatalf("legacy relations %v", rows)
	}

	r.setModel("groups")
	r.syncAll()
	retiredBefore := r.count(`SELECT count(*) FROM service WHERE retired_at IS NOT NULL AND forwarded_to IS NULL`)
	r.run()
	var still string
	if err := r.pool.QueryRow(r.ctx, `SELECT s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text=$1 AND e.native_id='OGP'`, r.ids["xc"]).Scan(&still); err != nil || still != gp {
		t.Fatalf("The Gold Plaza changed identity: %s -> %s (%v)", gp, still, err)
	}
	after := r.servicesOn("xc")
	for _, n := range []string{"The Gold Plaza", "Jackpot", "Soccer", "Nova Tournament"} {
		if _, ok := after[n]; !ok {
			t.Errorf("no service %q after the flip: %v", n, after)
		}
	}
	if n := r.count(`SELECT count(*) FROM service_member WHERE service_id::text=$1 AND role=$2`, gp, service.RoleLeg); n < 5 {
		t.Errorf("legs in The Gold Plaza: %d", n)
	}
	want := []string{
		"The Gold Plaza>Jackpot:svc_backup:backup",
		"The Gold Plaza>Nova Tournament:ts_backup:backup",
		"The Gold Plaza>Soccer:out_alternate:alternate",
	}
	if rows := r.relationRows(); !reflect.DeepEqual(rows, want) {
		t.Errorf("relations after the flip:\n got %v\nwant %v", rows, want)
	}
	if n := r.count(`SELECT count(*) FROM redundancy_leg WHERE programme='other'`); n < 3 {
		t.Errorf("programme verdicts stored: %d, want Jackpot, Soccer and Nova", n)
	}
	// The in-memory derivation says the same about the stored membership.
	snap, _, err := r.eng.Compute(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	groups := r.groups()
	var svcs []relSvc
	name := map[string]string{}
	stored, err := loadServices(r.ctx, r.pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stored {
		svcs = append(svcs, relSvc{ID: s.ID, Name: s.Name, Members: s.Members})
		name[s.ID] = s.Name
	}
	var mem []string
	for _, x := range deriveRelations(snap.Entities, snap.Edges, groups, svcs) {
		for _, e := range snap.Entities {
			if e.ID == x.MainEntity && e.VDCMID == r.ids["xc"] {
				mem = append(mem, name[x.Main]+">"+name[x.Backup]+":"+x.Kind+":"+x.LegRole)
			}
		}
	}
	sort.Strings(mem)
	if !reflect.DeepEqual(mem, want) {
		t.Errorf("deriveRelations on the stored membership:\n got %v\nwant %v (the SQL says %v)", mem, want, want)
	}

	// The flip retired nobody for good: a service that went away was forwarded to the one that took its place.
	if n := r.count(`SELECT count(*) FROM service WHERE retired_at IS NOT NULL AND forwarded_to IS NULL`); n != retiredBefore {
		t.Errorf("the flip retired %d services without a forward", n-retiredBefore)
	}

	// Steady: nothing is written, forced or not; the Syncers change nothing.
	if res := r.run(); res.Changed() {
		t.Fatalf("second run wrote: %+v", res)
	}
	r.syncAll()
	if res := r.run(); res.Changed() {
		t.Fatalf("run after the syncers wrote: %+v", res)
	}

	// Back to legacy: the lump again, nobody lost.
	r.setModel("legacy")
	r.syncAll()
	r.run()
	r.run()
	if got := r.servicesOn("xc"); len(got) != 2 {
		t.Errorf("after the flip back: %v", got)
	}
	if res := r.run(); res.Changed() {
		t.Errorf("settled legacy wrote: %+v", res)
	}
}

func (r *rig) syncAll() {
	r.t.Helper()
	for _, id := range r.ids {
		if _, err := r.syn.Sync(r.ctx, id); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *rig) groups() []redgroup.Group {
	r.t.Helper()
	gs, err := redstoreLoad(r.ctx, r.pool)
	if err != nil {
		r.t.Fatal(err)
	}
	return gs
}

// Shadow: the legacy result is applied untouched; the groups plan is only recorded, once; an unchanged cycle writes nothing.
func TestEngineShadowModelRecordsAndAppliesLegacy(t *testing.T) {
	r := newRig(t)
	r.device("src", "172.16.1.1")
	r.device("xc", "172.16.2.1")
	src, xc := goldPlazaInv(r)
	r.applyInv("src", src)
	r.applyInv("xc", xc)

	r.setModel("legacy")
	r.run()
	legacy := r.servicesOn("xc")
	shadowRows := func() int { return r.count(`SELECT count(*) FROM redundancy_shadow WHERE subject <> ''`) }
	base := shadowRows()
	cr := r.count(`SELECT count(*) FROM redundancy_shadow WHERE scope='membership' AND change='create' AND subject IN ('Jackpot','Soccer')`)
	ad := r.count(`SELECT count(*) FROM redundancy_shadow WHERE scope='relation' AND change='add'`)

	r.setModel("shadow")
	res := r.run()
	if res.ShadowRecords == 0 || res.Changed() {
		t.Fatalf("shadow run: %+v (records written, no service touched)", res)
	}
	if got := r.servicesOn("xc"); !reflect.DeepEqual(got, legacy) {
		t.Errorf("shadow changed the services: %v vs %v", got, legacy)
	}
	n := shadowRows()
	if n <= base {
		t.Fatalf("no shadow records")
	}
	if c := r.count(`SELECT count(*) FROM redundancy_shadow WHERE scope='membership' AND change='create' AND subject IN ('Jackpot','Soccer')`); c-cr != 2 {
		t.Errorf("create records for Jackpot and Soccer: %d", c-cr)
	}
	if c := r.count(`SELECT count(*) FROM redundancy_shadow WHERE scope='relation' AND change='add'`); c-ad != 2 {
		t.Errorf("relation add records: %d", c-ad)
	}
	// An unchanged cycle (forced, so the fingerprint does not skip it) writes no record.
	if res := r.run(); res.ShadowRecords != 0 || shadowRows() != n {
		t.Errorf("unchanged cycle wrote %d records (%d rows, was %d)", res.ShadowRecords, shadowRows(), n)
	}
}

// A fault of the groups model costs one cycle of the old behaviour: the round still runs, with the legacy model.
func TestEngineGroupsModelFallsBackToLegacy(t *testing.T) {
	r := newRig(t)
	r.device("src", "172.16.1.1")
	r.device("xc", "172.16.2.1")
	src, xc := goldPlazaInv(r)
	r.applyInv("src", src)
	r.applyInv("xc", xc)
	r.setModel("legacy")
	r.run()
	legacy := r.servicesOn("xc")
	retired := r.count(`SELECT count(*) FROM service WHERE retired_at IS NOT NULL`)
	// Break the model: a Limits value that makes the groups run panic is not available, so inject the fault into the
	// computation itself.
	r.eng.inject = func(snap Snapshot) {
		if snap.Model == modelGroups {
			panic("injected")
		}
	}
	r.setModel("groups")
	if _, err := r.eng.RunOnce(r.ctx, true); err != nil {
		t.Fatal(err)
	}
	if got := r.servicesOn("xc"); !reflect.DeepEqual(got, legacy) {
		t.Errorf("the fallback changed the services: %v vs %v", got, legacy)
	}
	if n := r.count(`SELECT count(*) FROM service WHERE retired_at IS NOT NULL`); n != retired {
		t.Errorf("the fallback retired %d services", n-retired)
	}
}

func redstoreLoad(ctx context.Context, q redstore.Queryer) ([]redgroup.Group, error) {
	return redstore.Load(ctx, q, redstore.Filter{})
}

// DryRun writes nothing and says what the groups model would do: The Gold Plaza keeps its service, Jackpot and Soccer are
// created, two relations are added, and nothing is retired without a forward.
func TestDryRunIsReadOnlyAndSaysWhatGroupsWouldDo(t *testing.T) {
	r := newRig(t)
	r.device("src", "172.16.1.1")
	r.device("xc", "172.16.2.1")
	src, xc := goldPlazaInv(r)
	r.applyInv("src", src)
	r.applyInv("xc", xc)
	r.setModel("legacy")
	r.run()
	tables := `(SELECT count(*) FROM service) + (SELECT count(*) FROM service_member) + (SELECT count(*) FROM redundancy_shadow) + (SELECT count(*) FROM event) + (SELECT count(*) FROM redundancy_leg WHERE programme <> '')`
	before := r.count(`SELECT ` + tables)

	res, err := DryRun(r.ctx, r.pool, "groups")
	if err != nil {
		t.Fatal(err)
	}
	if after := r.count(`SELECT ` + tables); after != before {
		t.Fatalf("the dry run wrote: %d -> %d rows", before, after)
	}
	created := map[string]bool{}
	for _, w := range res.Plan.Create {
		created[w.Name] = true
	}
	if !created["Jackpot"] || !created["Soccer"] {
		t.Errorf("plan creates %v", created)
	}
	for _, rt := range res.Plan.Retire {
		if rt.ForwardTo == "" {
			// A service of another test may be retired by this model too; ours must not be.
			var name string
			_ = r.pool.QueryRow(r.ctx, `SELECT name FROM service WHERE id::text=$1`, rt.ID).Scan(&name)
			if name == "The Gold Plaza" || name == "Nova Tournament" {
				t.Errorf("%s retired without a forward", name)
			}
		}
	}
	if len(res.Services) == 0 {
		t.Errorf("no computed services")
	}
	adds := 0
	for _, rec := range res.Records {
		if rec.Scope == "relation" && rec.Change == "add" && rec.Detail["main"] == "The Gold Plaza" {
			adds++
		}
	}
	if adds != 2 {
		t.Errorf("relation add records for The Gold Plaza: %d", adds)
	}
	// The legacy model against its own stored state changes nothing.
	leg, err := DryRun(r.ctx, r.pool, "legacy")
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range leg.Records {
		if rec.Detail["main"] == "The Gold Plaza" && rec.Change != "same" {
			t.Errorf("legacy dry run: %+v", rec)
		}
	}
}

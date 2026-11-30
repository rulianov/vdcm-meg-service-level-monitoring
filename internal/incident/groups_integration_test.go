//go:build integration

package incident

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
)

// gRig is the rig of the redundancy rebuild: the engine runs the groups model, its facts come from a table the test
// controls (which entity is lost), and the stored groups are written by hand the way discovery would.
type gRig struct {
	*rig
	lost map[string]bool // entity key -> the leg endpoint is lost
	vers int
}

func newGRig(t *testing.T) *gRig {
	t.Helper()
	g := &gRig{rig: newRig(t), lost: map[string]bool{}}
	g.eng.Model = func(context.Context) string { return appsettings.ModelGroups }
	g.eng.Facts = func(_ context.Context, _ path.Queryer, groups []redgroup.Group, now time.Time) (map[string]redgroup.GroupFacts, error) {
		byEnt := map[string]string{}
		for k, id := range g.ent {
			byEnt[id] = k
		}
		out := map[string]redgroup.GroupFacts{}
		for _, grp := range groups {
			lf := make([]redgroup.LegFacts, len(grp.Legs))
			for i, l := range grp.Legs {
				if l.EntityID == "" {
					continue
				}
				lf[i] = redgroup.LegFacts{Reachable: true, Loss: bt(g.lost[byEnt[l.EntityID]]), FlagsAt: now.Add(-5 * time.Second)}
				if g.lost[byEnt[l.EntityID]] {
					lf[i].Alarms = []string{"alarm TS Loss (critical)"}
				}
			}
			out[grp.ID] = redgroup.GroupFacts{Now: now, Group: grp, Legs: lf}
		}
		return out, nil
	}
	return g
}

func (g *gRig) exec(q string, args ...any) {
	g.t.Helper()
	if _, err := g.pool.Exec(g.ctx, q, args...); err != nil {
		g.t.Fatalf("%s: %v", q, err)
	}
}

func (g *gRig) entity(key, vdcmID, kind string) {
	g.t.Helper()
	var id string
	if err := g.pool.QueryRow(g.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, name) VALUES ($1::uuid,$2,$3,$3,$3) RETURNING id::text`,
		vdcmID, kind, "g6-"+key+"-"+g.va[:8]).Scan(&id); err != nil {
		g.t.Fatal(err)
	}
	g.ent[key] = id
}

func (g *gRig) service(name string, members map[string]string) {
	g.t.Helper()
	var id string
	if err := g.pool.QueryRow(g.ctx, `INSERT INTO service (name, health) VALUES ($1,'OK') RETURNING id::text`, name+"-"+g.va[:8]).Scan(&id); err != nil {
		g.t.Fatal(err)
	}
	g.svc[name] = id
	for en, role := range members {
		g.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)`, id, g.ent[en], role)
	}
}

type legSpec struct {
	entity string // key; "" is a virtual leg
	role   string
	idx    int
	parent *int
	active *bool
}

func (g *gRig) group(owner string, level redgroup.Level, mode string, legs ...legSpec) string {
	g.t.Helper()
	id := g.ent[owner] + ":" + string(level)
	pol, _ := json.Marshal(redgroup.Policy{Mode: mode})
	g.exec(`INSERT INTO redundancy_group (id, vdcm_id, owner_entity, level, selection, policy, observed_at) VALUES ($1,$2::uuid,$3::uuid,$4,'select',$5::jsonb,$6)`,
		id, g.vb, g.ent[owner], string(level), pol, g.clk.Now())
	for pos, l := range legs {
		var en any
		if l.entity != "" {
			en = g.ent[l.entity]
		}
		g.exec(`INSERT INTO redundancy_leg (group_id, pos, entity_id, role, idx, parent, active) VALUES ($1,$2,$3::uuid,$4,$5,$6,$7)`, id, pos, en, l.role, l.idx, l.parent, l.active)
	}
	return id
}

// flags rewrites the active flags of a group's legs (nil: the device says nothing) and stamps them fresh.
func (g *gRig) flags(groupID string, active ...*bool) {
	g.t.Helper()
	for pos, a := range active {
		g.exec(`UPDATE redundancy_leg SET active=$3 WHERE group_id=$1 AND pos=$2`, groupID, pos, a)
	}
	g.exec(`UPDATE redundancy_group SET observed_at=$2 WHERE id=$1`, groupID, g.clk.Now())
}

// raiseOn opens a critical loss alarm on the entity the way the lifecycle leaves it.
func (g *gRig) raiseOn(key, name string) string {
	g.t.Helper()
	var id string
	if err := g.pool.QueryRow(g.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ((SELECT vdcm_id FROM entity WHERE id=$1::uuid),'vdcm',$2,$3,'critical','loss',$1::uuid,$4,'open') RETURNING id::text`,
		g.ent[key], name+"|"+key, name, g.clk.Now().Add(-5*time.Second)).Scan(&id); err != nil {
		g.t.Fatal(err)
	}
	return id
}

func (g *gRig) clear(alarmID string) {
	g.t.Helper()
	g.exec(`UPDATE alarm SET state='cleared', cleared_at=$2, state_since=$2 WHERE id::text=$1`, alarmID, g.clk.Now())
}

func (g *gRig) impactOf(alarmID, svc string) string {
	g.t.Helper()
	var im string
	_ = g.pool.QueryRow(g.ctx, `SELECT impact FROM alarm_impact WHERE alarm_id::text=$1 AND service_id::text=$2`, alarmID, g.svc[svc]).Scan(&im)
	return im
}

func (g *gRig) alarmImpact(alarmID string) string {
	g.t.Helper()
	var im string
	if err := g.pool.QueryRow(g.ctx, `SELECT impact FROM alarm WHERE id::text=$1`, alarmID).Scan(&im); err != nil {
		g.t.Fatal(err)
	}
	return im
}

// incidentServices lists the services with an open incident_service row, by name, with the impact.
func (g *gRig) incidentServices(alarmID string) map[string]string {
	g.t.Helper()
	rows, err := g.pool.Query(g.ctx, `SELECT s.service_id::text, s.impact FROM incident_service s JOIN alarm a ON a.incident_id = s.incident_id
		WHERE a.id::text=$1 AND s.until IS NULL`, alarmID)
	if err != nil {
		g.t.Fatal(err)
	}
	defer rows.Close()
	byID := map[string]string{}
	for n, id := range g.svc {
		byID[id] = n
	}
	out := map[string]string{}
	for rows.Next() {
		var sid, im string
		if err := rows.Scan(&sid, &im); err != nil {
			g.t.Fatal(err)
		}
		out[byID[sid]] = im
	}
	return out
}

func (g *gRig) protected(name string) bool {
	g.t.Helper()
	var p bool
	if err := g.pool.QueryRow(g.ctx, `SELECT protected FROM service WHERE id::text=$1`, g.svc[name]).Scan(&p); err != nil {
		g.t.Fatal(err)
	}
	return p
}

// storeGraph writes a stored path version for the service.
func (g *gRig) storeGraph(svc string, gr path.Graph) {
	g.t.Helper()
	g.vers++
	raw, _ := json.Marshal(gr)
	g.exec(`INSERT INTO service_path (service_id, version, graph) VALUES ($1::uuid,$2,$3::jsonb)`, g.svc[svc], g.vers, raw)
}

// An alarm on a leg endpoint of an input_ts group has the impact of the leg: a standby leg with a healthy main is
// redundancy (the main's health is a WARNING, as today), both lost is service, and an alarm on the carrying leg is
// service.
func TestGroupImpactTSLegs(t *testing.T) {
	g := newGRig(t)
	g.entity("x_main", g.vb, "source")
	g.entity("x_bk", g.vb, "source")
	g.entity("x_out", g.vb, "output_service")
	g.service("fiesta", map[string]string{"x_main": "", "x_bk": "leg", "x_out": ""})
	gid := g.group("x_main", redgroup.LevelInputTS, "Floating",
		legSpec{"x_main", "main", 0, nil, bt(true)}, legSpec{"x_bk", "backup", 1, bp(0), bt(false)})

	g.at(10)
	g.flags(gid, bt(true), bt(false))
	g.lost["x_bk"] = true
	bk := g.raiseOn("x_bk", "TS Loss")
	g.cycle()
	if g.impactOf(bk, "fiesta") != "redundancy" || g.alarmImpact(bk) != "redundancy" {
		t.Fatalf("a lost standby with a healthy main: redundancy, got %q / %q", g.impactOf(bk, "fiesta"), g.alarmImpact(bk))
	}
	if g.health("fiesta") != "WARNING" || g.protected("fiesta") {
		t.Fatalf("the lost backup input warns the main, as today: %s protected=%v", g.health("fiesta"), g.protected("fiesta"))
	}

	// The main fails too: no healthy leg is left, the standby's alarm is the service's own.
	g.advance(5 * time.Second)
	g.flags(gid, bt(true), bt(false))
	g.lost["x_main"] = true
	mn := g.raiseOn("x_main", "TS Loss")
	g.cycle()
	if g.impactOf(mn, "fiesta") != "service" || g.impactOf(bk, "fiesta") != "service" {
		t.Fatalf("both lost: main=%q standby=%q", g.impactOf(mn, "fiesta"), g.impactOf(bk, "fiesta"))
	}
	if g.health("fiesta") != "ALARM" {
		t.Fatalf("both lost: %s", g.health("fiesta"))
	}
	// A steady state writes nothing.
	if st := g.cycle(); st.Changed() {
		t.Fatalf("steady: %+v", st)
	}

	// Only the standby lost again: back to redundancy and WARNING, the main alarm cleared.
	g.advance(5 * time.Second)
	g.clear(mn)
	g.lost["x_main"] = false
	g.advance(11 * time.Second)
	g.flags(gid, bt(true), bt(false))
	g.cycle()
	if g.impactOf(bk, "fiesta") != "redundancy" || g.health("fiesta") != "WARNING" {
		t.Fatalf("after the main is back: %q %s", g.impactOf(bk, "fiesta"), g.health("fiesta"))
	}
}

// An idle alternate is program switching: an alarm on it (or on its source) gives impact none, which is written to
// alarm_impact and never to incident_service, and the health does not move. On the active alternate it is service; the
// main, idle by then, gives none; a merged leg always carries.
func TestGroupImpactAlternates(t *testing.T) {
	g := newGRig(t)
	g.entity("proc", g.vb, "processing_service")
	g.entity("is_main", g.vb, "input_service")
	g.entity("is_alt", g.vb, "input_service")
	g.entity("src_alt", g.vb, "source")
	g.entity("is_mrg", g.vb, "input_service")
	g.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,'contains')`, g.ent["src_alt"], g.ent["is_alt"])
	g.service("gp", map[string]string{"proc": "processing", "is_main": "input", "is_alt": "leg", "src_alt": "leg", "is_mrg": "leg"})
	gid := g.group("proc", redgroup.LevelSvcAlternate, "NonRevertive",
		legSpec{"is_main", "main", 0, nil, bt(true)}, legSpec{"is_alt", "alternate", 1, nil, bt(false)}, legSpec{"is_mrg", "merged", 2, nil, nil})

	g.at(10)
	g.flags(gid, bt(true), bt(false), nil)
	g.lost["is_alt"] = true
	idle := g.raiseOn("is_alt", "Service Loss")
	idleSrc := g.raiseOn("src_alt", "TS Loss")
	g.cycle()
	for name, a := range map[string]string{"alternate": idle, "its source": idleSrc} {
		if g.impactOf(a, "gp") != "none" || g.alarmImpact(a) != "none" {
			t.Fatalf("the idle alternate (%s): impact %q alarm %q", name, g.impactOf(a, "gp"), g.alarmImpact(a))
		}
		if got := g.incidentServices(a); len(got) != 0 {
			t.Fatalf("none never reaches incident_service (%s): %v", name, got)
		}
	}
	if n := g.count(`SELECT count(*) FROM incident_service WHERE impact NOT IN ('service','redundancy','receiver')`); n != 0 {
		t.Fatalf("incident_service rows with another impact: %d", n)
	}
	if g.health("gp") != "OK" {
		t.Fatalf("an idle alternate never changes the health: %s", g.health("gp"))
	}
	if st := g.cycle(); st.Changed() {
		t.Fatalf("steady: %+v", st)
	}

	// The device switches the programme to the alternate: its alarms are the service's.
	g.advance(10 * time.Second)
	g.flags(gid, bt(false), bt(true), nil)
	g.cycle()
	if g.impactOf(idle, "gp") != "service" || g.impactOf(idleSrc, "gp") != "service" {
		t.Fatalf("the alternate is on air: %q %q", g.impactOf(idle, "gp"), g.impactOf(idleSrc, "gp"))
	}
	if g.health("gp") != "ALARM" {
		t.Fatalf("on air and lost: %s", g.health("gp"))
	}
	if got := g.incidentServices(idle); got["gp"] != "service" {
		t.Fatalf("incident services %v", got)
	}
	// The main is the idle one now.
	mn := g.raiseOn("is_main", "Service Loss")
	g.lost["is_main"] = true
	g.cycle()
	if g.impactOf(mn, "gp") != "none" {
		t.Fatalf("the idle main: %q", g.impactOf(mn, "gp"))
	}

	// A merged leg carries on air.
	g.clear(idle)
	g.clear(idleSrc)
	g.lost["is_alt"] = false
	g.advance(11 * time.Second)
	g.flags(gid, bt(true), bt(false), nil)
	g.lost["is_mrg"] = true
	mg := g.raiseOn("is_mrg", "Service Loss")
	g.cycle()
	if g.impactOf(mg, "gp") != "service" {
		t.Fatalf("a merged leg: %q", g.impactOf(mg, "gp"))
	}
}

// A switched group never protects, a protected group does, the mode off protects nothing, and with no group stored the
// rule of the legacy model applies (backup inputs included).
func TestProtectedFollowsTheGroups(t *testing.T) {
	g := newGRig(t)
	st := &appsettings.Store{Pool: g.pool}
	t.Cleanup(func() { _, _ = g.pool.Exec(g.ctx, `DELETE FROM app_setting WHERE key = 'protection'`) })
	g.eng.Protection = &appsettings.ProtectionCache{Store: st, Now: g.clk.Now}
	refresh := func() {
		t.Helper()
		g.advance(20 * time.Second) // beyond protectedEvery and the cache TTL
		g.cycle()
	}

	// No group at all: the legacy rule, a backup input in use protects.
	refresh()
	g.storeGraph("onlyB", labGraph(true, true, true))
	refresh()
	if !g.protected("onlyB") || g.health("onlyB") != "WARNING" {
		t.Fatalf("no group stored: legacy rule, protected=%v health=%s", g.protected("onlyB"), g.health("onlyB"))
	}

	g.entity("x_main", g.vb, "source")
	g.entity("x_bk", g.vb, "source")
	g.service("fiesta", map[string]string{"x_main": "", "x_bk": "leg"})
	gid := g.group("x_main", redgroup.LevelInputTS, "Revertive",
		legSpec{"x_main", "main", 0, nil, bt(false)}, legSpec{"x_bk", "backup", 1, bp(0), bt(true)})

	// A group is stored: the backup-input reason of the path is the groups' business now. onlyB's path says "backup
	// input in use", no group of it agrees: not protected. fiesta's Revertive group runs on its backup: protected.
	g.flags(gid, bt(false), bt(true))
	refresh()
	if g.protected("onlyB") {
		t.Fatalf("with groups the path's backup-input reason is skipped")
	}
	if !g.protected("fiesta") || g.health("fiesta") != "WARNING" {
		t.Fatalf("Revertive on its backup: protected=%v %s", g.protected("fiesta"), g.health("fiesta"))
	}

	// Floating on its backup with every leg healthy is in order.
	g.exec(`UPDATE redundancy_group SET policy='{"mode":"Floating"}' WHERE id=$1`, gid)
	g.flags(gid, bt(false), bt(true))
	refresh()
	if g.protected("fiesta") || g.health("fiesta") != "OK" {
		t.Fatalf("Floating, all healthy: protected=%v %s", g.protected("fiesta"), g.health("fiesta"))
	}
	// ... but not when no healthy standby is left.
	g.lost["x_main"] = true
	g.flags(gid, bt(false), bt(true))
	refresh()
	if !g.protected("fiesta") {
		t.Fatal("Floating on its backup with the main lost: no redundancy left, protected")
	}
	g.lost["x_main"] = false

	// A switched group never protects: the alternate is on air, even with its own Revertive backup carrying.
	g.entity("proc", g.vb, "processing_service")
	g.entity("is_main", g.vb, "input_service")
	g.entity("is_alt", g.vb, "input_service")
	g.entity("is_altbk", g.vb, "input_service")
	g.service("gp", map[string]string{"proc": "processing", "is_main": "input", "is_alt": "leg", "is_altbk": "leg"})
	sw := g.group("proc", redgroup.LevelSvcAlternate, "Revertive",
		legSpec{"is_main", "main", 0, nil, bt(false)}, legSpec{"is_alt", "alternate", 1, nil, bt(false)}, legSpec{"is_altbk", "backup", 1, bp(1), bt(true)})
	g.flags(gid, bt(true), bt(false))
	g.flags(sw, bt(false), bt(false), bt(true))
	refresh()
	if g.protected("gp") || g.health("gp") != "OK" {
		t.Fatalf("a switched group never protects: protected=%v %s", g.protected("gp"), g.health("gp"))
	}
	// The same group with the main carrying and the alternate chain idle is not protected either, of course.
	g.flags(sw, bt(true), bt(false), bt(false))
	refresh()
	if g.protected("gp") {
		t.Fatal("the main carries")
	}

	// off: nothing protects.
	g.flags(gid, bt(false), bt(true))
	g.lost["x_main"] = true
	refresh()
	if !g.protected("fiesta") {
		t.Fatal("protected again")
	}
	if err := st.SetProtection(g.ctx, appsettings.Protection{Mode: appsettings.ProtectionOff}, "test"); err != nil {
		t.Fatal(err)
	}
	refresh()
	if g.protected("fiesta") || g.protected("onlyB") {
		t.Fatal("the mode off never protects")
	}
}

// The model reaches the engine through Model; with it nil, or legacy, the engine reads no group: an alarm on a leg
// of a stored group keeps the rule of the path and no snapshot is written.
func TestLegacyModelIgnoresTheGroups(t *testing.T) {
	g := newGRig(t)
	g.entity("x_main", g.vb, "source")
	g.entity("x_bk", g.vb, "source")
	g.service("fiesta", map[string]string{"x_main": "", "x_bk": "leg"})
	gid := g.group("x_main", redgroup.LevelInputTS, "Floating",
		legSpec{"x_main", "main", 0, nil, bt(true)}, legSpec{"x_bk", "backup", 1, bp(0), bt(false)})
	g.flags(gid, bt(true), bt(false))
	calls := 0
	g.eng.Facts = func(context.Context, path.Queryer, []redgroup.Group, time.Time) (map[string]redgroup.GroupFacts, error) {
		calls++
		return nil, errors.New("must not be called")
	}
	g.eng.PathCurrent = func(context.Context, string) (path.Stored, error) {
		calls++
		return path.Stored{}, errors.New("must not be called")
	}
	for name, model := range map[string]func(context.Context) string{
		"nil":    nil,
		"legacy": func(context.Context) string { return appsettings.ModelLegacy },
		"shadow": func(context.Context) string { return appsettings.ModelShadow },
	} {
		g.eng.Model = model
		g.at(10)
		a := g.raiseOn("x_bk", "TS Loss-"+name)
		g.cycle()
		// no stored path: the entity is active in the path's eyes (today's rule): service
		if g.impactOf(a, "fiesta") != "service" || calls != 0 {
			t.Fatalf("%s: impact %q, calls %d", name, g.impactOf(a, "fiesta"), calls)
		}
		g.clear(a)
		g.advance(11 * time.Second)
		g.cycle()
	}
	if n := g.count(`SELECT count(*) FROM incident_path_state`); n != 0 {
		t.Fatalf("snapshots outside the groups model: %d", n)
	}
}

// The state of the service's path at the open and at the resolve of an incident is kept in incident_path_state, taken
// from the path store's current graph. The open snapshot is written once, a failure to take it never blocks the
// incident, and a steady state writes nothing.
func TestIncidentPathStateRoundTrip(t *testing.T) {
	g := newGRig(t)
	snapOf := func(version int, health string) path.Stored {
		gr := path.Graph{Stages: []path.Stage{{Index: 1, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: g.vb, Reachable: true}, Health: health, Active: true,
			Inputs: []path.Node{{Entity: path.EntityRef{EntityID: g.ent["b_in"], VDCMID: g.vb}, Health: health, AlarmCount: 1, RootCause: true, Active: true}},
			Groups: []path.RGroup{{ID: "gx", Level: redgroup.LevelInputTS, State: &redgroup.GroupState{GroupID: "gx", State: redgroup.StateBothLost, Health: "ALARM"}}}}}}}}
		return path.Stored{ServiceID: "x", Version: version, Graph: gr}
	}
	current := snapOf(7, "ALARM")
	var curErr error
	calls := 0
	g.eng.PathCurrent = func(_ context.Context, id string) (path.Stored, error) {
		calls++
		st := current
		st.ServiceID = id
		return st, curErr
	}
	ps := &path.Store{Pool: g.pool}

	// The incident opens: the failing source of the snapshot does not stop it.
	g.at(10)
	curErr = errors.New("the path store is down")
	a := g.raiseOn("b_in", "Service Loss")
	g.eng.Model = func(context.Context) string { return appsettings.ModelGroups }
	st := g.cycle()
	if st.Opened != 1 || g.alarmOf(g.vb, "Service Loss").Incident == "" {
		t.Fatalf("the incident opens although the snapshot failed: %+v", st)
	}
	if n := g.count(`SELECT count(*) FROM incident_path_state`); n != 0 {
		t.Fatalf("no snapshot was possible: %d", n)
	}
	// A second incident, with the store up: both services of the alarm get an 'open' row.
	g.clear(a)
	g.advance(11 * time.Second)
	curErr = nil
	g.cycle()
	g.advance(2 * time.Second)
	b := g.raiseOn("b_in", "Service Loss 2")
	g.cycle()
	inc := g.alarmOf(g.vb, "Service Loss 2").Incident
	if inc == "" {
		t.Fatal("no incident")
	}
	rows := g.count(`SELECT count(*) FROM incident_path_state WHERE incident_id::text=$1 AND kind='open'`, inc)
	if rows != 2 { // b_in is a member of main and onlyB
		t.Fatalf("open rows = %d", rows)
	}
	snap, version, ok, err := ps.IncidentState(g.ctx, inc, g.svc["main"], "open")
	if err != nil || !ok || version != 7 || snap.Version != 7 {
		t.Fatalf("round trip: %v ok=%v version=%d snap.Version=%d", err, ok, version, snap.Version)
	}
	if ns := snap.Nodes[g.ent["b_in"]]; ns.Health != "ALARM" || ns.AlarmCount != 1 || !ns.RootCause {
		t.Fatalf("node state %+v", ns)
	}
	if gs := snap.Groups["gx"]; gs.State != redgroup.StateBothLost || gs.Health != "ALARM" {
		t.Fatalf("group state %+v", gs)
	}
	if len(snap.Hops) != 1 || snap.Hops[0].Health != "ALARM" || !snap.Hops[0].Reachable {
		t.Fatalf("hops %+v", snap.Hops)
	}
	var takenAt time.Time
	_ = g.pool.QueryRow(g.ctx, `SELECT taken_at FROM incident_path_state WHERE incident_id::text=$1 AND service_id::text=$2 AND kind='open'`, inc, g.svc["main"]).Scan(&takenAt)

	// A steady state, and a flap of the alarm's severity inside the incident, write no snapshot.
	before := calls
	for i := 0; i < 3; i++ {
		g.advance(3 * time.Second)
		if st := g.cycle(); st.Changed() {
			t.Fatalf("steady: %+v", st)
		}
	}
	if calls != before || g.count(`SELECT count(*) FROM incident_path_state WHERE incident_id::text=$1`, inc) != 2 {
		t.Fatalf("steady cycles took snapshots: calls %d -> %d", before, calls)
	}

	// The incident resolves: the current state is taken again as 'resolved', the open rows stay as they were.
	current = snapOf(8, "OK")
	g.clear(b)
	g.advance(11 * time.Second)
	if st := g.cycle(); st.Resolved != 1 {
		t.Fatalf("resolved: %+v", st)
	}
	if n := g.count(`SELECT count(*) FROM incident_path_state WHERE incident_id::text=$1 AND kind='resolved' AND path_version=8`, inc); n != 2 {
		t.Fatalf("resolved rows = %d", n)
	}
	snap, version, ok, err = ps.IncidentState(g.ctx, inc, g.svc["main"], "resolved")
	if err != nil || !ok || version != 8 || snap.Hops[0].Health != "OK" {
		t.Fatalf("resolved round trip: %v ok=%v version=%d %+v", err, ok, version, snap.Hops)
	}
	var again time.Time
	var v int
	_ = g.pool.QueryRow(g.ctx, `SELECT taken_at, path_version FROM incident_path_state WHERE incident_id::text=$1 AND service_id::text=$2 AND kind='open'`, inc, g.svc["main"]).Scan(&again, &v)
	if !again.Equal(takenAt) || v != 7 {
		t.Fatalf("the open snapshot was rewritten: %v -> %v, version %d", takenAt, again, v)
	}
}

// With no redundancy_group row the groups model is the legacy model for the impact of alarms: the lost backup input of
// a stored backup relation is redundancy and WARNING, as in the existing backup tests.
func TestGroupsModelWithNoGroupsIsToday(t *testing.T) {
	b := newBackupRig(t)
	b.eng.Model = func(context.Context) string { return appsettings.ModelGroups }
	b.eng.Facts = func(context.Context, path.Queryer, []redgroup.Group, time.Time) (map[string]redgroup.GroupFacts, error) {
		t.Fatal("no group: no facts")
		return nil, nil
	}
	b.at(10)
	in := b.raise("x_bk", b.vb, "TS Loss", b.clk.Now().Add(-5*time.Second))
	chain := b.raise("j_out", b.va, "Output Loss", b.clk.Now().Add(-6*time.Second))
	b.cycle()
	if b.impactOf(in, "fiesta") != "redundancy" || b.impactOf(chain, "fiesta") != "" || b.health("fiesta") != "WARNING" {
		t.Fatalf("input %q chain %q health %s", b.impactOf(in, "fiesta"), b.impactOf(chain, "fiesta"), b.health("fiesta"))
	}
	b.advance(20 * time.Second)
	b.setBackup(true)
	b.cycle()
	if b.impactOf(chain, "fiesta") != "service" || b.health("fiesta") != "ALARM" {
		t.Fatalf("active: %q %s", b.impactOf(chain, "fiesta"), b.health("fiesta"))
	}
}

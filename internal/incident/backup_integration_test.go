//go:build integration

package incident

import (
	"encoding/json"
	"testing"
	"time"

	"vdcm-monitor/internal/path"
)

// backupRig adds the lab case of docs/PROPOSAL_BACKUP_SERVICE.md to the rig: va is the source device, vb the xCoder.
//
//	va: j_out (Jackpot's output)  ==link==>  vb: x_bk (the backup input of the xCoder, a ts_backup of x_main)
//
// Service "fiesta" (the main) holds x_main, x_bk (role source, through the backup group) and x_out; service "jeop" (the
// backup) holds j_out and x_bk as a receiver. A second main, "fiesta2", holds x_main too (a merged group).
type backupRig struct {
	*rig
	graphVersion int
}

func newBackupRig(t *testing.T) *backupRig {
	t.Helper()
	r := newRig(t)
	b := &backupRig{rig: r}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := r.pool.Exec(r.ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	add := func(key, vdcmID, kind string) {
		var id string
		if err := r.pool.QueryRow(r.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, name) VALUES ($1::uuid,$2,$3,$3,$3) RETURNING id::text`,
			vdcmID, kind, "bk-"+key+"-"+r.va[:8]).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r.ent[key] = id
	}
	add("j_out", r.va, "output_service")
	add("x_main", r.vb, "source")
	add("x_bk", r.vb, "source")
	add("x_out", r.vb, "output_service")
	exec(`INSERT INTO link (from_entity, to_entity, rule, confidence, status) VALUES ($1::uuid,$2::uuid,'test',1,'auto')`, r.ent["j_out"], r.ent["x_bk"])
	exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs) VALUES ($1::uuid,$2::uuid,'ts_backup',false,'{"index":1}')`, r.ent["x_main"], r.ent["x_bk"])
	svc := func(name string, members map[string]string) {
		var id string
		if err := r.pool.QueryRow(r.ctx, `INSERT INTO service (name, health) VALUES ($1,'OK') RETURNING id::text`, name+"-"+r.va[:8]).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r.svc[name] = id
		for en, role := range members {
			exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)`, id, r.ent[en], role)
		}
	}
	svc("fiesta", map[string]string{"x_main": "source", "x_bk": "source", "x_out": ""})
	svc("fiesta2", map[string]string{"x_main": "source", "x_out": ""})
	svc("jeop", map[string]string{"j_out": "", "x_bk": "receiver"})
	b.storeGraphs(false)
	return b
}

// storeGraphs writes the stored path of the three services: the main's xCoder hop carries the backup input only when
// carries is true; the backup service's path is the same either way.
func (b *backupRig) storeGraphs(carries bool) {
	b.t.Helper()
	b.graphVersion++
	node := func(key, vdcm string, active bool) path.Node {
		return path.Node{Entity: path.EntityRef{EntityID: b.ent[key], VDCMID: vdcm}, Active: active}
	}
	main := path.Graph{Stages: []path.Stage{{Index: 1, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: b.vb}, Active: true,
		Inputs: []path.Node{node("x_main", b.vb, !carries), node("x_bk", b.vb, carries)}, Outputs: []path.Node{node("x_out", b.vb, true)}}}}}}
	jeop := path.Graph{
		Stages: []path.Stage{
			{Index: 1, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: b.va}, Active: true, Outputs: []path.Node{node("j_out", b.va, true)}}}},
			{Index: 2, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: b.vb}, Active: true, Inputs: []path.Node{node("x_bk", b.vb, true)}}}},
		},
		Edges: []path.Edge{{FromEntity: b.ent["j_out"], ToEntity: b.ent["x_bk"]}},
	}
	for name, g := range map[string]path.Graph{"fiesta": main, "fiesta2": main, "jeop": jeop} {
		raw, _ := json.Marshal(g)
		if _, err := b.pool.Exec(b.ctx, `INSERT INTO service_path (service_id, version, graph) VALUES ($1::uuid,$2,$3::jsonb)`, b.svc[name], b.graphVersion, raw); err != nil {
			b.t.Fatal(err)
		}
	}
}

// setBackup moves the device to the backup input: the edge flag and the stored path agree.
func (b *backupRig) setBackup(active bool) {
	b.t.Helper()
	if _, err := b.pool.Exec(b.ctx, `UPDATE entity_edge SET active=$1 WHERE kind='ts_backup' AND to_entity::text=$2`, active, b.ent["x_bk"]); err != nil {
		b.t.Fatal(err)
	}
	b.storeGraphs(active)
}

// raise opens a loss alarm on the entity the way the lifecycle leaves it: open, critical.
func (b *backupRig) raise(key, vdcmID, name string, opened time.Time) string {
	b.t.Helper()
	var id string
	if err := b.pool.QueryRow(b.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm',$2,$2,'critical','loss',$3::uuid,$4,'open') RETURNING id::text`, vdcmID, name, b.ent[key], opened).Scan(&id); err != nil {
		b.t.Fatal(err)
	}
	return id
}

func (b *backupRig) impactOf(alarmID, svc string) string {
	b.t.Helper()
	var im string
	_ = b.pool.QueryRow(b.ctx, `SELECT impact FROM alarm_impact WHERE alarm_id::text=$1 AND service_id::text=$2`, alarmID, b.svc[svc]).Scan(&im)
	return im
}

func (b *backupRig) openServices(incident string) map[string]bool {
	b.t.Helper()
	out := map[string]bool{}
	for name, id := range b.svc {
		if b.count(`SELECT count(*) FROM incident_service WHERE incident_id::text=$1 AND service_id::text=$2 AND until IS NULL`, incident, id) > 0 {
			out[name] = true
		}
	}
	return out
}

func (b *backupRig) bound(alarmID string) []string {
	b.t.Helper()
	rows, err := b.pool.Query(b.ctx, `SELECT payload->>'serviceAdded' FROM alarm_event WHERE alarm_id::text=$1 AND kind='bound' ORDER BY id`, alarmID)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			b.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// While the backup is on standby an alarm of its chain affects only the backup service. When the backup becomes the
// active input the main joins the same incident (one escalation, one 'bound' event), its health follows and the
// state interval has a cause alarm. Back on standby, after the hold-down, everything is undone.
func TestBackupActiveBringsTheChainToTheMain(t *testing.T) {
	b := newBackupRig(t)
	b.at(10)
	a := b.raise("j_out", b.va, "Output Loss", b.clk.Now().Add(-5*time.Second))
	st := b.cycle()
	if st.Opened != 1 {
		t.Fatalf("one incident: %+v", st)
	}
	inc := b.alarmOf(b.va, "Output Loss").Incident
	if b.impactOf(a, "jeop") != "service" || b.impactOf(a, "fiesta") != "" {
		t.Fatalf("standby: only the backup service is hit: jeop=%q fiesta=%q", b.impactOf(a, "jeop"), b.impactOf(a, "fiesta"))
	}
	if got := b.openServices(inc); !got["jeop"] || got["fiesta"] || got["fiesta2"] {
		t.Fatalf("standby incident services: %v", got)
	}
	if b.health("fiesta") != "OK" || b.health("jeop") != "ALARM" || len(b.bound(a)) != 0 {
		t.Fatalf("standby health fiesta=%s jeop=%s bound=%v", b.health("fiesta"), b.health("jeop"), b.bound(a))
	}

	// The backup becomes the active input: the main (and the second main of its group) joins the incident.
	b.advance(20 * time.Second)
	b.setBackup(true)
	st = b.cycle()
	if st.Escalated != 1 || st.Opened != 0 {
		t.Fatalf("the same incident escalates once: %+v", st)
	}
	if got := b.alarmOf(b.va, "Output Loss"); got.Incident != inc || got.Role != "root" {
		t.Fatalf("same incident id, same root: %+v (was %s)", got, inc)
	}
	if b.impactOf(a, "fiesta") != "service" || b.impactOf(a, "fiesta2") != "service" || b.impactOf(a, "jeop") != "service" {
		t.Fatalf("active: fiesta=%q fiesta2=%q jeop=%q", b.impactOf(a, "fiesta"), b.impactOf(a, "fiesta2"), b.impactOf(a, "jeop"))
	}
	if got := b.openServices(inc); !got["jeop"] || !got["fiesta"] || !got["fiesta2"] {
		t.Fatalf("active incident services: %v", got)
	}
	if n := b.count(`SELECT count(*) FROM incident WHERE state <> 'resolved' AND root_vdcm_id::text = ANY($1)`, []string{b.va, b.vb}); n != 1 {
		t.Fatalf("incidents = %d", n)
	}
	if got := b.bound(a); len(got) != 2 || !(got[0] == b.svc["fiesta"] && got[1] == b.svc["fiesta2"] || got[0] == b.svc["fiesta2"] && got[1] == b.svc["fiesta"]) {
		t.Fatalf("one bound event per service added: %v", got)
	}
	var payload string
	_ = b.pool.QueryRow(b.ctx, `SELECT payload::text FROM alarm_event WHERE alarm_id::text=$1 AND kind='bound' AND payload->>'serviceAdded'=$2`, a, b.svc["fiesta"]).Scan(&payload)
	if payload != `{"serviceAdded": "`+b.svc["fiesta"]+`"}` {
		t.Fatalf("payload %s", payload)
	}
	var src string
	_ = b.pool.QueryRow(b.ctx, `SELECT source FROM alarm_event WHERE alarm_id::text=$1 AND kind='bound' LIMIT 1`, a).Scan(&src)
	if src != "engine" {
		t.Fatalf("source %s", src)
	}
	if b.health("fiesta") != "ALARM" || b.health("fiesta2") != "ALARM" {
		t.Fatalf("active health: %s %s", b.health("fiesta"), b.health("fiesta2"))
	}
	if n := b.count(`SELECT count(*) FROM state_interval WHERE subject_type='service' AND subject_id::text=$1 AND state='ALARM' AND cause_alarm_id::text=$2 AND cause_incident_id::text=$3`,
		b.svc["fiesta"], a, inc); n != 1 {
		t.Fatalf("the main's ALARM interval names the chain's alarm: %d", n)
	}
	// A steady state writes nothing and does not repeat the event or the escalation.
	if st := b.cycle(); st.Changed() || len(b.bound(a)) != 2 {
		t.Fatalf("steady: %+v bound=%v", st, b.bound(a))
	}

	// Failover flaps: standby and back inside the hold-down. No churn, no new escalation, no second event.
	b.advance(10 * time.Second)
	b.setBackup(false)
	if st := b.cycle(); st.Changed() || b.impactOf(a, "fiesta") != "service" || b.health("fiesta") != "ALARM" {
		t.Fatalf("held: %+v fiesta=%q %s", st, b.impactOf(a, "fiesta"), b.health("fiesta"))
	}
	b.advance(10 * time.Second)
	b.setBackup(true)
	if st := b.cycle(); st.Changed() || len(b.bound(a)) != 2 {
		t.Fatalf("flap: %+v bound=%v", st, b.bound(a))
	}

	// Standby for good: after the hold the main leaves the incident and the alarm.
	b.advance(5 * time.Second)
	b.setBackup(false)
	b.advance(backupHold / 2)
	b.cycle()
	if b.impactOf(a, "fiesta") != "service" {
		t.Fatal("still held halfway")
	}
	b.advance(backupHold)
	b.cycle()
	if b.impactOf(a, "fiesta") != "" || b.impactOf(a, "fiesta2") != "" || b.impactOf(a, "jeop") != "service" {
		t.Fatalf("after the hold: fiesta=%q fiesta2=%q jeop=%q", b.impactOf(a, "fiesta"), b.impactOf(a, "fiesta2"), b.impactOf(a, "jeop"))
	}
	if got := b.openServices(inc); got["fiesta"] || got["fiesta2"] || !got["jeop"] {
		t.Fatalf("incident services after standby: %v", got)
	}
	if n := b.count(`SELECT count(*) FROM incident_service WHERE incident_id::text=$1 AND service_id::text=$2 AND until IS NOT NULL`, inc, b.svc["fiesta"]); n != 1 {
		t.Fatalf("until is set for the main: %d", n)
	}
	if b.health("fiesta") != "OK" || b.health("fiesta2") != "OK" {
		t.Fatalf("health after standby: %s %s", b.health("fiesta"), b.health("fiesta2"))
	}
	if n := b.count(`SELECT count(*) FROM incident WHERE state <> 'resolved' AND root_vdcm_id::text = ANY($1)`, []string{b.va, b.vb}); n != 1 || b.alarmOf(b.va, "Output Loss").Incident != inc {
		t.Fatalf("the incident is the same one throughout")
	}
}

// An alarm that opens while the backup is already active binds the main from the start, and says so with a 'bound'
// event (the notifier plans on events: the raise could not know).
func TestBackupActiveFromTheStart(t *testing.T) {
	b := newBackupRig(t)
	b.setBackup(true)
	b.at(10)
	a := b.raise("j_out", b.va, "Output Loss", b.clk.Now().Add(-5*time.Second))
	if st := b.cycle(); st.Opened != 1 {
		t.Fatalf("%+v", st)
	}
	if b.impactOf(a, "fiesta") != "service" || b.health("fiesta") != "ALARM" || len(b.bound(a)) != 2 {
		t.Fatalf("fiesta=%q %s bound=%v", b.impactOf(a, "fiesta"), b.health("fiesta"), b.bound(a))
	}
	// The edge flag without the main's path agreeing (the device does not carry it yet) adds nothing.
	b2 := newBackupRig(t)
	if _, err := b2.pool.Exec(b2.ctx, `UPDATE entity_edge SET active=true WHERE kind='ts_backup' AND to_entity::text=$1`, b2.ent["x_bk"]); err != nil {
		t.Fatal(err)
	}
	b2.at(10)
	a2 := b2.raise("j_out", b2.va, "Output Loss", b2.clk.Now().Add(-5*time.Second))
	b2.cycle()
	if b2.impactOf(a2, "fiesta") != "" || b2.health("fiesta") != "OK" {
		t.Fatalf("the path does not carry the backup input: fiesta=%q %s", b2.impactOf(a2, "fiesta"), b2.health("fiesta"))
	}
}

// On standby a lost backup input still warns the main, as today (redundancy impact, WARNING), and an alarm elsewhere
// in the backup chain is the backup's own: the main stays OK and no position is derived.
func TestBackupStandbyKeepsToday(t *testing.T) {
	b := newBackupRig(t)
	b.at(10)
	in := b.raise("x_bk", b.vb, "TS Loss", b.clk.Now().Add(-5*time.Second))
	chain := b.raise("j_out", b.va, "Output Loss", b.clk.Now().Add(-6*time.Second))
	b.cycle()
	if b.impactOf(in, "fiesta") != "redundancy" || b.impactOf(chain, "fiesta") != "" {
		t.Fatalf("input fiesta=%q chain fiesta=%q", b.impactOf(in, "fiesta"), b.impactOf(chain, "fiesta"))
	}
	if b.impactOf(in, "jeop") != "receiver" || b.impactOf(chain, "jeop") != "service" {
		t.Fatalf("jeop: input=%q chain=%q", b.impactOf(in, "jeop"), b.impactOf(chain, "jeop"))
	}
	if b.health("fiesta") != "WARNING" {
		t.Fatalf("the backup input is lost: WARNING, got %s", b.health("fiesta"))
	}
	if len(b.bound(in))+len(b.bound(chain)) != 0 {
		t.Fatal("no bound event on standby")
	}
}

// A retired backup service and a removed edge undo the derived impact at once, without waiting for the hold.
func TestBackupRelationEndsUndoesEverything(t *testing.T) {
	for name, end := range map[string]func(b *backupRig){
		"retired": func(b *backupRig) {
			if _, err := b.pool.Exec(b.ctx, `UPDATE service SET retired_at=now() WHERE id::text=$1`, b.svc["jeop"]); err != nil {
				b.t.Fatal(err)
			}
		},
		"edge removed": func(b *backupRig) {
			if _, err := b.pool.Exec(b.ctx, `DELETE FROM entity_edge WHERE kind='ts_backup'`); err != nil {
				b.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBackupRig(t)
			b.setBackup(true)
			b.at(10)
			a := b.raise("j_out", b.va, "Output Loss", b.clk.Now().Add(-5*time.Second))
			b.cycle()
			if b.impactOf(a, "fiesta") != "service" {
				t.Fatal("active")
			}
			end(b)
			b.advance(time.Second)
			b.cycle()
			if b.impactOf(a, "fiesta") != "" || b.impactOf(a, "fiesta2") != "" {
				t.Fatalf("fiesta=%q fiesta2=%q", b.impactOf(a, "fiesta"), b.impactOf(a, "fiesta2"))
			}
			if b.health("fiesta") != "OK" {
				t.Fatalf("health %s", b.health("fiesta"))
			}
			if got := b.openServices(b.alarmOf(b.va, "Output Loss").Incident); got["fiesta"] || got["fiesta2"] {
				t.Fatalf("incident services %v", got)
			}
		})
	}
}

// With no ts_backup relation nothing is derived and the engine keeps no state for it.
func TestNoRelationDerivesNothing(t *testing.T) {
	r := newRig(t)
	r.at(10)
	if _, err := r.ing.ApplyHistory(r.ctx, r.va, nil); err != nil {
		t.Fatal(err)
	}
	r.cycle()
	if r.eng.backupSeen != nil {
		t.Fatalf("hold-down state without a relation: %v", r.eng.backupSeen)
	}
}

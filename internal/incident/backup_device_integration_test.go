//go:build integration

package incident

import (
	"testing"
	"time"

	"vdcm-monitor/internal/service"
)

const derivedSQL = service.DerivedImpactSQL

// raiseDevice opens an alarm on the device itself the way the monitor does when it cannot reach it: no entity,
// origin monitor, equipment, major.
func (b *backupRig) raiseDevice(vdcmID string, opened time.Time) string {
	b.t.Helper()
	var id string
	if err := b.pool.QueryRow(b.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'monitor','vdcm_unreachable','vdcm_unreachable','major','equipment',NULL,$2,'open') RETURNING id::text`, vdcmID, opened).Scan(&id); err != nil {
		b.t.Fatal(err)
	}
	return id
}

// derivedRows is what service.DerivedImpactSQL says about one alarm: service id to the entity id it reports (nil for
// an alarm on a device).
func (b *backupRig) derivedRows(alarmID string) map[string]*string {
	b.t.Helper()
	rows, err := b.pool.Query(b.ctx, `SELECT service_id, entity_id FROM (`+derivedSQL+`) d WHERE alarm_id = $1`, alarmID)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]*string{}
	for rows.Next() {
		var s string
		var e *string
		if err := rows.Scan(&s, &e); err != nil {
			b.t.Fatal(err)
		}
		out[s] = e
	}
	return out
}

// The source device of the backup chain cannot be reached. While the backup is on standby only the backup service is
// hit. When the backup becomes the active input the main (and the second main of its group) joins the same incident
// through the device: impact 'service', one escalation, one 'bound' event per service, health follows and the state
// interval names the alarm. Standby again, after the hold-down, everything is undone.
func TestBackupActiveDeviceAlarmReachesTheMain(t *testing.T) {
	b := newBackupRig(t)
	// The source device cannot be reached: the backup service is UNKNOWN, the mains do not depend on that device.
	if _, err := b.pool.Exec(b.ctx, `UPDATE vdcm SET rest_state='down', svc_metrics_state='down' WHERE id::text=$1`, b.va); err != nil {
		t.Fatal(err)
	}
	b.at(10)
	a := b.raiseDevice(b.va, b.clk.Now().Add(-5*time.Second))
	if st := b.cycle(); st.Opened != 1 {
		t.Fatalf("one incident: %+v", st)
	}
	inc := b.alarmOf(b.va, "vdcm_unreachable").Incident
	if b.impactOf(a, "jeop") != "service" || b.impactOf(a, "fiesta") != "" || b.impactOf(a, "fiesta2") != "" {
		t.Fatalf("standby: jeop=%q fiesta=%q fiesta2=%q", b.impactOf(a, "jeop"), b.impactOf(a, "fiesta"), b.impactOf(a, "fiesta2"))
	}
	if got := b.openServices(inc); !got["jeop"] || got["fiesta"] || got["fiesta2"] {
		t.Fatalf("standby incident services: %v", got)
	}
	if b.health("fiesta") != "OK" || b.health("jeop") != "UNKNOWN" || len(b.bound(a)) != 0 || len(b.derivedRows(a)) != 0 {
		t.Fatalf("standby: fiesta=%s jeop=%s bound=%v derived=%v", b.health("fiesta"), b.health("jeop"), b.bound(a), b.derivedRows(a))
	}

	// The backup becomes the active input.
	b.advance(20 * time.Second)
	b.setBackup(true)
	st := b.cycle()
	if st.Escalated != 1 || st.Opened != 0 {
		t.Fatalf("the same incident escalates once: %+v", st)
	}
	if got := b.alarmOf(b.va, "vdcm_unreachable"); got.Incident != inc || got.Role != "root" {
		t.Fatalf("same incident, same root: %+v (was %s)", got, inc)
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
	got := b.bound(a)
	if len(got) != 2 || !(got[0] == b.svc["fiesta"] && got[1] == b.svc["fiesta2"] || got[0] == b.svc["fiesta2"] && got[1] == b.svc["fiesta"]) {
		t.Fatalf("one bound event per service added: %v", got)
	}
	var payload string
	_ = b.pool.QueryRow(b.ctx, `SELECT payload::text FROM alarm_event WHERE alarm_id::text=$1 AND kind='bound' AND payload->>'serviceAdded'=$2`, a, b.svc["fiesta"]).Scan(&payload)
	if payload != `{"serviceAdded": "`+b.svc["fiesta"]+`"}` {
		t.Fatalf("payload %s", payload)
	}
	// DerivedImpactSQL reports the two mains, with no entity; the backup service has a member on the device.
	rows := b.derivedRows(a)
	if len(rows) != 2 || rows[b.svc["fiesta"]] != nil || rows[b.svc["fiesta2"]] != nil {
		t.Fatalf("derived rows: %v", rows)
	}
	if b.health("fiesta") != "ALARM" || b.health("fiesta2") != "ALARM" {
		t.Fatalf("active health: %s %s", b.health("fiesta"), b.health("fiesta2"))
	}
	if n := b.count(`SELECT count(*) FROM state_interval WHERE subject_type='service' AND subject_id::text=$1 AND state='ALARM' AND cause_alarm_id::text=$2 AND cause_incident_id::text=$3`,
		b.svc["fiesta"], a, inc); n != 1 {
		t.Fatalf("the main's ALARM interval names the device alarm: %d", n)
	}
	// The alarm is listed under the main by the alarm list's condition (alarm_id and service_id of the derived rows).
	if n := b.count(`SELECT count(*) FROM (`+derivedSQL+`) d WHERE d.alarm_id = $1 AND d.service_id = $2`, a, b.svc["fiesta"]); n != 1 {
		t.Fatalf("derived row of the main: %d", n)
	}
	// A steady state writes nothing and does not repeat the event or the escalation.
	if st := b.cycle(); st.Changed() || len(b.bound(a)) != 2 {
		t.Fatalf("steady: %+v bound=%v", st, b.bound(a))
	}

	// Failover flaps inside the hold-down: no churn, no new escalation, no second event.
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

	// Standby for good: after the hold the mains leave the incident and the alarm.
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
	if b.health("fiesta") != "OK" || b.health("fiesta2") != "OK" {
		t.Fatalf("health after standby: %s %s", b.health("fiesta"), b.health("fiesta2"))
	}
	if n := b.count(`SELECT count(*) FROM incident WHERE state <> 'resolved' AND root_vdcm_id::text = ANY($1)`, []string{b.va, b.vb}); n != 1 || b.alarmOf(b.va, "vdcm_unreachable").Incident != inc {
		t.Fatal("the incident is the same one throughout")
	}
}

// An alarm that opens while the backup is already active binds the mains from the start (with the 'bound' events);
// the xCoder, which hosts a member of the main, is not part of the derivation: its own alarm is the main's already.
func TestBackupActiveDeviceAlarmFromTheStart(t *testing.T) {
	b := newBackupRig(t)
	b.setBackup(true)
	b.at(10)
	a := b.raiseDevice(b.va, b.clk.Now().Add(-5*time.Second))
	own := b.raiseDevice(b.vb, b.clk.Now().Add(-5*time.Second))
	if st := b.cycle(); st.Opened != 2 {
		t.Fatalf("%+v", st)
	}
	if b.impactOf(a, "fiesta") != "service" || b.impactOf(a, "fiesta2") != "service" || len(b.bound(a)) != 2 || b.health("fiesta") != "ALARM" {
		t.Fatalf("source device: fiesta=%q bound=%v %s", b.impactOf(a, "fiesta"), b.bound(a), b.health("fiesta"))
	}
	// The xCoder hosts members of both mains: they are hit by its alarm as for any device, with no derived row, and
	// the backup service holds only a receive-only input there.
	if b.impactOf(own, "fiesta") != "service" || b.impactOf(own, "jeop") != "receiver" || len(b.bound(own)) != 0 || len(b.derivedRows(own)) != 0 {
		t.Fatalf("xCoder: fiesta=%q jeop=%q bound=%v derived=%v", b.impactOf(own, "fiesta"), b.impactOf(own, "jeop"), b.bound(own), b.derivedRows(own))
	}
	// The edge flag without the main's path agreeing (the device does not carry it yet) adds nothing.
	b2 := newBackupRig(t)
	if _, err := b2.pool.Exec(b2.ctx, `UPDATE entity_edge SET active=true WHERE kind='ts_backup' AND to_entity::text=$1`, b2.ent["x_bk"]); err != nil {
		t.Fatal(err)
	}
	b2.at(10)
	a2 := b2.raiseDevice(b2.va, b2.clk.Now().Add(-5*time.Second))
	b2.cycle()
	if b2.impactOf(a2, "fiesta") != "" || b2.health("fiesta") != "OK" {
		t.Fatalf("the path does not carry the backup input: fiesta=%q %s", b2.impactOf(a2, "fiesta"), b2.health("fiesta"))
	}
}

// A main that already has a member on the chain's device is hit by the alarm of that device as for any device: no
// derived row, no 'bound' event for it, one impact row; the other main of the group is still derived.
func TestBackupActiveDeviceAlreadyHostsAMemberOfTheMain(t *testing.T) {
	b := newBackupRig(t)
	var onA string
	if err := b.pool.QueryRow(b.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, name) VALUES ($1::uuid,'output_service','bk-fa-'||$2,'bk-fa','fa') RETURNING id::text`,
		b.va, b.va[:8]).Scan(&onA); err != nil {
		t.Fatal(err)
	}
	if _, err := b.pool.Exec(b.ctx, `INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, b.svc["fiesta"], onA); err != nil {
		t.Fatal(err)
	}
	b.at(10)
	a := b.raiseDevice(b.va, b.clk.Now().Add(-5*time.Second))
	b.cycle()
	if b.impactOf(a, "fiesta") != "service" || b.impactOf(a, "fiesta2") != "" || len(b.bound(a)) != 0 {
		t.Fatalf("standby: fiesta=%q fiesta2=%q bound=%v", b.impactOf(a, "fiesta"), b.impactOf(a, "fiesta2"), b.bound(a))
	}
	b.advance(20 * time.Second)
	b.setBackup(true)
	b.cycle()
	got := b.bound(a)
	if b.impactOf(a, "fiesta") != "service" || b.impactOf(a, "fiesta2") != "service" || len(got) != 1 || got[0] != b.svc["fiesta2"] {
		t.Fatalf("active: fiesta=%q fiesta2=%q bound=%v", b.impactOf(a, "fiesta"), b.impactOf(a, "fiesta2"), got)
	}
	if n := b.count(`SELECT count(*) FROM alarm_impact WHERE alarm_id::text=$1 AND service_id::text=$2`, a, b.svc["fiesta"]); n != 1 {
		t.Fatalf("impact rows of the main: %d", n)
	}
	rows := b.derivedRows(a)
	if _, dup := rows[b.svc["fiesta"]]; dup || len(rows) != 1 {
		t.Fatalf("only the second main is derived: %v", rows)
	}
}

// A retired backup service and a removed edge undo the derived device impact at once, without waiting for the hold.
func TestBackupDeviceRelationEndsUndoesEverything(t *testing.T) {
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
			a := b.raiseDevice(b.va, b.clk.Now().Add(-5*time.Second))
			b.cycle()
			if b.impactOf(a, "fiesta") != "service" || b.health("fiesta") != "ALARM" {
				t.Fatal("active")
			}
			end(b)
			b.advance(time.Second)
			b.cycle()
			if b.impactOf(a, "fiesta") != "" || b.impactOf(a, "fiesta2") != "" || b.health("fiesta") != "OK" {
				t.Fatalf("fiesta=%q fiesta2=%q health %s", b.impactOf(a, "fiesta"), b.impactOf(a, "fiesta2"), b.health("fiesta"))
			}
			if got := b.openServices(b.alarmOf(b.va, "vdcm_unreachable").Incident); got["fiesta"] || got["fiesta2"] {
				t.Fatalf("incident services %v", got)
			}
		})
	}
}

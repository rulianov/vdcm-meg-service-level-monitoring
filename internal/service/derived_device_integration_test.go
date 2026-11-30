//go:build integration

package service

import (
	"testing"
	"time"
)

// An alarm on a device itself (entity_id NULL) is derived for a service that has no member on that device and has an
// alarm_impact row 'service' (the engine writes it for the main while it is on air with a backup chain through the
// device): DerivedImpactSQL lists it with a NULL entity, the health follows, the state interval gets the alarm as its
// cause. A service with a member on the device, another impact value and a cleared alarm are not derived.
func TestDerivedImpactOfADeviceAlarm(t *testing.T) {
	r := newRig(t) // r.id is the device of the chain
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := r.pool.Exec(r.ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	var other string // the device of the main service
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state) VALUES ($1,'10.253.250.250',8443,'up') RETURNING id::text`, "svc-other-"+r.id[:8]).Scan(&other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM vdcm WHERE id::text=$1`, other) })
	exec(`UPDATE vdcm SET rest_state='up' WHERE id::text=$1`, r.id)
	entity := func(vdcm, native string) string {
		var id string
		if err := r.pool.QueryRow(r.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'output_service',$2,$2) RETURNING id::text`, vdcm, native).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mk := func(name, entity, role string) string {
		var id string
		if err := r.pool.QueryRow(r.ctx, `INSERT INTO service (name, health, anchor_key) VALUES ($1,'OK',$2) RETURNING id::text`, name, r.id+":"+name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)`, id, entity, role)
		return id
	}
	main := mk("dd-main", entity(other, "dd-main"), "")               // no member on the chain's device
	backup := mk("dd-backup", entity(r.id, "dd-backup"), "")          // a live member there
	rcv := mk("dd-receiver", entity(r.id, "dd-receiver"), "receiver") // a receive-only member there
	t.Cleanup(func() { exec(`DELETE FROM service WHERE id::text = ANY($1)`, []string{main, backup, rcv}) })

	var alarm string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'monitor','vdcm_unreachable','vdcm_unreachable','major','equipment',NULL,now(),'open') RETURNING id::text`, r.id).Scan(&alarm); err != nil {
		t.Fatal(err)
	}
	impact := func(service, impact string) {
		t.Helper()
		exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,$3)
			ON CONFLICT (alarm_id, service_id) DO UPDATE SET impact=EXCLUDED.impact`, alarm, service, impact)
	}
	derived := func() map[string]*string {
		t.Helper()
		rows, err := r.pool.Query(r.ctx, `SELECT service_id, entity_id FROM (`+DerivedImpactSQL+`) d WHERE alarm_id = $1`, alarm)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]*string{}
		for rows.Next() {
			var s string
			var e *string
			if err := rows.Scan(&s, &e); err != nil {
				t.Fatal(err)
			}
			out[s] = e
		}
		return out
	}
	up := &HealthUpdater{Pool: r.pool, Clock: r.clk}
	health := func(id string) (h string) {
		r.clk.Advance(10 * time.Second)
		if _, err := up.Refresh(r.ctx); err != nil {
			t.Fatal(err)
		}
		_ = r.pool.QueryRow(r.ctx, `SELECT health FROM service WHERE id::text=$1`, id).Scan(&h)
		return
	}

	// What the engine writes for an unreachable device: 'service' for the live members, 'receiver' for the receivers.
	impact(backup, "service")
	impact(rcv, "receiver")
	if got := derived(); len(got) != 0 {
		t.Fatalf("members of the device are not derived: %v", got)
	}
	if h := health(main); h != "OK" {
		t.Fatalf("no row for the main: %s", h)
	}
	// Another impact for the main: not derived.
	impact(main, "redundancy")
	if got := derived(); len(got) != 0 {
		t.Fatalf("redundancy is not derived: %v", got)
	}
	// The derived row, with a NULL entity: the main is in ALARM and the interval names the device alarm.
	impact(main, "service")
	got := derived()
	if e, ok := got[main]; !ok || e != nil || len(got) != 1 {
		t.Fatalf("derived rows %v", got)
	}
	if h := health(main); h != "ALARM" {
		t.Fatalf("derived device impact: %s", h)
	}
	var cause *string
	if err := r.pool.QueryRow(r.ctx, `SELECT cause_alarm_id::text FROM state_interval WHERE subject_type='service' AND subject_id::text=$1 AND to_at IS NULL`, main).Scan(&cause); err != nil {
		t.Fatal(err)
	}
	if cause == nil || *cause != alarm {
		t.Fatalf("cause alarm of the main's interval: %v want %s", cause, alarm)
	}
	// The main gets a member on the device: it is an ordinary member now, nothing is derived for it any more.
	exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, main, entity(r.id, "dd-main-on-chain"))
	if got := derived(); len(got) != 0 {
		t.Fatalf("a member of the device is not derived: %v", got)
	}
	exec(`DELETE FROM service_member WHERE service_id::text=$1 AND entity_id IN (SELECT id FROM entity WHERE native_id='dd-main-on-chain')`, main)
	if got := derived(); len(got) != 1 {
		t.Fatalf("derived again: %v", got)
	}
	// A cleared alarm counts for nobody.
	exec(`UPDATE alarm SET state='cleared' WHERE id::text=$1`, alarm)
	if h := health(main); h != "OK" {
		t.Fatalf("cleared: %s", h)
	}
	exec(`DELETE FROM alarm WHERE id::text=$1`, alarm)
}

// BackupNotes: the main of an active relation carries the note naming the backup service and the device that takes
// the backup input; a standby relation, a retired backup service and a service with no relation have none.
func TestBackupNotes(t *testing.T) {
	r := newRig(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := r.pool.Exec(r.ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`UPDATE vdcm SET name='bn-xcoder' WHERE id::text=$1`, r.id)
	entity := func(native string) string {
		var id string
		if err := r.pool.QueryRow(r.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'source',$2,$2) RETURNING id::text`, r.id, native).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mk := func(name string, members map[string]string) string {
		var id string
		if err := r.pool.QueryRow(r.ctx, `INSERT INTO service (name, health, anchor_key) VALUES ($1,'OK',$2) RETURNING id::text`, name, r.id+":"+name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		for en, role := range members {
			exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)`, id, en, role)
		}
		return id
	}
	m, bk := entity("bn-main"), entity("bn-backup")
	exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs) VALUES ($1::uuid,$2::uuid,'ts_backup',false,'{"index":1}')`, m, bk)
	main := mk("bn-fiesta", map[string]string{m: "source", bk: "source"})
	backup := mk("bn-jackpot", map[string]string{bk: "receiver"})
	lone := mk("bn-lone", map[string]string{entity("bn-lone"): ""})
	t.Cleanup(func() { exec(`DELETE FROM service WHERE id::text = ANY($1)`, []string{main, backup, lone}) })

	notes := func() map[string][]string {
		t.Helper()
		got, err := BackupNotes(r.ctx, r.pool, []string{main, backup, lone})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := notes(); len(got) != 0 {
		t.Fatalf("standby: %v", got)
	}
	exec(`UPDATE entity_edge SET active=true WHERE kind='ts_backup' AND to_entity::text=$1`, bk)
	want := "Carrying a different programme: on air with bn-jackpot (bn-xcoder)"
	if got := notes(); len(got) != 1 || len(got[main]) != 1 || got[main][0] != want {
		t.Fatalf("active: %v", got)
	}
	if got, err := BackupNotes(r.ctx, r.pool, nil); err != nil || len(got) != 0 {
		t.Fatalf("no ids: %v %v", got, err)
	}
	exec(`UPDATE service SET retired_at=now() WHERE id::text=$1`, backup)
	if got := notes(); len(got) != 0 {
		t.Fatalf("retired backup: %v", got)
	}
}

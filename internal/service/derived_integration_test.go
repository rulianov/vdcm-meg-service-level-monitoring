//go:build integration

package service

import (
	"testing"
	"time"
)

// An alarm of the backup service's chain counts for the main service while the engine has written an alarm_impact
// row 'service' for it (DerivedImpactSQL): the health follows, the state interval gets the cause alarm, and without
// the row, or with another impact, nothing changes.
func TestHealthCountsDerivedImpact(t *testing.T) {
	r := newRig(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := r.pool.Exec(r.ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`UPDATE vdcm SET rest_state='up' WHERE id::text=$1`, r.id)
	var chain, main, backup string // the chain's entity, the main service, the backup service
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'output_service','dv-chain','chain') RETURNING id::text`, r.id).Scan(&chain); err != nil {
		t.Fatal(err)
	}
	var own string // an entity that makes the main service a real, reachable service
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'output_service','dv-main','main') RETURNING id::text`, r.id).Scan(&own); err != nil {
		t.Fatal(err)
	}
	mk := func(name, entity string) string {
		var id string
		if err := r.pool.QueryRow(r.ctx, `INSERT INTO service (name, health, anchor_key) VALUES ($1,'OK',$2) RETURNING id::text`, name, r.id+":"+name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, id, entity)
		return id
	}
	main, backup = mk("dv-main", own), mk("dv-backup", chain)
	var alarm string
	insert := func(severity, category, state string) {
		t.Helper()
		if err := r.pool.QueryRow(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
			VALUES ($1::uuid,'vdcm','dv-alarm','dv-alarm',$2,$3,$4::uuid,now(),$5) RETURNING id::text`, r.id, severity, category, chain, state).Scan(&alarm); err != nil {
			t.Fatal(err)
		}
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
	impact := func(service, impact string) {
		t.Helper()
		exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,$3)
			ON CONFLICT (alarm_id, service_id) DO UPDATE SET impact=EXCLUDED.impact`, alarm, service, impact)
	}

	insert("critical", "loss", "open")
	// The engine has not written the row for the main: it is not affected (fail-safe), the backup service is.
	if h := health(main); h != "OK" {
		t.Fatalf("no row: %s", h)
	}
	if h := health(backup); h != "ALARM" {
		t.Fatalf("the backup service itself: %s", h)
	}
	// Other impacts are not derived rows.
	impact(main, "redundancy")
	if h := health(main); h != "OK" {
		t.Fatalf("redundancy impact without membership: %s", h)
	}
	// The derived row: the main is in ALARM, the state interval names the chain's alarm.
	impact(main, "service")
	if h := health(main); h != "ALARM" {
		t.Fatalf("derived impact service: %s", h)
	}
	var cause *string
	if err := r.pool.QueryRow(r.ctx, `SELECT cause_alarm_id::text FROM state_interval WHERE subject_type='service' AND subject_id::text=$1 AND to_at IS NULL`, main).Scan(&cause); err != nil {
		t.Fatal(err)
	}
	if cause == nil || *cause != alarm {
		t.Fatalf("cause alarm of the main's interval: %v want %s", cause, alarm)
	}
	// The same alarm counted by two paths (the main also becomes a member of the entity) is one 'any': still ALARM.
	exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, main, chain)
	if h := health(main); h != "ALARM" {
		t.Fatalf("member and derived at once: %s", h)
	}
	exec(`DELETE FROM service_member WHERE service_id::text=$1 AND entity_id::text=$2`, main, chain)
	// The engine drops the row (standby, retired): back to OK.
	exec(`DELETE FROM alarm_impact WHERE alarm_id::text=$1 AND service_id::text=$2`, alarm, main)
	if h := health(main); h != "OK" {
		t.Fatalf("row gone: %s", h)
	}
	// A minor alarm warns only; a flapping major one warns and does not alarm.
	exec(`DELETE FROM alarm WHERE id::text=$1`, alarm)
	insert("minor", "loss", "open")
	impact(main, "service")
	if h := health(main); h != "WARNING" {
		t.Fatalf("minor derived: %s", h)
	}
	exec(`DELETE FROM alarm WHERE id::text=$1`, alarm)
	insert("major", "loss", "flapping")
	impact(main, "service")
	if h := health(main); h != "WARNING" {
		t.Fatalf("flapping major derived: %s", h)
	}
	// A cleared alarm counts for nobody.
	exec(`UPDATE alarm SET state='cleared' WHERE id::text=$1`, alarm)
	if h := health(main); h != "OK" {
		t.Fatalf("cleared: %s", h)
	}
	exec(`DELETE FROM alarm WHERE id::text=$1`, alarm)
	exec(`DELETE FROM service WHERE id::text = ANY($1)`, []string{main, backup})
}

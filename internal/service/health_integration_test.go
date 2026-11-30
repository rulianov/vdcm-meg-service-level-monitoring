//go:build integration

package service

import (
	"testing"
	"time"
)

func TestHealthFromAlarmsAndReachability(t *testing.T) {
	r := newRig(t)
	es, ed := gateway()
	r.discover(es, ed)
	r.sync()
	up := &HealthUpdater{Pool: r.pool, Clock: r.clk}

	health := func(anchor string) (h string) {
		_ = r.pool.QueryRow(r.ctx, `SELECT health FROM service WHERE anchor_key=$1 AND retired_at IS NULL`, r.id+":"+anchor).Scan(&h)
		return
	}
	setRest := func(state string) {
		if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET rest_state=$2 WHERE id::text=$1`, r.id, state); err != nil {
			t.Fatal(err)
		}
	}
	alarm := func(entityNative, kind, name, cat, sev, state string) {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
			SELECT $1::uuid,'vdcm',$2,$3,$5,$4,e.id,now(),$6 FROM entity e WHERE e.vdcm_id=$1::uuid AND e.native_id=$7 AND e.kind=$8`,
			r.id, name+entityNative, name, cat, sev, state, entityNative, kind); err != nil {
			t.Fatal(err)
		}
	}
	refresh := func() HealthResult {
		r.clk.Advance(10 * time.Second)
		res, err := up.Refresh(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// A vDCM that was never reached: its services are UNKNOWN, not OK.
	refresh()
	if health("o1") != "UNKNOWN" {
		t.Fatalf("never reached: %s", health("o1"))
	}
	setRest("up")
	refresh()
	if health("o1") != "OK" || health("o2") != "OK" {
		t.Fatalf("reachable and quiet: %s %s", health("o1"), health("o2"))
	}

	// A P1 alarm on the source TS (a member of both services) puts both in ALARM; a P2 alarm only warns.
	alarm("S", "source", "CC Error", "etr290_p1", "major", "open")
	alarm("o2", "output_service", "PTS Error", "etr290_p2", "minor", "open")
	res := refresh()
	if health("o1") != "ALARM" || health("o2") != "ALARM" || res.ServicesChanged != 2 {
		t.Fatalf("%s %s %+v", health("o1"), health("o2"), res)
	}
	// Clear the P1: o1 is OK again, o2 only warns because of its P2 alarm.
	if _, err := r.pool.Exec(r.ctx, `UPDATE alarm SET state='cleared' WHERE vdcm_id::text=$1 AND category='etr290_p1'`, r.id); err != nil {
		t.Fatal(err)
	}
	refresh()
	if health("o1") != "OK" || health("o2") != "WARNING" {
		t.Fatalf("%s %s", health("o1"), health("o2"))
	}
	// A redundancy alarm (risk, not impact) only warns even when major; an info alarm does not warn.
	alarm("o1", "output_service", "Redundancy Lost", "redundancy", "major", "open")
	alarm("o1", "output_service", "Info thing", "other", "info", "open")
	refresh()
	if health("o1") != "WARNING" {
		t.Fatalf("a major redundancy alarm warns but does not alarm: %s", health("o1"))
	}
	// Soaking alarms do not count yet.
	if _, err := r.pool.Exec(r.ctx, `UPDATE alarm SET state='soaking' WHERE vdcm_id::text=$1`, r.id); err != nil {
		t.Fatal(err)
	}
	refresh()
	if health("o1") != "OK" || health("o2") != "OK" {
		t.Fatalf("%s %s", health("o1"), health("o2"))
	}

	// Unreachable: UNKNOWN again, and the vDCM itself is in ALARM.
	setRest("down")
	refresh()
	var vh string
	_ = r.pool.QueryRow(r.ctx, `SELECT health FROM vdcm WHERE id::text=$1`, r.id).Scan(&vh)
	if health("o1") != "UNKNOWN" || vh != "ALARM" {
		t.Fatalf("service %s, vdcm %s", health("o1"), vh)
	}

	// Unchanged state writes nothing; every change left an interval and exactly one is open.
	if res := refresh(); res.ServicesChanged != 0 || res.VDCMsChanged != 0 {
		t.Fatalf("%+v", res)
	}
	var open, total int
	_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FILTER (WHERE to_at IS NULL), count(*) FROM state_interval i JOIN service s ON s.id=i.subject_id
		WHERE i.subject_type='service' AND s.anchor_key=$1`, r.id+":o1").Scan(&open, &total)
	if open != 1 || total < 5 {
		t.Fatalf("open=%d total=%d", open, total)
	}
}

// M2-06: a vDCM that cannot be reached at all leaves its services UNKNOWN even
// while alarms are open on them; a partial outage keeps the service states;
// the vDCM's own health follows how much of it answers.
func TestUnreachableVDCMAndPartialOutage(t *testing.T) {
	r := newRig(t)
	es, ed := gateway()
	r.discover(es, ed)
	r.sync()
	up := &HealthUpdater{Pool: r.pool, Clock: r.clk}

	health := func(anchor string) (h string) {
		_ = r.pool.QueryRow(r.ctx, `SELECT health FROM service WHERE anchor_key=$1 AND retired_at IS NULL`, r.id+":"+anchor).Scan(&h)
		return
	}
	vdcmHealth := func() (h string) {
		_ = r.pool.QueryRow(r.ctx, `SELECT health FROM vdcm WHERE id::text=$1`, r.id).Scan(&h)
		return
	}
	states := func(rest, svc, host string) {
		t.Helper()
		if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET rest_state=$2, svc_metrics_state=$3, host_metrics_state=$4 WHERE id::text=$1`, r.id, rest, svc, host); err != nil {
			t.Fatal(err)
		}
		r.clk.Advance(10 * time.Second)
		if _, err := up.Refresh(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what, wantSvc, wantVDCM string) {
		t.Helper()
		if s, v := health("o1"), vdcmHealth(); s != wantSvc || v != wantVDCM {
			t.Fatalf("%s: service %s, vDCM %s; want %s, %s", what, s, v, wantSvc, wantVDCM)
		}
	}

	// A status-derived ts_loss alarm (origin monitor) on the source is open.
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		SELECT $1::uuid,'monitor','status|ts_loss|in|S|','ts_loss','critical','loss',e.id,now(),'open' FROM entity e
		WHERE e.vdcm_id=$1::uuid AND e.native_id='S' AND e.kind='source'`, r.id); err != nil {
		t.Fatal(err)
	}

	states("up", "up", "up")
	check("everything answers", "ALARM", "OK")

	states("down", "up", "up")
	check("REST down, metrics up: the service states are kept", "ALARM", "WARNING")
	states("auth_failed", "up", "up")
	check("REST credentials rejected, metrics up", "ALARM", "WARNING")
	states("up", "up", "down")
	check("host metrics down only", "ALARM", "WARNING")
	states("up", "down", "up")
	check("REST up, service metrics down: the gauges are not being read, but REST answers", "ALARM", "WARNING")

	states("down", "down", "down")
	check("nothing answers: UNKNOWN, not ALARM", "UNKNOWN", "ALARM")
	states("tls_error", "down", "up")
	check("certificate rejected and no service metrics", "UNKNOWN", "ALARM")

	states("unknown", "unknown", "unknown")
	check("never reached", "UNKNOWN", "UNKNOWN")

	// The application reports it is not ready: the vDCM is in ALARM even though everything answers.
	states("up", "up", "up")
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, opened_at, state)
		VALUES ($1::uuid,'monitor','mon|vdcm_not_ready','vdcm_not_ready','major','equipment',now(),'open')`, r.id); err != nil {
		t.Fatal(err)
	}
	states("up", "up", "up")
	check("not ready", "ALARM", "ALARM")
	// A reachability warning alone (metrics_stale) only warns.
	if _, err := r.pool.Exec(r.ctx, `UPDATE alarm SET state='cleared' WHERE vdcm_id::text=$1 AND name='vdcm_not_ready'`, r.id); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, opened_at, state)
		VALUES ($1::uuid,'monitor','mon|metrics_stale|svc','metrics_stale','warning','reachability',now(),'open')`, r.id); err != nil {
		t.Fatal(err)
	}
	states("up", "up", "up")
	check("metrics stale", "ALARM", "WARNING")
}

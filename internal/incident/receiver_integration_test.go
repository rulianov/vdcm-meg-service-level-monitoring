//go:build integration

package incident

import (
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// receiverRig turns the rig into the lab case: service "main" is A (a_src, a_in, a_out) plus B's source and input
// service as receive-only inputs (B forwards nothing). The service that used B's input is gone.
func receiverRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := r.pool.Exec(r.ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`DELETE FROM service WHERE id::text=$1`, r.svc["onlyB"])
	exec(`DELETE FROM service_member WHERE service_id::text=$1 AND entity_id::text = $2`, r.svc["main"], r.ent["b_out"])
	exec(`UPDATE service_member SET role='receiver' WHERE service_id::text=$1 AND entity_id::text = ANY($2)`, r.svc["main"], []string{r.ent["b_src"], r.ent["b_in"]})
	exec(`DELETE FROM entity WHERE id::text=$1`, r.ent["b_out"])
	return r
}

// A loss on a receive-only input is visible on the service but only warns: no ALARM, no incident of its own, no
// outage; and the receiving device being unreachable does not make the service UNKNOWN.
func TestReceiveOnlyAlarmWarnsTheServiceAtMost(t *testing.T) {
	r := receiverRig(t)
	r.at(10)
	if _, err := r.ing.ApplyHistory(r.ctx, r.vb, []vdcm.RawAlarm{tsLoss("Open", "00"), svcLoss("Open", "01")}); err != nil {
		t.Fatal(err)
	}
	// Before the engine has looked (no alarm_impact row yet) the alarm must not count in full.
	if _, err := r.hu.Refresh(r.ctx); err != nil {
		t.Fatal(err)
	}
	if h := r.health("main"); h != "WARNING" {
		t.Fatalf("before the roll-up a receiver alarm already only warns: %s", h)
	}
	r.advance(12 * time.Second)
	r.cycle()
	for _, name := range []string{"TS Loss", "Service Loss"} {
		a := r.alarmOf(r.vb, name)
		if a.Impact != "receiver" || a.Role != "standalone" || a.Incident != "" {
			t.Fatalf("%s: %+v", name, a)
		}
	}
	if n := r.count(`SELECT count(*) FROM alarm_impact i JOIN alarm a ON a.id=i.alarm_id WHERE i.service_id::text=$1 AND i.impact='receiver' AND a.vdcm_id::text=$2`, r.svc["main"], r.vb); n != 2 {
		t.Fatalf("alarm_impact rows: %d", n)
	}
	if n := r.count(`SELECT count(*) FROM incident WHERE state <> 'resolved' AND root_vdcm_id::text = ANY($1)`, []string{r.va, r.vb}); n != 0 {
		t.Fatalf("incidents: %d", n)
	}
	if h := r.health("main"); h != "WARNING" {
		t.Fatalf("a critical loss on a receiver: %s, want WARNING", h)
	}
	// The alarms are on the service (the Alarms tab filters by member).
	if n := r.count(`SELECT count(*) FROM alarm a WHERE EXISTS (SELECT 1 FROM service_member m WHERE m.service_id::text=$1 AND m.entity_id=a.entity_id) AND a.state IN ('open','flapping','clearing')`, r.svc["main"]); n != 2 {
		t.Fatalf("alarms of the service: %d", n)
	}

	// The receiving device cannot be reached: the service does not go UNKNOWN, nor worse than it was.
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET rest_state='down', svc_metrics_state='down' WHERE id::text=$1`, r.vb); err != nil {
		t.Fatal(err)
	}
	r.advance(12 * time.Second)
	r.cycle()
	if h := r.health("main"); h != "WARNING" {
		t.Fatalf("the receiver device is down: %s, want WARNING (still the receiver's own alarms)", h)
	}
	if _, err := r.pool.Exec(r.ctx, `UPDATE alarm SET state='cleared', cleared_at=now() WHERE vdcm_id::text=$1`, r.vb); err != nil {
		t.Fatal(err)
	}
	r.advance(12 * time.Second)
	r.cycle()
	if h := r.health("main"); h != "OK" {
		t.Fatalf("receiver down, nothing alarming: %s, want OK", h)
	}
}

// With an upstream cause the receiver's alarm joins the incident and the service is hit by the root at full impact;
// when the root clears, the receiver's alarm goes back to being a standalone warning.
func TestReceiveOnlyAlarmFollowsTheUpstreamRoot(t *testing.T) {
	r := receiverRig(t)
	r.at(10)
	if _, err := r.ing.ApplyHistory(r.ctx, r.va, []vdcm.RawAlarm{tsLoss("Open", "00")}); err != nil {
		t.Fatal(err)
	}
	r.advance(2 * time.Second)
	if _, err := r.ing.ApplyHistory(r.ctx, r.vb, []vdcm.RawAlarm{tsLoss("Open", "02")}); err != nil {
		t.Fatal(err)
	}
	r.advance(12 * time.Second)
	r.cycle()
	root, rx := r.alarmOf(r.va, "TS Loss"), r.alarmOf(r.vb, "TS Loss")
	if root.Role != "root" || root.Impact != "service" || rx.Role != "consequential" || rx.Root != root.ID || rx.Impact != "receiver" || rx.Incident != root.Incident {
		t.Fatalf("root %+v receiver %+v", root, rx)
	}
	if n := r.count(`SELECT count(*) FROM incident_service WHERE incident_id::text=$1 AND service_id::text=$2 AND impact='service' AND until IS NULL`, root.Incident, r.svc["main"]); n != 1 {
		t.Fatalf("incident_service rows: %d", n)
	}
	if h := r.health("main"); h != "ALARM" {
		t.Fatalf("the sender is down: %s", h)
	}

	// The sender recovers; the receiver still has no signal: a warning again, no incident.
	r.advance(5 * time.Second)
	if _, err := r.ing.ApplyHistory(r.ctx, r.va, []vdcm.RawAlarm{tsLoss("Closed", "20")}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		r.advance(12 * time.Second)
		r.cycle()
	}
	rx = r.alarmOf(r.vb, "TS Loss")
	if rx.Role != "standalone" || rx.Incident != "" || rx.Impact != "receiver" {
		t.Fatalf("after the root cleared: %+v", rx)
	}
	if h := r.health("main"); h != "WARNING" {
		t.Fatalf("after the root cleared: %s", h)
	}
}

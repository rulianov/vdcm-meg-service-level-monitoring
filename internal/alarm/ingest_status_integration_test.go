//go:build integration

package alarm

import (
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// The reconcile over the open set and the Status alarms (WP11), against PostgreSQL.

// icmp is an alarm that only the Status pages list: northbound off (guide p.1105), on the source of the rig's TS.
func icmp(sub int) vdcm.RawAlarm {
	return vdcm.RawAlarm{App: "XGRESS", Text: "Destination IP Not Reachable Through ICMP", Subject: "Board 1, Port 65533, TS 0.0.0.0:25004",
		TypeID: 1000 + sub, Board: 1, Port: 65532, TSRef: 6, Sub1: 65535, Sub2: 65535, Severity: "Major", Behaviour: "ClearedBySystem",
		DeviceTime: "2026/11/06 01:17:05", Raw: []byte(`{"text":"Destination IP Not Reachable Through ICMP"}`)}
}

func (r *rig) live(source string) int {
	r.t.Helper()
	if source == "" {
		return r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND state<>'cleared'`, r.id)
	}
	return r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND state<>'cleared' AND detail->>'alarmSource'=$2`, r.id, source)
}

func (r *rig) eventCount() int {
	r.t.Helper()
	return r.count(`SELECT count(*) FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text=$1`, r.id)
}

func TestSameAlarmInBothSourcesIsOneAlarm(t *testing.T) {
	r := newRig(t)
	hist := pidError("Open", "Major", "2026/11/06 06:00:00")
	status := hist // what the Status pages say about the same alarm: the same identification
	status.Severity = "Minor"
	res, err := r.ing.ReconcileOpenOpts(r.ctx, r.id, []vdcm.RawAlarm{hist}, ReconcileOpts{Status: []vdcm.RawAlarm{status}})
	if err != nil || res.Raised != 1 || res.StatusRaised != 0 || res.Bound != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if n := r.live(""); n != 1 {
		t.Fatalf("%d alarms for one condition", n)
	}
	var src, vsev string
	_ = r.pool.QueryRow(r.ctx, `SELECT coalesce(detail->>'alarmSource',''), vdcm_severity FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&src, &vsev)
	if src != "" || vsev != "Major" {
		t.Errorf("the open set's entry wins: source %q severity %q", src, vsev)
	}
	// The history cursor raising the same alarm adds nothing either.
	if res, _ := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{hist}); res.Raised != 0 {
		t.Errorf("%+v", res)
	}
	// The Status set alone first, the open set later: still one alarm, still the status provenance.
	r2 := newRig(t)
	if res, _ := r2.ing.ReconcileOpenOpts(r2.ctx, r2.id, nil, ReconcileOpts{Status: []vdcm.RawAlarm{status}}); res.StatusRaised != 1 {
		t.Fatalf("%+v", res)
	}
	if res, _ := r2.ing.ReconcileOpenOpts(r2.ctx, r2.id, []vdcm.RawAlarm{hist}, ReconcileOpts{Status: []vdcm.RawAlarm{status}}); res.Raised != 0 {
		t.Fatalf("northbound switched on later: %+v", res)
	}
	if n := r2.live(""); n != 1 {
		t.Fatalf("%d alarms", n)
	}
}

func TestStatusOnlyAlarmIsRaisedBoundAndClearedByTheStatusSet(t *testing.T) {
	r := newRig(t)
	a := icmp(1)
	res, err := r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{Status: []vdcm.RawAlarm{a}})
	if err != nil || res.Raised != 1 || res.StatusRaised != 1 || res.Bound != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	var ent, src, evSrc string
	var opened time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT entity_id::text, detail->>'alarmSource', opened_at FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&ent, &src, &opened)
	if ent != r.src || src != "status" || !opened.Equal(r.clk.Now()) {
		t.Fatalf("bound to %s (want the source %s), alarmSource %q, opened %v (first sight %v)", ent, r.src, src, opened, r.clk.Now())
	}
	_ = r.pool.QueryRow(r.ctx, `SELECT e.source FROM alarm_event e JOIN alarm x ON x.id=e.alarm_id WHERE x.vdcm_id::text=$1 AND e.kind IN ('raised','soaking') LIMIT 1`, r.id).Scan(&evSrc)
	if evSrc != "status" {
		t.Errorf("event source %q: a status alarm is told apart from a history one", evSrc)
	}

	// Idempotent: the same reconcile again writes nothing.
	ev := r.eventCount()
	var upd time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT updated_at FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&upd)
	r.clk.Advance(time.Minute)
	res, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{Status: []vdcm.RawAlarm{a}})
	var upd2 time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT updated_at FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&upd2)
	if res.Raised+res.Refreshed+res.Cleared+res.InferredClears != 0 || r.eventCount() != ev || !upd.Equal(upd2) {
		t.Fatalf("a second identical reconcile changed something: %+v events %d->%d updated %v->%v", res, ev, r.eventCount(), upd, upd2)
	}

	// Gone from the Status set: one miss keeps it; back, the miss is forgotten; two in a row clear it as inferred.
	res, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{Status: nil})
	if res.InferredClears != 0 || r.live("status") != 1 {
		t.Fatalf("one miss must not clear: %+v", res)
	}
	_, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{Status: []vdcm.RawAlarm{a}})
	res, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{})
	if res.InferredClears != 0 || r.count(`SELECT missed_polls FROM alarm WHERE vdcm_id::text=$1`, r.id) != 1 {
		t.Fatalf("no flapping on a momentary absence: %+v", res)
	}
	r.clk.Advance(time.Minute)
	res, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{})
	if res.InferredClears != 1 || res.StatusCleared != 1 {
		t.Fatalf("two clean reads clear it: %+v", res)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND state='cleared' AND clear_inferred AND detail->>'alarmSource'='status'`, r.id); n != 1 {
		t.Fatal("cleared as inferred, still marked as a status alarm")
	}
	// It comes back: a new occurrence.
	if res, _ := r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{Status: []vdcm.RawAlarm{a}}); res.Raised != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestFailedStatusReadNeverClearsAnAlarm(t *testing.T) {
	r := newRig(t)
	hist := pidError("Open", "Major", "2026/11/06 06:00:00")
	only := icmp(2)
	if _, err := r.ing.ReconcileOpenOpts(r.ctx, r.id, []vdcm.RawAlarm{hist}, ReconcileOpts{Status: []vdcm.RawAlarm{only}}); err != nil {
		t.Fatal(err)
	}
	if r.live("") != 2 || r.live("status") != 1 {
		t.Fatal("setup")
	}
	// The status read fails (or is stale, or was never made): the status-only alarm is held however many times the
	// open set is reconciled; the history alarm in the open set is untouched.
	for i := 0; i < 6; i++ {
		res, err := r.ing.ReconcileOpenOpts(r.ctx, r.id, []vdcm.RawAlarm{hist}, ReconcileOpts{HoldStatus: true})
		if err != nil || res.InferredClears != 0 || res.Raised != 0 {
			t.Fatalf("round %d: %+v %v", i, res, err)
		}
	}
	if r.live("") != 2 || r.count(`SELECT max(missed_polls) FROM alarm WHERE vdcm_id::text=$1`, r.id) != 0 {
		t.Fatal("a held alarm counted a miss")
	}
	// An empty Status set that was actually read is a statement: two such reads clear it.
	_, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, []vdcm.RawAlarm{hist}, ReconcileOpts{})
	res, _ := r.ing.ReconcileOpenOpts(r.ctx, r.id, []vdcm.RawAlarm{hist}, ReconcileOpts{})
	if res.StatusCleared != 1 || r.live("") != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestHoldStatusDoesNotProtectHistoryAlarms(t *testing.T) {
	r := newRig(t)
	hist := pidError("Open", "Major", "2026/11/06 06:00:00")
	_, _ = r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{hist})
	// The open set was read and is empty; only the Status read is in doubt: the history alarm ends as ever.
	_, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{HoldStatus: true})
	res, _ := r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{HoldStatus: true})
	if res.InferredClears != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestNoInferHoldsEverything(t *testing.T) {
	r := newRig(t)
	hist := pidError("Open", "Major", "2026/11/06 06:00:00")
	only := icmp(3)
	_, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, []vdcm.RawAlarm{hist}, ReconcileOpts{Status: []vdcm.RawAlarm{only}})
	for i := 0; i < 5; i++ {
		res, err := r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{NoInfer: true})
		if err != nil || res.InferredClears != 0 {
			t.Fatalf("%+v %v", res, err)
		}
	}
	if r.live("") != 2 {
		t.Fatal("NoInfer cleared an alarm")
	}
	// It still raises and resets counters.
	res, _ := r.ing.ReconcileOpenOpts(r.ctx, r.id, []vdcm.RawAlarm{hist}, ReconcileOpts{NoInfer: true, Status: []vdcm.RawAlarm{icmp(4)}})
	if res.Raised != 1 || res.StatusRaised != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestStatusAlarmSurvivesTheOpenSetLosingItAndTheProvenanceIsKept(t *testing.T) {
	r := newRig(t)
	hist := pidError("Open", "Major", "2026/11/06 06:00:00")
	// Raised from the open set (history provenance); the open set then drops it while the Status pages still list it
	// (northbound switched off meanwhile): it stays, one alarm, no new one.
	_, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, []vdcm.RawAlarm{hist}, ReconcileOpts{Status: []vdcm.RawAlarm{hist}})
	for i := 0; i < 4; i++ {
		res, _ := r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{Status: []vdcm.RawAlarm{hist}})
		if res.Raised != 0 || res.InferredClears != 0 {
			t.Fatalf("round %d: %+v", i, res)
		}
	}
	if r.live("") != 1 || r.live("status") != 0 {
		t.Fatal("one alarm, history provenance")
	}
}

func TestSettingOffClearsWhatTheStatusSetRaised(t *testing.T) {
	r := newRig(t)
	_, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{Status: []vdcm.RawAlarm{icmp(5), icmp(6)}})
	if r.live("status") != 2 {
		t.Fatal("setup")
	}
	// The setting goes off: plain reconciles. The alarms only the Status pages listed end by the ordinary rule.
	_, _ = r.ing.ReconcileOpen(r.ctx, r.id, nil)
	res, _ := r.ing.ReconcileOpen(r.ctx, r.id, nil)
	if res.InferredClears != 2 || r.live("") != 0 {
		t.Fatalf("%+v", res)
	}
}

// The lab capture of 203.0.113.103 end to end: 12 open alarms, 21 on the Status pages.
func TestReconcileTheLabCaptureWithBothSources(t *testing.T) {
	open, status := capture(t, "203.0.113.103")
	r := newRig(t)
	for i := range open { // the open set carries the query time; for this test only the identity matters
		open[i].Severity = "Major"
	}
	res, err := r.ing.ReconcileOpenOpts(r.ctx, r.id, open, ReconcileOpts{Status: status})
	if err != nil || res.Raised != 21 || res.StatusRaised != 9 {
		t.Fatalf("%+v %v", res, err)
	}
	if r.live("") != 21 || r.live("status") != 9 {
		t.Fatalf("live %d, status-only %d", r.live(""), r.live("status"))
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND name='Destination IP Not Reachable Through ICMP'`, r.id); n != 8 {
		t.Errorf("%d unreachable-destination alarms", n)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND name='TS Loss'`, r.id); n != 1 {
		t.Errorf("%d TS Loss", n)
	}
	// The second identical reconcile writes nothing.
	ev := r.eventCount()
	res, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, open, ReconcileOpts{Status: status})
	if res.Raised+res.Cleared+res.InferredClears+res.Refreshed != 0 || r.eventCount() != ev {
		t.Fatalf("%+v events %d->%d", res, ev, r.eventCount())
	}
	// Without the setting: the plain open-set reconcile, twice, clears exactly the nine.
	_, _ = r.ing.ReconcileOpen(r.ctx, r.id, open)
	res, _ = r.ing.ReconcileOpen(r.ctx, r.id, open)
	if res.InferredClears != 9 || r.live("") != 12 {
		t.Fatalf("%+v live %d", res, r.live(""))
	}
}

// An operator deleted a status-only alarm: it is not raised again from the Status set while it holds, and a failed
// Status read does not release the dismissal (the alarm would come straight back when the read recovers).
func TestDismissedStatusAlarmStaysDismissedAcrossAFailedRead(t *testing.T) {
	r := newRig(t)
	a := icmp(7)
	_, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{Status: []vdcm.RawAlarm{a}})
	r.dismiss("vdcm", a.IdentityKey())
	if res, _ := r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{Status: []vdcm.RawAlarm{a}}); res.Raised != 0 || r.alarms() != 0 {
		t.Fatalf("%+v", res)
	}
	for i := 0; i < 4; i++ { // the Status read fails: nothing in the set, held
		if _, err := r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{HoldStatus: true}); err != nil {
			t.Fatal(err)
		}
	}
	if r.dismissals() != 1 {
		t.Fatal("a failed read released the dismissal")
	}
	if res, _ := r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{Status: []vdcm.RawAlarm{a}}); res.Raised != 0 || r.alarms() != 0 {
		t.Fatalf("the alarm came back after the read recovered: %+v", res)
	}
	// Two reads that really lack it end the dismissal as for any alarm.
	_, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{})
	_, _ = r.ing.ReconcileOpenOpts(r.ctx, r.id, nil, ReconcileOpts{})
	if r.dismissals() != 0 {
		t.Fatal("the dismissal must end with the condition")
	}
}

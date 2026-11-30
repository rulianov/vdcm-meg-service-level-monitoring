//go:build integration

package alarm

import (
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

func tsLoss(status, severity, devTime string) vdcm.RawAlarm {
	return vdcm.RawAlarm{App: "XGRESS", Text: "TS Loss", Subject: "Board 1, Port 65533, TS 0.0.0.0:25004", TypeID: 55, Board: 1, Port: 65532,
		TSRef: 6, Sub1: 65535, Sub2: 65535, Severity: severity, Status: status, DeviceTime: devTime,
		Detail: map[string][]string{"TS": {"0.0.0.0:25004"}}, Raw: []byte(`{"text":"TS Loss"}`)}
}

var (
	statusScope  = Scope{Prefix: StatusPrefix, Source: "status"}
	monitorScope = Scope{Prefix: MonitorPrefix, Source: "rule"}
)

// monRig adds the monitor writer to the ingestion rig.
type monRig struct {
	*rig
	mon *Monitor
}

func newMonRig(t *testing.T) *monRig {
	r := newRig(t)
	return &monRig{rig: r, mon: &Monitor{Pool: r.pool, Clock: r.clk}}
}

// inputLoss reconciles the status alarms with the input TS :25004 in loss
// (lost) or not, the way ScrapeSink.Evaluate does after each scrape.
func (r *monRig) inputLoss(lost bool) MonitorResult {
	r.t.Helper()
	ix, err := LoadEntityIndex(r.ctx, r.pool, r.id)
	if err != nil {
		r.t.Fatal(err)
	}
	var gs []Gauge
	if lost {
		gs = []Gauge{{Type: "Input_TSLoss", TS: ":25004"}}
	}
	r.clk.Advance(15 * time.Second)
	res, err := r.mon.Reconcile(r.ctx, r.id, statusScope, StatusConditions(ix, gs))
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *monRig) open(origin string) int {
	return r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND origin=$2 AND state<>'cleared'`, r.id, origin)
}

// openOnSource counts every open alarm of the source entity, whatever its origin.
func (r *monRig) openOnSource() int {
	return r.count(`SELECT count(*) FROM alarm WHERE entity_id::text=$1 AND state<>'cleared'`, r.src)
}

func TestStatusAlarmRaiseDebounceAndClear(t *testing.T) {
	r := newMonRig(t)

	// One scrape with the gauge up is not enough, and a blip leaves nothing behind.
	if res := r.inputLoss(true); res.Raised != 0 {
		t.Fatalf("raised on the first observation: %+v", res)
	}
	r.inputLoss(false)
	r.inputLoss(true)
	r.inputLoss(false)
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1`, r.id); n != 0 {
		t.Fatalf("a gauge that flaps scrape by scrape created %d alarms", n)
	}

	// Two in a row raise exactly one alarm, bound to the source.
	r.inputLoss(true)
	if res := r.inputLoss(true); res.Raised != 1 {
		t.Fatalf("%+v", res)
	}
	var origin, name, cat, sev, state, ent, key string
	if err := r.pool.QueryRow(r.ctx, `SELECT origin, name, category, severity, state, entity_id::text, identity_key FROM alarm WHERE vdcm_id::text=$1`, r.id).
		Scan(&origin, &name, &cat, &sev, &state, &ent, &key); err != nil {
		t.Fatal(err)
	}
	if origin != "monitor" || name != "ts_loss" || cat != "loss" || sev != "critical" || state != "open" || ent != r.src || key != "status|ts_loss|in|:25004|" {
		t.Fatalf("%s %s %s %s %s %s %s", origin, name, cat, sev, state, ent, key)
	}
	// Staying lost writes nothing and raises nothing again.
	for i := 0; i < 3; i++ {
		if res := r.inputLoss(true); res != (MonitorResult{}) {
			t.Fatalf("steady state changed something: %+v", res)
		}
	}

	// One scrape without the gauge does not clear it; coming back resets the count; two in a row clear it.
	if res := r.inputLoss(false); res.Cleared != 0 {
		t.Fatalf("cleared after one scrape: %+v", res)
	}
	r.inputLoss(true)
	if res := r.inputLoss(false); res.Cleared != 0 {
		t.Fatalf("the miss counter must have been reset: %+v", res)
	}
	if res := r.inputLoss(false); res.Cleared != 1 {
		t.Fatalf("%+v", res)
	}
	var inferred bool
	var clearedAt *time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT clear_inferred, cleared_at FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&inferred, &clearedAt)
	if clearedAt == nil || inferred {
		t.Fatalf("cleared_at=%v inferred=%v: the monitor saw the gauge drop, it did not infer it", clearedAt, inferred)
	}
	var raised, cleared int
	_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FILTER (WHERE kind='raised' AND source='status'), count(*) FILTER (WHERE kind='cleared' AND source='status')
		FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text=$1`, r.id).Scan(&raised, &cleared)
	if raised != 1 || cleared != 1 {
		t.Fatalf("events: %d raised, %d cleared", raised, cleared)
	}
}

// ALM-13 / M2-06: TS Loss is northbound-disabled on the device, so no vDCM
// alarm ever arrives; the gauge alone yields exactly one alarm.
func TestInputLossWithTSLossNorthboundDisabled(t *testing.T) {
	r := newMonRig(t)
	for i := 0; i < 5; i++ {
		r.inputLoss(true)
		if r.openOnSource() > 1 {
			t.Fatal("more than one alarm for one loss")
		}
	}
	if r.openOnSource() != 1 || r.open("monitor") != 1 || r.open("vdcm") != 0 {
		t.Fatalf("on source %d, monitor %d, vdcm %d", r.openOnSource(), r.open("monitor"), r.open("vdcm"))
	}
}

// With TS Loss northbound-enabled the vDCM's alarm is already open: the gauge
// must not add a second one, and records itself on the vDCM's alarm.
func TestInputLossWithTSLossEnabledIsMerged(t *testing.T) {
	r := newMonRig(t)
	if res, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{tsLoss("Open", "Critical", "2026/11/05 22:00:00")}); err != nil || res.Raised != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	for i := 0; i < 5; i++ {
		r.inputLoss(true)
		if r.openOnSource() != 1 {
			t.Fatalf("pass %d: %d open alarms for one loss", i, r.openOnSource())
		}
	}
	if r.open("monitor") != 0 {
		t.Fatal("no status alarm may be created next to the vDCM's")
	}
	var sd string
	if err := r.pool.QueryRow(r.ctx, `SELECT detail->'statusDerived'->>'name' FROM alarm WHERE vdcm_id::text=$1 AND origin='vdcm'`, r.id).Scan(&sd); err != nil || sd != "ts_loss" {
		t.Fatalf("the vDCM alarm must record that the monitor saw the loss as well: %q %v", sd, err)
	}
}

// The gauge is noticed first; the vDCM's own alarm arrives later (history
// cursor or open set): the two collapse into the vDCM's alarm.
func TestDeviceAlarmArrivingAfterTheStatusAlarmAbsorbsIt(t *testing.T) {
	for _, via := range []string{"history", "open_set"} {
		t.Run(via, func(t *testing.T) {
			r := newMonRig(t)
			r.inputLoss(true)
			r.inputLoss(true)
			if r.openOnSource() != 1 || r.open("monitor") != 1 {
				t.Fatal("setup: the status alarm should be open")
			}
			raise := tsLoss("Open", "Critical", "2026/11/05 22:00:00")
			var err error
			if via == "history" {
				_, err = r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{raise})
			} else {
				_, err = r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{raise})
			}
			if err != nil {
				t.Fatal(err)
			}
			if r.openOnSource() != 1 || r.open("vdcm") != 1 || r.open("monitor") != 0 {
				t.Fatalf("on source %d, vdcm %d, monitor %d: want the vDCM's alarm only", r.openOnSource(), r.open("vdcm"), r.open("monitor"))
			}
			var merged string
			_ = r.pool.QueryRow(r.ctx, `SELECT detail->>'mergedInto' FROM alarm WHERE vdcm_id::text=$1 AND origin='monitor'`, r.id).Scan(&merged)
			var devID string
			_ = r.pool.QueryRow(r.ctx, `SELECT id::text FROM alarm WHERE vdcm_id::text=$1 AND origin='vdcm'`, r.id).Scan(&devID)
			if merged != devID {
				t.Fatalf("the closed status alarm must point at the vDCM's alarm: %q vs %q", merged, devID)
			}
			// The gauge keeps being reported: still one alarm.
			for i := 0; i < 3; i++ {
				r.inputLoss(true)
			}
			if r.openOnSource() != 1 {
				t.Fatalf("%d open alarms", r.openOnSource())
			}
		})
	}
}

// If the vDCM clears its alarm while the gauge still says lost, the monitor's
// alarm takes over at once, so the loss is never without an alarm.
func TestStatusAlarmTakesOverWhenTheDeviceAlarmClears(t *testing.T) {
	r := newMonRig(t)
	_, _ = r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{tsLoss("Open", "Critical", "2026/11/05 22:00:00")})
	r.inputLoss(true)
	r.inputLoss(true)
	if r.openOnSource() != 1 || r.open("vdcm") != 1 {
		t.Fatal("setup")
	}
	_, _ = r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{tsLoss("Closed", "Cleared", "2026/11/05 22:05:00")})
	if r.openOnSource() != 0 {
		t.Fatal("setup: the device alarm should be cleared")
	}
	r.inputLoss(true)
	if r.openOnSource() != 1 || r.open("monitor") != 1 {
		t.Fatalf("on source %d, monitor %d", r.openOnSource(), r.open("monitor"))
	}
}

// Only a device alarm of category loss merges; a PID Error on the same source does not hide the loss.
func TestOtherDeviceAlarmsDoNotMerge(t *testing.T) {
	r := newMonRig(t)
	_, _ = r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{pidError("Open", "Major", "2026/11/05 22:00:00")})
	r.inputLoss(true)
	r.inputLoss(true)
	if r.open("vdcm") != 1 || r.open("monitor") != 1 || r.openOnSource() != 2 {
		t.Fatalf("vdcm %d monitor %d on source %d", r.open("vdcm"), r.open("monitor"), r.openOnSource())
	}
}

// The three kinds of alarm never clear one another: the open-set reconcile of
// device alarms ignores monitor and status alarms, and the monitor's
// reconciles ignore device alarms and each other's scope.
func TestReconcilesDoNotTouchEachOthersAlarms(t *testing.T) {
	r := newMonRig(t)
	// A device alarm on the source (PID Error), a status alarm on the source, and a monitor-origin alarm on the vDCM.
	if _, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{pidError("Open", "Major", "2026/11/06 06:00:00")}); err != nil {
		t.Fatal(err)
	}
	r.inputLoss(true)
	r.inputLoss(true)
	unreachable := []Condition{{Key: "vdcm_unreachable", Name: "vdcm_unreachable", Severity: SevCritical, Category: "reachability", Subject: "REST interface not answering"}}
	for i := 0; i < 2; i++ {
		if _, err := r.mon.Reconcile(r.ctx, r.id, monitorScope, unreachable); err != nil {
			t.Fatal(err)
		}
	}
	if r.open("vdcm") != 1 || r.open("monitor") != 2 {
		t.Fatalf("setup: vdcm %d monitor %d", r.open("vdcm"), r.open("monitor"))
	}

	// ReconcileOpen of device alarms with an empty open set, many times: it clears the device alarm only.
	for i := 0; i < 4; i++ {
		if _, err := r.ing.ReconcileOpen(r.ctx, r.id, nil); err != nil {
			t.Fatal(err)
		}
	}
	if r.open("vdcm") != 0 {
		t.Fatal("the device alarm should have been cleared by the open-set reconcile")
	}
	if r.open("monitor") != 2 {
		t.Fatalf("the open-set reconcile of device alarms cleared a monitor or status alarm: %d left", r.open("monitor"))
	}
	// A clear message from the vDCM, for any identity, does not reach them either.
	_, _ = r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{tsLoss("Closed", "Cleared", "2026/11/06 06:01:00"), pidError("Closed", "Cleared", "2026/11/06 06:01:00")})
	if r.open("monitor") != 2 {
		t.Fatal("a vDCM clear message cleared a monitor alarm")
	}

	// Now the other direction: a live device alarm, and empty reconciles of each monitor scope.
	if _, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{pidError("Open", "Major", "2026/11/06 06:02:00")}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		r.clk.Advance(time.Second)
		if _, err := r.mon.Reconcile(r.ctx, r.id, statusScope, nil); err != nil {
			t.Fatal(err)
		}
	}
	if r.open("vdcm") != 1 || r.open("monitor") != 1 {
		t.Fatalf("an empty status reconcile must clear the status alarm only: vdcm %d monitor %d", r.open("vdcm"), r.open("monitor"))
	}
	var left string
	_ = r.pool.QueryRow(r.ctx, `SELECT name FROM alarm WHERE vdcm_id::text=$1 AND origin='monitor' AND state<>'cleared'`, r.id).Scan(&left)
	if left != "vdcm_unreachable" {
		t.Fatalf("the monitor-scope alarm must survive a status reconcile: %q", left)
	}
	for i := 0; i < 4; i++ {
		if _, err := r.mon.Reconcile(r.ctx, r.id, monitorScope, nil); err != nil {
			t.Fatal(err)
		}
	}
	if r.open("vdcm") != 1 || r.open("monitor") != 0 {
		t.Fatalf("vdcm %d monitor %d", r.open("vdcm"), r.open("monitor"))
	}
}

func TestMonitorScopeKeepsWhatItCannotTellYet(t *testing.T) {
	r := newMonRig(t)
	cond := []Condition{{Key: "discovery_partial", Name: "discovery_partial", Severity: SevWarning, Category: "discovery", Subject: "partial"}}
	for i := 0; i < 2; i++ {
		if _, err := r.mon.Reconcile(r.ctx, r.id, monitorScope, cond); err != nil {
			t.Fatal(err)
		}
	}
	keep := Scope{Prefix: MonitorPrefix, Source: "rule", Keep: []string{"discovery_partial"}}
	for i := 0; i < 4; i++ { // a restart: the discovery result is not known yet
		if _, err := r.mon.Reconcile(r.ctx, r.id, keep, nil); err != nil {
			t.Fatal(err)
		}
	}
	if r.open("monitor") != 1 {
		t.Fatal("an alarm in Keep must be left alone")
	}
	for i := 0; i < 2; i++ { // known and complete now
		if _, err := r.mon.Reconcile(r.ctx, r.id, monitorScope, nil); err != nil {
			t.Fatal(err)
		}
	}
	if r.open("monitor") != 0 {
		t.Fatal("cleared after two evaluations without the condition")
	}
}

// A partial outage that becomes a full one changes the alarm's severity in place; an entity
// discovered after the alarm was raised is bound to it later.
func TestSeverityChangeAndLateBinding(t *testing.T) {
	r := newMonRig(t)
	warn := []Condition{{Key: "vdcm_unreachable", Name: "vdcm_unreachable", Severity: SevWarning, Category: "reachability"}}
	crit := []Condition{{Key: "vdcm_unreachable", Name: "vdcm_unreachable", Severity: SevCritical, Category: "reachability"}}
	for i := 0; i < 2; i++ {
		_, _ = r.mon.Reconcile(r.ctx, r.id, monitorScope, warn)
	}
	res, err := r.mon.Reconcile(r.ctx, r.id, monitorScope, crit)
	if err != nil || res.Updated != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	var sev string
	var n int
	_ = r.pool.QueryRow(r.ctx, `SELECT max(severity), count(*) FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&sev, &n)
	if sev != "critical" || n != 1 {
		t.Fatalf("%s, %d rows: the alarm must be updated, not duplicated", sev, n)
	}

	// Status alarm raised for a TS no entity has yet; the entity appears with the next discovery.
	gs := []Gauge{{Type: "Input_TSLoss", TS: ":26000"}}
	for i := 0; i < 2; i++ {
		_, _ = r.mon.Reconcile(r.ctx, r.id, statusScope, StatusConditions(nil, gs))
	}
	var ent *string
	_ = r.pool.QueryRow(r.ctx, `SELECT entity_id::text FROM alarm WHERE vdcm_id::text=$1 AND name='ts_loss'`, r.id).Scan(&ent)
	if ent != nil {
		t.Fatal("setup: no entity yet")
	}
	var src2 string
	_ = r.pool.QueryRow(r.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, attrs) VALUES ($1::uuid,'source','s2','1-65532-7--','{"metricTS":":26000"}') RETURNING id::text`, r.id).Scan(&src2)
	ix, _ := LoadEntityIndex(r.ctx, r.pool, r.id)
	_, _ = r.mon.Reconcile(r.ctx, r.id, statusScope, StatusConditions(ix, gs))
	_ = r.pool.QueryRow(r.ctx, `SELECT entity_id::text FROM alarm WHERE vdcm_id::text=$1 AND name='ts_loss'`, r.id).Scan(&ent)
	if ent == nil || *ent != src2 {
		t.Fatalf("bound to %v, want %s", ent, src2)
	}
}

// The detail of a live alarm follows the condition only when the condition asks for it (RefreshDetail), and an unchanged
// detail writes nothing. discovery_partial lists the current failed calls: after the first raise it showed a 403 that later
// discoveries no longer counted (an internal note that is not part of this repository).
func TestRefreshDetailOfALiveAlarm(t *testing.T) {
	r := newMonRig(t)
	cond := func(refresh bool, w ...string) []Condition {
		return []Condition{{Key: "discovery_partial", Name: "discovery_partial", Severity: SevWarning, Category: "discovery",
			Subject: "partial", Detail: map[string]any{"warnings": w}, RefreshDetail: refresh}}
	}
	detail := func() (d string, upd int64) {
		r.t.Helper()
		if err := r.pool.QueryRow(r.ctx, `SELECT detail::text, extract(epoch from updated_at)::bigint FROM alarm WHERE vdcm_id::text=$1 AND state<>'cleared'`, r.id).
			Scan(&d, &upd); err != nil {
			r.t.Fatal(err)
		}
		return
	}
	for i := 0; i < 2; i++ {
		if _, err := r.mon.Reconcile(r.ctx, r.id, monitorScope, cond(true, "500", "403")); err != nil {
			t.Fatal(err)
		}
	}
	d0, u0 := detail()
	if d0 != `{"warnings": ["500", "403"]}` {
		t.Fatalf("raised with %s", d0)
	}
	// Unchanged: nothing is written.
	r.clk.Advance(time.Minute)
	if res, err := r.mon.Reconcile(r.ctx, r.id, monitorScope, cond(true, "500", "403")); err != nil || res.Updated != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, u := detail(); u != u0 || u == r.clk.Now().Unix() {
		t.Fatal("an unchanged detail rewrote the row")
	}
	// Without RefreshDetail the detail stays as raised.
	if res, err := r.mon.Reconcile(r.ctx, r.id, monitorScope, cond(false, "500")); err != nil || res.Updated != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if d, _ := detail(); d != d0 {
		t.Fatalf("a condition without RefreshDetail changed the detail: %s", d)
	}
	// With it the detail follows the condition; the alarm stays one row, still open.
	r.clk.Advance(time.Minute)
	if res, err := r.mon.Reconcile(r.ctx, r.id, monitorScope, cond(true, "500")); err != nil || res.Updated != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if d, u := detail(); d != `{"warnings": ["500"]}` || u != r.clk.Now().Unix() { // updated_at is the monitor's clock
		t.Fatalf("%s %d", d, u)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1`, r.id); n != 1 || r.open("monitor") != 1 {
		t.Fatalf("%d rows", n)
	}
}

//go:build integration

package alarm

import (
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// The lab's flapping alarms through the real ingestion: PID Error raised and
// cleared within seconds, again and again (reference/captures, 203.0.113.103).

func (r *rig) tick(p ParamSource) TickResult {
	r.t.Helper()
	res, err := (&Lifecycle{Pool: r.pool, Clock: r.clk, Params: p}).Tick(r.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *rig) states() map[string]int {
	r.t.Helper()
	rows, err := r.pool.Query(r.ctx, `SELECT state || CASE WHEN suppressed THEN '/suppressed' ELSE '' END, count(*) FROM alarm WHERE vdcm_id::text=$1 GROUP BY 1`, r.id)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			r.t.Fatal(err)
		}
		out[s] = n
	}
	return out
}

func (r *rig) events() map[string]int {
	r.t.Helper()
	rows, err := r.pool.Query(r.ctx, `SELECT e.kind, count(*) FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text=$1 GROUP BY 1`, r.id)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			r.t.Fatal(err)
		}
		out[k] = n
	}
	return out
}

// pidAt builds a PID Error message at a wall-clock second of the 06:00 UTC
// test minute (the rig's device is at UTC-8).
func pidAt(status string, sec int) vdcm.RawAlarm {
	sev := "Major"
	if status == "Closed" {
		sev = "Cleared"
	}
	return pidError(status, sev, "2026/11/05 22:00:"+twoDigits(sec))
}

func twoDigits(n int) string {
	return string([]byte{byte('0' + n/10), byte('0' + n%10)})
}

func TestBlipInsideTheRaiseSoakNeverOpens(t *testing.T) { // INC-09
	r := newRig(t)
	r.ing.Params = BuiltinParams{} // PID Error is P1: 5 s soak
	res, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{pidAt("Open", 0), pidAt("Closed", 2)})
	if err != nil || res.Raised != 1 || res.Blips != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if got := r.states(); got["cleared/suppressed"] != 1 || len(got) != 1 {
		t.Fatalf("a blip is a suppressed occurrence and nothing is open: %v", got)
	}
	ev := r.events()
	if ev["soaking"] != 1 || ev["blip"] != 1 || ev["raised"] != 0 || ev["cleared"] != 0 {
		t.Fatalf("the blip is recorded in alarm_event, but there is no raise/clear pair: %v", ev)
	}
}

func TestSoakPromotesAndHealthCountsOnlyOpenAlarms(t *testing.T) {
	r := newRig(t)
	r.ing.Params = BuiltinParams{}
	if _, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{pidAt("Open", 0)}); err != nil {
		t.Fatal(err)
	}
	if got := r.states(); got["soaking"] != 1 {
		t.Fatalf("%v", got)
	}
	r.clk.Advance(10 * time.Second)
	if res := r.tick(nil); res.Opened != 0 {
		t.Fatalf("5 s soak plus the observation lag is not over yet: %+v", res)
	}
	r.clk.Advance(2 * time.Second)
	if res := r.tick(nil); res.Opened != 1 {
		t.Fatalf("%+v", res)
	}
	if got := r.states(); got["open"] != 1 {
		t.Fatalf("%v", got)
	}
	if ev := r.events(); ev["raised"] != 1 {
		t.Fatalf("one raised event, written when the alarm opened: %v", ev)
	}
	// The soaking-to-open move is idempotent: a second tick changes nothing.
	if res := r.tick(nil); res.Changed() {
		t.Fatalf("%+v", res)
	}
}

func TestLossAlarmClearsAfterTheShortHold(t *testing.T) {
	r := newRig(t)
	r.ing.Params = BuiltinParams{}
	loss := vdcm.RawAlarm{App: "XGRESS", Text: "TS Loss", Subject: "Board 1, Port 65533, TS 0.0.0.0:25004", TypeID: 55, Board: 1, Port: 65532, TSRef: 6,
		Sub1: 65535, Sub2: 65535, Severity: "Critical", Status: "Open", DeviceTime: "2026/11/05 22:00:00", Detail: map[string][]string{"TS": {"0.0.0.0:25004"}}}
	if _, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{loss}); err != nil {
		t.Fatal(err)
	}
	if got := r.states(); got["open"] != 1 {
		t.Fatalf("a loss alarm is open at once: %v", got)
	}
	r.clk.Advance(30 * time.Second)
	clr := loss
	clr.Status, clr.Severity, clr.DeviceTime = "Closed", "Cleared", "2026/11/05 22:00:30"
	if _, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{clr}); err != nil {
		t.Fatal(err)
	}
	if got := r.states(); got["clearing"] != 1 {
		t.Fatalf("held for the clear soak: %v", got)
	}
	r.clk.Advance(9 * time.Second)
	r.tick(nil)
	if got := r.states(); got["clearing"] != 1 {
		t.Fatalf("%v", got)
	}
	r.clk.Advance(2 * time.Second)
	r.tick(nil)
	if got := r.states(); got["cleared"] != 1 || len(got) != 1 {
		t.Fatalf("%v", got)
	}
	var cleared time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT cleared_at FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&cleared)
	if want := time.Date(2026, 11, 6, 6, 0, 30, 0, time.UTC); !cleared.Equal(want) {
		t.Fatalf("cleared_at is the time of the raw clear, not of the end of the hold: %v", cleared)
	}
}

func TestRepeatedRaiseAndClearBecomesOneFlappingAlarm(t *testing.T) {
	r := newRig(t)
	r.ing.Params = BuiltinParams{}
	// 203.0.113.103: PID Error for 1-2 s, every 10-20 s. Three cycles in the
	// same minute: the third raise is the fifth transition.
	cur := 0
	for _, at := range []int{0, 12, 28} {
		r.clk.Advance(time.Duration(at+2-cur) * time.Second) // the batch is applied once its clear has happened
		cur = at + 2
		if _, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{pidAt("Open", at), pidAt("Closed", at+2)}); err != nil {
			t.Fatal(err)
		}
	}
	got := r.states()
	if got["flapping"] != 1 {
		t.Fatalf("one flapping alarm: %v", got)
	}
	if got["cleared/suppressed"] != 2 {
		t.Fatalf("the two earlier occurrences were blips: %v", got)
	}
	ev := r.events()
	if ev["flap_start"] != 1 || ev["raised"] != 0 || ev["cleared"] != 0 {
		t.Fatalf("the feed gets one 'flapping' event and no raise/clear cycles: %v", ev)
	}
	var count int
	var cond bool
	_ = r.pool.QueryRow(r.ctx, `SELECT flap_count, cond_active FROM alarm WHERE vdcm_id::text=$1 AND state='flapping'`, r.id).Scan(&count, &cond)
	if count != 6 || cond {
		t.Fatalf("flap count %d (5 transitions + the last clear), condition on=%v", count, cond)
	}

	// More toggling keeps counting in the same alarm.
	r.clk.Advance(20 * time.Second)
	if _, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{pidAt("Open", 0)}); err != nil {
		t.Fatal(err)
	}
	if got := r.states(); got["flapping"] != 1 || len(got) != 2 {
		t.Fatalf("%v", got)
	}

	// Stable for the hold-down: it ends. The open set still has it, so it is open.
	r.clk.Advance(5*time.Minute - time.Second)
	if res := r.tick(nil); res.FlapEnded != 0 {
		t.Fatalf("%+v", res)
	}
	r.clk.Advance(time.Second)
	if res := r.tick(nil); res.FlapEnded != 1 {
		t.Fatalf("%+v", res)
	}
	if got := r.states(); got["open"] != 1 {
		t.Fatalf("%v", got)
	}
	if ev := r.events(); ev["flap_end"] != 1 {
		t.Fatalf("%v", ev)
	}
}

func TestInferredClearStillNeedsTwoMissedPollsWithSoak(t *testing.T) {
	r := newRig(t)
	r.ing.Params = BuiltinParams{}
	open := pidError("Open", "Major", "2026/11/06 06:00:00")
	if _, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{open}); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(30 * time.Second)
	r.tick(nil)
	res, _ := r.ing.ReconcileOpen(r.ctx, r.id, nil)
	if res.InferredClears != 0 {
		t.Fatalf("one miss does not clear: %+v", res)
	}
	r.clk.Advance(time.Minute)
	res, _ = r.ing.ReconcileOpen(r.ctx, r.id, nil)
	if res.InferredClears != 1 {
		t.Fatalf("%+v", res)
	}
	if got := r.states(); got["clearing"] != 1 {
		t.Fatalf("the inferred clear is held like any other: %v", got)
	}
	r.clk.Advance(20 * time.Second)
	r.tick(nil)
	var inferred bool
	_ = r.pool.QueryRow(r.ctx, `SELECT clear_inferred FROM alarm WHERE vdcm_id::text=$1 AND state='cleared'`, r.id).Scan(&inferred)
	if !inferred {
		t.Fatal("the clear must stay marked inferred")
	}
}

func TestPolicyParamsFromTheDatabase(t *testing.T) {
	r := newRig(t)
	p := &PGParams{Pool: r.pool, Clock: r.clk}
	if got := p.For(r.ctx, CatLoss, 55, "TS Loss"); got.RaiseSoak != 0 || got.ClearSoak != 10*time.Second || got.FlapCount != 5 {
		t.Fatalf("seeded class defaults: %+v", got)
	}
	if got := p.For(r.ctx, CatETR290P2, 800, "PTS Discontinuity"); got.RaiseSoak != 15*time.Second {
		t.Fatalf("%+v", got)
	}
	if got := p.For(r.ctx, Category("no-such-class"), 0, "x"); got.RaiseSoak != 15*time.Second {
		t.Fatalf("an unknown category uses the '*' row: %+v", got)
	}
	// A per-alarm row overrides the columns it sets and inherits the rest.
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm_policy (type_id, category, severity, raise_soak_s, flap_count) VALUES (800, 'etr290_p2', 'minor', 40, 8)
		ON CONFLICT (type_id) WHERE type_id IS NOT NULL DO UPDATE SET raise_soak_s=40, flap_count=8, clear_soak_s=NULL`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM alarm_policy WHERE type_id = 800`) })
	r.clk.Advance(time.Minute) // past the cache
	got := p.For(r.ctx, CatETR290P2, 800, "PTS Discontinuity")
	if got.RaiseSoak != 40*time.Second || got.FlapCount != 8 || got.ClearSoak != 15*time.Second {
		t.Fatalf("override: %+v", got)
	}
	if other := p.For(r.ctx, CatETR290P2, 933, "PTS Error"); other.RaiseSoak != 15*time.Second {
		t.Fatalf("other alarms of the class are not affected: %+v", other)
	}
}

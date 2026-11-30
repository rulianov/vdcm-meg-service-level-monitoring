//go:build integration

package alarm

import (
	"context"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// openedCleared reads the two times of the only alarm of the rig's vDCM.
func (r *rig) openedCleared() (opened time.Time, cleared *time.Time) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, `SELECT opened_at, cleared_at FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&opened, &cleared); err != nil {
		r.t.Fatal(err)
	}
	return
}

// The defect found on the lab database: an alarm first seen in the open set was dated at our observation
// (with a fraction of a second), its clear by the device's whole-second time, so a clear within the same second
// came out before the raise.
func TestClearNeverBeforeRaiseWhenSeenInOpenSet(t *testing.T) {
	r := newRig(t)
	r.clk.Advance(700 * time.Millisecond) // 06:00:00.700
	open := pidError("Open", "Major", "2026/11/05 22:00:00")
	if _, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{open}); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(300 * time.Millisecond)
	clear := pidError("Closed", "Cleared", "2026/11/05 22:00:00") // device time, whole seconds: 06:00:00
	clear.Number = 41
	if res, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{clear}); err != nil || res.Cleared != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	opened, cleared := r.openedCleared()
	if cleared == nil || cleared.Before(opened) {
		t.Fatalf("cleared_at %v is before opened_at %v", cleared, opened)
	}
	if opened.Nanosecond() != 0 {
		t.Fatalf("opened_at must be whole seconds: %v", opened)
	}
}

func TestClockSkewIsClampedNotNegative(t *testing.T) {
	r := newRig(t)
	// The device's clock is two seconds ahead of the zone offset we hold: the clear is dated before the raise.
	raise := pidError("Open", "Major", "2026/11/05 21:59:58")
	raise.Number = 10
	clear := pidError("Closed", "Cleared", "2026/11/05 21:59:55")
	clear.Number = 11
	r.clk.Advance(2 * time.Second) // 06:00:02: both device times are in the past
	if res, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{raise, clear}); err != nil || res.Raised != 1 || res.Cleared != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	opened, cleared := r.openedCleared()
	if cleared == nil || !cleared.Equal(opened) {
		t.Fatalf("a clear dated before its raise is moved up to it: opened %v cleared %v", opened, cleared)
	}
}

func TestDeviceClockAheadIsNeverInTheFuture(t *testing.T) {
	r := newRig(t)
	raise := pidError("Open", "Major", "2026/11/05 22:00:09") // 9 s ahead of the monitor
	if _, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{raise}); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(3 * time.Second)
	clear := pidError("Closed", "Cleared", "2026/11/05 22:00:10")
	if _, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{clear}); err != nil {
		t.Fatal(err)
	}
	opened, cleared := r.openedCleared()
	if opened.After(r.clk.Now()) || cleared.After(r.clk.Now()) || cleared.Before(opened) {
		t.Fatalf("opened %v cleared %v now %v", opened, *cleared, r.clk.Now())
	}
}

func TestWithoutADeviceZoneBothTimesAreObservationSeconds(t *testing.T) {
	r := newRig(t)
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET tz_offset_s = NULL WHERE id::text=$1`, r.id); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(250 * time.Millisecond)
	if _, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{pidError("Open", "Major", "2026/11/05 22:00:00")}); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(900 * time.Millisecond)
	if _, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{pidError("Closed", "Cleared", "2026/11/05 22:00:01")}); err != nil {
		t.Fatal(err)
	}
	opened, cleared := r.openedCleared()
	if opened.Nanosecond() != 0 || cleared == nil || cleared.Nanosecond() != 0 || cleared.Before(opened) {
		t.Fatalf("opened %v cleared %v", opened, cleared)
	}
}

// The case that started this work: a Warning message and its Cleared message one second apart are one alarm
// with a duration of one second, not two events, and the message numbers of both are kept.
func TestRaiseAndClearOneSecondApartIsOneAlarm(t *testing.T) {
	for _, soak := range []bool{false, true} {
		name := "no soak"
		if soak {
			name = "default soak"
		}
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			if soak {
				r.ing.Params = BuiltinParams{}
			}
			raise := vdcm.RawAlarm{App: "XGRESS", Number: 120, Text: "PTS Error", Subject: "Board 1, Port 1, TS 1, PID 481", TypeID: 933, Board: 1, Port: 0,
				TSRef: 1, Sub1: 65535, Sub2: 65535, Severity: "Warning", Status: "Open", DeviceTime: "2026/11/05 22:00:00",
				Detail: map[string][]string{"PID": {"481"}}, Raw: []byte(`{"number":120}`)}
			clear := raise
			clear.Number, clear.Severity, clear.Status, clear.DeviceTime = 121, "Cleared", "Closed", "2026/11/05 22:00:01"
			r.clk.Advance(2 * time.Second)
			res, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{raise, clear})
			if err != nil || res.Raised != 1 || res.Cleared != 1 {
				t.Fatalf("%+v %v", res, err)
			}
			if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1`, r.id); n != 1 {
				t.Fatalf("%d alarms for one raise and one clear", n)
			}
			var opened, cleared time.Time
			var rn, cn *int
			var suppressed bool
			if err := r.pool.QueryRow(r.ctx, `SELECT opened_at, cleared_at, raise_number, clear_number, suppressed FROM alarm WHERE vdcm_id::text=$1`, r.id).
				Scan(&opened, &cleared, &rn, &cn, &suppressed); err != nil {
				t.Fatal(err)
			}
			if cleared.Sub(opened) != time.Second {
				t.Fatalf("duration %v, want 1s", cleared.Sub(opened))
			}
			if rn == nil || *rn != 120 || cn == nil || *cn != 121 {
				t.Fatalf("message numbers %v %v", rn, cn)
			}
			if suppressed != soak {
				t.Fatalf("suppressed = %v with soak=%v", suppressed, soak)
			}
			// The events say which message they came from, and the clear's number is not on the raise.
			want := map[string]int{"raised": 120, "soaking": 120, "cleared": 121, "blip": 121}
			rows, err := r.pool.Query(r.ctx, `SELECT e.kind, coalesce((e.payload->>'messageNumber')::int, 0) FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text=$1`, r.id)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			seen := 0
			for rows.Next() {
				var kind string
				var n int
				_ = rows.Scan(&kind, &n)
				if w, ok := want[kind]; !ok || w != n {
					t.Errorf("event %s carries message number %d", kind, n)
				}
				seen++
			}
			if seen != 2 {
				t.Fatalf("%d events, want a raise and a clear", seen)
			}
		})
	}
}

func TestClearedAfterTheHoldKeepsTheClearTimeAndNumber(t *testing.T) {
	r := newRig(t)
	r.ing.Params = fixedParams{Params{ClearSoak: 10 * time.Second, FlapCount: 1 << 20, FlapWindow: time.Minute, FlapHold: time.Minute}}
	lc := &Lifecycle{Pool: r.pool, Clock: r.clk, Params: r.ing.Params}
	raise := pidError("Open", "Major", "2026/11/05 22:00:00")
	raise.Number = 5
	clear := pidError("Closed", "Cleared", "2026/11/05 22:00:03")
	clear.Number = 6
	r.clk.Advance(3 * time.Second)
	if _, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{raise, clear}); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(30 * time.Second)
	if res, err := lc.Tick(r.ctx); err != nil || res.Cleared != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	opened, cleared := r.openedCleared()
	if cleared.Sub(opened) != 3*time.Second {
		t.Fatalf("the hold does not lengthen the alarm: %v", cleared.Sub(opened))
	}
	var cn int
	_ = r.pool.QueryRow(r.ctx, `SELECT clear_number FROM alarm WHERE vdcm_id::text=$1`, r.id).Scan(&cn)
	if cn != 6 {
		t.Fatalf("clear_number = %d", cn)
	}
}

type fixedParams struct{ p Params }

func (f fixedParams) For(context.Context, Category, int, string) Params { return f.p }

// The database refuses a clear before the raise, whoever writes it (migration 00021).
func TestDatabaseGuardClampsAClearBeforeTheRaise(t *testing.T) {
	r := newRig(t)
	var id string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, opened_at, cleared_at, state)
		VALUES ($1::uuid,'monitor','guard','x','info', now(), now() - interval '5 seconds','cleared') RETURNING id::text`, r.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE id::text=$1 AND cleared_at < opened_at`, id); n != 0 {
		t.Fatal("insert not clamped")
	}
	if _, err := r.pool.Exec(r.ctx, `UPDATE alarm SET cleared_at = opened_at - interval '1 minute' WHERE id::text=$1`, id); err != nil {
		t.Fatal(err)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE id::text=$1 AND cleared_at < opened_at`, id); n != 0 {
		t.Fatal("update not clamped")
	}
}

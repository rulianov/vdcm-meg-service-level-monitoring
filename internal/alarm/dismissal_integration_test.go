//go:build integration

package alarm

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// An operator's delete of an active alarm leaves a dismissal: the device still reports the condition, and the next poll
// must not raise it again. The dismissal ends when the condition ends. (The delete itself is internal/query's
// DELETE /alarms/{id}; here it is done the way that handler does it, by SQL.)

func (r *rig) dismiss(origin, key string) {
	r.t.Helper()
	if _, err := r.pool.Exec(r.ctx, `DELETE FROM alarm WHERE vdcm_id::text=$1 AND origin=$2 AND identity_key=$3`, r.id, origin, key); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm_dismissal (vdcm_id, origin, identity_key, dismissed_by) VALUES ($1::uuid,$2,$3,'test')
		ON CONFLICT DO NOTHING`, r.id, origin, key); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) dismissals() int {
	return r.count(`SELECT count(*) FROM alarm_dismissal WHERE vdcm_id::text=$1`, r.id)
}

func (r *rig) alarms() int { return r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1`, r.id) }

func TestDismissedDeviceAlarmIsNotRaisedAgainWhileItHolds(t *testing.T) {
	r := newRig(t)
	open := pidError("Open", "Major", "2026/11/05 22:00:00")
	if res, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{open}); err != nil || res.Raised != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	r.dismiss("vdcm", open.IdentityKey())

	// The open set still carries it, poll after poll: nothing is raised, and the dismissal stays.
	for i := 0; i < 4; i++ {
		res, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{open})
		if err != nil || res.Raised != 0 || res.Ignored == 0 {
			t.Fatalf("poll %d: %+v %v", i, res, err)
		}
	}
	// A replayed history raise is held back too.
	if res, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{open}); err != nil || res.Raised != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if r.alarms() != 0 || r.dismissals() != 1 {
		t.Fatalf("alarms=%d dismissals=%d", r.alarms(), r.dismissals())
	}

	// The device ends the condition: its clear message releases the dismissal, and the next occurrence is a new alarm.
	if _, err := r.ing.ApplyHistory(r.ctx, r.id, []vdcm.RawAlarm{pidError("Closed", "Cleared", "2026/11/05 22:05:00")}); err != nil {
		t.Fatal(err)
	}
	if r.dismissals() != 0 {
		t.Fatal("a clear from the device must release the dismissal")
	}
	if res, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{open}); err != nil || res.Raised != 1 {
		t.Fatalf("the next occurrence must raise: %+v %v", res, err)
	}
}

func TestDismissalEndsWhenTheOpenSetNoLongerCarriesTheCondition(t *testing.T) {
	r := newRig(t)
	open := pidError("Open", "Major", "2026/11/05 22:00:00")
	r.dismiss("vdcm", open.IdentityKey())

	missed := func() int {
		return r.count(`SELECT missed_polls FROM alarm_dismissal WHERE vdcm_id::text=$1`, r.id)
	}
	// One read without it counts a miss; the condition coming back resets the count: a blip does not release.
	if _, err := r.ing.ReconcileOpen(r.ctx, r.id, nil); err != nil || missed() != 1 {
		t.Fatalf("missed=%d %v", missed(), err)
	}
	if _, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{open}); err != nil || missed() != 0 {
		t.Fatalf("missed=%d %v", missed(), err)
	}
	// MissedPollsToClear reads in a row without it: released.
	for i := 0; i < MissedPollsToClear; i++ {
		if _, err := r.ing.ReconcileOpen(r.ctx, r.id, nil); err != nil {
			t.Fatal(err)
		}
	}
	if r.dismissals() != 0 {
		t.Fatal("the condition ended: the dismissal must be released")
	}
	if res, err := r.ing.ReconcileOpen(r.ctx, r.id, []vdcm.RawAlarm{open}); err != nil || res.Raised != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestDismissedMonitorAlarmIsNotRaisedAgainWhileItHolds(t *testing.T) {
	r := newMonRig(t)
	r.inputLoss(true)
	r.inputLoss(true)
	var key string
	if err := r.pool.QueryRow(r.ctx, `SELECT identity_key FROM alarm WHERE vdcm_id::text=$1 AND origin='monitor' AND state<>'cleared'`, r.id).Scan(&key); err != nil {
		t.Fatalf("the status alarm was not raised: %v", err)
	}
	r.dismiss("monitor", key)

	for i := 0; i < 4; i++ {
		if res := r.inputLoss(true); res.Raised != 0 {
			t.Fatalf("evaluation %d raised a dismissed alarm: %+v", i, res)
		}
	}
	if r.open("monitor") != 0 || r.dismissals() != 1 {
		t.Fatalf("open=%d dismissals=%d", r.open("monitor"), r.dismissals())
	}
	// The gauge goes quiet: released after MissedPollsToClear evaluations, and the monitor goes idle only then.
	for i := 0; i < MissedPollsToClear; i++ {
		r.inputLoss(false)
	}
	if r.dismissals() != 0 {
		t.Fatal("the condition ended: the dismissal must be released")
	}
	r.inputLoss(true)
	if res := r.inputLoss(true); res.Raised != 1 {
		t.Fatalf("a new occurrence must raise: %+v", res)
	}
}

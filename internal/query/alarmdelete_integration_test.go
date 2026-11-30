//go:build integration

package query

import (
	"context"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/platform/clock"
)

func (e *env) count(q string, args ...any) (n int) {
	e.t.Helper()
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return
}

func (e *env) alarmID(name string) string {
	e.t.Helper()
	var id string
	if err := e.pool.QueryRow(context.Background(), `SELECT id::text FROM alarm WHERE vdcm_id::text=$1 AND name=$2 ORDER BY opened_at DESC LIMIT 1`, e.id, name).Scan(&id); err != nil {
		e.t.Fatalf("no alarm %q: %v", name, err)
	}
	return id
}

var nodeLicensing = vdcm.RawAlarm{App: "Node", Text: "Licensing Warning", TypeID: 847, Board: 0, Port: 65535, TSRef: 4294967295, Sub1: 65535, Sub2: 65535, Severity: "Warning", Status: "Open"}

func TestDeleteAlarmInAnyState(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	ing := &alarm.Ingestor{Pool: e.pool, Clock: clock.NewFake(time.Now()), Params: alarm.NoSoak{}}
	id := e.alarmID("Licensing Warning")
	path := "/api/v1/alarms/" + id

	// Who may, and what is refused.
	if e.send("DELETE", path, "", nil, nil) != 401 || e.send("DELETE", path, "viewer", nil, nil) != 403 || e.send("DELETE", path, "operator", nil, nil) != 403 {
		t.Fatal("only an engineer may delete an alarm")
	}
	if e.send("DELETE", "/api/v1/alarms/not-a-uuid", "engineer", nil, nil) != 404 ||
		e.send("DELETE", "/api/v1/alarms/00000000-0000-0000-0000-000000000000", "engineer", nil, nil) != 404 {
		t.Fatal("an unknown alarm is 404")
	}
	if e.send("DELETE", path+"?reraise=maybe", "engineer", nil, nil) != 422 {
		t.Fatal("a bad reraise is 422")
	}
	if e.count(`SELECT count(*) FROM alarm WHERE id::text=$1`, id) != 1 {
		t.Fatal("a refused request must delete nothing")
	}

	// An open, acknowledged alarm with a comment: everything that hangs on it goes, and the answer says it is held.
	if e.send("POST", path+"/ack", "operator", map[string]any{"comment": "looking"}, nil) != 200 {
		t.Fatal("ack")
	}
	if e.count(`SELECT count(*) FROM alarm_event WHERE alarm_id::text=$1`, id) == 0 || e.count(`SELECT count(*) FROM alarm_comment WHERE alarm_id::text=$1`, id) == 0 {
		t.Fatal("the alarm should have events and a comment before the delete")
	}
	var out struct {
		ID       string
		Deleted  bool
		Held     bool
		WasState string
	}
	if code := e.send("DELETE", path, "engineer", nil, &out); code != 200 || !out.Deleted || !out.Held || out.WasState != "open" || out.ID != id {
		t.Fatalf("%d %+v", code, out)
	}
	for _, q := range []string{`SELECT count(*) FROM alarm WHERE id::text=$1`, `SELECT count(*) FROM alarm_event WHERE alarm_id::text=$1`,
		`SELECT count(*) FROM alarm_comment WHERE alarm_id::text=$1`, `SELECT count(*) FROM alarm_impact WHERE alarm_id::text=$1`} {
		if n := e.count(q, id); n != 0 {
			t.Fatalf("%s: %d rows left", q, n)
		}
	}
	if e.get(path, nil) != 404 || e.send("DELETE", path, "engineer", nil, nil) != 404 {
		t.Fatal("a deleted alarm is gone, and deleting it again is 404")
	}
	// Held: the device still reports it and the next poll does not bring it back.
	if res, err := ing.ReconcileOpen(ctx, e.id, []vdcm.RawAlarm{nodeLicensing}); err != nil || res.Raised != 0 {
		t.Fatalf("a held alarm came back: %+v %v", res, err)
	}
	if e.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND name='Licensing Warning'`, e.id) != 0 {
		t.Fatal("a held alarm must stay deleted while the condition holds")
	}

	// The condition ends and comes back: a new alarm. Delete that one with reraise=allow: it returns at the next poll.
	for i := 0; i < alarm.MissedPollsToClear; i++ {
		if _, err := ing.ReconcileOpen(ctx, e.id, nil); err != nil {
			t.Fatal(err)
		}
	}
	if res, err := ing.ReconcileOpen(ctx, e.id, []vdcm.RawAlarm{nodeLicensing}); err != nil || res.Raised != 1 {
		t.Fatalf("a new occurrence must raise: %+v %v", res, err)
	}
	id2 := e.alarmID("Licensing Warning")
	if code := e.send("DELETE", "/api/v1/alarms/"+id2+"?reraise=allow", "engineer", nil, &out); code != 200 || out.Held {
		t.Fatalf("%d %+v", code, out)
	}
	if res, err := ing.ReconcileOpen(ctx, e.id, []vdcm.RawAlarm{nodeLicensing}); err != nil || res.Raised != 1 {
		t.Fatalf("reraise=allow: the condition still holds, so it comes back: %+v %v", res, err)
	}

	// A cleared alarm can be deleted too, and needs no hold.
	for i := 0; i < alarm.MissedPollsToClear; i++ {
		if _, err := ing.ReconcileOpen(ctx, e.id, nil); err != nil {
			t.Fatal(err)
		}
	}
	id3 := e.alarmID("Licensing Warning")
	var st string
	if err := e.pool.QueryRow(ctx, `SELECT state FROM alarm WHERE id::text=$1`, id3).Scan(&st); err != nil || st != "cleared" {
		t.Fatalf("state %q %v", st, err)
	}
	if code := e.send("DELETE", "/api/v1/alarms/"+id3, "engineer", nil, &out); code != 200 || out.Held || out.WasState != "cleared" {
		t.Fatalf("%d %+v", code, out)
	}
	if e.count(`SELECT count(*) FROM alarm_dismissal WHERE vdcm_id::text=$1`, e.id) != 0 {
		t.Fatal("a cleared alarm leaves no dismissal")
	}
}

// The root alarm of an incident is deleted: the incident follows on the engine's next pass instead of dangling.
func TestDeleteRootAlarmOfAnIncident(t *testing.T) {
	e := setup(t)
	runEngine(t)
	id := e.alarmID("TS Loss")
	var inc string
	if err := e.pool.QueryRow(context.Background(), `SELECT incident_id::text FROM alarm WHERE id::text=$1`, id).Scan(&inc); err != nil || inc == "" {
		t.Fatalf("the TS Loss alarm should be in an incident: %q %v", inc, err)
	}
	var out struct{ IncidentID *string }
	if code := e.send("DELETE", "/api/v1/alarms/"+id, "engineer", nil, &out); code != 200 || out.IncidentID == nil || *out.IncidentID != inc {
		t.Fatalf("%d %+v", code, out)
	}
	runEngine(t)
	var state string
	if err := e.pool.QueryRow(context.Background(), `SELECT state FROM incident WHERE id::text=$1`, inc).Scan(&state); err != nil || state != "resolved" {
		t.Fatalf("an incident without alarms must resolve: %q %v", state, err)
	}
	if n := e.count(`SELECT count(*) FROM incident_alarm WHERE incident_id::text=$1`, inc); n != 0 {
		t.Fatalf("%d alarms still in the incident", n)
	}
}

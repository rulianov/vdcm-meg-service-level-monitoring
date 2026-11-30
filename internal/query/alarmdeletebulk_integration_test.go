//go:build integration

package query

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
)

// bulkAuditGuard is the test guard that also writes the audit log, as the real auth service does: the handlers audit only
// when their guard can.
type bulkAuditGuard struct {
	fakeGuard
	svc *auth.Service
}

func (g bulkAuditGuard) Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any) {
	g.svc.Audit(ctx, p, action, target, before, after)
}

// withAudit makes the env's mux write the audit log into the test database.
func (e *env) withAudit() {
	e.t.Helper()
	clk := clock.NewFake(time.Now())
	mux := http.NewServeMux()
	g := bulkAuditGuard{svc: auth.NewService(auth.NewPGStore(e.pool), clk, auth.Config{}, nil)}
	(&Handlers{Pool: e.pool, Auth: g, Clock: clk}).Register(mux)
	e.mux = mux
}

// rawAlarms are the three alarms setup raises, as the device reports them (same as setup), plus an extra node alarm.
func rawAlarms() (a1, a2, node, extra vdcm.RawAlarm) {
	mk := func(text string, typeID int, sev, ts string) vdcm.RawAlarm {
		return vdcm.RawAlarm{App: "XGRESS", Text: text, TypeID: typeID, Board: 1, Port: 0, TSRef: 4294967295, Sub1: 65535, Sub2: 65535,
			Severity: sev, Status: "Open", Subject: "subject " + text, Detail: map[string][]string{"TS": {ts}}}
	}
	a1 = mk("TS Loss", 55, "Major", "233.1.1.1:50000")
	a2 = mk("PTS Error", 933, "Warning", "233.1.1.2:50000")
	extra = nodeLicensing
	extra.Text, extra.TypeID = "Fan Warning", 848
	return a1, a2, nodeLicensing, extra
}

type delResp struct {
	Results []struct {
		ID, Status, WasState, Message string
		Held                          *bool
	}
	Counts struct{ Requested, Deleted, NotFound, Errors, Held int }
}

func (r delResp) item(id string) (st string, held *bool, was string) {
	for _, it := range r.Results {
		if it.ID == id {
			return it.Status, it.Held, it.WasState
		}
	}
	return "missing", nil, ""
}

func (e *env) alarmRows(id string) (events, comments, impacts, members int) {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM alarm_event WHERE alarm_id::text=$1`, id),
		e.count(`SELECT count(*) FROM alarm_comment WHERE alarm_id::text=$1`, id),
		e.count(`SELECT count(*) FROM alarm_impact WHERE alarm_id::text=$1`, id),
		e.count(`SELECT count(*) FROM incident_alarm WHERE alarm_id::text=$1`, id)
}

func TestBulkDeleteAlarms(t *testing.T) {
	e := setup(t)
	e.withAudit()
	runEngine(t)
	ctx := context.Background()
	a1, a2, node, extra := rawAlarms()
	ing := &alarm.Ingestor{Pool: e.pool, Clock: clock.NewFake(time.Now()), Params: alarm.NoSoak{}}
	if res, err := ing.ReconcileOpen(ctx, e.id, []vdcm.RawAlarm{a1, a2, node, extra}); err != nil || res.Raised != 1 {
		t.Fatalf("the extra alarm: %+v %v", res, err)
	}
	runEngine(t)

	tsLoss, pts, lic, fan := e.alarmID("TS Loss"), e.alarmID("PTS Error"), e.alarmID("Licensing Warning"), e.alarmID("Fan Warning")
	var inc string
	if err := e.pool.QueryRow(ctx, `SELECT incident_id::text FROM alarm WHERE id::text=$1`, tsLoss).Scan(&inc); err != nil || inc == "" {
		t.Fatalf("TS Loss should be in an incident: %q %v", inc, err)
	}
	// An acknowledged alarm with a comment that flaps, a cleared one, an open one that is in an incident, and a Fan
	// Warning that must survive: its delete is made to fail.
	if e.send("POST", "/api/v1/alarms/"+pts+"/ack", "operator", map[string]any{"comment": "looking"}, nil) != 200 {
		t.Fatal("ack")
	}
	if _, err := e.pool.Exec(ctx, `UPDATE alarm SET state='flapping' WHERE id::text=$1`, pts); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE alarm SET state='cleared', cleared_at=now() WHERE id::text=$1`, lic); err != nil {
		t.Fatal(err)
	}
	if ev, _, imp, mem := e.alarmRows(tsLoss); ev == 0 || imp == 0 || mem == 0 {
		t.Fatalf("TS Loss should have events, impact and an incident: %d %d %d", ev, imp, mem)
	}
	if ev, cm, _, _ := e.alarmRows(pts); ev == 0 || cm == 0 {
		t.Fatalf("PTS Error should have events and a comment: %d %d", ev, cm)
	}
	fanEvents, _, fanImpact, _ := e.alarmRows(fan)

	// The delete of Fan Warning fails in the database; the others must not notice.
	trigger := fmt.Sprintf(`CREATE FUNCTION bulk_delete_test_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'test: refuse'; END $$;
		CREATE TRIGGER bulk_delete_test_fail BEFORE DELETE ON alarm FOR EACH ROW WHEN (OLD.id = '%s'::uuid) EXECUTE FUNCTION bulk_delete_test_fail()`, fan)
	if _, err := e.pool.Exec(ctx, trigger); err != nil {
		t.Fatal(err)
	}
	dropped := false
	drop := func() {
		if !dropped {
			dropped = true
			_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER bulk_delete_test_fail ON alarm; DROP FUNCTION bulk_delete_test_fail()`)
		}
	}
	t.Cleanup(drop)

	// Who may.
	path := "/api/v1/alarms/delete"
	req := map[string]any{"ids": []string{tsLoss}}
	if e.send("POST", path, "", req, nil) != 401 || e.send("POST", path, "viewer", req, nil) != 403 || e.send("POST", path, "operator", req, nil) != 403 {
		t.Fatal("only an engineer may delete alarms")
	}
	for _, bad := range []any{map[string]any{"ids": []string{}}, map[string]any{"ids": []string{tsLoss}, "reraise": "maybe"}} {
		if e.send("POST", path, "engineer", bad, nil) != 422 {
			t.Fatalf("%v must be 422", bad)
		}
	}
	if e.count(`SELECT count(*) FROM alarm WHERE id::text=$1`, tsLoss) != 1 || e.count(`SELECT count(*) FROM audit_log WHERE (action='alarm.delete' AND target=$1) OR (action='alarm.delete_bulk' AND after->'ids' @> to_jsonb($1::text))`, tsLoss) != 0 {
		t.Fatal("a refused request must delete and audit nothing")
	}

	unknown := "00000000-0000-4000-8000-000000000042"
	var out delResp
	ids := []string{tsLoss, pts, unknown, lic, "not-a-uuid", tsLoss, fan} // default reraise: hold
	if code := e.send("POST", path, "engineer", map[string]any{"ids": ids}, &out); code != 200 {
		t.Fatalf("%d", code)
	}
	if out.Counts.Requested != 6 || out.Counts.Deleted != 3 || out.Counts.NotFound != 2 || out.Counts.Errors != 1 || out.Counts.Held != 2 || len(out.Results) != 6 {
		t.Fatalf("counts %+v results %+v", out.Counts, out.Results)
	}
	for _, c := range []struct {
		id, status, was string
		held            bool
	}{{tsLoss, "deleted", "open", true}, {pts, "deleted", "flapping", true}, {lic, "deleted", "cleared", false}} {
		st, held, was := out.item(c.id)
		if st != c.status || was != c.was || held == nil || *held != c.held {
			t.Errorf("%s: %s %v %q", c.id, st, held, was)
		}
	}
	for _, id := range []string{unknown, "not-a-uuid"} {
		if st, held, was := out.item(id); st != "notFound" || held != nil || was != "" {
			t.Errorf("%s: %s %v %q", id, st, held, was)
		}
	}
	if st, held, _ := out.item(fan); st != "error" || held != nil {
		t.Errorf("fan: %s %v", st, held)
	}
	for _, it := range out.Results {
		if it.Status != "deleted" && it.Message == "" {
			t.Errorf("%s has no message", it.ID)
		}
		if it.Status == "error" && it.Message != "could not delete the alarm" {
			t.Errorf("the error must not leak details: %q", it.Message)
		}
	}

	// Cascades: the three are gone with everything that hung on them.
	for _, id := range []string{tsLoss, pts, lic} {
		if ev, cm, imp, mem := e.alarmRows(id); ev+cm+imp+mem != 0 || e.count(`SELECT count(*) FROM alarm WHERE id::text=$1`, id) != 0 {
			t.Errorf("%s: %d events %d comments %d impacts %d memberships left", id, ev, cm, imp, mem)
		}
	}
	// The failed one is exactly as it was: its transaction rolled back.
	if ev, _, imp, _ := e.alarmRows(fan); ev != fanEvents || imp != fanImpact || e.count(`SELECT count(*) FROM alarm WHERE id::text=$1 AND state='open'`, fan) != 1 {
		t.Errorf("fan warning changed: %d events %d impacts", ev, imp)
	}
	// Dismissals: the open and the flapping alarm are held, the cleared one and the failed one are not.
	var keys []string
	rows, err := e.pool.Query(ctx, `SELECT alarm_name FROM alarm_dismissal WHERE vdcm_id::text=$1 ORDER BY alarm_name`, e.id)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, n)
	}
	rows.Close()
	if !slices.Equal(keys, []string{"PTS Error", "TS Loss"}) {
		t.Fatalf("dismissals %q", keys)
	}

	// Audit: one alarm.delete per deleted alarm (a copy of it, reraise, held), none for the others, one summary.
	for _, c := range []struct {
		id, name, state string
		held            bool
	}{{tsLoss, "TS Loss", "open", true}, {pts, "PTS Error", "flapping", true}, {lic, "Licensing Warning", "cleared", false}} {
		var n int
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='alarm.delete' AND target=$1 AND actor='t'
			AND before->>'name'=$2 AND before->>'state'=$3 AND before->>'vdcmId'=$4 AND (after->>'held')::boolean=$5 AND after->>'reraise'='hold'`,
			c.id, c.name, c.state, e.id, c.held).Scan(&n); err != nil || n != 1 {
			t.Errorf("alarm.delete audit of %s: %d %v", c.name, n, err)
		}
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action='alarm.delete' AND target IN ($1,$2)`, fan, unknown); n != 0 {
		t.Errorf("%d audit records for alarms that were not deleted", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action='alarm.delete_bulk' AND target='batch' AND actor='t' AND after->'ids' @> to_jsonb($1::text)`, tsLoss); n != 1 {
		t.Fatalf("summary records: %d", n)
	}
	var sum struct {
		Reraise string
		Actor   string
		IDs     []string
		Deleted []string
		Counts  struct{ Requested, Deleted, NotFound, Errors, Held int }
	}
	if err := e.pool.QueryRow(ctx, `SELECT after FROM audit_log WHERE action='alarm.delete_bulk' AND after->'ids' @> to_jsonb($1::text)`, tsLoss).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	if sum.Reraise != "hold" || sum.Actor != "t" || len(sum.IDs) != 6 || !slices.Equal(sum.Deleted, []string{tsLoss, pts, lic}) ||
		sum.Counts.Requested != 6 || sum.Counts.Deleted != 3 || sum.Counts.NotFound != 2 || sum.Counts.Errors != 1 || sum.Counts.Held != 2 {
		t.Fatalf("summary %+v", sum)
	}

	// Incident and service health follow on the engine's next pass, as after a single delete.
	runEngine(t)
	var state string
	if err := e.pool.QueryRow(ctx, `SELECT state FROM incident WHERE id::text=$1`, inc).Scan(&state); err != nil || state != "resolved" {
		t.Fatalf("an incident without alarms must resolve: %q %v", state, err)
	}
	if _, err := (&service.HealthUpdater{Pool: e.pool, Clock: clock.NewFake(time.Now())}).Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	var svcs svcList
	if e.get("/api/v1/services?vdcmId="+e.id, &svcs) != 200 {
		t.Fatal("services")
	}
	for _, s := range svcs.Items {
		if s.Name == "Channel 1" || s.Name == "Channel 2" {
			if s.Health != "OK" || s.AlarmCount != 0 {
				t.Errorf("%s: %s with %d alarms after its alarm was deleted", s.Name, s.Health, s.AlarmCount)
			}
		}
	}

	// The device still reports everything. Held: nothing comes back for TS Loss and PTS Error. The cleared Licensing
	// Warning had no dismissal, so its condition raises a new alarm.
	if res, err := ing.ReconcileOpen(ctx, e.id, []vdcm.RawAlarm{a1, a2, node, extra}); err != nil || res.Raised != 1 {
		t.Fatalf("raised %+v %v", res, err)
	}
	if e.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND name IN ('TS Loss','PTS Error')`, e.id) != 0 {
		t.Fatal("held alarms must stay deleted while the device reports them")
	}
	if e.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND name='Licensing Warning' AND state='open'`, e.id) != 1 {
		t.Fatal("a delete of a cleared alarm holds nothing: a new occurrence raises")
	}

	// A replay finds them gone; once the failure is gone the last one goes too.
	drop()
	out = delResp{}
	if code := e.send("POST", path, "admin", map[string]any{"ids": []string{tsLoss, pts, fan}, "reraise": "allow"}, &out); code != 200 ||
		out.Counts.Requested != 3 || out.Counts.Deleted != 1 || out.Counts.NotFound != 2 || out.Counts.Errors != 0 || out.Counts.Held != 0 {
		t.Fatalf("%d %+v", code, out)
	}
	if st, held, was := out.item(fan); st != "deleted" || held == nil || *held || was != "open" {
		t.Errorf("fan: %s %v %q", st, held, was)
	}
	// reraise=allow leaves no dismissal behind (the two from before are still there).
	if e.count(`SELECT count(*) FROM alarm_dismissal WHERE vdcm_id::text=$1`, e.id) != 2 {
		t.Fatal("allow must not add a dismissal")
	}
}

// reraise=allow: an active alarm is deleted without a dismissal and returns at the next poll.
func TestBulkDeleteAllowLeavesNothingBehind(t *testing.T) {
	e := setup(t)
	e.withAudit()
	runEngine(t)
	ctx := context.Background()
	a1, a2, node, _ := rawAlarms()
	ing := &alarm.Ingestor{Pool: e.pool, Clock: clock.NewFake(time.Now()), Params: alarm.NoSoak{}}
	ids := []string{e.alarmID("TS Loss"), e.alarmID("PTS Error"), e.alarmID("Licensing Warning")}
	var out delResp
	if code := e.send("POST", "/api/v1/alarms/delete", "engineer", map[string]any{"ids": ids, "reraise": "allow"}, &out); code != 200 ||
		out.Counts.Deleted != 3 || out.Counts.Held != 0 || out.Counts.NotFound != 0 || out.Counts.Errors != 0 {
		t.Fatalf("%d %+v", code, out)
	}
	for _, it := range out.Results {
		if it.Held == nil || *it.Held {
			t.Errorf("%+v: allow holds nothing", it)
		}
	}
	if e.count(`SELECT count(*) FROM alarm_dismissal WHERE vdcm_id::text=$1`, e.id) != 0 {
		t.Fatal("reraise=allow leaves no dismissal")
	}
	if res, err := ing.ReconcileOpen(ctx, e.id, []vdcm.RawAlarm{a1, a2, node}); err != nil || res.Raised != 3 {
		t.Fatalf("the condition still holds, so all three come back: %+v %v", res, err)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action='alarm.delete' AND target = ANY($1::text[]) AND after->>'reraise'='allow' AND after->>'held'='false'`, ids); n != 3 {
		t.Fatalf("alarm.delete records: %d", n)
	}
}

// 200 ids go through, 201 are refused whole.
func TestBulkDeleteLimitAgainstDatabase(t *testing.T) {
	e := setup(t)
	ids := make([]string, 201)
	for i := range ids {
		ids[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
	}
	var out delResp
	if code := e.send("POST", "/api/v1/alarms/delete", "engineer", map[string]any{"ids": ids}, &out); code != 422 {
		t.Fatalf("201 ids: %d", code)
	}
	if code := e.send("POST", "/api/v1/alarms/delete", "engineer", map[string]any{"ids": ids[:200]}, &out); code != 200 || out.Counts.Requested != 200 || out.Counts.NotFound != 200 {
		t.Fatalf("200 ids: %d %+v", code, out.Counts)
	}
}

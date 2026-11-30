//go:build integration

package reports

import (
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/sla"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/internal/timeline"
)

type fakeGuard struct{}

func (fakeGuard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		if role == "" {
			w.WriteHeader(401)
			return
		}
		if !role.AtLeast(min) {
			w.WriteHeader(403)
			return
		}
		next(w, r)
	})
}

type rig struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	clk    *clock.Fake
	job    *sla.Job
	calc   *sla.Calculator
	up     *service.HealthUpdater
	mux    *http.ServeMux
	svc    string
	vdcm   string
	entity string
	tag    string
	day0   time.Time
}

func (r *rig) exec(sql string, args ...any) {
	r.t.Helper()
	if _, err := r.pool.Exec(r.ctx, sql, args...); err != nil {
		r.t.Fatalf("%s: %v", sql, err)
	}
}

func (r *rig) id(sql string, args ...any) string {
	r.t.Helper()
	var id string
	if err := r.pool.QueryRow(r.ctx, sql, args...).Scan(&id); err != nil {
		r.t.Fatalf("%s: %v", sql, err)
	}
	return id
}

func (r *rig) at(h, m int) time.Time {
	return r.day0.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
}

func (r *rig) set(t time.Time) { r.clk.Advance(t.Sub(r.clk.Now())) }

// step advances the fake clock to t and runs one health refresh (which beats).
func (r *rig) step(t time.Time) {
	r.t.Helper()
	r.set(t)
	if _, err := r.up.Refresh(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) get(path, accept string, out any) (int, string) {
	r.t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-Test-Role", "viewer")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	if out != nil && rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			r.t.Fatalf("%v\n%s", err, rec.Body)
		}
	}
	return rec.Code, rec.Body.String()
}

// newRig builds one service on one vDCM with an entity, and a fake clock at
// 2026-11-02 00:00 UTC (the partitions of November 2026 exist).
func newRig(t *testing.T) *rig {
	t.Helper()
	dsn := os.Getenv("VDCM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	tag := hex.EncodeToString(b)
	day0 := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	clk := clock.NewFake(day0)
	r := &rig{t: t, ctx: ctx, pool: pool, clk: clk, day0: day0, tag: tag}
	// Coverage is global; this is a private database and a fake time line.
	r.exec(`DELETE FROM sla_coverage`)
	r.exec(`DELETE FROM kpi_daily`)
	r.exec(`DELETE FROM kpi_vdcm_daily`)
	r.vdcm = r.id(`INSERT INTO vdcm (name, mgmt_host, rest_state, health) VALUES ($1,$2,'up','OK') RETURNING id::text`,
		"rep-"+tag, "10.250."+itoa(int(b[0]))+"."+itoa(int(b[1])))
	r.svc = r.id(`INSERT INTO service (name, health, health_since, tags) VALUES ($1,'OK',$2,ARRAY[$3]) RETURNING id::text`, "Channel "+tag, day0, "tag-"+tag)
	r.entity = r.id(`INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'output_service','n1','Out 1') RETURNING id::text`, r.vdcm)
	r.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'output')`, r.svc, r.entity)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, r.svc)
		_, _ = pool.Exec(ctx, `DELETE FROM state_interval WHERE subject_id::text IN ($1,$2)`, r.svc, r.vdcm)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, r.vdcm)
		_, _ = pool.Exec(ctx, `DELETE FROM sla_coverage`)
	})

	store := &sla.Store{Pool: pool}
	r.calc = &sla.Calculator{Store: store, Clock: clk, Maint: sla.PGMaintenance{Store: &maintenance.Store{Pool: pool}}}
	r.job = &sla.Job{Calc: r.calc, Clock: clk, BeatEvery: time.Second, Tolerance: 45 * time.Minute, RecentDays: 3}
	r.up = &service.HealthUpdater{Pool: pool, Clock: clk, AfterRefresh: r.job.Beat}
	r.mux = http.NewServeMux()
	(&timeline.Handlers{Auth: fakeGuard{}, Builder: &timeline.Builder{Pool: pool, Store: store, Maint: &maintenance.Store{Pool: pool}, Clock: clk}}).Register(r.mux)
	(&Handlers{Auth: fakeGuard{}, Clock: clk, Reporter: &Reporter{Calc: r.calc, Store: store, Pool: pool}}).Register(r.mux)
	return r
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// history plays a day: OK from 00:00, a 30-minute ALARM at 10:00 caused by an
// alarm, the monitor stopped from 11:00 to 15:30, OK again until 20:00.
func (r *rig) history() (alarmID string) {
	r.t.Helper()
	// The monitor starts watching: the first heartbeat opens the coverage.
	r.step(r.at(0, 0))
	if err := r.job.Housekeeping(r.ctx); err != nil {
		r.t.Fatal(err)
	}
	for m := 30; m <= 9*60+30; m += 30 {
		r.step(r.at(0, m))
	}
	alarmID = r.id(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm','k-'||$2,'TS Loss','critical','loss',$3::uuid,$4,'open') RETURNING id::text`, r.vdcm, r.tag, r.entity, r.at(10, 0))
	r.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,'raised','history','{}')`, alarmID, r.at(10, 0))
	r.step(r.at(10, 0))
	r.exec(`UPDATE alarm SET state='cleared', cleared_at=$2 WHERE id::text=$1`, alarmID, r.at(10, 30))
	r.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,'cleared','history','{}')`, alarmID, r.at(10, 30))
	r.step(r.at(10, 30))
	r.step(r.at(11, 0))
	// The monitor is down until 15:30: no refresh, so no heartbeat either.
	for m := 15*60 + 30; m <= 20*60; m += 30 {
		r.step(r.at(m/60, m%60))
	}
	return alarmID
}

func TestHistoryTimelineAndAvailabilityEndToEnd(t *testing.T) {
	r := newRig(t)
	alarmID := r.history()

	// The health updater recorded the transitions, with the alarm that caused the first.
	var states, withCause int
	var cause *string
	_ = r.pool.QueryRow(r.ctx, `SELECT count(*), count(cause_alarm_id) FROM state_interval WHERE subject_type='service' AND subject_id::text=$1`, r.svc).Scan(&states, &withCause)
	if states != 3 || withCause != 1 {
		t.Fatalf("intervals %d, with a cause %d", states, withCause)
	}
	_ = r.pool.QueryRow(r.ctx, `SELECT cause_alarm_id::text FROM state_interval WHERE subject_type='service' AND subject_id::text=$1 AND state='ALARM'`, r.svc).Scan(&cause)
	if cause == nil || *cause != alarmID {
		t.Fatalf("cause %v want %s", cause, alarmID)
	}
	// Refreshing again with nothing changed writes nothing.
	var xminBefore, xminAfter string
	_ = r.pool.QueryRow(r.ctx, `SELECT string_agg(xmin::text, ',') FROM state_interval WHERE subject_id::text=$1`, r.svc).Scan(&xminBefore)
	r.step(r.at(20, 5))
	_ = r.pool.QueryRow(r.ctx, `SELECT string_agg(xmin::text, ',') FROM state_interval WHERE subject_id::text=$1`, r.svc).Scan(&xminAfter)
	if xminBefore != xminAfter {
		t.Fatal("an unchanged refresh rewrote state intervals")
	}
	var segs int
	_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FROM sla_coverage`).Scan(&segs)
	if segs != 2 {
		t.Fatalf("coverage segments = %d, want 2 (the stop is a gap)", segs)
	}

	period := sla.Span{From: r.at(0, 0), To: r.at(24, 0)}
	figs, meta, err := r.calc.Compute(r.ctx, sla.KindService, []sla.Subject{{ID: r.svc}}, period)
	if err != nil || meta.Origin == nil {
		t.Fatalf("%v %+v", err, meta)
	}
	f := figs[r.svc]
	// Watched 00:00-11:00 and 15:30-20:05; the 4.5 hours between are unmonitored, not OK.
	if f.Alarm != 1800 || f.Unmonitored != 16200 || f.OK != (11*3600-1800)+(4*3600+35*60) || f.Outages != 1 || f.Restored != 1 {
		t.Fatalf("%+v", f.Summary)
	}
	if a, ok := f.Availability(sla.Policy{}); !ok || a < 0.9679 || a > 0.9680 { // 54300 / (54300 + 1800)
		t.Fatalf("availability %v", a)
	}

	// Timeline: merged, newest first, filterable.
	var tl struct {
		Items []timeline.Item `json:"items"`
		Total int             `json:"total"`
		Bands []timeline.Band `json:"bands"`
	}
	if code, body := r.get("/api/v1/services/"+r.svc+"/timeline?from=2026-11-02&to=2026-11-03", "", &tl); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	kinds := map[string]int{}
	for _, it := range tl.Items {
		kinds[it.Kind+"/"+it.Sub]++
	}
	if kinds["alarm/raised"] != 1 || kinds["alarm/cleared"] != 1 || kinds["state/service"] < 3 {
		t.Fatalf("%v", kinds)
	}
	for i := 1; i < len(tl.Items); i++ {
		if tl.Items[i].At.After(tl.Items[i-1].At) {
			t.Fatal("not newest first")
		}
	}
	var unmon int64
	for _, b := range tl.Bands {
		if b.Cat == sla.Unmonitored {
			unmon += int64(b.To.Sub(b.From) / time.Second)
		}
	}
	if unmon != 16200 {
		t.Fatalf("band unmonitored = %d", unmon)
	}
	var onlyAlarm struct{ Total int }
	_, _ = r.get("/api/v1/services/"+r.svc+"/timeline?from=2026-11-02&to=2026-11-03&kind=alarm&severity=critical&q=ts+loss", "", &onlyAlarm)
	if onlyAlarm.Total != 2 {
		t.Fatalf("filtered total %d", onlyAlarm.Total)
	}
	if code, _ := r.get("/api/v1/services/"+r.svc+"/timeline?kind=nope", "", nil); code != 400 {
		t.Fatalf("bad kind: %d", code)
	}
	if code, _ := r.get("/api/v1/services/00000000-0000-0000-0000-000000000000/timeline", "", nil); code != 404 {
		t.Fatalf("unknown service: %d", code)
	}

	// Availability report: JSON and CSV agree, and the numbers match.
	var rep struct {
		Items  []Row `json:"items"`
		Totals Row   `json:"totals"`
	}
	path := "/api/v1/reports/availability?from=2026-11-02&to=2026-11-03&groupBy=service&serviceId=" + r.svc
	if code, body := r.get(path, "", &rep); code != 200 || len(rep.Items) != 1 {
		t.Fatalf("%d %s", code, body)
	}
	row := rep.Items[0]
	if row.AlarmSeconds != 1800 || row.Outages != 1 || row.MTTRSeconds == nil || *row.MTTRSeconds != 1800 || row.CollectingSince == nil {
		t.Fatalf("%+v", row)
	}
	code, body := r.get(path, "text/csv", nil)
	if code != 200 {
		t.Fatal(code)
	}
	cr, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil || len(cr) != 3 || cr[1][0] != r.svc {
		t.Fatalf("%v %v", err, cr)
	}
	if code, _ := r.get(path+"&format=csv", "", nil); code != 200 {
		t.Fatal("format=csv")
	}
	if code, _ := r.get("/api/v1/reports/availability.csv?from=2026-11-02&to=2026-11-03", "", nil); code != 200 {
		t.Fatal("availability.csv")
	}
	// By tag, and by vDCM (the vDCM itself has history from the first refresh).
	var byTag struct{ Items []Row }
	_, _ = r.get("/api/v1/reports/availability?from=2026-11-02&to=2026-11-03&groupBy=tag&tag=tag-"+r.tag, "", &byTag)
	if len(byTag.Items) != 1 || byTag.Items[0].Key != "tag-"+r.tag || byTag.Items[0].AlarmSeconds != 1800 {
		t.Fatalf("%+v", byTag.Items)
	}
	var byVDCM struct{ Items []Row }
	_, _ = r.get("/api/v1/reports/availability?from=2026-11-02&to=2026-11-03&groupBy=vdcm&vdcmId="+r.vdcm, "", &byVDCM)
	if len(byVDCM.Items) != 1 || byVDCM.Items[0].VDCMID != r.vdcm {
		t.Fatalf("%+v", byVDCM.Items)
	}

	// Top offenders: the service has 30 minutes of downtime.
	var top struct{ Items []Offender }
	_, _ = r.get("/api/v1/reports/top-offenders?from=2026-11-02&to=2026-11-03&kind=service&serviceId="+r.svc, "", &top)
	if len(top.Items) != 1 || top.Items[0].DowntimeSeconds != 1800 || top.Items[0].Outages != 1 {
		t.Fatalf("%+v", top.Items)
	}

	// Roles: nothing without a session.
	req := httptest.NewRequest("GET", path, nil)
	rec := httptest.NewRecorder()
	r.mux.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}
}

func TestRollupEqualsExactComputation(t *testing.T) {
	r := newRig(t)
	r.history()
	// The service stays OK for the next days while the monitor keeps watching.
	r.exec(`UPDATE sla_coverage SET to_at=$1 WHERE id=(SELECT max(id) FROM sla_coverage)`, r.at(10*24, 0))
	r.set(r.at(10*24, 0))
	n, err := r.job.Rollup(r.ctx)
	if err != nil || n == 0 {
		t.Fatalf("rollup wrote %d rows: %v", n, err)
	}
	var rows int
	_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FROM kpi_daily WHERE service_id::text=$1`, r.svc).Scan(&rows)
	if rows != 10 { // November 2 to 11; the 12th has no time yet
		t.Fatalf("kpi_daily rows = %d", rows)
	}
	// Running it again with nothing changed writes nothing (no churn), apart from today's row.
	n2, err := r.job.Rollup(r.ctx)
	if err != nil || n2 != 0 {
		t.Fatalf("second roll-up wrote %d rows: %v", n2, err)
	}

	subs := []sla.Subject{{ID: r.svc}}
	period := sla.Span{From: r.at(0, 0), To: r.at(10*24, 0)}
	rolled, meta, err := r.calc.Compute(r.ctx, sla.KindService, subs, period)
	if err != nil {
		t.Fatal(err)
	}
	if meta.FromRollup != 10 {
		t.Fatalf("expected 10 days from the roll-up, got %d", meta.FromRollup)
	}
	exactCalc := *r.calc
	exactCalc.ExactMax = 400 * 24 * time.Hour
	exact, _, err := exactCalc.Compute(r.ctx, sla.KindService, subs, period)
	if err != nil {
		t.Fatal(err)
	}
	a, b := rolled[r.svc].Summary, exact[r.svc].Summary
	a.Runs, b.Runs = nil, nil
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("roll-up %+v\nexact   %+v", a, b)
	}
	if a.Alarm != 1800 || a.Outages != 1 {
		t.Fatalf("%+v", a)
	}
	// And the sum of kpi_daily is what the report says.
	var sumAlarm, sumOK int64
	_ = r.pool.QueryRow(r.ctx, `SELECT sum(seconds_alarm), sum(seconds_ok) FROM kpi_daily WHERE service_id::text=$1 AND day < '2026-11-12'`, r.svc).Scan(&sumAlarm, &sumOK)
	if sumAlarm != a.Alarm || sumOK != a.OK {
		t.Fatalf("kpi_daily sums %d/%d vs %d/%d", sumAlarm, sumOK, a.Alarm, a.OK)
	}

	var days struct {
		Days []DayRow `json:"days"`
	}
	if code, body := r.get("/api/v1/services/"+r.svc+"/availability?from=2026-11-02&to=2026-11-05&bucket=day", "", &days); code != 200 || len(days.Days) != 3 {
		t.Fatalf("%d %s", code, body)
	}
	if days.Days[0].AlarmSeconds != 1800 || !days.Days[0].Rolled || days.Days[1].Availability == nil || *days.Days[1].Availability != 1 {
		t.Fatalf("%+v", days.Days)
	}
}

func TestNoHistoryIsNotOneHundredPercent(t *testing.T) {
	r := newRig(t)
	// The monitor has been watching since 00:00, but this service has no recorded state at all.
	r.step(r.at(0, 0))
	r.exec(`DELETE FROM state_interval WHERE subject_id::text=$1`, r.svc)
	r.step(r.at(1, 0))
	var rep struct{ Items []Row }
	_, _ = r.get("/api/v1/reports/availability?from=2026-11-02&to=2026-11-03&serviceId="+r.svc, "", &rep)
	if len(rep.Items) != 1 {
		t.Fatalf("%+v", rep)
	}
	row := rep.Items[0]
	if row.Availability != nil || row.HasData || row.UnmonitoredSeconds == 0 {
		t.Fatalf("a subject with no history must have no figure: %+v", row)
	}
}

func TestMaintenanceWindowIsExcluded(t *testing.T) {
	r := newRig(t)
	r.history()
	// Planned work covering the whole alarm and an hour before it.
	r.exec(`INSERT INTO maintenance_window (scope, starts_at, ends_at, reason, created_by) VALUES ($1::jsonb,$2,$3,'planned','test')`,
		`{"serviceIds":["`+r.svc+`"]}`, r.at(9, 0), r.at(11, 0))
	t.Cleanup(func() {
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM maintenance_window WHERE reason='planned' AND created_by='test'`)
	})
	figs, _, err := r.calc.Compute(r.ctx, sla.KindService, []sla.Subject{{ID: r.svc}}, sla.Span{From: r.at(0, 0), To: r.at(24, 0)})
	if err != nil {
		t.Fatal(err)
	}
	f := figs[r.svc]
	// 09:00-11:00 is monitored and now MAINTENANCE, the alarm inside it is not an outage.
	if f.Alarm != 0 || f.Maintenance != 2*3600 || f.Outages != 0 {
		t.Fatalf("%+v", f.Summary)
	}
	var tl struct{ Items []timeline.Item }
	_, _ = r.get("/api/v1/services/"+r.svc+"/timeline?from=2026-11-02&to=2026-11-03&kind=maintenance", "", &tl)
	if len(tl.Items) != 2 {
		t.Fatalf("maintenance items: %+v", tl.Items)
	}
}

func TestFailoversAreDerivedFromPathVersions(t *testing.T) {
	r := newRig(t)
	r.step(r.at(0, 0))
	vb := r.id(`INSERT INTO vdcm (name, mgmt_host, rest_state, health) VALUES ($1,$2,'up','OK') RETURNING id::text`, "rep-b-"+r.tag, "10.249.1."+itoa(len(r.tag)))
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM vdcm WHERE id::text=$1`, vb) })
	version := func(n int, at time.Time, mainActive bool) {
		r.exec(`INSERT INTO service_path (service_id, version, graph, computed_at) VALUES ($1::uuid,$2,'{}',$3)`, r.svc, n, at)
		r.exec(`INSERT INTO hop (service_id, path_version, vdcm_id, stage, leg, active, health) VALUES ($1::uuid,$2,$3::uuid,1,'main',$4,'OK')`, r.svc, n, r.vdcm, mainActive)
		r.exec(`INSERT INTO hop (service_id, path_version, vdcm_id, stage, leg, active, health) VALUES ($1::uuid,$2,$3::uuid,1,'backup',$4,'OK')`, r.svc, n, vb, !mainActive)
	}
	version(1, r.at(1, 0), true)
	version(2, r.at(2, 0), false)
	version(3, r.at(3, 0), true)
	r.set(r.at(12, 0))

	var rep struct {
		Items  []FailoverService
		Events []FailoverEvent
	}
	if code, body := r.get("/api/v1/reports/failovers?from=2026-11-02&to=2026-11-03", "", &rep); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	var mine *FailoverService
	for i := range rep.Items {
		if rep.Items[i].ServiceID == r.svc {
			mine = &rep.Items[i]
		}
	}
	if mine == nil || mine.Failovers != 1 || mine.SwitchBacks != 1 {
		t.Fatalf("%+v", rep.Items)
	}
	// The same events are on the service timeline.
	var tl struct{ Items []timeline.Item }
	_, _ = r.get("/api/v1/services/"+r.svc+"/timeline?from=2026-11-02&to=2026-11-03&kind=failover", "", &tl)
	if len(tl.Items) != 2 || tl.Items[0].Sub != "switch_back" {
		t.Fatalf("%+v", tl.Items)
	}
	code, body := r.get("/api/v1/reports/failovers?from=2026-11-02&to=2026-11-03&view=events", "text/csv", nil)
	if code != 200 || !strings.Contains(body, "switch_back") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestFirstTransitionOfAServiceThatNeverChangedKeepsItsFirstState(t *testing.T) {
	r := newRig(t)
	r.step(r.at(0, 0))                                                    // coverage starts; no transition yet
	r.exec(`DELETE FROM state_interval WHERE subject_id::text=$1`, r.svc) // a service from before the history existed
	r.exec(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm','k2-'||$2,'TS Loss','critical','loss',$3::uuid,$4,'open')`, r.vdcm, r.tag, r.entity, r.at(2, 0))
	r.step(r.at(2, 0))
	var first string
	var from time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT state, from_at FROM state_interval WHERE subject_id::text=$1 ORDER BY from_at LIMIT 1`, r.svc).Scan(&first, &from)
	if first != "OK" || !from.Equal(r.at(0, 0)) {
		t.Fatalf("the state before the first change was lost: %s from %v", first, from)
	}
}

//go:build integration

package diskhealth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/retention"
	"vdcm-monitor/internal/store"
)

// The cleanup deletes by age on a whole database, so the tests run in a scratch database of their own that TestMain
// creates next to VDCM_TEST_DATABASE_URL and drops afterwards: monitor_test_disk_<hex>. They are never pointed at a
// database that holds data that matters, and the lab is never involved.
var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	base := os.Getenv("VDCM_TEST_DATABASE_URL")
	if base == "" {
		os.Exit(m.Run())
	}
	ctx := context.Background()
	u, err := url.Parse(base)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name := "monitor_test_disk_" + hex.EncodeToString(b)
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		fmt.Fprintln(os.Stderr, "create database:", err)
		os.Exit(2)
	}
	u.Path = "/" + name
	dsn := u.String()
	code := 2
	func() {
		defer func() {
			if testPool != nil {
				testPool.Close()
			}
			_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
			admin.Close()
		}()
		if err := store.Migrate(ctx, dsn); err != nil {
			fmt.Fprintln(os.Stderr, "migrate:", err)
			return
		}
		if testPool, err = store.Open(ctx, dsn); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return
		}
		code = m.Run()
	}()
	os.Exit(code)
}

type db struct {
	t   *testing.T
	ctx context.Context
	p   *pgxpool.Pool
}

func newDB(t *testing.T) *db {
	t.Helper()
	if testPool == nil {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	return &db{t: t, ctx: context.Background(), p: testPool}
}

func (d *db) exec(sql string, args ...any) {
	d.t.Helper()
	if _, err := d.p.Exec(d.ctx, sql, args...); err != nil {
		d.t.Fatalf("%v\n%s", err, sql)
	}
}

func (d *db) str(sql string, args ...any) (s string) {
	d.t.Helper()
	if err := d.p.QueryRow(d.ctx, sql, args...).Scan(&s); err != nil {
		d.t.Fatalf("%v\n%s", err, sql)
	}
	return
}

func (d *db) n(sql string, args ...any) (n int) {
	d.t.Helper()
	if err := d.p.QueryRow(d.ctx, sql, args...).Scan(&n); err != nil {
		d.t.Fatalf("%v\n%s", err, sql)
	}
	return
}

func (d *db) months(table string, t time.Time) {
	d.t.Helper()
	if _, err := retention.EnsureMonthPartitions(d.ctx, d.p, table, t, 0, 0); err != nil {
		d.t.Fatal(err)
	}
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// ---- the migration and the alarm on the system row ---------------------------------------

func TestSystemRowIsInvisibleToVdcmListsButCarriesTheAlarms(t *testing.T) {
	d := newDB(t)
	if d.n(`SELECT count(*) FROM vdcm WHERE id = $1::uuid AND removed_at IS NOT NULL AND NOT enabled`, SystemVDCMID) != 1 {
		t.Fatal("the reserved system row is missing, or visible as a live vDCM")
	}
	if d.n(`SELECT count(*) FROM vdcm WHERE removed_at IS NULL`) != 0 {
		t.Fatal("a vDCM list would show the system row")
	}

	clk := clock.NewFake(time.Now().UTC())
	mon := &alarm.Monitor{Pool: d.p, Clock: clk, Log: quiet()}
	set := DefaultSettings()
	snap := Snapshot{At: clk.Now(), Disks: []Disk{disk("postgres+victoriametrics", 23, 2.8)}}
	w := snap.Disks[0]
	conds := Conditions(Verdict{Level: LevelCritical, Worst: &w}, snap, set)
	sc := alarm.Scope{Prefix: alarm.SystemPrefix, Source: "rule"}
	for i := 0; i < alarm.RaiseObservations; i++ { // the shared monitor needs two evaluations in a row
		if _, err := mon.Reconcile(d.ctx, SystemVDCMID, sc, conds); err != nil {
			t.Fatal(err)
		}
	}
	var name, sev, cat, origin, subject string
	if err := d.p.QueryRow(d.ctx, `SELECT name, severity, category, origin, subject FROM alarm WHERE vdcm_id = $1::uuid AND state <> 'cleared'`, SystemVDCMID).
		Scan(&name, &sev, &cat, &origin, &subject); err != nil {
		t.Fatal(err)
	}
	if name != AlarmCritical || sev != "critical" || cat != "system" || origin != "monitor" || !strings.HasPrefix(subject, "Disk 12 % free") {
		t.Fatalf("%s %s %s %s %q", name, sev, cat, origin, subject)
	}
	if d.n(`SELECT count(*) FROM alarm_event e JOIN alarm a ON a.id = e.alarm_id WHERE a.vdcm_id = $1::uuid AND e.kind = 'raised'`, SystemVDCMID) != 1 {
		t.Error("the notifier reads alarm_event: the raise must be there")
	}
	// The notifier's join and the alarm lists find it by vdcm without a removed filter.
	if d.n(`SELECT count(*) FROM alarm a JOIN vdcm v ON v.id = a.vdcm_id WHERE v.name = 'Monitor (system)'`) != 1 {
		t.Error("the alarm is not visible through the plain vdcm join")
	}

	// Exclusive: critical gives way to low, then the alarm clears.
	low := Conditions(Verdict{Level: LevelLow, Worst: &w}, snap, set)
	for i := 0; i < alarm.MissedPollsToClear+1; i++ {
		if _, err := mon.Reconcile(d.ctx, SystemVDCMID, sc, low); err != nil {
			t.Fatal(err)
		}
	}
	if d.n(`SELECT count(*) FROM alarm WHERE vdcm_id = $1::uuid AND state <> 'cleared' AND name = $2`, SystemVDCMID, AlarmLow) != 1 ||
		d.n(`SELECT count(*) FROM alarm WHERE vdcm_id = $1::uuid AND state <> 'cleared' AND name = $2`, SystemVDCMID, AlarmCritical) != 0 {
		t.Fatal("critical must clear when only low holds")
	}
	for i := 0; i < alarm.MissedPollsToClear+1; i++ {
		_, _ = mon.Reconcile(d.ctx, SystemVDCMID, sc, nil)
	}
	if d.n(`SELECT count(*) FROM alarm WHERE vdcm_id = $1::uuid AND state <> 'cleared'`, SystemVDCMID) != 0 {
		t.Fatal("the alarm did not clear")
	}
	// Leave nothing behind for the tests of other packages that share the database.
	d.exec(`DELETE FROM alarm_event WHERE alarm_id IN (SELECT id FROM alarm WHERE vdcm_id = $1::uuid)`, SystemVDCMID)
	d.exec(`DELETE FROM alarm WHERE vdcm_id = $1::uuid`, SystemVDCMID)
}

// ---- sizes -------------------------------------------------------------------------------

func TestPostgresSizesFromTheRealServer(t *testing.T) {
	d := newDB(t)
	m := &Measurer{PG: d.p}
	sz := m.pgSizes(d.ctx, time.Now())
	if !sz.Reachable || sz.DatabaseBytes == 0 || sz.ClusterBytes < sz.DatabaseBytes {
		t.Fatalf("%+v", sz)
	}
	if len(sz.TopTables) == 0 || len(sz.TopTables) > 8 {
		t.Fatalf("top tables %+v", sz.TopTables)
	}
	for i, tb := range sz.TopTables {
		if strings.Contains(tb.Name, "_y20") {
			t.Errorf("%s: partitions are rolled up into their parent", tb.Name)
		}
		if i > 0 && tb.Bytes > sz.TopTables[i-1].Bytes {
			t.Error("not sorted by size")
		}
	}
	if sz.TotalBytes() < sz.DatabaseBytes {
		t.Error("the PostgreSQL total includes at least this database")
	}
}

// ---- the cleanup SQL ---------------------------------------------------------------------

type seed struct {
	vd, svc                                      string
	oldClearedAlarm, newClearedAlarm, openAlarm  string
	alarmOfOpenIncident, alarmInOpenIncidentLink string
	alarmOfResolved                              string
	openInc, resolvedOld, resolvedNew            string
}

func daysAgo(clk *clock.Fake, n int) time.Time { return clk.Now().AddDate(0, 0, -n) }

func seedData(d *db, clk *clock.Fake) seed {
	var s seed
	s.vd = d.str(`INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ('disk-1','10.249.9.1',8443) RETURNING id::text`)
	s.svc = d.str(`INSERT INTO service (name) VALUES ('disk-svc') RETURNING id::text`)
	for ago := 0; ago <= 200; ago += 20 {
		for _, tbl := range []string{"alarm_event", "event", "state_interval", "notification_delivery"} {
			d.months(tbl, daysAgo(clk, ago))
		}
	}
	k := 0
	alarmRow := func(state string, openedAgo int, clearedAgo *int, incident any) string {
		k++
		var cleared any
		if clearedAgo != nil {
			cleared = daysAgo(clk, *clearedAgo)
		}
		id := d.str(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, opened_at, cleared_at, state, incident_id)
			VALUES ($1::uuid,'vdcm',$2,'PID Error','major',$3,$4,$5,$6::uuid) RETURNING id::text`, s.vd, fmt.Sprint("dk", k), daysAgo(clk, openedAgo), cleared, state, incident)
		d.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid,$2,'raised','history')`, id, daysAgo(clk, openedAgo))
		return id
	}
	i := func(n int) *int { return &n }
	s.openInc = d.str(`INSERT INTO incident (title, severity, state, opened_at) VALUES ('open-inc','major','open',$1) RETURNING id::text`, daysAgo(clk, 150))
	s.resolvedOld = d.str(`INSERT INTO incident (title, severity, state, opened_at, resolved_at) VALUES ('old-resolved','major','resolved',$1,$1) RETURNING id::text`, daysAgo(clk, 150))
	s.resolvedNew = d.str(`INSERT INTO incident (title, severity, state, opened_at, resolved_at) VALUES ('new-resolved','major','resolved',$1,$1) RETURNING id::text`, daysAgo(clk, 3))

	s.oldClearedAlarm = alarmRow("cleared", 130, i(120), nil)
	s.newClearedAlarm = alarmRow("cleared", 12, i(10), nil)
	s.openAlarm = alarmRow("open", 200, nil, nil)
	s.alarmOfOpenIncident = alarmRow("cleared", 130, i(120), s.openInc)
	s.alarmInOpenIncidentLink = alarmRow("cleared", 130, i(120), nil)
	d.exec(`INSERT INTO incident_alarm (incident_id, alarm_id, role, added_at) VALUES ($1::uuid,$2::uuid,'consequential',$3)`, s.openInc, s.alarmInOpenIncidentLink, daysAgo(clk, 130))
	s.alarmOfResolved = alarmRow("cleared", 130, i(120), s.resolvedOld)

	// 60 path versions of one service: 30 old ones (10..40 days ago... computed 100 to 71 days ago) and 30 recent ones.
	for v := 1; v <= 60; v++ {
		ago := 100 - v // v=1 -> 99 days ago ... v=30 -> 70 days ago, v=60 -> 40 days ago
		if v > 55 {
			ago = 60 - v // the last five versions are from the last days: v=56 -> 4 days ago ... v=60 -> 0
		}
		d.exec(`INSERT INTO service_path (service_id, version, graph, computed_at) VALUES ($1::uuid,$2,'{}',$3)`, s.svc, v, daysAgo(clk, ago))
	}
	// A second service with only 3 versions, all old: it keeps them all (fewer than the newest K).
	svc2 := d.str(`INSERT INTO service (name) VALUES ('disk-svc-2') RETURNING id::text`)
	for v := 1; v <= 3; v++ {
		d.exec(`INSERT INTO service_path (service_id, version, graph, computed_at) VALUES ($1::uuid,$2,'{}',$3)`, svc2, v, daysAgo(clk, 300))
	}

	chn := d.str(`INSERT INTO notification_channel (name, type) VALUES ('disk-ch','webhook') RETURNING id::text`)
	deliv := func(status string, ago int, incident any) string {
		id := d.str(`INSERT INTO notification_delivery (created_at, channel_id, incident_id, event, status) VALUES ($1,$2::uuid,$3::uuid,'open',$4) RETURNING id::text`,
			daysAgo(clk, ago), chn, incident, status)
		d.exec(`INSERT INTO notification_attempt (delivery_id, at, ok, duration_ms) VALUES ($1::uuid,$2,true,5)`, id, daysAgo(clk, ago))
		return id
	}
	deliv("sent", 100, nil)           // goes
	deliv("dead", 100, s.resolvedOld) // goes (its incident is resolved)
	deliv("sent", 100, s.openInc)     // stays: open incident
	deliv("queued", 100, nil)         // stays: still has work
	deliv("failed", 100, nil)         // stays: will be retried
	deliv("sent", 5, nil)             // stays: recent
	mask := d.str(`INSERT INTO alarm_mask (scope_kind, vdcm_id, alarm_name, reason, created_by) VALUES ('vdcm',$1::uuid,'x','r','t') RETURNING id::text`, s.vd)
	d.exec(`INSERT INTO alarm_mask_hit_daily (mask_id, day, hits) VALUES ($1::uuid,$2,5), ($1::uuid,$3,5)`, mask, daysAgo(clk, 100), daysAgo(clk, 2))

	d.exec(`INSERT INTO state_interval (subject_type, subject_id, state, from_at, to_at) VALUES
		('service',$1::uuid,'OK',$2,$3), ('service',$1::uuid,'OK',$4,NULL)`, s.svc, daysAgo(clk, 150), daysAgo(clk, 149), daysAgo(clk, 160)) // the open one from 160 days ago stays
	d.exec(`INSERT INTO event (at, kind, service_id) VALUES ($1,'failover',$3::uuid), ($2,'failover',$3::uuid)`, daysAgo(clk, 150), daysAgo(clk, 5), s.svc)
	return s
}

func wipe(d *db) {
	for _, q := range []string{`DELETE FROM notification_attempt`, `DELETE FROM notification_delivery`, `DELETE FROM notification_channel`, `DELETE FROM alarm_mask`,
		`DELETE FROM state_interval`, `DELETE FROM event`, `DELETE FROM alarm_event`, `DELETE FROM incident`, `DELETE FROM alarm`, `DELETE FROM service`,
		`DELETE FROM vdcm WHERE name = 'disk-1'`, `DELETE FROM disk_cleanup_action`} {
		d.exec(q)
	}
}

type auditRec struct {
	mu   sync.Mutex
	rows []string
}

func (a *auditRec) fn(_ context.Context, p *auth.Principal, action, target string, _, after any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	who := "system"
	if p != nil {
		who = p.Username
	}
	a.rows = append(a.rows, who+" "+action+" "+target)
}

func newCleaner(d *db, clk *clock.Fake, aud *auditRec) *Cleaner {
	c := &Cleaner{Pool: d.p, Clock: clk, Log: quiet(), Batch: 7, Pause: time.Millisecond, Retention: &retention.Job{Pool: d.p, Clock: clk, Batch: 7}}
	if aud != nil {
		c.Audit = aud.fn
	}
	return c
}

func TestStagesDeleteOnlyWhatTheyMayAndDryRunDoesNothing(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC().Truncate(time.Second))
	s := seedData(d, clk)
	t.Cleanup(func() { wipe(d) })
	aud := &auditRec{}
	c := newCleaner(d, clk, aud)
	set := DefaultSettings().Cleanup
	req := func(stage string, dry bool) Request {
		return Request{Stage: stage, DryRun: dry, Trigger: "manual", Principal: &auth.Principal{Username: "tester", Role: auth.RoleAdmin}, Reason: "test", Free: 1 << 30, Settings: set}
	}
	count := func(q string, a ...any) int { return d.n(q, a...) }
	snapshot := func() [8]int {
		return [8]int{count(`SELECT count(*) FROM service_path`), count(`SELECT count(*) FROM notification_delivery`), count(`SELECT count(*) FROM notification_attempt`),
			count(`SELECT count(*) FROM alarm`), count(`SELECT count(*) FROM alarm_event`), count(`SELECT count(*) FROM incident`),
			count(`SELECT count(*) FROM alarm_mask_hit_daily`), count(`SELECT count(*) FROM state_interval`) + count(`SELECT count(*) FROM event WHERE kind <> 'disk_cleanup'`)}
	}

	// ---- path versions: keep the newest 20 of a service and everything from the last 14 days
	before := snapshot()
	a, err := c.Run(d.ctx, req(StagePathVersions, true))
	if err != nil || a.Status != "ok" || !a.DryRun {
		t.Fatalf("%+v %v", a, err)
	}
	if snapshot() != before {
		t.Fatal("a dry run changed data")
	}
	wantPaths := a.Result.Tables["service_path"]
	if wantPaths != 40 { // versions 1..40 are older than 14 days and not among the newest 20 (41..60)
		t.Fatalf("the preview counts %d path versions, want 40", wantPaths)
	}
	a, err = c.Run(d.ctx, req(StagePathVersions, false))
	if err != nil || a.Status != "ok" || a.Rows != wantPaths {
		t.Fatalf("real run %+v %v: must delete exactly what the preview said", a, err)
	}
	if got := count(`SELECT count(*) FROM service_path WHERE service_id::text = $1`, s.svc); got != 20 {
		t.Errorf("%d versions kept, want the newest 20", got)
	}
	if count(`SELECT count(*) FROM service_path WHERE service_id::text = $1 AND version = 60`, s.svc) != 1 {
		t.Error("the current version must always stay")
	}
	if count(`SELECT count(*) FROM service_path WHERE service_id <> $1::uuid`, s.svc) != 3 {
		t.Error("a service with fewer versions than the newest K keeps them all, however old")
	}
	if a2, _ := c.Run(d.ctx, req(StagePathVersions, false)); a2.Rows != 0 {
		t.Errorf("a second run must find nothing (idempotent): %+v", a2)
	}

	// ---- logs: finished deliveries of closed incidents and old counters
	a, _ = c.Run(d.ctx, req(StageLogs, true))
	if a.Result.Tables["notification_delivery"] != 2 || a.Result.Tables["notification_attempt"] != 2 || a.Result.Tables["alarm_mask_hit_daily"] != 1 {
		t.Fatalf("logs preview %+v", a.Result.Tables)
	}
	a, _ = c.Run(d.ctx, req(StageLogs, false))
	if a.Status != "ok" || a.Rows != 5 {
		t.Fatalf("logs %+v", a)
	}
	var statuses []string
	rows, _ := d.p.Query(d.ctx, `SELECT status || ':' || coalesce(incident_id::text = $1, false)::text FROM notification_delivery ORDER BY 1`, s.openInc)
	for rows.Next() {
		var st string
		_ = rows.Scan(&st)
		statuses = append(statuses, st)
	}
	rows.Close()
	if strings.Join(statuses, ",") != "failed:false,queued:false,sent:false,sent:true" {
		t.Errorf("deliveries left: %v (queued, failed, a recent one and the one of an open incident must stay)", statuses)
	}
	if count(`SELECT count(*) FROM notification_attempt`) != 4 {
		t.Error("attempts follow their deliveries")
	}
	if count(`SELECT count(*) FROM alarm_mask_hit_daily`) != 1 {
		t.Error("the recent mask counter stays")
	}

	// ---- history (off by default, run by hand here): the hard rules
	set.HistoryDays = 60
	a, _ = c.Run(d.ctx, req(StageHistory, true))
	if a.Result.Tables["alarm"] != 2 || a.Result.Tables["incident"] != 1 || a.Result.Tables["state_interval"] != 1 || a.Result.Tables["event"] != 1 {
		t.Fatalf("history preview %+v", a.Result.Tables)
	}
	a, _ = c.Run(d.ctx, req(StageHistory, false))
	if a.Status != "ok" {
		t.Fatalf("%+v", a)
	}
	exists := func(table, id string) bool {
		return count(`SELECT count(*) FROM `+table+` WHERE id::text = $1`, id) == 1
	}
	switch {
	case exists("alarm", s.oldClearedAlarm), exists("alarm", s.alarmOfResolved):
		t.Error("an old cleared alarm without an open incident must go")
	case !exists("alarm", s.newClearedAlarm):
		t.Error("a recent cleared alarm must stay")
	case !exists("alarm", s.openAlarm):
		t.Error("an OPEN alarm must never be deleted, however old")
	case !exists("alarm", s.alarmOfOpenIncident), !exists("alarm", s.alarmInOpenIncidentLink):
		t.Error("cleared alarms that belong to an open incident must stay")
	case !exists("incident", s.openInc) || exists("incident", s.resolvedOld) || !exists("incident", s.resolvedNew):
		t.Error("incidents: the open one and the recent resolved one stay, the old resolved one goes")
	}
	if count(`SELECT count(*) FROM alarm_event WHERE alarm_id::text = ANY($1)`, []string{s.openAlarm, s.alarmOfOpenIncident, s.alarmInOpenIncidentLink, s.newClearedAlarm}) != 4 {
		t.Error("events of kept alarms stay")
	}
	if count(`SELECT count(*) FROM alarm_event WHERE alarm_id::text = ANY($1)`, []string{s.oldClearedAlarm, s.alarmOfResolved}) != 0 {
		t.Error("events go with their alarm")
	}
	if count(`SELECT count(*) FROM state_interval WHERE subject_id::text = $1 AND to_at IS NULL`, s.svc) != 1 {
		t.Error("an open health interval must never be deleted")
	}
	// Entities and services are current state: untouched by any stage.
	if count(`SELECT count(*) FROM service WHERE id::text = $1`, s.svc) != 1 || count(`SELECT count(*) FROM vdcm WHERE id::text = $1`, s.vd) != 1 {
		t.Error("current state was touched")
	}

	// ---- every action is recorded, audited and an event
	if n := count(`SELECT count(*) FROM disk_cleanup_action WHERE trigger = 'manual' AND actor = 'tester'`); n != 7 {
		t.Errorf("%d history rows", n)
	}
	if count(`SELECT count(*) FROM disk_cleanup_action WHERE dry_run AND status = 'ok'`) < 3 || count(`SELECT count(*) FROM disk_cleanup_action WHERE status = 'running'`) != 0 {
		t.Error("dry runs are recorded as such and nothing is left running")
	}
	if count(`SELECT count(*) FROM event WHERE kind = 'disk_cleanup'`) != count(`SELECT count(*) FROM disk_cleanup_action`) {
		t.Error("one monitor event per action")
	}
	aud.mu.Lock()
	if len(aud.rows) != count(`SELECT count(*) FROM disk_cleanup_action`) || !strings.HasPrefix(aud.rows[0], "tester disk.cleanup disk_cleanup_action/") {
		t.Errorf("audit entries: %v", aud.rows)
	}
	aud.mu.Unlock()
	acts, err := c.Actions(d.ctx, 5)
	if err != nil || len(acts) != 5 || acts[0].StartedAt.Before(acts[1].StartedAt) {
		t.Errorf("history order: %v %v", acts, err)
	}
}

func TestRetentionNowRunsTheApprovedPeriodsAndItsPreviewChangesNothing(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC().Truncate(time.Second))
	t.Cleanup(func() { wipe(d) })
	vd := d.str(`INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ('disk-1','10.249.9.1',8443) RETURNING id::text`)
	d.months("alarm_event", daysAgo(clk, 500))
	old := d.str(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, opened_at, cleared_at, state) VALUES ($1::uuid,'vdcm','r1','x','major',$2,$2,'cleared') RETURNING id::text`, vd, daysAgo(clk, 500))
	open := d.str(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, opened_at, state) VALUES ($1::uuid,'vdcm','r2','x','major',$2,'open') RETURNING id::text`, vd, daysAgo(clk, 500))
	c := newCleaner(d, clk, nil)
	set := DefaultSettings().Cleanup
	r := Request{Stage: StageRetentionNow, DryRun: true, Trigger: "auto", Reason: "t", Settings: set}
	a, err := c.Run(d.ctx, r)
	if err != nil || a.Status != "ok" || a.Result.Tables["alarm_history"] != 1 {
		t.Fatalf("%+v %v", a, err)
	}
	if d.n(`SELECT count(*) FROM alarm`) != 2 {
		t.Fatal("the preview deleted something")
	}
	r.DryRun = false
	a, err = c.Run(d.ctx, r)
	if err != nil || a.Status != "ok" || a.Result.Tables["alarm_history"] < 1 {
		t.Fatalf("%+v %v", a, err)
	}
	if d.n(`SELECT count(*) FROM alarm WHERE id::text = $1`, old) != 0 || d.n(`SELECT count(*) FROM alarm WHERE id::text = $1`, open) != 1 {
		t.Fatal("retention removes the old cleared alarm and never the open one")
	}
}

func TestOnlyOneCleanupRunsAtATime(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	t.Cleanup(func() {
		d.exec(`DELETE FROM disk_cleanup_action`)
		d.exec(`DELETE FROM event WHERE kind = 'disk_cleanup'`)
	})
	c := newCleaner(d, clk, nil)
	r1, err := c.Begin(d.ctx, Request{Stage: StageLogs, DryRun: true, Trigger: "manual", Settings: DefaultSettings().Cleanup})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Begin(d.ctx, Request{Stage: StageLogs, DryRun: true, Trigger: "manual", Settings: DefaultSettings().Cleanup}); err != ErrBusy {
		t.Fatalf("second run: %v, want ErrBusy", err)
	}
	if r1.Action().Status != "running" || r1.Action().ID == 0 {
		t.Errorf("%+v", r1.Action())
	}
	r1.Execute(d.ctx)
	r2, err := c.Begin(d.ctx, Request{Stage: StageLogs, DryRun: true, Trigger: "manual", Settings: DefaultSettings().Cleanup})
	if err != nil {
		t.Fatalf("the lock must be released after Execute: %v", err)
	}
	r2.Execute(d.ctx)
	if _, err := c.Begin(d.ctx, Request{Stage: "nope"}); err == nil {
		t.Error("an unknown stage")
	}
}

func TestVacuumFullGivesDiskBackFromASmallTableOnly(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	d.exec(`CREATE TABLE IF NOT EXISTS disk_vac_test (id bigint GENERATED ALWAYS AS IDENTITY, pad text NOT NULL)`)
	t.Cleanup(func() {
		d.exec(`DROP TABLE IF EXISTS disk_vac_test`)
		d.exec(`DELETE FROM disk_cleanup_action`)
		d.exec(`DELETE FROM event WHERE kind = 'disk_cleanup'`)
	})
	d.exec(`TRUNCATE disk_vac_test`)
	d.exec(`INSERT INTO disk_vac_test (pad) SELECT repeat('x', 1000) FROM generate_series(1, 40000)`) // about 40 MB
	d.exec(`DELETE FROM disk_vac_test WHERE id % 10 <> 0`)                                            // 90 % gone
	d.exec(`VACUUM disk_vac_test`)                                                                    // reusable space inside the file, not given back
	d.exec(`ANALYZE disk_vac_test`)
	size := func() int64 {
		var n int64
		if err := d.p.QueryRow(d.ctx, `SELECT pg_total_relation_size('disk_vac_test')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := size()
	if before < 30<<20 {
		t.Fatalf("the plain vacuum must not have shrunk the file: %d", before)
	}

	c := newCleaner(d, clk, nil)
	c.episode = map[string]int64{"disk_vac_test": 36000} // what earlier stages of this episode deleted from it
	set := DefaultSettings().Cleanup
	req := Request{Stage: StageVacuum, DryRun: true, Trigger: "manual", Settings: set, Free: 10 << 30}
	a, err := c.Run(d.ctx, req)
	if err != nil || a.Status != "ok" || len(a.Result.Notes) == 0 || !strings.Contains(strings.Join(a.Result.Notes, " "), "disk_vac_test") {
		t.Fatalf("preview %+v %v", a, err)
	}
	if size() != before {
		t.Fatal("the preview rewrote the table")
	}
	// Not enough room for a copy: skipped, and said.
	req.Free = 1 << 20
	a, _ = c.Run(d.ctx, req)
	if !strings.Contains(strings.Join(a.Result.Notes, " "), "not enough free space") {
		t.Errorf("notes %v", a.Result.Notes)
	}
	// The real run, with room.
	req.DryRun, req.Free = false, 10<<30
	a, err = c.Run(d.ctx, req)
	if err != nil || a.Status != "ok" || a.Result.Bytes <= 0 {
		t.Fatalf("real %+v %v", a, err)
	}
	if after := size(); after >= before/2 {
		t.Errorf("the table was %d bytes and is %d: the file must have shrunk", before, after)
	}
	// A table above the limit is never rewritten.
	set.VacuumMaxTableMB = 16
	c2 := newCleaner(d, clk, nil)
	c2.episode = map[string]int64{"disk_vac_test": 36000}
	cands, err := c2.vacuumCandidates(d.ctx, int64(set.VacuumMaxTableMB)<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range cands {
		if v.Table == "disk_vac_test" {
			t.Error("the table is below the 16 MiB floor / above the cap and must not be a candidate")
		}
	}
}

func TestSettingsRoundTripWithPreconditionAndFallback(t *testing.T) {
	d := newDB(t)
	t.Cleanup(func() { d.exec(`DELETE FROM app_setting WHERE key = $1`, SettingsKey) })
	st := &SettingsStore{Pool: d.p}
	got, meta, err := st.Get(d.ctx)
	if err != nil || meta.Custom || ETag(got) != ETag(DefaultSettings()) {
		t.Fatalf("defaults: %+v %+v %v", got, meta, err)
	}
	next := DefaultSettings()
	next.Thresholds.WarnFreeGiB = 12
	next.Cleanup.Stages[StageHistory] = true
	if _, _, err := st.Put(d.ctx, `"stale"`, next, "tester"); err != ErrPrecondition {
		t.Fatalf("stale etag: %v", err)
	}
	if _, after, err := st.Put(d.ctx, ETag(got), next, "tester"); err != nil || after.Thresholds.WarnFreeGiB != 12 {
		t.Fatalf("put: %v", err)
	}
	got, meta, _ = st.Get(d.ctx)
	if !meta.Custom || meta.UpdatedBy != "tester" || got.Thresholds.WarnFreeGiB != 12 || !got.Cleanup.Stages[StageHistory] {
		t.Fatalf("%+v %+v", got, meta)
	}
	bad := next
	bad.Thresholds.CriticalPercentFree = 50
	if _, _, err := st.Put(d.ctx, ETag(got), bad, "tester"); err == nil {
		t.Fatal("invalid settings stored")
	} else if _, ok := err.(*ValidationError); !ok {
		t.Fatalf("%T", err)
	}
	// A hand-edited row that no longer validates falls back to the defaults instead of switching the monitoring off.
	d.exec(`UPDATE app_setting SET value = '{"thresholds":{"warnPercentFree":1,"criticalPercentFree":5}}' WHERE key = $1`, SettingsKey)
	got, meta, _ = st.Get(d.ctx)
	if meta.Custom || got.Thresholds.WarnPercentFree != 20 {
		t.Fatalf("fallback: %+v %+v", got, meta)
	}
}

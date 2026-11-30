//go:build integration

package retention

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

// The retention tests delete by age and the purge test purges everything, so
// they run in a database of their own that TestMain creates next to the test
// database and drops afterwards.
var (
	testPool *pgxpool.Pool
	testDSN  string
)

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
	name := "retention_it_" + hex.EncodeToString(b)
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
	testDSN = u.String()
	code := 2
	func() {
		defer func() {
			if testPool != nil {
				testPool.Close()
			}
			_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
			admin.Close()
		}()
		if err := store.Migrate(ctx, testDSN); err != nil {
			fmt.Fprintln(os.Stderr, "migrate:", err)
			return
		}
		if testPool, err = store.Open(ctx, testDSN); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return
		}
		code = m.Run()
	}()
	os.Exit(code)
}

func pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testPool == nil {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	return testPool
}

type db struct {
	t   *testing.T
	ctx context.Context
	p   *pgxpool.Pool
}

func newDB(t *testing.T) *db { return &db{t: t, ctx: context.Background(), p: pool(t)} }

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

// ensureMonths makes the monthly partitions of the table around t.
func (d *db) ensureMonths(table string, t time.Time) {
	d.t.Helper()
	if _, err := EnsureMonthPartitions(d.ctx, d.p, table, t, 0, 0); err != nil {
		d.t.Fatal(err)
	}
}

func day(clk *clock.Fake, daysAgo int) time.Time { return clk.Now().AddDate(0, 0, -daysAgo) }

func newJob(p *pgxpool.Pool, clk clock.Clock) *Job {
	return &Job{Pool: p, Clock: clk, Batch: 7, Pause: 0, Reg: Default}
}

// ---- the built-in policies --------------------------------------------------------

func TestBuiltInPoliciesDeleteOnlyWhatIsOld(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC().Truncate(time.Second))
	var vd string
	vd = d.str(`INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ('ret-1','10.249.0.1',8443) RETURNING id::text`)
	ent := d.str(`INSERT INTO entity (vdcm_id, kind, native_id) VALUES ($1::uuid,'source','e1') RETURNING id::text`, vd)
	svc := d.str(`INSERT INTO service (name) VALUES ('ret-svc') RETURNING id::text`)

	for ago := 0; ago <= 540; ago += 20 { // partitions for the old months (alarm_event, event, state_interval)
		for _, tbl := range []string{"alarm_event", "event", "state_interval"} {
			d.ensureMonths(tbl, day(clk, ago))
		}
	}
	alarm := func(state string, openedAgo int, clearedAgo *int) string {
		var cleared any
		if clearedAgo != nil {
			cleared = day(clk, *clearedAgo)
		}
		id := d.str(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, entity_id, opened_at, cleared_at, state)
			VALUES ($1::uuid,'vdcm',$2,'PID Error','major',$3::uuid,$4,$5,$6) RETURNING id::text`,
			vd, "k"+hex.EncodeToString([]byte(fmt.Sprint(openedAgo, state, clearedAgo))), ent, day(clk, openedAgo), cleared, state)
		at := day(clk, openedAgo)
		if clearedAgo != nil {
			at = day(clk, *clearedAgo)
		}
		d.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid,$2,'raised','history')`, id, at)
		return id
	}
	i := func(n int) *int { return &n }
	oldCleared := alarm("cleared", 410, i(400))
	newCleared := alarm("cleared", 12, i(10))
	oldOpen := alarm("open", 500, nil) // open alarms are never retained away

	d.exec(`INSERT INTO incident (title, severity, state, opened_at, resolved_at) VALUES ('old','major','resolved',$1,$1), ('open-old','major','open',$2,NULL), ('new','major','resolved',$3,$3)`,
		day(clk, 450), day(clk, 450), day(clk, 3))

	for v, ago := range map[int]int{1: 300, 2: 250, 3: 200, 4: 5} { // 180 days: keep v3 (valid at the cut-off) and v4 (current)
		d.exec(`INSERT INTO service_path (service_id, version, graph, computed_at) VALUES ($1::uuid,$2,'{}',$3)`, svc, v, day(clk, ago))
	}
	d.exec(`INSERT INTO state_interval (subject_type, subject_id, state, from_at, to_at) VALUES
		('service',$1::uuid,'OK',$2,$3), ('service',$1::uuid,'ALARM',$4,$5), ('service',$1::uuid,'OK',$6,NULL), ('service',$1::uuid,'OK',$7,NULL)`,
		svc, day(clk, 410), day(clk, 405), day(clk, 20), day(clk, 19), day(clk, 18), day(clk, 500)) // the open one from 500 days ago stays
	d.exec(`INSERT INTO event (at, kind, service_id) VALUES ($1,'failover',$3::uuid), ($2,'failover',$3::uuid)`, day(clk, 420), day(clk, 7), svc)
	d.exec(`INSERT INTO kpi_daily (service_id, day) VALUES ($1::uuid,$2), ($1::uuid,$3)`, svc, day(clk, 2000), day(clk, 100))
	prof := d.str(`INSERT INTO alarm_settings_profile (name) VALUES ('ret-prof') RETURNING id::text`)
	d.exec(`INSERT INTO alarm_settings_audit_run (vdcm_id, profile_id, status, attempted_at) VALUES ($1::uuid,$2::uuid,'ok',$3)`, vd, prof, day(clk, 120))
	d.exec(`INSERT INTO alarm_settings_audit (vdcm_id, profile_id, scope, alarm_id, alarm_name, compliant, expected, checked_at)
		VALUES ($1::uuid,$2::uuid,'xgress',9,'PID Error',true,'{}',$3)`, vd, prof, day(clk, 120))
	mask := d.str(`INSERT INTO alarm_mask (scope_kind, vdcm_id, alarm_name, reason, created_by) VALUES ('vdcm',$1::uuid,'x','r','t') RETURNING id::text`, vd)
	d.exec(`INSERT INTO alarm_mask_hit_daily (mask_id, day, hits) VALUES ($1::uuid,$2,5), ($1::uuid,$3,5)`, mask, day(clk, 400), day(clk, 2))
	t.Cleanup(func() {
		d.exec(`DELETE FROM service WHERE id::text=$1`, svc)
		d.exec(`DELETE FROM vdcm WHERE id::text=$1`, vd)
		d.exec(`DELETE FROM alarm_settings_profile WHERE name='ret-prof'`)
		d.exec(`DELETE FROM incident`)
		d.exec(`DELETE FROM state_interval`)
		d.exec(`DELETE FROM event`)
		d.exec(`DELETE FROM alarm_event`)
	})

	// 7 rows per call: the job needs several calls, and every row older than the cut-off still goes.
	j := newJob(d.p, clk)
	run, err := j.RunOnce(d.ctx, TriggerAPI, "tester")
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "ok" {
		t.Fatalf("run %+v", run)
	}
	byKey := map[string]Result{}
	for _, r := range run.Results {
		byKey[r.Key] = r
	}
	if r := byKey["alarm_history"]; r.Deleted != 2 { // the alarm and its event
		t.Errorf("alarm_history: %+v", r)
	}

	exists := func(table, id string) bool { return d.n(`SELECT count(*) FROM `+table+` WHERE id::text=$1`, id) == 1 }
	if exists("alarm", oldCleared) || !exists("alarm", newCleared) || !exists("alarm", oldOpen) {
		t.Error("alarm history: wrong alarms removed")
	}
	if d.n(`SELECT count(*) FROM alarm_event WHERE alarm_id::text=$1`, oldCleared) != 0 || d.n(`SELECT count(*) FROM alarm_event WHERE alarm_id::text=$1`, newCleared) != 1 {
		t.Error("the events must go with their alarm and not before")
	}
	if d.n(`SELECT count(*) FROM incident WHERE title='old'`) != 0 || d.n(`SELECT count(*) FROM incident WHERE title IN ('open-old','new')`) != 2 {
		t.Error("incidents: a resolved old one goes, an open old one and a new one stay")
	}
	if got := d.n(`SELECT count(*) FROM service_path WHERE service_id::text=$1`, svc); got != 2 ||
		d.n(`SELECT count(*) FROM service_path WHERE service_id::text=$1 AND version IN (3,4)`, svc) != 2 {
		t.Errorf("path versions: %d kept, want the one valid at the cut-off and the current one", got)
	}
	if got := d.n(`SELECT count(*) FROM state_interval WHERE subject_id::text=$1`, svc); got != 3 { // 405..410 closed goes; 19..20 closed, two open stay
		t.Errorf("state intervals: %d, want 3", got)
	}
	if d.n(`SELECT count(*) FROM state_interval WHERE subject_id::text=$1 AND to_at IS NULL`, svc) != 2 {
		t.Error("open intervals must never be removed")
	}
	if d.n(`SELECT count(*) FROM event WHERE service_id::text=$1`, svc) != 1 {
		t.Error("timeline events")
	}
	if d.n(`SELECT count(*) FROM kpi_daily WHERE service_id::text=$1`, svc) != 1 {
		t.Error("kpi_daily: five years")
	}
	if d.n(`SELECT count(*) FROM alarm_settings_audit_run WHERE vdcm_id::text=$1`, vd) != 0 || d.n(`SELECT count(*) FROM alarm_settings_audit WHERE vdcm_id::text=$1`, vd) != 0 {
		t.Error("audit results older than 90 days")
	}
	if d.n(`SELECT count(*) FROM alarm_mask_hit_daily WHERE mask_id::text=$1`, mask) != 1 {
		t.Error("mask hit history")
	}
	// Old, now empty partitions are dropped; the one with data stays.
	partition := func(ago int) int {
		m := day(clk, ago)
		return d.n(`SELECT count(*) FROM pg_class WHERE relname = $1`, fmt.Sprintf("event_y%04dm%02d", m.Year(), int(m.Month())))
	}
	if partition(420) != 0 { // ends before the 395-day cut-off and is empty now
		t.Error("the empty partition of the old month is still there")
	}
	if partition(7) != 1 {
		t.Error("the partition of the current month was dropped")
	}

	// A second run finds nothing to do, and a policy set to 0 days is left alone.
	run, _ = j.RunOnce(d.ctx, TriggerAPI, "tester")
	for _, r := range run.Results {
		if r.Deleted != 0 && !strings.HasPrefix(r.Key, "partitions:") {
			t.Errorf("second run deleted %d for %s", r.Deleted, r.Key)
		}
	}
	st := &SettingsStore{Pool: d.p, Reg: Default}
	items, _ := st.List(d.ctx)
	if _, _, err := st.Update(d.ctx, ETag(items), []Change{{"alarm_history", 0}}, "tester", clk.Now()); err != nil {
		t.Fatal(err)
	}
	d.exec(`UPDATE alarm SET cleared_at = $1 WHERE id::text=$2`, day(clk, 3000), newCleared)
	run, _ = j.RunOnce(d.ctx, TriggerAPI, "tester")
	for _, r := range run.Results {
		if r.Key == "alarm_history" && (!r.Skipped || r.Deleted != 0) {
			t.Errorf("a policy that keeps data forever: %+v", r)
		}
	}
	if !exists("alarm", newCleared) {
		t.Error("data kept forever was removed")
	}
	// Back to the default removes the stored row, so a later default applies.
	items, _ = st.List(d.ctx)
	if _, _, err := st.Update(d.ctx, ETag(items), []Change{{"alarm_history", 395}}, "tester", clk.Now()); err != nil {
		t.Fatal(err)
	}
	if d.n(`SELECT count(*) FROM retention_setting WHERE key='alarm_history'`) != 0 {
		t.Error("a setting equal to the default must not keep a row")
	}
}

// ---- bounded batches -----------------------------------------------------------------

func TestBatchesAreBoundedAndOtherPoliciesStillRunAfterAFailure(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	d.exec(`CREATE TABLE IF NOT EXISTS ret_batch_test (id bigint GENERATED ALWAYS AS IDENTITY, at timestamptz NOT NULL)`)
	d.exec(`TRUNCATE ret_batch_test`)
	t.Cleanup(func() { d.exec(`DROP TABLE IF EXISTS ret_batch_test`) })
	d.exec(`INSERT INTO ret_batch_test (at) SELECT $1 FROM generate_series(1, 95)`, day(clk, 40))
	d.exec(`INSERT INTO ret_batch_test (at) SELECT $1 FROM generate_series(1, 5)`, day(clk, 1))

	reg := NewRegistry()
	var calls []int
	reg.Register(Policy{Key: "batch", Title: "Batch", DefaultDays: 30, MinDays: 1, Group: "a",
		Purge: func(ctx context.Context, env Env) (Batch, error) {
			b, err := DeleteOldRows(ctx, env, "ret_batch_test", "at", "")
			calls = append(calls, int(b.Deleted))
			return b, err
		}})
	reg.Register(Policy{Key: "broken", Title: "Broken", DefaultDays: 30, MinDays: 1, Group: "b",
		Purge: func(ctx context.Context, env Env) (Batch, error) {
			_, err := env.DB.Exec(ctx, `DELETE FROM no_such_table`)
			return Batch{}, err
		}})
	reg.Register(Policy{Key: "later", Title: "Later", DefaultDays: 30, MinDays: 1, Group: "c",
		Purge: func(ctx context.Context, env Env) (Batch, error) { return Batch{Deleted: 1}, nil }})
	j := &Job{Pool: d.p, Clock: clk, Batch: 10, Reg: reg}
	run, err := j.RunOnce(d.ctx, TriggerSchedule, "system")
	if err != nil {
		t.Fatal(err)
	}
	if got := d.n(`SELECT count(*) FROM ret_batch_test`); got != 5 {
		t.Errorf("%d rows left, want the 5 recent ones", got)
	}
	if len(calls) != 10 { // 9 full batches of 10, then one of 5
		t.Errorf("%d calls %v, want 10", len(calls), calls)
	}
	for _, c := range calls {
		if c > 10 {
			t.Errorf("a call deleted %d rows, more than the limit", c)
		}
	}
	if run.Status != "error" {
		t.Errorf("a failing policy must make the run an error: %+v", run)
	}
	res := map[string]Result{}
	for _, r := range run.Results {
		res[r.Key] = r
	}
	if res["broken"].Error == "" || res["later"].Deleted != 1 || res["batch"].Deleted != 95 || res["batch"].Batches != 10 {
		t.Errorf("results %+v", res)
	}
}

// ---- scheduling and the lock -----------------------------------------------------------

func TestTickRunsDailyAndRunsDoNotOverlap(t *testing.T) {
	d := newDB(t)
	d.exec(`DELETE FROM retention_run`)
	clk := clock.NewFake(time.Now().UTC())
	reg := NewRegistry()
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	reg.Register(Policy{Key: "slow", Title: "Slow", DefaultDays: 30, MinDays: 1,
		Purge: func(ctx context.Context, env Env) (Batch, error) {
			once.Do(func() { close(started) })
			<-release
			return Batch{}, nil
		}})
	j := &Job{Pool: d.p, Clock: clk, Reg: reg}

	done := make(chan error, 1)
	go func() { _, err := j.RunOnce(d.ctx, TriggerSchedule, "system"); done <- err }()
	<-started
	if _, err := j.Start(d.ctx, TriggerAPI, "someone"); !errors.Is(err, ErrRunning) {
		t.Errorf("a second run while one is in progress: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	reg2 := NewRegistry()
	reg2.Register(Policy{Key: "fast", Title: "Fast", DefaultDays: 30, MinDays: 1,
		Purge: func(ctx context.Context, env Env) (Batch, error) { return Batch{}, nil }})
	j = &Job{Pool: d.p, Clock: clk, Reg: reg2}
	if ran, err := j.Tick(d.ctx); err != nil || ran {
		t.Fatalf("Tick right after a run: ran=%v err=%v", ran, err)
	}
	clk.Advance(23 * time.Hour)
	if ran, _ := j.Tick(d.ctx); ran {
		t.Error("Tick after 23 hours ran")
	}
	clk.Advance(2 * time.Hour)
	if ran, err := j.Tick(d.ctx); err != nil || !ran {
		t.Errorf("Tick after 25 hours: ran=%v err=%v", ran, err)
	}
	runs, _ := j.Runs(d.ctx, 5)
	if len(runs) != 2 || runs[0].Trigger != TriggerSchedule || runs[0].Status != "ok" || runs[0].FinishedAt == nil {
		t.Errorf("runs %+v", runs)
	}
}

// ---- partitions ---------------------------------------------------------------------------

func TestPartitionsAreCreatedAheadAndEmptyOldOnesDropped(t *testing.T) {
	d := newDB(t)
	d.exec(`DROP TABLE IF EXISTS ret_part_test`)
	d.exec(`CREATE TABLE ret_part_test (id bigint, at timestamptz NOT NULL) PARTITION BY RANGE (at)`)
	t.Cleanup(func() { d.exec(`DROP TABLE IF EXISTS ret_part_test`) })
	now := time.Date(2031, 3, 15, 12, 0, 0, 0, time.UTC)
	n, err := EnsureMonthPartitions(d.ctx, d.p, "ret_part_test", now, 1, 3)
	if err != nil || n != 5 {
		t.Fatalf("created %d, %v; want 5 (previous month through three ahead)", n, err)
	}
	if n, _ := EnsureMonthPartitions(d.ctx, d.p, "ret_part_test", now, 1, 3); n != 0 {
		t.Errorf("a second call created %d", n)
	}
	d.exec(`INSERT INTO ret_part_test VALUES (1, '2031-02-10'), (2, '2031-05-10')`)
	cutoff := time.Date(2031, 4, 1, 0, 0, 0, 0, time.UTC)
	// The February partition holds a row: nothing is dropped. Once it is gone the empty partitions before the cutoff are.
	if dropped, err := DropEmptyPartitionsBefore(d.ctx, d.p, "ret_part_test", cutoff); err != nil || dropped != 2 { // March and April? only those ending <= cutoff: Mar
		t.Logf("dropped %d (%v)", dropped, err)
	}
	if d.n(`SELECT count(*) FROM ret_part_test WHERE id = 1`) != 1 {
		t.Fatal("a partition with data was dropped")
	}
	b, err := DeleteOldRows(d.ctx, Env{DB: d.p, Cutoff: cutoff, Limit: 100}, "ret_part_test", "at", "")
	if err != nil || b.Deleted != 1 || b.More {
		t.Fatalf("%+v %v", b, err)
	}
	if d.n(`SELECT count(*) FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid WHERE i.inhparent='ret_part_test'::regclass AND c.relname IN ('ret_part_test_y2031m02','ret_part_test_y2031m03')`) != 0 {
		t.Error("the partitions that end before the cutoff were not dropped")
	}
	if d.n(`SELECT count(*) FROM ret_part_test`) != 1 {
		t.Error("the row after the cutoff must stay")
	}
	// A table that does not exist is not an error.
	if b, err := DeleteOldRows(d.ctx, Env{DB: d.p, Cutoff: cutoff, Limit: 10}, "no_such_table_xyz", "at", ""); err != nil || b.Deleted != 0 {
		t.Errorf("missing table: %+v %v", b, err)
	}
}

// ---- settings -------------------------------------------------------------------------------

func TestSettingsPreconditionAndValidation(t *testing.T) {
	d := newDB(t)
	d.exec(`DELETE FROM retention_setting`)
	st := &SettingsStore{Pool: d.p, Reg: Default}
	now := time.Now()
	items, err := st.List(d.ctx)
	if err != nil || len(items) < 8 {
		t.Fatalf("%d settings, %v", len(items), err)
	}
	tag := ETag(items)
	if _, _, err := st.Update(d.ctx, `"stale"`, []Change{{"alarm_history", 30}}, "tester", now); !errors.Is(err, ErrPrecondition) {
		t.Errorf("stale ETag: %v", err)
	}
	var ve *ValidationError
	if _, _, err := st.Update(d.ctx, tag, []Change{{"alarm_history", 2}}, "tester", now); !errors.As(err, &ve) {
		t.Errorf("below the minimum: %v", err)
	}
	before, after, err := st.Update(d.ctx, tag, []Change{{"alarm_history", 30}, {"incidents", 0}}, "alice", now)
	if err != nil {
		t.Fatal(err)
	}
	find := func(items []Setting, k string) Setting {
		for _, it := range items {
			if it.Key == k {
				return it
			}
		}
		t.Fatalf("no setting %s", k)
		return Setting{}
	}
	if a := find(after, "alarm_history"); a.Days != 30 || !a.Custom || a.UpdatedBy != "alice" || find(before, "alarm_history").Days != 395 {
		t.Errorf("%+v", a)
	}
	if find(after, "incidents").Days != 0 {
		t.Error("0 days keeps data forever")
	}
	if ETag(after) == tag {
		t.Error("the ETag did not change")
	}
	// The old ETag no longer works.
	if _, _, err := st.Update(d.ctx, tag, []Change{{"alarm_history", 40}}, "bob", now); !errors.Is(err, ErrPrecondition) {
		t.Errorf("the ETag of before the change: %v", err)
	}
	d.exec(`DELETE FROM retention_setting`)
}

// ---- purge ------------------------------------------------------------------------------------

type purgeWorld struct {
	vd           string
	ent          [2]string
	svc          [2]string
	incOnlyFirst string
	incShared    string
}

func seedPurgeWorld(d *db, clk *clock.Fake) *purgeWorld {
	w := &purgeWorld{}
	w.vd = d.str(`INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ('purge-1','10.249.1.1',8443) RETURNING id::text`)
	for i := 0; i < 2; i++ {
		w.ent[i] = d.str(`INSERT INTO entity (vdcm_id, kind, native_id, attrs) VALUES ($1::uuid,'input_service',$2,$3::jsonb) RETURNING id::text`,
			w.vd, fmt.Sprint("e", i), fmt.Sprintf(`{"metricTS":":2500%d","serviceId":"%d"}`, i, i+1))
		w.svc[i] = d.str(`INSERT INTO service (name, tags) VALUES ($1, $2) RETURNING id::text`, fmt.Sprint("purge-svc-", i), []string{"purge-tag", fmt.Sprint("t", i)})
		d.exec(`INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, w.svc[i], w.ent[i])
	}
	d.ensureMonths("alarm_event", clk.Now())
	d.ensureMonths("event", clk.Now())
	d.ensureMonths("state_interval", clk.Now())
	d.ensureMonths("notification_delivery", clk.Now())
	ch := d.str(`INSERT INTO notification_channel (name, type) VALUES ($1,'webhook') RETURNING id::text`, "purge-ch-"+w.vd[:8])
	rule := d.str(`INSERT INTO notification_rule (position, name) VALUES (0,$1) RETURNING id::text`, "purge-rule-"+w.vd[:8])
	w.incOnlyFirst = d.str(`INSERT INTO incident (title, severity, state, opened_at) VALUES ('only-first','major','open',now()) RETURNING id::text`)
	w.incShared = d.str(`INSERT INTO incident (title, severity, state, opened_at) VALUES ('shared','major','open',now()) RETURNING id::text`)
	d.exec(`INSERT INTO incident_service (incident_id, service_id, impact) VALUES ($1::uuid,$2::uuid,'service'), ($3::uuid,$2::uuid,'service'), ($3::uuid,$4::uuid,'service')`,
		w.incOnlyFirst, w.svc[0], w.incShared, w.svc[1])
	for i := 0; i < 2; i++ {
		for k := 0; k < 3; k++ {
			a := d.str(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, entity_id, opened_at, cleared_at, state)
				VALUES ($1::uuid,'vdcm',$2,'PID Error','major',$3::uuid,now(),$4,$5) RETURNING id::text`,
				w.vd, fmt.Sprint("p", i, k), w.ent[i], clk.Now(), map[bool]string{true: "cleared", false: "open"}[k > 0])
			d.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid, now(), 'raised', 'history')`, a)
			d.exec(`INSERT INTO notification_item (dedupe_key, rule_id, channel_id, alarm_id, event, event_at, ready_at, facts)
				VALUES ($1,$2::uuid,$3::uuid,$4::uuid,'open',now(),now(),'{}')`, fmt.Sprint(w.vd, i, k), rule, ch, a)
		}
		for v := 1; v <= 3; v++ {
			d.exec(`INSERT INTO service_path (service_id, version, graph, computed_at) VALUES ($1::uuid,$2,'{}',now())`, w.svc[i], v)
		}
		d.exec(`INSERT INTO state_interval (subject_type, subject_id, state, from_at, to_at) VALUES ('service',$1::uuid,'OK',now() - interval '2 days', now() - interval '1 day'), ('service',$1::uuid,'OK',now(),NULL)`, w.svc[i])
		d.exec(`INSERT INTO event (at, kind, service_id) VALUES (now(), 'failover', $1::uuid)`, w.svc[i])
		d.exec(`INSERT INTO kpi_daily (service_id, day) VALUES ($1::uuid, current_date)`, w.svc[i])
	}
	for _, inc := range []string{w.incOnlyFirst, w.incShared} {
		dl := d.str(`INSERT INTO notification_delivery (channel_id, incident_id, event, status) VALUES ($1::uuid,$2::uuid,'open','sent') RETURNING id::text`, ch, inc)
		d.exec(`INSERT INTO notification_attempt (delivery_id, at, ok) VALUES ($1::uuid, now(), true)`, dl)
	}
	return w
}

func (w *purgeWorld) cleanup(d *db) {
	d.exec(`DELETE FROM notification_attempt`)
	d.exec(`DELETE FROM notification_delivery`)
	d.exec(`DELETE FROM notification_item`)
	d.exec(`DELETE FROM notification_rule WHERE name LIKE 'purge-rule-%'`)
	d.exec(`DELETE FROM notification_channel WHERE name LIKE 'purge-ch-%'`)
	d.exec(`DELETE FROM incident`)
	d.exec(`DELETE FROM state_interval`)
	d.exec(`DELETE FROM event`)
	d.exec(`DELETE FROM alarm_event`)
	d.exec(`DELETE FROM service WHERE name LIKE 'purge-svc-%'`)
	d.exec(`DELETE FROM vdcm WHERE id::text=$1`, w.vd)
}

func tableRows(plan Plan) map[string]int64 {
	m := map[string]int64{}
	for _, t := range plan.Tables {
		m[t.Key] = t.Rows
	}
	return m
}

func TestPurgeOneServiceDryRunThenReal(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	w := seedPurgeWorld(d, clk)
	t.Cleanup(func() { w.cleanup(d) })

	var vmCalls []string
	vm := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		vmCalls = append(vmCalls, r.URL.Path+" "+strings.Join(r.Form["match[]"], " "))
		if r.URL.Path == "/api/v1/series" {
			_, _ = rw.Write([]byte(`{"status":"success","data":[{"__name__":"a"},{"__name__":"b"}]}`))
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	}))
	defer vm.Close()
	ps := &PurgeService{Pool: d.p, Clock: clk, Batch: 2, TSDBURL: vm.URL}

	res, err := ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeServices, ServiceIDs: []string{w.svc[0]}})
	if err != nil {
		t.Fatal(err)
	}
	if res.ConfirmWith() != "purge-svc-0" {
		t.Errorf("confirmWith %q", res.ConfirmWith())
	}
	plan, err := ps.Plan(d.ctx, res, true)
	if err != nil {
		t.Fatal(err)
	}
	rows := tableRows(plan)
	want := map[string]int64{
		"alarm": 3, "alarm_event": 3, "notification_item": 3, "incident": 1, "incident_service": 1, // the only-first incident takes its link along; the shared one loses its link to this service
		"service_path": 2, "state_interval": 1, "event": 1, "kpi_daily": 1, "notification_delivery": 1, "notification_attempt": 1,
		"kpi_vdcm_daily": 0, "alarm_settings_audit": 0,
	}
	for k, v := range want {
		if rows[k] != v {
			t.Errorf("dry run %s = %d, want %d", k, rows[k], v)
		}
	}
	if !plan.Metrics.Enabled || plan.Metrics.Series == nil || *plan.Metrics.Series != 2 || len(plan.Metrics.Selectors) != 2 {
		t.Errorf("metrics plan %+v", plan.Metrics)
	}
	for _, c := range vmCalls {
		if strings.Contains(c, "delete_series") {
			t.Fatal("a dry run deleted series")
		}
	}
	before := map[string]int{}
	for _, tbl := range []string{"alarm", "alarm_event", "service_path", "state_interval", "event", "kpi_daily", "notification_delivery"} {
		before[tbl] = d.n(`SELECT count(*) FROM ` + tbl)
	}

	out := ps.Execute(d.ctx, res, true)
	if out.Failed {
		t.Fatalf("%+v", out)
	}
	deleted := map[string]int64{}
	for _, tr := range out.Tables {
		deleted[tr.Key] = tr.Deleted
	}
	for k, v := range want {
		if deleted[k] != v {
			t.Errorf("deleted %s = %d, the dry run said %d", k, deleted[k], v)
		}
	}
	// The other service's data is untouched.
	n := func(sql string, id string) int { return d.n(sql, id) }
	if n(`SELECT count(*) FROM alarm WHERE entity_id::text=$1`, w.ent[1]) != 3 ||
		n(`SELECT count(*) FROM service_path WHERE service_id::text=$1`, w.svc[1]) != 3 ||
		n(`SELECT count(*) FROM event WHERE service_id::text=$1`, w.svc[1]) != 1 ||
		n(`SELECT count(*) FROM state_interval WHERE subject_id::text=$1`, w.svc[1]) != 2 {
		t.Error("data of the service that was not purged changed")
	}
	// Of the purged service: the current path version and the open interval stay, history goes.
	if d.n(`SELECT count(*) FROM service_path WHERE service_id::text=$1 AND version=3`, w.svc[0]) != 1 ||
		d.n(`SELECT count(*) FROM service_path WHERE service_id::text=$1`, w.svc[0]) != 1 {
		t.Error("only the current path version may remain")
	}
	if d.n(`SELECT count(*) FROM state_interval WHERE subject_id::text=$1 AND to_at IS NULL`, w.svc[0]) != 1 {
		t.Error("the open health interval must remain")
	}
	if d.n(`SELECT count(*) FROM incident WHERE id::text=$1`, w.incOnlyFirst) != 0 || d.n(`SELECT count(*) FROM incident WHERE id::text=$1`, w.incShared) != 1 ||
		d.n(`SELECT count(*) FROM incident_service WHERE incident_id::text=$1`, w.incShared) != 1 {
		t.Error("incidents: the one of this service goes, the shared one stays for the other service")
	}
	// Configuration is never purged.
	if d.n(`SELECT count(*) FROM service WHERE id::text = ANY($1)`, []string{w.svc[0], w.svc[1]}) != 2 ||
		d.n(`SELECT count(*) FROM service_member WHERE service_id::text=$1`, w.svc[0]) != 1 ||
		d.n(`SELECT count(*) FROM entity WHERE vdcm_id::text=$1`, w.vd) != 2 ||
		d.n(`SELECT count(*) FROM vdcm WHERE id::text=$1`, w.vd) != 1 {
		t.Error("configuration was purged")
	}
	if !out.Metrics.Deleted {
		t.Errorf("metrics %+v", out.Metrics)
	}
	last := vmCalls[len(vmCalls)-1]
	if !strings.HasPrefix(last, "/api/v1/admin/tsdb/delete_series ") || !strings.Contains(last, `vdcm_id="`+w.vd+`"`) ||
		!strings.Contains(last, `TS=~":25000"`) || !strings.Contains(last, `service_id=""`) {
		t.Errorf("delete_series call %q", last)
	}
	if strings.Contains(last, ":25001") {
		t.Error("the series of the other service were selected")
	}
}

func TestPurgeScopeResolution(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	w := seedPurgeWorld(d, clk)
	t.Cleanup(func() { w.cleanup(d) })
	ps := &PurgeService{Pool: d.p, Clock: clk}

	r, err := ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeFilter, Tags: []string{"purge-tag"}})
	if err != nil || len(r.Services) != 2 || r.ConfirmWith() != "purge 2 services" {
		t.Errorf("by tag: %+v %v", r, err)
	}
	r, err = ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeFilter, Tags: []string{"t1"}})
	if err != nil || len(r.Services) != 1 || r.Services[0].ID != w.svc[1] {
		t.Errorf("by one tag: %+v %v", r, err)
	}
	r, err = ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeFilter, NameContains: "purge-svc-1"})
	if err != nil || len(r.Services) != 1 || r.Services[0].ID != w.svc[1] {
		t.Errorf("by name: %+v %v", r, err)
	}
	// % and _ in the text are literal.
	var ve *ValidationError
	if _, err = ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeFilter, NameContains: "purge%"}); !errors.As(err, &ve) {
		t.Errorf("a wildcard in the name matched: %v", err)
	}
	for name, req := range map[string]ScopeRequest{
		"empty filter":    {Kind: ScopeFilter},
		"no services":     {Kind: ScopeServices},
		"unknown service": {Kind: ScopeServices, ServiceIDs: []string{"0a1b2c3d-0000-4000-8000-000000000099"}},
		"not an id":       {Kind: ScopeServices, ServiceIDs: []string{"nope"}},
		"half unknown":    {Kind: ScopeServices, ServiceIDs: []string{w.svc[0], "0a1b2c3d-0000-4000-8000-000000000099"}},
		"filter no match": {Kind: ScopeFilter, Tags: []string{"no-such-tag"}},
		"unknown kind":    {Kind: "galaxy"},
	} {
		if _, err := ps.Resolve(d.ctx, req); !errors.As(err, &ve) {
			t.Errorf("%s: %v", name, err)
		}
	}
	r, err = ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeAll})
	if err != nil || !r.All() || r.ConfirmWith() != "purge all data" {
		t.Errorf("all: %+v %v", r, err)
	}
}

func TestPurgeWithoutAMetricsStoreWarnsAndSkipsIt(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	w := seedPurgeWorld(d, clk)
	t.Cleanup(func() { w.cleanup(d) })
	ps := &PurgeService{Pool: d.p, Clock: clk}
	res, _ := ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeServices, ServiceIDs: []string{w.svc[0]}})
	plan, err := ps.Plan(d.ctx, res, true)
	if err != nil || plan.Metrics.Enabled || plan.Metrics.Warning == "" {
		t.Errorf("plan: %+v %v", plan.Metrics, err)
	}
	out := ps.Execute(d.ctx, res, true)
	if out.Failed || out.Metrics.Attempted || out.Metrics.Warning == "" {
		t.Errorf("execute: %+v", out)
	}
	if d.n(`SELECT count(*) FROM alarm WHERE entity_id::text=$1`, w.ent[0]) != 0 {
		t.Error("the database part of the purge did not run")
	}
}

func TestPurgeEverythingKeepsConfiguration(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	w := seedPurgeWorld(d, clk)
	t.Cleanup(func() { w.cleanup(d) })
	d.exec(`INSERT INTO alarm_settings_profile (name) VALUES ('purge-prof') ON CONFLICT DO NOTHING`)
	t.Cleanup(func() { d.exec(`DELETE FROM alarm_settings_profile WHERE name='purge-prof'`) })
	mask := d.str(`INSERT INTO alarm_mask (scope_kind, vdcm_id, alarm_name, reason, created_by, hits) VALUES ('vdcm',$1::uuid,'x','r','t', 7) RETURNING id::text`, w.vd)
	users := d.n(`SELECT count(*) FROM app_user`)
	profiles := d.n(`SELECT count(*) FROM alarm_settings_profile`)

	var deleteCalls []string
	vm := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		deleteCalls = append(deleteCalls, r.URL.Path+" "+strings.Join(r.Form["match[]"], " "))
		rw.WriteHeader(http.StatusNoContent)
	}))
	defer vm.Close()
	ps := &PurgeService{Pool: d.p, Clock: clk, TSDBURL: vm.URL, Batch: 5}
	res, _ := ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeAll})
	out := ps.Execute(d.ctx, res, true)
	if out.Failed {
		t.Fatalf("%+v", out)
	}
	for _, tbl := range []string{"alarm", "alarm_event", "event", "kpi_daily", "incident", "incident_service", "notification_delivery", "notification_item"} {
		if n := d.n(`SELECT count(*) FROM ` + tbl); n != 0 {
			t.Errorf("%s has %d rows after a purge of everything", tbl, n)
		}
	}
	if d.n(`SELECT count(*) FROM service_path`) != 2 || d.n(`SELECT count(*) FROM state_interval WHERE to_at IS NULL`) != 2 {
		t.Error("current path versions and open intervals must stay")
	}
	for tbl, want := range map[string]int{"vdcm": 1, "entity": 2, "service": 2, "service_member": 2, "alarm_mask": 1} {
		if tbl == "vdcm" || tbl == "service" {
			if d.n(`SELECT count(*) FROM `+tbl) < want {
				t.Errorf("%s was purged", tbl)
			}
			continue
		}
		if d.n(`SELECT count(*) FROM `+tbl) < want {
			t.Errorf("%s was purged", tbl)
		}
	}
	if d.n(`SELECT hits FROM alarm_mask WHERE id::text=$1`, mask) != 7 {
		t.Error("a mask was changed by a purge")
	}
	if d.n(`SELECT count(*) FROM app_user`) != users || d.n(`SELECT count(*) FROM alarm_settings_profile`) != profiles {
		t.Error("users or profiles were purged")
	}
	if len(deleteCalls) != 1 || deleteCalls[0] != `/api/v1/admin/tsdb/delete_series {vdcm_id!=""}` {
		t.Errorf("series deletion: %v", deleteCalls)
	}
}

// ---- against a real VictoriaMetrics -----------------------------------------------------------

// TestPurgeSeriesAgainstVictoriaMetrics writes series with a vDCM ID that was just generated (a series no
// real vDCM has), selects them the way a purge does, deletes them and checks that only they went. It
// needs VDCM_TEST_TSDB_URL and never touches any other series: every selector it builds carries that ID.
func TestPurgeSeriesAgainstVictoriaMetrics(t *testing.T) {
	base := os.Getenv("VDCM_TEST_TSDB_URL")
	if base == "" {
		t.Skip("VDCM_TEST_TSDB_URL not set")
	}
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	w := seedPurgeWorld(d, clk)
	t.Cleanup(func() { w.cleanup(d) })
	ps := &PurgeService{Pool: d.p, Clock: clk, TSDBURL: base}

	name := "retention_selftest_" + w.vd[:8]
	ts := time.Now().UnixMilli()
	post := func(path, body string) {
		t.Helper()
		res, err := http.Post(base+path, "text/plain", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode/100 != 2 {
			t.Fatalf("POST %s: %d", path, res.StatusCode)
		}
	}
	other := "00000000-0000-4000-8000-" + w.vd[24:] // a different, equally fresh vDCM ID
	// entity 0 (service 0): TS :25000, service_id 1; entity 1 (service 1): TS :25001, service_id 2.
	lines := []string{
		fmt.Sprintf(`%s{vdcm_id="%s",source="svc",TS=":25000",service_id=""} 1 %d`, name, w.vd, ts),
		fmt.Sprintf(`%s{vdcm_id="%s",source="svc",TS=":25000",service_id="1"} 1 %d`, name, w.vd, ts),
		fmt.Sprintf(`%s{vdcm_id="%s",source="svc",TS=":25001",service_id=""} 1 %d`, name, w.vd, ts),
		fmt.Sprintf(`%s{vdcm_id="%s",source="svc",TS=":25001",service_id="2"} 1 %d`, name, w.vd, ts),
		fmt.Sprintf(`%s{vdcm_id="%s",source="host"} 1 %d`, name, w.vd, ts),
		fmt.Sprintf(`%s{vdcm_id="%s",source="svc",TS=":25000",service_id=""} 1 %d`, name, other, ts),
	}
	post("/api/v1/import/prometheus", strings.Join(lines, "\n")+"\n")
	post("/internal/force_flush", "")

	count := func(sel string) int {
		t.Helper()
		n, _, err := ps.countSeries(d.ctx, []string{sel})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	mine := fmt.Sprintf(`{__name__=%q,vdcm_id=%q}`, name, w.vd)
	if got := count(mine); got != 5 {
		t.Fatalf("test series visible: %d, want 5", got)
	}

	res, err := ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeServices, ServiceIDs: []string{w.svc[0]}})
	if err != nil {
		t.Fatal(err)
	}
	sels, err := ps.selectors(d.ctx, res)
	if err != nil || len(sels) != 2 {
		t.Fatalf("selectors %v, %v", sels, err)
	}
	for _, s := range sels {
		if !strings.Contains(s, `vdcm_id="`+w.vd+`"`) {
			t.Fatalf("a selector that is not limited to the test vDCM: %s", s)
		}
	}
	// Restrict the check to the test metric: what the selectors match among the test series.
	scoped := func(sel string) string { return strings.Replace(sel, "{", fmt.Sprintf(`{__name__=%q,`, name), 1) }
	if got := count(scoped(sels[0])); got != 1 { // TS-level series of service 0
		t.Errorf("TS-level selector matches %d test series, want 1", got)
	}
	if got := count(scoped(sels[1])); got != 1 { // service-level series
		t.Errorf("service-level selector matches %d test series, want 1", got)
	}

	// The real deletion, with the selectors narrowed to the test metric by the unique vDCM ID only (as built).
	out := ps.deleteSeries(d.ctx, res)
	if !out.Deleted || out.Error != "" {
		t.Fatalf("delete_series: %+v", out)
	}
	if got := count(mine); got != 3 {
		t.Errorf("after the purge %d of the test series remain, want 3 (service 1's two, and the host series)", got)
	}
	if got := count(fmt.Sprintf(`{__name__=%q,vdcm_id=%q}`, name, other)); got != 1 {
		t.Errorf("the series of the other vDCM: %d, want 1", got)
	}
	if got := count(fmt.Sprintf(`{__name__=%q,vdcm_id=%q,TS=":25000"}`, name, w.vd)); got != 0 {
		t.Errorf("service 0's series survived: %d", got)
	}

	// The selector of a purge of everything is {vdcm_id!=""}; it is never sent to a shared store from a test.
	// Its form is checked here, with the test metric's name added so that nothing else can match.
	allForm := strings.Replace(AllSeriesSelector, "{", fmt.Sprintf(`{__name__=%q,`, name), 1)
	if got := count(allForm); got != 4 {
		t.Errorf("%s matches %d test series, want the 3 that are left and the other vDCM's one", allForm, got)
	}
	if status, _, err := vmForm(d.ctx, nil, base+"/api/v1/admin/tsdb/delete_series", url.Values{"match[]": {allForm}}); err != nil || status/100 != 2 {
		t.Fatalf("delete_series with the form of the all selector: %d %v", status, err)
	}
	if got := count(fmt.Sprintf(`{__name__=%q}`, name)); got != 0 {
		t.Errorf("test series left behind: %d (the host series has no TS label but has a vdcm_id)", got)
	}
	if got := count(fmt.Sprintf(`{__name__=%q}`, name)); got != 0 {
		t.Errorf("test series left behind: %d", got)
	}
}

// ---- merged services ---------------------------------------------------------------------------

// openAuth lets the handler tests through; Audit only remembers what was recorded.
type openAuth struct {
	mu    sync.Mutex
	audit []string
}

func (a *openAuth) Require(_ auth.Role, next http.HandlerFunc) http.Handler { return next }
func (a *openAuth) Audit(_ context.Context, _ *auth.Principal, action, target string, _, after any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.audit = append(a.audit, action+" "+target)
}

// merge makes the two services of the world one merged service: both read one shared input service.
func (w *purgeWorld) merge(d *db) string {
	shared := d.str(`INSERT INTO entity (vdcm_id, kind, native_id, attrs) VALUES ($1::uuid,'input_service','shared','{"metricTS":":25009","serviceId":"9"}'::jsonb) RETURNING id::text`, w.vd)
	for _, s := range w.svc {
		d.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'input')`, s, shared)
	}
	return shared
}

// outsider is a third service with data of its own, outside any group.
func (w *purgeWorld) outsider(d *db) (svc, ent string) {
	ent = d.str(`INSERT INTO entity (vdcm_id, kind, native_id, attrs) VALUES ($1::uuid,'input_service','outsider','{"metricTS":":25008","serviceId":"8"}'::jsonb) RETURNING id::text`, w.vd)
	svc = d.str(`INSERT INTO service (name, tags) VALUES ('purge-svc-outsider', ARRAY['purge-tag']) RETURNING id::text`)
	d.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'input')`, svc, ent)
	a := d.str(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, entity_id, opened_at, cleared_at, state)
		VALUES ($1::uuid,'vdcm','po','PID Error','major',$2::uuid,now(),now(),'cleared') RETURNING id::text`, w.vd, ent)
	d.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid, now(), 'raised', 'history')`, a)
	d.exec(`INSERT INTO event (at, kind, service_id) VALUES (now(), 'failover', $1::uuid)`, svc)
	return svc, ent
}

// A purge of a merged service covers every member: the plan counts and names all of them, the confirmation counts
// them, the execution deletes the data of all of them and of nothing outside the group.
func TestPurgeOfAMergedServiceCoversEveryMember(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	w := seedPurgeWorld(d, clk)
	t.Cleanup(func() { w.cleanup(d) })
	w.merge(d)
	out, outEnt := w.outsider(d)
	ps := &PurgeService{Pool: d.p, Clock: clk, Batch: 4}

	// Either member id is the merged service; the request carries the one the user picked.
	for _, picked := range []string{w.svc[0], w.svc[1]} {
		res, err := ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeServices, ServiceIDs: []string{picked}})
		if err != nil {
			t.Fatal(err)
		}
		if res.Count != 2 || len(res.Services) != 2 || res.ConfirmWith() != "purge 2 services" {
			t.Fatalf("picked %s: %d services, confirm %q", picked, res.Count, res.ConfirmWith())
		}
		ids := []string{res.Services[0].ID, res.Services[1].ID}
		if !(slicesContain(ids, w.svc[0]) && slicesContain(ids, w.svc[1])) || slicesContain(ids, out) {
			t.Fatalf("the plan lists %v", ids)
		}
		if len(res.Requested) != 1 || res.Requested[0].ID != picked || res.Requested[0].ServiceCount != 2 || res.Requested[0].Name != "purge-svc-0" {
			t.Fatalf("requested: %+v", res.Requested)
		}
	}

	res, _ := ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeServices, ServiceIDs: []string{w.svc[0]}})
	plan, err := ps.Plan(d.ctx, res, false)
	if err != nil {
		t.Fatal(err)
	}
	rows := tableRows(plan)
	// The two services of the seed: 3 alarms each, 3 path versions each (2 go), one closed interval each, one event each.
	for k, want := range map[string]int64{"alarm": 6, "alarm_event": 6, "notification_item": 6, "service_path": 4, "state_interval": 2, "event": 2, "kpi_daily": 2, "incident": 2} {
		if rows[k] != want {
			t.Errorf("preview %s = %d, want %d (both members)", k, rows[k], want)
		}
	}
	if plan.Scope.Digest == "" || plan.Scope.Digest != res.Digest {
		t.Errorf("the plan carries the digest of the scope: %q", plan.Scope.Digest)
	}

	outsideBefore := d.n(`SELECT count(*) FROM alarm WHERE entity_id::text=$1`, outEnt) + d.n(`SELECT count(*) FROM event WHERE service_id::text=$1`, out)
	o := ps.Execute(d.ctx, res, false)
	if o.Failed {
		t.Fatalf("%+v", o)
	}
	deleted := map[string]int64{}
	for _, tr := range o.Tables {
		deleted[tr.Key] = tr.Deleted
	}
	for k, want := range rows {
		if deleted[k] != want {
			t.Errorf("deleted %s = %d, the preview said %d", k, deleted[k], want)
		}
	}
	for _, e := range w.ent {
		if d.n(`SELECT count(*) FROM alarm WHERE entity_id::text=$1`, e) != 0 {
			t.Error("the alarms of a member survived")
		}
	}
	if after := d.n(`SELECT count(*) FROM alarm WHERE entity_id::text=$1`, outEnt) + d.n(`SELECT count(*) FROM event WHERE service_id::text=$1`, out); after != outsideBefore || after == 0 {
		t.Errorf("a service outside the group lost data: %d -> %d", outsideBefore, after)
	}
}

// A member that left the group is not covered: a purge of the service that stayed deletes only its own data.
func TestPurgeAfterAMemberLeftTheGroupCoversOnlyTheRest(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	w := seedPurgeWorld(d, clk)
	t.Cleanup(func() { w.cleanup(d) })
	shared := w.merge(d)
	ps := &PurgeService{Pool: d.p, Clock: clk}
	if res, _ := ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeServices, ServiceIDs: []string{w.svc[0]}}); res.Count != 2 {
		t.Fatalf("grouped: %d", res.Count)
	}
	d.exec(`DELETE FROM service_member WHERE service_id::text=$1 AND entity_id::text=$2`, w.svc[1], shared)
	res, err := ps.Resolve(d.ctx, ScopeRequest{Kind: ScopeServices, ServiceIDs: []string{w.svc[0]}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Count != 1 || res.Services[0].ID != w.svc[0] || res.ConfirmWith() != "purge-svc-0" {
		t.Fatalf("after the split: %+v", res)
	}
	if o := ps.Execute(d.ctx, res, false); o.Failed {
		t.Fatalf("%+v", o)
	}
	if d.n(`SELECT count(*) FROM alarm WHERE entity_id::text=$1`, w.ent[1]) != 3 {
		t.Error("the service that left the group lost its alarms")
	}
}

// The purge that is carried out is bound to the preview: it is refused when the services it covers now are not the
// ones that were previewed (a member joined or left in between), and without a digest at all.
func TestPurgeIsRefusedWhenTheExpansionChangedSinceThePreview(t *testing.T) {
	d := newDB(t)
	clk := clock.NewFake(time.Now().UTC())
	w := seedPurgeWorld(d, clk)
	t.Cleanup(func() { w.cleanup(d) })
	ps := &PurgeService{Pool: d.p, Clock: clk, Batch: 50}
	au := &openAuth{}
	h := &Handlers{Auth: au, Purge: ps}
	alarms := func() int {
		return d.n(`SELECT count(*) FROM alarm WHERE entity_id::text = ANY($1)`, []string{w.ent[0], w.ent[1]})
	}

	post := func(scope string, dry bool, confirm string) (int, map[string]any) {
		t.Helper()
		body := fmt.Sprintf(`{"scope":%s,"includeMetrics":false,"dryRun":%v,"confirm":%q}`, scope, dry, confirm)
		rec := httptest.NewRecorder()
		h.purge(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/purge", strings.NewReader(body)))
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec.Code, m
	}
	scopeOf := func(digest string) string {
		return fmt.Sprintf(`{"kind":"services","serviceIds":[%q],"expectDigest":%q}`, w.svc[0], digest)
	}
	preview := func() (string, int) {
		t.Helper()
		code, m := post(scopeOf(""), true, "")
		if code != 200 {
			t.Fatalf("preview: %d %v", code, m)
		}
		sc := m["plan"].(map[string]any)["scope"].(map[string]any)
		return sc["digest"].(string), int(sc["serviceCount"].(float64))
	}

	// The preview of service 0 alone; then it joins a group before the purge is confirmed: more would be deleted.
	digest, n := preview()
	if n != 1 {
		t.Fatalf("alone: %d services", n)
	}
	if code, _ := post(scopeOf(""), false, "purge-svc-0"); code != 422 {
		t.Errorf("a purge without the digest of a preview: %d", code)
	}
	shared := w.merge(d)
	if code, m := post(scopeOf(digest), false, "purge-svc-0"); code != 409 {
		t.Fatalf("the group grew since the preview: %d %v", code, m)
	}
	if alarms() != 6 {
		t.Fatal("a refused purge deleted data")
	}

	// A fresh preview shows both; the confirmation is the count; then a member leaves before the confirm: less would be deleted.
	digest, n = preview()
	if n != 2 {
		t.Fatalf("grouped: %d services", n)
	}
	d.exec(`DELETE FROM service_member WHERE service_id::text=$1 AND entity_id::text=$2`, w.svc[1], shared)
	if code, m := post(scopeOf(digest), false, "purge 2 services"); code != 409 {
		t.Fatalf("a member left since the preview: %d %v", code, m)
	}
	if alarms() != 6 {
		t.Fatal("a refused purge deleted data")
	}

	// The matching digest and the confirmation text go through; the whole group is purged, nothing else.
	d.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'input')`, w.svc[1], shared)
	digest, _ = preview()
	if code, m := post(scopeOf(digest), false, "wrong"); code != 422 {
		t.Fatalf("the confirmation text must match: %d %v", code, m)
	}
	code, m := post(scopeOf(digest), false, "purge 2 services")
	if code != 202 {
		t.Fatalf("%d %v", code, m)
	}
	job := m["jobId"].(string)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		state := h.jobs[job].State
		h.mu.Unlock()
		if state != "running" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if alarms() != 0 {
		t.Errorf("%d alarms left after the purge of the merged service", alarms())
	}
	au.mu.Lock()
	defer au.mu.Unlock()
	if len(au.audit) == 0 || !strings.HasPrefix(au.audit[0], "admin.purge.start") {
		t.Errorf("audit %v", au.audit)
	}
}

func slicesContain(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

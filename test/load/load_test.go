//go:build load

package load

import (
	"context"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

func dsn(t *testing.T) string {
	t.Helper()
	d := os.Getenv("VDCM_LOAD_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_LOAD_DATABASE_URL not set")
	}
	if err := CheckSafe(d); err != nil {
		t.Fatal(err)
	}
	return d
}

// TestTopologyIsDeterministic needs no database: two builds of the same config are identical.
func TestTopologyIsDeterministic(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Channels = 300
	a, b := Build(cfg), Build(cfg)
	ea, ga := a.Counts()
	eb, gb := b.Counts()
	if ea != eb || ga != gb || ea == 0 {
		t.Fatalf("entities %d/%d edges %d/%d", ea, eb, ga, gb)
	}
	for i := range a.Devices {
		for j := range a.Devices[i].Inv.Entities {
			x, y := a.Devices[i].Inv.Entities[j], b.Devices[i].Inv.Entities[j]
			if x.NativeID != y.NativeID || len(x.Keys) != len(y.Keys) || (len(x.Keys) > 0 && x.Keys[0].Value != y.Keys[0].Value) {
				t.Fatalf("device %d entity %d differs", i, j)
			}
		}
	}
}

// TestBuildDataset resets the database and builds the whole dataset: the topology through the real discovery, service
// sync, correlation and path code, then the alarm and health history by COPY, the first health refresh, and the
// live alarms through the real ingestor. It takes several minutes at full scale.
func TestBuildDataset(t *testing.T) {
	d := dsn(t)
	ctx := context.Background()
	cfg := ConfigFromEnv()
	if err := Reset(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	top := Build(cfg)
	ents, edges := top.Counts()
	t.Logf("topology: %d vDCMs, %d entities, %d edges", len(top.Devices), ents, edges)
	if err := top.InsertDevices(ctx, pool); err != nil {
		t.Fatal(err)
	}
	clk := clock.Real{}
	var rep Report
	if err := top.Discover(ctx, pool, 8, clk, t.Logf, &rep); err != nil {
		t.Fatal(err)
	}
	if err := Correlate(ctx, pool, clk, &rep, t.Logf); err != nil {
		t.Fatal(err)
	}
	if err := Counts(ctx, pool, &rep); err != nil {
		t.Fatal(err)
	}
	t.Logf("entities %d edges %d services %d (active %d) links %d", rep.Entities, rep.Edges, rep.Services, rep.ActiveServices, rep.Links)

	subjects, err := LoadSubjects(ctx, pool, top)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d alarm subjects", len(subjects))
	st, err := Backfill(ctx, pool, top, subjects, time.Now(), t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("backfill: %+v", st)

	// The first health refresh (every service goes UNKNOWN to OK) and the first SLA housekeeping.
	hu := &service.HealthUpdater{Pool: pool, Clock: clk}
	t0 := time.Now()
	hr, err := hu.Refresh(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("first health refresh: %v (%+v)", time.Since(t0).Round(time.Millisecond), hr)

	if _, err := SeedLive(ctx, pool, top, subjects, cfg.LiveOpen, cfg.Seed, t.Logf); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ANALYZE`); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM alarm`).Scan(&n)
	t.Logf("alarms in table: %d", n)
}

// TestEngineCycles measures each periodic loop of the engine role on the dataset, one after the other, with a
// sampler watching pg_stat_activity (longest transaction, lock waiters, connections, CPU).
func TestEngineCycles(t *testing.T) {
	d := dsn(t)
	ctx := context.Background()
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	l := NewLoops(pool)
	runs := 5
	if n := envInt("VDCM_LOAD_RUNS"); n > 0 {
		runs = n
	}
	top := Build(ConfigFromEnv())
	if err := top.AttachIDs(ctx, pool); err != nil {
		t.Fatal(err)
	}
	cycles := append(DiscoveryCycles(pool, top), l.Cycles(pool)...)
	if only := os.Getenv("VDCM_LOAD_ONLY"); only != "" { // comma separated cycle names
		var keep []Cycle
		for _, c := range cycles {
			if strings.Contains(","+only+",", ","+c.Name+",") {
				keep = append(keep, c)
			}
		}
		cycles = keep
	}
	stats, act := Measure(ctx, pool, DatabaseName(d), cycles, runs, t.Logf)
	t.Logf("\n%s", Table(stats, act))
}

// TestProfileCompute runs the correlation computation (snapshot load plus the pure run) a few times, for
// `-test.cpuprofile`. It writes nothing.
func TestProfileCompute(t *testing.T) {
	d := dsn(t)
	ctx := context.Background()
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	eng := NewLoops(pool).Correlation
	if os.Getenv("VDCM_LOAD_FORCED") == "1" { // the whole run, including the writes, for -test.cpuprofile
		for i := 0; i < 3; i++ {
			t0 := time.Now()
			if _, err := eng.RunOnce(ctx, true); err != nil {
				t.Fatal(err)
			}
			t.Logf("forced run %d: %v", i, time.Since(t0).Round(time.Millisecond))
		}
		return
	}
	for i := 0; i < 3; i++ {
		t0 := time.Now()
		snap, out, err := eng.Compute(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("compute %d: %v (%d entities, %d edges, %d links)", i, time.Since(t0).Round(time.Millisecond), len(snap.Entities), len(snap.Edges), len(out.Links))
	}
}

// TestRunPure times the pure correlation run (no database) on the stored snapshot: wall time and process CPU time.
func TestRunPure(t *testing.T) {
	d := dsn(t)
	ctx := context.Background()
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	snap, _, err := NewLoops(pool).Correlation.Compute(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		var r0, r1 syscall.Rusage
		_ = syscall.Getrusage(syscall.RUSAGE_SELF, &r0)
		t0 := time.Now()
		out := correlation.Run(snap)
		wall := time.Since(t0)
		_ = syscall.Getrusage(syscall.RUSAGE_SELF, &r1)
		cpu := time.Duration(r1.Utime.Nano()-r0.Utime.Nano()) + time.Duration(r1.Stime.Nano()-r0.Stime.Nano())
		t.Logf("correlation.Run: wall %v, cpu %v (%d links, %d services)", wall.Round(time.Millisecond), cpu.Round(time.Millisecond), len(out.Links), len(out.Services.Services))
	}
}

// TestIngestBench replays an hour of background alarms (the configured daily rate) through the real ingestor in the
// 5 s poll groups the collector delivers, then a storm of 2,000 alarms on one vDCM in a single page (TEST_PLAN
// profile 2), then runs the alarm engine and the health refresh over the result. It adds alarms to the database.
func TestIngestBench(t *testing.T) {
	d := dsn(t)
	ctx := context.Background()
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cfg := ConfigFromEnv()
	top := Build(cfg)
	if err := top.AttachIDs(ctx, pool); err != nil {
		t.Fatal(err)
	}
	subjects, err := LoadSubjects(ctx, pool, top)
	if err != nil {
		t.Fatal(err)
	}
	storm := 2000
	if n := envInt("VDCM_LOAD_STORM"); n > 0 {
		storm = n
	}
	l := NewLoops(pool)
	sam := StartSampler(ctx, pool, DatabaseName(d))
	hours := 1.0
	if h, err := strconv.ParseFloat(os.Getenv("VDCM_LOAD_INGEST_HOURS"), 64); err == nil && h > 0 {
		hours = h
	}
	res, err := IngestBench(ctx, pool, top, subjects, hours, storm, cfg.Seed, &alarm.PGParams{Pool: pool, Clock: clock.Real{}})
	act := sam.Stop()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ingest: %d messages in %d calls, %v wall = %.0f messages/s; per call p50 %v p95 %v p99 %v max %v",
		res.Messages, res.Calls, res.Wall.Round(time.Millisecond), res.PerSecond, res.P50.Round(100*time.Microsecond), res.P95.Round(100*time.Microsecond),
		res.P99.Round(100*time.Microsecond), res.Max.Round(100*time.Microsecond))
	t.Logf("storm: %d alarms on one vDCM in one page: %v", res.StormMessages, res.StormCall.Round(time.Millisecond))
	t.Logf("database while ingesting: max active %d, lock waiters %d, longest xact %v (%s)", act.MaxActive, act.MaxLockWaiters, act.LongestXact.Round(time.Millisecond), act.LongestXactSQL)
	for i := 0; i < 3; i++ {
		t0 := time.Now()
		st, err := l.Incident.Cycle(ctx)
		t.Logf("alarm engine cycle %d after the storm: %v (%+v) err=%v", i+1, time.Since(t0).Round(time.Millisecond), st, err)
	}
	for i := 0; i < 2; i++ {
		t0 := time.Now()
		hr, err := l.Health.Refresh(ctx)
		t.Logf("health refresh %d after the storm: %v (%+v) err=%v", i+1, time.Since(t0).Round(time.Millisecond), hr, err)
	}
}

// TestRetention sets the history retention to the shortest allowed (7 days) and runs the retention job over the
// 30 days of history, with the sampler on: duration, rows, longest transaction and lock waits. It deletes data.
func TestRetention(t *testing.T) {
	d := dsn(t)
	ctx := context.Background()
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, k := range []string{"alarm_history", "incidents", "service_health_history", "timeline_events"} {
		if _, err := pool.Exec(ctx, `INSERT INTO retention_setting (key, days) VALUES ($1, 7) ON CONFLICT (key) DO UPDATE SET days = 7`, k); err != nil {
			t.Fatal(err)
		}
	}
	job := NewLoops(pool).Retention
	job.Pause = 20 * time.Millisecond // the production pause (250 ms) only stretches the run; the load is the batches
	sam := StartSampler(ctx, pool, DatabaseName(d))
	t0 := time.Now()
	run, err := job.RunOnce(ctx, "api", "load")
	act := sam.Stop()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("retention run: %v, status %s, %s", time.Since(t0).Round(time.Second), run.Status, run.Error)
	for _, r := range run.Results {
		if r.Deleted > 0 || r.Error != "" || r.Unfinished {
			t.Logf("  %-26s days %-3d deleted %-9d batches %-4d unfinished %v %s", r.Key, r.Days, r.Deleted, r.Batches, r.Unfinished, r.Error)
		}
	}
	t.Logf("database during the run: max active %d, lock waiters %d, longest xact %v (%s), lock wait %v (%s)",
		act.MaxActive, act.MaxLockWaiters, act.LongestXact.Round(time.Millisecond), act.LongestXactSQL, act.LongestLockWait.Round(time.Millisecond), act.LockWaitSQL)
}

// TestCycleStatements runs the cycles named in VDCM_LOAD_ONLY a few times with a statement tracer and prints where the
// database time goes (the statements by total time).
func TestCycleStatements(t *testing.T) {
	d := dsn(t)
	ctx := context.Background()
	stats := NewSQLStats()
	pcfg, err := pgxpool.ParseConfig(d)
	if err != nil {
		t.Fatal(err)
	}
	pcfg.ConnConfig.Tracer = stats
	pool, err := pgxpool.NewWithConfig(ctx, pcfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	l := NewLoops(pool)
	only := os.Getenv("VDCM_LOAD_ONLY")
	if only == "" {
		only = "incident_cycle"
	}
	for _, c := range l.Cycles(pool) {
		if !strings.Contains(","+only+",", ","+c.Name+",") {
			continue
		}
		_ = c.Fn(ctx) // warm up, and let a first pass absorb the changes
		stats.Reset()
		t0 := time.Now()
		for i := 0; i < 5; i++ {
			if err := c.Fn(ctx); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("%s: %v per run\n%s", c.Name, (time.Since(t0) / 5).Round(time.Millisecond), stats.Top(8))
	}
}

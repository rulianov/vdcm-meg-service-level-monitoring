package selfmon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/tsdb"
)

var t0 = time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)

type rig struct {
	clk *clock.Fake
	rec *Recorder
	svc *Service

	dbErr, tsdbErr error
	active         []string
	writer         []tsdb.Stats
	queue          *QueueStats
}

func newRig() *rig {
	r := &rig{clk: clock.NewFake(t0)}
	r.rec = NewRecorder(r.clk)
	r.active = []string{"v1", "v2", "v3"}
	r.rec.SetActiveTargets(func() []string { return r.active })
	r.svc = &Service{
		Clock: r.clk, Recorder: r.rec, Version: "1.2.3", BuildTag: "20261106", Started: t0.Add(-time.Hour),
		Roles: []string{"api", "collector"}, AllRoles: []string{"api", "collector", "engine", "notifier"},
		Database: func(context.Context) (time.Duration, error) { return 3 * time.Millisecond, r.dbErr },
		Schema:   func(context.Context) (int64, bool, error) { return 12, false, nil },
		TSDB:     func(context.Context) (time.Duration, error) { return 8 * time.Millisecond, r.tsdbErr },
		TSDBWriter: func() []tsdb.Stats {
			return r.writer
		},
		Names: func(context.Context) (map[string]string, error) {
			return map[string]string{"v1": "Alpha", "v2": "Bravo"}, nil
		},
		Notifications: func(context.Context) (QueueStats, error) {
			if r.queue == nil {
				return QueueStats{}, ErrUnavailable
			}
			return *r.queue, nil
		},
		OpenAlarms: func(context.Context) (Alarms, error) { return Alarms{"major": 2, "minor": 1}, nil },
		CacheFor:   -1, // tests advance a fake clock; never reuse a report unless a test says so
	}
	// The real loops, as the supervisor would register them.
	r.rec.Register(LoopSpec{Name: "liveness", Kind: KindCollector, Interval: 10 * time.Second, Critical: true})
	r.rec.Register(LoopSpec{Name: "svc_metrics", Kind: KindCollector, Interval: 15 * time.Second, Critical: true})
	r.rec.Register(LoopSpec{Name: "alarm_audit", Kind: KindCollector, Interval: time.Minute})
	r.rec.Register(LoopSpec{Name: "correlation", Kind: KindEngine, Interval: 15 * time.Second, Critical: true})
	return r
}

// healthy makes every loop run now.
func (r *rig) healthy() {
	for _, v := range r.active {
		r.rec.RunObserved(v, "liveness", 40*time.Millisecond, nil)
		r.rec.RunObserved(v, "svc_metrics", 120*time.Millisecond, nil)
		r.rec.RunObserved(v, "alarm_audit", time.Second, nil)
	}
	r.rec.Observe("correlation", 20*time.Millisecond, nil)
}

func (r *rig) loop(rep *Report, name string) LoopReport {
	for _, l := range rep.Loops {
		if l.Name == name {
			return l
		}
	}
	panic("no loop " + name)
}

func codes(rep *Report) string {
	var out []string
	for _, i := range rep.Issues {
		out = append(out, i.Severity+":"+i.Code)
	}
	return strings.Join(out, ",")
}

func TestHealthyMonitorReportsOK(t *testing.T) {
	r := newRig()
	r.healthy()
	r.clk.Advance(5 * time.Second)
	rep := r.svc.Report(context.Background())
	if rep.Status != StatusOK || len(rep.Issues) != 0 {
		t.Fatalf("%s %v", rep.Status, rep.Issues)
	}
	if rep.Version != "1.2.3" || rep.UptimeSeconds != 3600+5 || len(rep.AbsentRoles) != 2 || rep.AbsentRoles[0] != "engine" {
		t.Fatalf("%+v", rep)
	}
	if !rep.Database.OK || rep.Database.SchemaVersion == nil || *rep.Database.SchemaVersion != 12 || rep.Database.LatencyMs != 3 {
		t.Fatalf("database: %+v", rep.Database)
	}
	if !rep.TSDB.Configured || !rep.TSDB.OK || rep.TSDB.LatencyMs != 8 {
		t.Fatalf("tsdb: %+v", rep.TSDB)
	}
	l := r.loop(rep, "liveness")
	if l.Status != LoopOK || l.Targets != 3 || l.Runs != 3 || l.LagSeconds != 5 || l.LastDurationMs != 40 {
		t.Fatalf("%+v", l)
	}
	if rep.Notifications.Available {
		t.Fatal("without a notification queue the report says not available")
	}
	if len(rep.VDCMs) != 3 || rep.VDCMs[0].Name == "" && rep.VDCMs[1].Name == "" {
		t.Fatalf("names should be attached: %+v", rep.VDCMs)
	}
}

func TestCriticalLoopGoesStaleAfterThreeIntervals(t *testing.T) {
	r := newRig()
	r.healthy()
	// The correlation engine runs every 15 s: 3x is 45 s.
	r.clk.Advance(45 * time.Second)
	if rep := r.svc.Report(context.Background()); r.loop(rep, "correlation").Status != LoopOK {
		t.Fatalf("exactly three intervals is not yet stale: %+v", r.loop(rep, "correlation"))
	}
	r.clk.Advance(time.Second)
	rep := r.svc.Report(context.Background())
	if l := r.loop(rep, "correlation"); l.Status != LoopStale || l.LagSeconds != 46 || l.StaleAfter != 45 {
		t.Fatalf("%+v", l)
	}
	if rep.Status != StatusCritical || !strings.Contains(codes(rep), "critical:loop_stale:correlation") {
		t.Fatalf("a stale critical loop makes the monitor critical: %s %s", rep.Status, codes(rep))
	}
	if msg := rep.Issues[0].Message; !strings.Contains(msg, "correlation") || !strings.Contains(msg, "46 s") || !strings.Contains(msg, "15 s") {
		t.Fatalf("message: %q", msg)
	}
	// It recovers as soon as the loop runs again.
	r.rec.Observe("correlation", time.Millisecond, nil)
	if rep := r.svc.Report(context.Background()); r.loop(rep, "correlation").Status != LoopOK {
		t.Fatalf("recovers: %+v", r.loop(rep, "correlation"))
	}
}

func TestCollectorLoopsAreJudgedAgainstTheBackoffNotJustTheInterval(t *testing.T) {
	r := newRig()
	r.healthy()
	// liveness is every 10 s, but a loop that fails everywhere backs off to 60 s between attempts: 30 s of
	// silence is expected and must not raise the banner; 3x60 s is not.
	r.clk.Advance(100 * time.Second)
	rep := r.svc.Report(context.Background())
	if l := r.loop(rep, "liveness"); l.Status != LoopOK || l.StaleAfter != 180 {
		t.Fatalf("%+v", l)
	}
	r.clk.Advance(81 * time.Second)
	rep = r.svc.Report(context.Background())
	if r.loop(rep, "liveness").Status != LoopStale || rep.Status != StatusCritical {
		t.Fatalf("%s %s", rep.Status, codes(rep))
	}
}

func TestNonCriticalStaleLoopIsOnlyAWarning(t *testing.T) {
	r := newRig()
	r.healthy()
	r.clk.Advance(2*time.Minute + 59*time.Second)
	for _, v := range r.active { // everything but the hourly settings audit keeps running
		r.rec.RunObserved(v, "liveness", time.Millisecond, nil)
		r.rec.RunObserved(v, "svc_metrics", time.Millisecond, nil)
	}
	r.rec.Observe("correlation", time.Millisecond, nil)
	r.clk.Advance(2 * time.Second) // the audit last ran 3 min 1 s ago; it is checked every minute
	rep := r.svc.Report(context.Background())
	if r.loop(rep, "alarm_audit").Status != LoopStale || rep.Status != StatusDegraded || !strings.Contains(codes(rep), "warning:loop_stale:alarm_audit") {
		t.Fatalf("%s %s", rep.Status, codes(rep))
	}
}

func TestNoVDCMsMeansIdleNotStale(t *testing.T) {
	r := newRig()
	r.active = nil
	r.clk.Advance(10 * time.Minute)
	r.rec.Observe("correlation", time.Millisecond, nil)
	rep := r.svc.Report(context.Background())
	if l := r.loop(rep, "liveness"); l.Status != LoopIdle {
		t.Fatalf("with nothing to poll the poll loops are idle: %+v", l)
	}
	if rep.Status != StatusOK {
		t.Fatalf("%s %s", rep.Status, codes(rep))
	}
}

func TestLoopThatNeverRanIsStaleOnceDue(t *testing.T) {
	r := newRig()
	r.clk.Advance(30 * time.Second)
	if rep := r.svc.Report(context.Background()); r.loop(rep, "correlation").Status != LoopIdle {
		t.Fatalf("first run not yet overdue: %+v", r.loop(rep, "correlation"))
	}
	r.clk.Advance(20 * time.Second)
	rep := r.svc.Report(context.Background())
	if r.loop(rep, "correlation").Status != LoopStale || rep.Status != StatusCritical {
		t.Fatalf("a loop that never started is the case the banner exists for: %s", codes(rep))
	}
}

func TestDatabaseAndMetricsStoreDownAreCritical(t *testing.T) {
	r := newRig()
	r.healthy()
	r.dbErr = errors.New("connection refused")
	rep := r.svc.Report(context.Background())
	if rep.Status != StatusCritical || rep.Database.OK || rep.Database.Error == "" || rep.Database.SchemaVersion != nil {
		t.Fatalf("%+v", rep.Database)
	}
	r.dbErr, r.tsdbErr = nil, errors.New("timeout")
	rep = r.svc.Report(context.Background())
	if rep.Status != StatusCritical || !strings.Contains(codes(rep), "critical:tsdb_down") || rep.TSDB.OK {
		t.Fatalf("%s %+v", codes(rep), rep.TSDB)
	}
}

func TestWriterCountersAndDropWarning(t *testing.T) {
	r := newRig()
	r.healthy()
	r.writer = []tsdb.Stats{
		{QueuedBytes: 100, QueuedChunks: 2, SamplesQueued: 50, SamplesSent: 40, SamplesDropped: 0, ConsecutiveFails: 0, LastSuccess: t0},
		{QueuedBytes: 900, QueuedChunks: 5, SamplesQueued: 70, SamplesSent: 10, SamplesDropped: 0, ConsecutiveFails: 4, LastError: "503", Failures: 4},
	}
	rep := r.svc.Report(context.Background())
	w := rep.TSDB.Writer
	if w == nil || w.QueuedBytes != 1000 || w.QueuedChunks != 7 || w.SamplesSent != 50 || w.ConsecutiveFailures != 4 || w.LastError != "503" || w.Targets != 2 {
		t.Fatalf("%+v", w)
	}
	if !strings.Contains(codes(rep), "warning:tsdb_writer_failing") || rep.Status != StatusDegraded {
		t.Fatalf("%s %s", rep.Status, codes(rep))
	}
	// Drops warn for ten minutes after the counter last grew, then the warning goes (the counter itself stays).
	r.writer[1].ConsecutiveFails, r.writer[1].SamplesDropped = 0, 12
	if rep = r.svc.Report(context.Background()); !strings.Contains(codes(rep), "warning:tsdb_dropping") {
		t.Fatalf("%s", codes(rep))
	}
	r.clk.Advance(9 * time.Minute)
	r.healthy()
	if rep = r.svc.Report(context.Background()); !strings.Contains(codes(rep), "tsdb_dropping") {
		t.Fatal("still inside the window")
	}
	r.clk.Advance(2 * time.Minute)
	r.healthy()
	if rep = r.svc.Report(context.Background()); strings.Contains(codes(rep), "tsdb_dropping") || rep.TSDB.Writer.SamplesDropped != 12 {
		t.Fatalf("%s %+v", codes(rep), rep.TSDB.Writer)
	}
}

func TestNotificationQueueIsOptional(t *testing.T) {
	r := newRig()
	r.healthy()
	r.queue = &QueueStats{Depth: 4, OldestAgeSeconds: 700}
	rep := r.svc.Report(context.Background())
	if !rep.Notifications.Available || rep.Notifications.Queue.Depth != 4 || !strings.Contains(codes(rep), "warning:notifications_backlog") {
		t.Fatalf("%+v %s", rep.Notifications, codes(rep))
	}
	r.queue = nil
	if rep = r.svc.Report(context.Background()); rep.Notifications.Available || rep.Notifications.Queue != nil {
		t.Fatalf("%+v", rep.Notifications)
	}
}

func TestPerVDCMLatencyAndErrorRate(t *testing.T) {
	r := newRig()
	for i := 0; i < 10; i++ {
		d := time.Duration(i+1) * 10 * time.Millisecond
		r.rec.RunObserved("v1", "liveness", d, nil)
		var err error
		if i%2 == 0 {
			err = errors.New("timeout after 8s")
		}
		r.rec.RunObserved("v2", "liveness", d, err)
	}
	rep := r.svc.Report(context.Background())
	var v1, v2 VDCMReport
	for _, v := range rep.VDCMs {
		switch v.ID {
		case "v1":
			v1 = v
		case "v2":
			v2 = v
		}
	}
	if rep.VDCMs[0].ID != "v2" {
		t.Fatalf("the worst vDCM comes first: %v", rep.VDCMs[0].ID)
	}
	p := v1.Polls["liveness"]
	if v1.ErrorRate != 0 || p.Runs != 10 || p.AvgMs != 55 || p.P95Ms != 100 || p.LastMs != 100 || !p.LastOK {
		t.Fatalf("v1: %+v %+v", v1, p)
	}
	if v2.ErrorRate != 0.5 || v2.Polls["liveness"].Errors != 5 || v2.Name != "Bravo" {
		t.Fatalf("v2: %+v", v2)
	}
	if v2.Polls["liveness"].LastError != "" || v2.LastError != "" {
		// the last run (i=9) succeeded, so no current error is shown
		t.Fatalf("a recovered poll must not show an old error: %+v", v2)
	}
	r.rec.RunObserved("v2", "liveness", time.Second, errors.New("tls handshake failed"))
	for _, v := range r.svc.Report(context.Background()).VDCMs {
		if v.ID == "v2" && v.LastError != "tls handshake failed" {
			t.Fatalf("%+v", v)
		}
	}
}

func TestRingKeepsOnlyTheLastResultsAndPrunesRemovedVDCMs(t *testing.T) {
	r := newRig()
	for i := 0; i < 100; i++ {
		var err error
		if i < 40 { // old failures fall out of the window
			err = errors.New("x")
		}
		r.rec.RunObserved("v1", "liveness", time.Millisecond, err)
	}
	rep := r.svc.Report(context.Background())
	var v1 VDCMReport
	for _, v := range rep.VDCMs {
		if v.ID == "v1" {
			v1 = v
		}
	}
	if p := v1.Polls["liveness"]; p.Runs != ringSize || p.Errors != 0 {
		t.Fatalf("%+v", p)
	}
	if l := r.loop(rep, "liveness"); l.Runs != 100 || l.Errors != 40 {
		t.Fatalf("counters never forget: %+v", l)
	}
	r.active = []string{"v2"}
	for _, v := range r.svc.Report(context.Background()).VDCMs {
		if v.ID == "v1" {
			t.Fatal("a vDCM that is no longer supervised must disappear")
		}
	}
}

func TestManyVDCMsFailingIsAWarningAboutTheMonitorsOwnNetwork(t *testing.T) {
	r := newRig()
	r.healthy()
	for _, v := range r.active {
		for i := 0; i < 5; i++ {
			r.rec.RunObserved(v, "liveness", time.Second, errors.New("dial tcp: i/o timeout"))
		}
	}
	rep := r.svc.Report(context.Background())
	if rep.VDCMsFailing != 3 || !strings.Contains(codes(rep), "warning:vdcms_failing") {
		t.Fatalf("%d %s", rep.VDCMsFailing, codes(rep))
	}
	if r.loop(rep, "liveness").Status != LoopDegraded {
		t.Fatalf("%+v", r.loop(rep, "liveness"))
	}
}

func TestReportIsCachedBriefly(t *testing.T) {
	r := newRig()
	r.svc.CacheFor = 5 * time.Second
	r.healthy()
	calls := 0
	r.svc.Database = func(context.Context) (time.Duration, error) { calls++; return 0, nil }
	r.svc.Report(context.Background())
	r.clk.Advance(4 * time.Second)
	r.svc.Report(context.Background())
	if calls != 1 {
		t.Fatalf("a second banner poll within the cache window must not probe again: %d", calls)
	}
	r.clk.Advance(2 * time.Second)
	r.svc.Report(context.Background())
	if calls != 2 {
		t.Fatalf("%d", calls)
	}
}

func TestWatchFactoryRegistersTheRealIntervals(t *testing.T) {
	rec := NewRecorder(clock.NewFake(t0))
	f := rec.WatchFactory(func(collector.Target) []collector.Loop {
		return []collector.Loop{{Name: "liveness", Interval: 10 * time.Second}, {Name: "alarm_audit", Interval: time.Minute}, {Name: "custom", Interval: time.Hour}}
	})
	f(collector.Target{ID: "v1"})
	f(collector.Target{ID: "v2"}) // the factory runs again for every vDCM
	byName := map[string]LoopReport{}
	for _, l := range rec.Snapshot().Loops {
		byName[l.Name] = l
	}
	if len(byName) != 3 || !byName["liveness"].Critical || byName["alarm_audit"].Critical || byName["custom"].Critical || byName["liveness"].IntervalSeconds != 10 {
		t.Fatalf("%+v", byName)
	}
}

func TestPrometheusText(t *testing.T) {
	r := newRig()
	r.healthy()
	r.writer = []tsdb.Stats{{QueuedBytes: 123, SamplesSent: 9, SamplesDropped: 2, LastSuccess: t0}}
	r.queue = &QueueStats{Depth: 3, OldestAgeSeconds: 12}
	r.clk.Advance(7 * time.Second)
	out := r.svc.Prometheus(context.Background())
	for _, want := range []string{
		`vdcm_monitor_build_info{version="1.2.3",build_tag="20261106",go_version="go`,
		"vdcm_monitor_status 1\n", // degraded: the writer dropped samples
		"vdcm_monitor_database_up 1\n",
		"vdcm_monitor_tsdb_up 1\n",
		"vdcm_monitor_tsdb_buffer_bytes 123\n",
		"vdcm_monitor_tsdb_samples_dropped_total 2\n",
		`vdcm_monitor_loop_runs_total{loop="liveness"} 3`,
		`vdcm_monitor_loop_lag_seconds{loop="liveness"} 7`,
		`vdcm_monitor_loop_stale{loop="correlation"} 0`,
		`vdcm_monitor_loop_last_success_timestamp_seconds{loop="correlation"} ` + itoa(t0.Unix()),
		`vdcm_monitor_vdcm_poll_duration_seconds{vdcm_id="v1",vdcm="Alpha",loop="liveness"} 0.04`,
		`vdcm_monitor_alarms_open{severity="major"} 2`,
		"vdcm_monitor_notification_queue_depth 3\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	// The exposition format wants the samples of one metric together, under a single HELP and TYPE.
	seen, last := map[string]bool{}, ""
	for _, line := range strings.Split(out, "\n") {
		if line == "" || strings.HasPrefix(line, "# HELP") || strings.HasPrefix(line, "# TYPE") {
			continue
		}
		name := line[:strings.IndexAny(line, "{ ")]
		if name != last && seen[name] {
			t.Fatalf("samples of %s are not contiguous", name)
		}
		seen[name], last = true, name
	}
	if strings.Count(out, "# TYPE vdcm_monitor_loop_runs_total counter") != 1 {
		t.Fatal("one TYPE line per metric")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// ---- HTTP -------------------------------------------------------------------

type fakeGuard struct{ role auth.Role }

func (g fakeGuard) Authenticate(r *http.Request) (*auth.Principal, error) {
	if role := auth.Role(r.Header.Get("X-Test-Role")); role != "" {
		return &auth.Principal{Username: "t", Role: role}, nil
	}
	return nil, auth.ErrUnauthenticated
}

func (g fakeGuard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := g.Authenticate(r)
		switch {
		case err != nil:
			w.WriteHeader(401)
		case !p.Role.AtLeast(min):
			w.WriteHeader(403)
		default:
			next(w, r)
		}
	})
}

func serve(t *testing.T, h *Handlers, remote, role, path string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.Register(mux)
	req := httptest.NewRequest("GET", path, nil)
	req.RemoteAddr = remote
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestEndpointRoles(t *testing.T) {
	r := newRig()
	r.healthy()
	h := &Handlers{Service: r.svc, Auth: fakeGuard{}}
	for path, min := range map[string]string{"/api/v1/admin/system": "engineer", "/api/v1/system/health": "engineer", "/api/v1/health-summary": "viewer"} {
		for _, role := range []string{"", "viewer", "operator", "engineer", "admin"} {
			want := 200
			switch {
			case role == "":
				want = 401
			case !auth.Role(role).AtLeast(auth.Role(min)):
				want = 403
			}
			if got := serve(t, h, "203.0.113.5:4000", role, path).Code; got != want {
				t.Errorf("%s as %q: %d, want %d", path, role, got, want)
			}
		}
	}
}

func TestSummaryCarriesNoInternals(t *testing.T) {
	r := newRig()
	r.healthy()
	r.dbErr = errors.New("dial tcp 10.9.9.9:5432: connect: connection refused")
	rec := serve(t, &Handlers{Service: r.svc, Auth: fakeGuard{}}, "203.0.113.5:4000", "viewer", "/api/v1/health-summary")
	var s Summary
	_ = json.Unmarshal(rec.Body.Bytes(), &s)
	if s.Status != StatusCritical || len(s.Issues) != 1 || s.Issues[0].Code != "database_down" {
		t.Fatalf("%s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "10.9.9.9") || strings.Contains(rec.Body.String(), "version") {
		t.Fatalf("a viewer learns that the monitor is unhealthy, not why in detail: %s", rec.Body)
	}
	full := serve(t, &Handlers{Service: r.svc, Auth: fakeGuard{}}, "203.0.113.5:4000", "engineer", "/api/v1/admin/system")
	if !strings.Contains(full.Body.String(), "10.9.9.9") {
		t.Fatalf("an engineer sees the cause: %s", full.Body)
	}
}

func TestMetricsAccess(t *testing.T) {
	r := newRig()
	r.healthy()
	withAuth := &Handlers{Service: r.svc, Auth: fakeGuard{}}
	cases := []struct {
		name   string
		h      *Handlers
		remote string
		role   string
		hdr    []string
		want   int
	}{
		{"loopback needs no credentials", withAuth, "127.0.0.1:5000", "", nil, 200},
		{"ipv6 loopback", withAuth, "[::1]:5000", "", nil, 200},
		{"a forwarded request is not local", withAuth, "127.0.0.1:5000", "", []string{"X-Forwarded-For", "198.51.100.7"}, 403},
		{"remote without credentials", withAuth, "203.0.113.5:4000", "", nil, 403},
		{"remote viewer", withAuth, "203.0.113.5:4000", "viewer", nil, 403},
		{"remote engineer", withAuth, "203.0.113.5:4000", "engineer", nil, 200},
		{"remote admin", withAuth, "203.0.113.5:4000", "admin", nil, 200},
		{"no api role: loopback only", &Handlers{Service: r.svc}, "10.0.0.1:1", "admin", nil, 403},
		{"no api role: loopback", &Handlers{Service: r.svc}, "127.0.0.1:1", "", nil, 200},
	}
	for _, c := range cases {
		rec := serve(t, c.h, c.remote, c.role, "/metrics", c.hdr...)
		if rec.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, rec.Code, c.want)
		}
		if c.want == 200 && !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
			t.Errorf("%s: content type %q", c.name, rec.Header().Get("Content-Type"))
		}
	}
}

func TestNoAPIRoleMountsOnlyMetrics(t *testing.T) {
	r := newRig()
	if rec := serve(t, &Handlers{Service: r.svc}, "127.0.0.1:1", "admin", "/api/v1/admin/system"); rec.Code != 404 {
		t.Fatalf("%d", rec.Code)
	}
}

func TestReportJSONHasArraysNotNulls(t *testing.T) {
	// A process without the collector and engine roles has no loops and no vDCMs: the UI iterates both.
	svc := &Service{Clock: clock.NewFake(t0), Started: t0, Roles: []string{"api"}, AllRoles: []string{"api", "collector"}}
	b, err := json.Marshal(svc.Report(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]any
	_ = json.Unmarshal(b, &generic)
	for _, key := range []string{"loops", "vdcms", "issues", "roles", "absentRoles"} {
		if _, ok := generic[key].([]any); !ok {
			t.Errorf("%s must be an array, got %v in %s", key, generic[key], b)
		}
	}
	// The same with a Recorder that has seen nothing.
	svc.Recorder = NewRecorder(clock.NewFake(t0))
	b, _ = json.Marshal(svc.Report(context.Background()))
	if strings.Contains(string(b), `"loops":null`) || strings.Contains(string(b), `"vdcms":null`) {
		t.Fatalf("null where the UI expects an array: %s", b)
	}
}

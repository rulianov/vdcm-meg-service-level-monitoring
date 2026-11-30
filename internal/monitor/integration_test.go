//go:build integration

package monitor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
	"vdcm-monitor/internal/store"
)

type rig struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	id    string
	src   string // source entity, :25063
	isvc  string // input service 2 of that TS
	sink  *ScrapeSink
	loops []collector.Loop

	mu         sync.Mutex
	svcBody    string
	diffClock  *clock.Fake
	seriesSeen atomic.Int64
}

type countingSeries struct{ n *atomic.Int64 }

func (c countingSeries) Samples(_ string, s []scrape.Sample) { c.n.Add(int64(len(s))) }

func gauges(tsLoss, svcLoss int) string {
	return fmt.Sprintf(`# TYPE vdcm_ts_status_gauge gauge
vdcm_ts_status_gauge{TS=":25063",board="1",channel_id="c",direction="in",port="local",type="Input_TSLoss"} %d.0
vdcm_ts_status_gauge{TS=":25063",board="1",channel_id="c",direction="in",port="local",type="Input_InBackup"} 0.0
vdcm_ts_status_gauge{TS=":25099",board="1",channel_id="x",direction="in",port="local",type="Input_TSLoss"} 0.0
# TYPE vdcm_service_status_gauge gauge
vdcm_service_status_gauge{SvcName="AVC",TS=":25063",board="1",channel_id="c",direction="in",port="local",service_id="2",type="Input_Svc_Loss"} %d.0
vdcm_service_status_gauge{SvcName="AVC",TS=":25063",board="1",channel_id="c",direction="in",port="local",service_id="2",type="Input_Svc_Present"} 1.0
`, tsLoss, svcLoss)
}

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
	r := &rig{t: t, ctx: ctx, pool: pool, svcBody: gauges(0, 0), diffClock: clock.NewFake(t0)}
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ($1,$2,8443) RETURNING id::text`,
		"mon-"+hex.EncodeToString(b), fmt.Sprintf("10.251.%d.%d", b[0], b[1])).Scan(&r.id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, r.id) })
	if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, attrs) VALUES ($1::uuid,'source','s','1-65532-9--','{"metricTS":":25063"}') RETURNING id::text`, r.id).Scan(&r.src); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, sw_ref, attrs) VALUES ($1::uuid,'input_service','i','1-65532-9-2-','{"metricTS":":25063","serviceId":2}') RETURNING id::text`, r.id).Scan(&r.isvc); err != nil {
		t.Fatal(err)
	}

	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		_, _ = w.Write([]byte(r.svcBody))
	}))
	host := httptest.NewServer(http.HandlerFunc(serveHost))
	t.Cleanup(svc.Close)
	t.Cleanup(host.Close)
	r.wire(svc, host)
	return r
}

// wire builds a fresh sink and loops, as after a restart of the monitor.
func (r *rig) wire(svc, host *httptest.Server) {
	h, sp := hostPort(r.t, svc)
	_, hp := hostPort(r.t, host)
	r.sink = &ScrapeSink{Pool: r.pool, Alarms: &alarm.Monitor{Pool: r.pool, Clock: clock.Real{}}, Clock: clock.Real{}, Series: countingSeries{&r.seriesSeen}}
	l := &ScrapeLoops{
		Scraper: scrape.New(scrape.Config{}), Differ: scrape.NewDiffer(r.diffClock, 0), Sink: r.sink,
		Observed: NewObserved(nil), AfterService: r.sink.Evaluate,
	}
	r.loops = l.Factory()(collector.Target{ID: r.id, Address: net.JoinHostPort(h, "8443"), MetricsSvcPort: sp, MetricsHostPort: hp})
}

// serveHost answers with a device clock 3 s ahead of the monitor's and PST.
func serveHost(w http.ResponseWriter, _ *http.Request) {
	fmt.Fprintf(w, "# TYPE node_time_seconds gauge\nnode_time_seconds %d\n# TYPE node_time_zone_offset_seconds gauge\nnode_time_zone_offset_seconds{time_zone=\"PST\"} -28800\n",
		time.Now().Unix()+3)
}

func (r *rig) setBody(svc string) {
	r.mu.Lock()
	r.svcBody = svc
	r.mu.Unlock()
}

func (r *rig) scrapeService() {
	r.t.Helper()
	if err := r.loops[0].Run(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) scrapeHost() {
	r.t.Helper()
	if err := r.loops[1].Run(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return
}

func (r *rig) openAlarms() map[string]string { // name -> entity
	rows, err := r.pool.Query(r.ctx, `SELECT name, coalesce(entity_id::text,'') FROM alarm WHERE vdcm_id::text=$1 AND state<>'cleared'`, r.id)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var n, e string
		_ = rows.Scan(&n, &e)
		out[n] = e
	}
	return out
}

func TestScrapesFeedStatusTableAndAlarms(t *testing.T) {
	r := newRig(t)

	// Healthy: the status of both entities is stored, no alarm exists.
	r.scrapeService()
	if n := r.count(`SELECT count(*) FROM entity_status WHERE vdcm_id::text=$1`, r.id); n != 2 {
		t.Fatalf("%d status rows, want one per entity (the unknown TS :25099 binds to nothing)", n)
	}
	flags := func() string { // jsonb orders keys by length; compare the canonical form
		var raw []byte
		_ = r.pool.QueryRow(r.ctx, `SELECT flags FROM entity_status WHERE entity_id::text=$1`, r.src).Scan(&raw)
		var m map[string]float64
		_ = json.Unmarshal(raw, &m)
		b, _ := json.Marshal(m)
		return string(b)
	}
	if f := flags(); f != `{"Input_InBackup":0,"Input_TSLoss":0}` {
		t.Fatalf("flags %s", f)
	}
	if r.seriesSeen.Load() == 0 {
		t.Fatal("the series must reach the SampleSink seam")
	}
	var changedAt0 time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT changed_at FROM entity_status WHERE entity_id::text=$1`, r.src).Scan(&changedAt0)

	// An unchanged scrape writes nothing.
	var xmin0 string
	_ = r.pool.QueryRow(r.ctx, `SELECT string_agg(xmin::text, ',' ORDER BY entity_id) FROM entity_status WHERE vdcm_id::text=$1`, r.id).Scan(&xmin0)
	r.scrapeService()
	var xmin1 string
	_ = r.pool.QueryRow(r.ctx, `SELECT string_agg(xmin::text, ',' ORDER BY entity_id) FROM entity_status WHERE vdcm_id::text=$1`, r.id).Scan(&xmin1)
	if xmin0 != xmin1 {
		t.Fatal("an unchanged scrape must not write the status table")
	}
	if len(r.openAlarms()) != 0 {
		t.Fatal("healthy gauges raised an alarm")
	}

	// TS loss and service loss: stored at once, alarms after the second scrape.
	r.setBody(gauges(1, 1))
	r.scrapeService()
	if f := flags(); f != `{"Input_InBackup":0,"Input_TSLoss":1}` {
		t.Fatalf("the change must be stored immediately: %s", f)
	}
	if len(r.openAlarms()) != 0 {
		t.Fatalf("one scrape must not raise: %v", r.openAlarms())
	}
	r.scrapeService()
	got := r.openAlarms()
	if len(got) != 2 || got["ts_loss"] != r.src || got["service_loss"] != r.isvc {
		t.Fatalf("%v", got)
	}
	r.scrapeService()
	r.scrapeService()
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1`, r.id); n != 2 {
		t.Fatalf("%d alarm rows for two conditions", n)
	}

	// Recovery: cleared after two clean scrapes.
	r.setBody(gauges(0, 0))
	r.scrapeService()
	if len(r.openAlarms()) != 2 {
		t.Fatal("one clean scrape must not clear")
	}
	r.scrapeService()
	if len(r.openAlarms()) != 0 {
		t.Fatalf("%v", r.openAlarms())
	}
	var changedAt1 time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT changed_at FROM entity_status WHERE entity_id::text=$1`, r.src).Scan(&changedAt1)
	if !changedAt1.After(changedAt0) {
		t.Fatal("changed_at must move when the flags change")
	}

	// A restart of the monitor with unchanged gauges rewrites no flags: changed_at stays.
	r.wire(r.fakeServers())
	r.scrapeService()
	var changedAt2 time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT changed_at FROM entity_status WHERE entity_id::text=$1`, r.src).Scan(&changedAt2)
	if !changedAt2.Equal(changedAt1) {
		t.Fatal("after a restart the stored flags are compared, not rewritten")
	}
}

// fakeServers returns the test servers again for a second wiring.
func (r *rig) fakeServers() (*httptest.Server, *httptest.Server) {
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		_, _ = w.Write([]byte(r.svcBody))
	}))
	host := httptest.NewServer(http.HandlerFunc(serveHost))
	r.t.Cleanup(svc.Close)
	r.t.Cleanup(host.Close)
	return svc, host
}

func TestFullSnapshotConfirmsStatusAndHostMetricsFeedTimeAndSkew(t *testing.T) {
	r := newRig(t)
	r.scrapeService()
	var observed0, changed0 time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT observed_at, changed_at FROM entity_status WHERE entity_id::text=$1`, r.src).Scan(&observed0, &changed0)

	// Five minutes later the Differ delivers a full snapshot: nothing changed, so only observed_at moves.
	time.Sleep(10 * time.Millisecond)
	r.diffClock.Advance(6 * time.Minute)
	r.scrapeService()
	var observed1, changed1 time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT observed_at, changed_at FROM entity_status WHERE entity_id::text=$1`, r.src).Scan(&observed1, &changed1)
	if !observed1.After(observed0) || !changed1.Equal(changed0) {
		t.Fatalf("observed %v -> %v, changed %v -> %v", observed0, observed1, changed0, changed1)
	}

	// The host scrape yields the device's UTC offset (through the alarm loop's helper) and its clock skew.
	var tz *int
	_ = r.pool.QueryRow(r.ctx, `SELECT tz_offset_s FROM vdcm WHERE id::text=$1`, r.id).Scan(&tz)
	if tz != nil {
		t.Fatal("setup")
	}
	r.scrapeHost()
	var skew *int64
	var checked *time.Time
	if err := r.pool.QueryRow(r.ctx, `SELECT tz_offset_s, clock_skew_ms, clock_checked_at FROM vdcm WHERE id::text=$1`, r.id).Scan(&tz, &skew, &checked); err != nil {
		t.Fatal(err)
	}
	if tz == nil || *tz != -28800 || skew == nil || checked == nil || *skew < 0 || *skew > 6000 {
		t.Fatalf("tz %v skew %v checked %v", tz, skew, checked)
	}
}

func TestStateLoopRaisesAndClearsMonitorAlarms(t *testing.T) {
	r := newRig(t)
	clk := clock.NewFake(t0)
	obs := NewObserved(clk)
	rc := reach("down", "down", "down")
	s := &StateLoops{Observed: obs, Alarms: &alarm.Monitor{Pool: r.pool, Clock: clk}, Clock: clk,
		Reach: func(string) map[string]collector.ClassStatus { return rc }}
	loop := s.Factory()(collector.Target{ID: r.id})[0]
	if loop.Name != "monitor_state" || loop.Class != "" {
		t.Fatalf("%+v", loop)
	}
	obs.Start(r.id)
	obs.AppState(r.id, "Ready")
	obs.Discovery(r.id, discovery.Result{})
	run := func() {
		t.Helper()
		clk.Advance(10 * time.Second)
		if err := loop.Run(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	open := func() map[string]bool {
		out := map[string]bool{}
		for n := range r.openAlarms() {
			out[n] = true
		}
		return out
	}

	run()
	if len(open()) != 0 {
		t.Fatalf("raised on the first observation: %v", open())
	}
	run()
	if got := open(); !got["vdcm_unreachable"] {
		t.Fatalf("%v", got)
	}
	var origin, cat, sev string
	_ = r.pool.QueryRow(r.ctx, `SELECT origin, category, severity FROM alarm WHERE vdcm_id::text=$1 AND name='vdcm_unreachable'`, r.id).Scan(&origin, &cat, &sev)
	if origin != "monitor" || cat != "reachability" || sev != "critical" {
		t.Fatalf("%s %s %s", origin, cat, sev)
	}

	// The service endpoint never answered and /State says NotReady and discovery was partial.
	obs.AppState(r.id, "NotReady")
	obs.Discovery(r.id, discovery.Result{Partial: true, Degraded: true, Warnings: []string{"w"}, Faults: []string{"w"}})
	clk.Advance(2 * time.Minute)
	run()
	run()
	got := open()
	for _, want := range []string{"vdcm_unreachable", "vdcm_not_ready", "metrics_stale", "discovery_partial"} {
		if !got[want] {
			t.Fatalf("missing %s in %v", want, got)
		}
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND name='metrics_stale' AND state<>'cleared'`, r.id); n != 2 {
		t.Fatalf("one metrics_stale per endpoint, got %d", n)
	}

	// Everything recovers.
	rc = reach("up", "up", "up")
	obs.AppState(r.id, "Ready")
	obs.Discovery(r.id, discovery.Result{})
	obs.ScrapeResult(r.id, scrape.SourceService, nil)
	obs.ScrapeResult(r.id, scrape.SourceHost, nil)
	run()
	if len(open()) == 0 {
		t.Fatal("one clean evaluation must not clear")
	}
	run()
	if got := open(); len(got) != 0 {
		t.Fatalf("still open: %v", got)
	}
}

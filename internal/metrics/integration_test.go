//go:build integration

package metrics

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/internal/tsdb"
)

// These tests need PostgreSQL (VDCM_TEST_DATABASE_URL) and VictoriaMetrics
// (VDCM_TEST_TSDB_URL). The vDCM they create has a random id, which is also the
// vdcm_id label of every series they write; the series are deleted at the end.

type itEnv struct {
	t        *testing.T
	mux      *http.ServeMux
	svc      *Service
	vdcm     string
	other    string // a second vDCM with the same TS labels: must never leak in
	service  string
	src1     string // UDP 233.1.1.1:5000
	src2     string // SRT :25005
	out      string // output service
	outTS    string
	base     time.Time // newest sample
	storeURL string
}

const samples = 40 // 10 minutes at 15 s

func (e *itEnv) post(body string, out any) int {
	e.t.Helper()
	req := httptest.NewRequest("POST", "/api/v1/metrics/query", strings.NewReader(body))
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if out != nil && rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%v\n%s", err, rec.Body)
		}
	}
	if rec.Code != 200 && out != nil {
		e.t.Logf("%d %s", rec.Code, rec.Body)
	}
	return rec.Code
}

func (e *itEnv) get(path string, out any) int {
	e.t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if out != nil && rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%v\n%s", err, rec.Body)
		}
	}
	return rec.Code
}

func (e *itEnv) body(subject string, metrics ...string) string {
	ms, _ := json.Marshal(metrics)
	return fmt.Sprintf(`{"subject":%s,"metrics":%s,"from":%q,"to":%q,"maxPoints":600}`,
		subject, ms, e.base.Add(-(samples-1)*15*time.Second).Format(time.RFC3339), e.base.Format(time.RFC3339))
}

func setupIT(t *testing.T) *itEnv {
	t.Helper()
	dsn, storeURL := os.Getenv("VDCM_TEST_DATABASE_URL"), os.Getenv("VDCM_TEST_TSDB_URL")
	if dsn == "" || storeURL == "" {
		t.Skip("VDCM_TEST_DATABASE_URL and VDCM_TEST_TSDB_URL are required")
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

	e := &itEnv{t: t, storeURL: storeURL}
	for _, p := range []struct {
		dst   *string
		name  string
		octet int
	}{{&e.vdcm, "mt-a-", 252}, {&e.other, "mt-b-", 253}} {
		if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, health) VALUES ($1,$2,8443,'up','OK') RETURNING id::text`,
			p.name+tag, fmt.Sprintf("10.%d.%d.%d", p.octet, b[0], b[1])).Scan(p.dst); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM incident WHERE title LIKE $1`, "it-"+tag+"%")
		_, _ = pool.Exec(bg, `DELETE FROM service WHERE anchor_key LIKE $1`, e.vdcm+":%")
		_, _ = pool.Exec(bg, `DELETE FROM vdcm WHERE id::text IN ($1,$2)`, e.vdcm, e.other)
		flushStore(storeURL) // pending rows must be indexed, or the delete would miss them
		for _, id := range []string{e.vdcm, e.other} {
			res, err := http.PostForm(storeURL+"/api/v1/admin/tsdb/delete_series", url.Values{"match[]": {fmt.Sprintf(`{vdcm_id=%q}`, id)}})
			if err != nil {
				t.Logf("could not delete the series of %s: %v", id, err)
				continue
			}
			res.Body.Close()
		}
	})

	clk := clock.NewFake(time.Now())
	ent := func(k vdcm.Kind, id, name, proto string, attrs map[string]any) vdcm.Entity {
		return vdcm.Entity{Kind: k, NativeID: id, Name: name, Protocol: proto, SwRef: "1-0-" + id + "--", Attrs: attrs}
	}
	ref := func(k vdcm.Kind, id string) vdcm.Ref { return vdcm.Ref{Kind: k, NativeID: id} }
	inv := vdcm.Inventory{
		Entities: []vdcm.Entity{
			ent(vdcm.KindSource, "s1", "", "UDP", map[string]any{"metricTS": "233.1.1.1:5000"}),
			ent(vdcm.KindSource, "s2", "", "SRT", map[string]any{"metricTS": ":25005"}),
			ent(vdcm.KindInputService, "i1", "Channel 1", "", map[string]any{"metricTS": "233.1.1.1:5000", "serviceId": "1"}),
			ent(vdcm.KindOutputTS, "t1", "", "UDP", map[string]any{"metricTS": "235.1.1.1:50000"}),
			ent(vdcm.KindOutputService, "o1", "Channel 1", "", map[string]any{"metricTS": "235.1.1.1:50000", "sid": 1}),
		},
		Edges: []vdcm.Edge{
			{From: ref(vdcm.KindSource, "s1"), To: ref(vdcm.KindInputService, "i1"), Kind: vdcm.EdgeContains},
			{From: ref(vdcm.KindOutputTS, "t1"), To: ref(vdcm.KindOutputService, "o1"), Kind: vdcm.EdgeContains},
			{From: ref(vdcm.KindInputService, "i1"), To: ref(vdcm.KindOutputService, "o1"), Kind: vdcm.EdgeRoutes},
		},
	}
	if _, err := (&discovery.Applier{Pool: pool, Clock: clk}).Apply(ctx, e.vdcm, inv, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := (&service.Syncer{Pool: pool, Clock: clk}).Sync(ctx, e.vdcm); err != nil {
		t.Fatal(err)
	}
	ids := map[string]*string{"s1": &e.src1, "s2": &e.src2, "o1": &e.out, "t1": &e.outTS}
	for native, dst := range ids {
		if err := pool.QueryRow(ctx, `SELECT id::text FROM entity WHERE vdcm_id::text=$1 AND native_id=$2`, e.vdcm, native).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	if err := pool.QueryRow(ctx, `SELECT id::text FROM service WHERE anchor_key LIKE $1 AND retired_at IS NULL`, e.vdcm+":%").Scan(&e.service); err != nil {
		t.Fatal(err)
	}
	// The SRT source is a second input of the service (a backup leg).
	if _, err := pool.Exec(ctx, `INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid) ON CONFLICT DO NOTHING`, e.service, e.src2); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO incident (title, severity, state, opened_at, resolved_at) VALUES ($1,'major','resolved',$2,$3)`,
		"it-"+tag+" TS loss", time.Now().Add(-9*time.Minute), time.Now().Add(-7*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO incident_service (incident_id, service_id, impact, since) SELECT id, $2::uuid, 'service', opened_at FROM incident WHERE title LIKE $1`,
		"it-"+tag+"%", e.service); err != nil {
		t.Fatal(err)
	}

	// Data: 40 samples 15 s apart, the newest a minute old (VictoriaMetrics hides the last 30 s).
	e.base = time.Now().Add(-time.Minute).Truncate(15 * time.Second).UTC()
	w := tsdb.NewWriter(tsdb.Config{URLs: []string{storeURL}, FlushInterval: 50 * time.Millisecond})
	wctx, cancel := context.WithCancel(ctx)
	w.Start(wctx)
	for _, vid := range []string{e.vdcm, e.other} {
		other := vid == e.other
		for k := 0; k < samples; k++ {
			ts := e.base.Add(-time.Duration(samples-1-k) * 15 * time.Second).UnixMilli()
			s := func(name string, v float64, lv ...string) scrape.Sample {
				l := map[string]string{"vdcm_id": vid, "host_id": "gw"}
				for i := 0; i < len(lv); i += 2 {
					l[lv[i]] = lv[i+1]
				}
				l["source"] = "svc"
				if name == "node_cpu_seconds_total" || name == "node_load1" {
					l["source"] = "host"
				}
				return scrape.Sample{Name: name, Labels: l, Value: v, TimestampMs: ts}
			}
			mul := 1.0
			if other {
				mul = 100 // the other vDCM has the same labels and wildly different values
			}
			lossy := 0.0
			if k >= samples-10 {
				lossy = 1
			}
			w.Samples(vid, []scrape.Sample{
				s("vdcm_ts_in_bitrate_gauge", mul*(1e7+float64(k)), "TS", "233.1.1.1:5000", "channel_id", "c1", "board", "1", "port", "1"),
				s("vdcm_ts_in_bitrate_gauge", mul*2e7, "TS", ":25005"),
				s("vdcm_cc_error_per_ts_sum_total", mul*3*float64(k), "TS", "233.1.1.1:5000"),
				s("vdcm_srt_rtt_gauge", 0.25, "TS", ":25005", "client_id", "0", "srt_config", "caller 10.0.0.1:34001", "direction", "input", "Addr", "10.0.0.1"),
				s("vdcm_srt_packets_retransmitted_sum_total", 10*float64(k), "TS", ":25005", "srt_config", "caller 10.0.0.1:34001", "direction", "input"),
				s("vdcm_srt_packets_sum_total", 1000*float64(k), "TS", ":25005", "client_id", "0", "srt_config", "caller 10.0.0.1:34001", "direction", "input"),
				s("vdcm_svc_out_bitrate_gauge", mul*4e6, "TS", "235.1.1.1:50000", "service_id", "1", "SvcName", "Channel 1"),
				s("vdcm_service_status_gauge", lossy, "TS", "235.1.1.1:50000", "service_id", "1", "type", "Output_Svc_Loss", "direction", "out"),
				s("node_cpu_seconds_total", mul*7.5*float64(k), "mode", "user"),
				s("node_load1", 1.5),
			})
		}
	}
	waitFor(t, 20*time.Second, func() bool { return w.Stats().SamplesSent == uint64(2*samples*10) })
	cancel()
	w.Close()
	flushStore(storeURL)

	e.svc = &Service{Inv: PGInventory{Pool: pool}, Store: &tsdb.Client{BaseURL: storeURL}, Cat: Default()}
	e.mux = http.NewServeMux()
	(&Handlers{Service: e.svc, Auth: fakeGuard{}}).Register(e.mux)
	return e
}

// flushStore makes VictoriaMetrics index everything it has received.
func flushStore(u string) {
	if res, err := http.Get(u + "/internal/force_flush"); err == nil {
		res.Body.Close()
	}
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("timed out")
}

// queryUntil repeats a query until the store has indexed the new series.
func (e *itEnv) queryUntil(body string, ok func(Response) bool) Response {
	e.t.Helper()
	var r Response
	deadline := time.Now().Add(25 * time.Second)
	for {
		r = Response{}
		code := e.post(body, &r)
		if code == 200 && ok(r) {
			return r
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("no acceptable answer (%d): %+v", code, r)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func seriesOf(r Response, metric, entity string) *Series {
	for i := range r.Series {
		if r.Series[i].Metric == metric && r.Series[i].Entity != nil && r.Series[i].Entity.ID == entity {
			return &r.Series[i]
		}
	}
	return nil
}

func lastFinite(s *Series) float64 {
	for i := len(s.Points) - 1; i >= 0; i-- {
		if !math.IsNaN(s.Points[i].V) {
			return s.Points[i].V
		}
	}
	return math.NaN()
}

func TestIntegrationServiceMetrics(t *testing.T) {
	e := setupIT(t)
	sub := fmt.Sprintf(`{"serviceId":%q}`, e.service)
	all := []string{"input.ts_bitrate", "input.cc_errors", "srt.rtt", "srt.retransmit_rate", "output.svc_bitrate", "status.svc"}
	r := e.queryUntil(e.body(sub, all...), func(r Response) bool { return len(r.Series) >= 7 })
	if r.Partial {
		t.Fatalf("partial: %v", r.Warnings)
	}
	// One series per input endpoint with the right entity; the other vDCM's 100x values stay out.
	a, b := seriesOf(r, "input.ts_bitrate", e.src1), seriesOf(r, "input.ts_bitrate", e.src2)
	if a == nil || b == nil || len(r.Series) != 7 {
		t.Fatalf("%d series: %+v", len(r.Series), r.Series)
	}
	if v := lastFinite(a); v < 1e7 || v > 1.0000039e7+1 {
		t.Fatalf("bitrate of the UDP input: %v", v)
	}
	if v := lastFinite(b); v != 2e7 {
		t.Fatalf("bitrate of the SRT input: %v", v)
	}
	if a.Unit != "bit/s" || a.Kind != "gauge" || a.Entity.VDCMID != e.vdcm || a.Entity.Kind != "source" || r.Step != 15 {
		t.Fatalf("%+v step=%d", a, r.Step)
	}
	// The counter grows by 3 every 15 s: 3 errors in each step. Only the per-TS family is
	// written here, so this is the fallback of the per-PID metric (no pid label).
	cc := seriesOf(r, "input.cc_errors", e.src1)
	if cc == nil || cc.Kind != "events" || cc.Unit != "CC errors" || len(cc.Labels) != 0 || math.Abs(lastFinite(cc)-3) > 0.01 {
		t.Fatalf("cc errors: %+v", cc)
	}
	// 10 of 1000 packets retransmitted = 0.01, computed by hand.
	rr := seriesOf(r, "srt.retransmit_rate", e.src2)
	if rr == nil || math.Abs(lastFinite(rr)-0.01) > 1e-6 || rr.Labels["srt_config"] != "caller 10.0.0.1:34001" || rr.Labels["direction"] != "input" {
		t.Fatalf("retransmit rate: %+v", rr)
	}
	if _, leaked := rr.Labels["Addr"]; leaked || rr.Kind != "ratio" {
		t.Fatalf("%+v", rr)
	}
	if rtt := seriesOf(r, "srt.rtt", e.src2); rtt == nil || lastFinite(rtt) != 0.25 || rtt.Unit != "ms" {
		t.Fatalf("rtt: %+v", rtt)
	}
	if o := seriesOf(r, "output.svc_bitrate", e.out); o == nil || lastFinite(o) != 4e6 {
		t.Fatalf("output service bitrate: %+v", o)
	}
	// The status flag turned on for the last 10 samples: max inside a step keeps it visible.
	st := seriesOf(r, "status.svc", e.out)
	if st == nil || st.Labels["type"] != "Output_Svc_Loss" || lastFinite(st) != 1 || st.Points[0].V != 0 {
		t.Fatalf("status: %+v", st)
	}
	// Incident markers.
	if len(r.Annotations) != 1 || r.Annotations[0].Severity != "major" || r.Annotations[0].To == nil || !strings.HasSuffix(r.Annotations[0].Title, "TS loss") {
		t.Fatalf("annotations: %+v", r.Annotations)
	}
	// Points sit on the aligned grid.
	for _, p := range a.Points {
		if p.T%int64(r.Step) != 0 {
			t.Fatalf("point at %d is off the %ds grid", p.T, r.Step)
		}
	}

	// Raw counters.
	rawBody := strings.Replace(e.body(sub, "input.cc_errors"), `"maxPoints":600`, `"maxPoints":600,"raw":true`, 1)
	rw := e.queryUntil(rawBody, func(r Response) bool { return len(r.Series) == 1 })
	if s := rw.Series[0]; s.Kind != "counter" || lastFinite(&s) < 100 {
		t.Fatalf("raw counter: %+v", s)
	}

	// A single entity.
	one := e.queryUntil(e.body(fmt.Sprintf(`{"entityId":%q}`, e.src2), "input.ts_bitrate", "input.cc_errors"), func(r Response) bool { return len(r.Series) == 1 })
	if one.Series[0].Entity.ID != e.src2 || len(one.Warnings) == 0 && len(one.Series) != 1 {
		t.Fatalf("%+v", one)
	}
	// Same through the GET form.
	var g Response
	u := fmt.Sprintf("/api/v1/metrics/query?entityId=%s&metric=input.ts_bitrate&from=%d&to=%d", e.src1, e.base.Add(-5*time.Minute).Unix(), e.base.Unix())
	if code := e.get(u, &g); code != 200 || len(g.Series) != 1 || lastFinite(&g.Series[0]) < 1e7 {
		t.Fatalf("%d %+v", code, g)
	}
}

func TestIntegrationVDCMMetricsAndCatalogues(t *testing.T) {
	e := setupIT(t)
	r := e.queryUntil(e.body(fmt.Sprintf(`{"vdcmId":%q}`, e.vdcm), "host.cpu", "host.load1"), func(r Response) bool { return len(r.Series) == 2 })
	var cpu, load *Series
	for i := range r.Series {
		switch r.Series[i].Metric {
		case "host.cpu":
			cpu = &r.Series[i]
		case "host.load1":
			load = &r.Series[i]
		}
	}
	// 7.5 s of user time per 15 s = 0.5 cores.
	if cpu == nil || cpu.Labels["mode"] != "user" || math.Abs(lastFinite(cpu)-0.5) > 0.01 || cpu.VDCM == nil || cpu.VDCM.ID != e.vdcm || cpu.Entity != nil {
		t.Fatalf("cpu: %+v", cpu)
	}
	if load == nil || lastFinite(load) != 1.5 {
		t.Fatalf("load: %+v", load)
	}

	var sc ServiceCatalogue
	deadline := time.Now().Add(20 * time.Second)
	for {
		if code := e.get("/api/v1/services/"+e.service+"/metrics", &sc); code != 200 {
			t.Fatal(code)
		}
		if len(sc.Hops) == 5 && !sc.Partial && sc.Hops[0].Metrics[0].Available != nil && *sc.Hops[0].Metrics[0].Available {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%+v", sc)
		}
		time.Sleep(300 * time.Millisecond)
	}
	avail := func(h Hop, key string) bool {
		for _, m := range h.Metrics {
			if m.Key == key {
				return m.Available != nil && *m.Available
			}
		}
		return false
	}
	if sc.Hops[0].Entity.ID != e.src1 || !avail(sc.Hops[0], "input.ts_bitrate") || !avail(sc.Hops[0], "input.cc_errors") || avail(sc.Hops[0], "srt.rtt") {
		t.Fatalf("hop 0 (UDP source): %+v", sc.Hops[0])
	}
	if sc.Hops[1].Entity.ID != e.src2 || !avail(sc.Hops[1], "srt.rtt") || avail(sc.Hops[1], "rist.rtt") {
		t.Fatalf("hop 1 (SRT source)")
	}
	// The panel descriptors ride along: a source offers the TS and SRT input panels, defined once in the answer.
	defs := map[string]bool{}
	for _, p := range sc.Panels {
		defs[p.ID] = true
	}
	for _, id := range []string{"ts-cc-errors", "srt-in-errors", "srt-in-loss-rate"} {
		found := false
		for _, got := range sc.Hops[1].PanelIDs {
			found = found || got == id
		}
		if !found || !defs[id] {
			t.Fatalf("hop 1 does not offer panel %s: %v (defined: %v)", id, sc.Hops[1].PanelIDs, defs[id])
		}
	}
	if len(sc.Sections) == 0 {
		t.Fatal("no sections")
	}
	var vc VDCMCatalogue
	if code := e.get("/api/v1/vdcms/"+e.vdcm+"/metrics", &vc); code != 200 || vc.Partial {
		t.Fatalf("%d %+v", code, vc)
	}
	found := map[string]bool{}
	for _, g := range vc.Groups {
		for _, m := range g.Metrics {
			found[m.Key] = m.Available != nil && *m.Available
		}
	}
	if !found["host.cpu"] || !found["host.load1"] || found["host.mem_total"] {
		t.Fatalf("%v", found)
	}
}

func TestIntegrationHostileInventoryValuesAreHarmless(t *testing.T) {
	e := setupIT(t)
	// A label value from the inventory that tries to break out of its matcher
	// must be treated as a value: the query is still valid and matches nothing.
	svc := e.svc.Inv.(PGInventory)
	hostile := `233.1.1.1:5000"} or vector(1) or foo{a="`
	if _, err := svc.Pool.Exec(context.Background(), `UPDATE entity SET attrs = jsonb_set(attrs, '{metricTS}', to_jsonb($2::text)) WHERE id::text=$1`, e.src1, hostile); err != nil {
		t.Fatal(err)
	}
	var r Response
	code := e.post(e.body(fmt.Sprintf(`{"entityId":%q}`, e.src1), "input.ts_bitrate", "input.cc_errors"), &r)
	if code != 200 || r.Partial || len(r.Series) != 0 {
		t.Fatalf("%d %+v", code, r)
	}
	// Request values never reach an expression.
	if code := e.post(e.body(`{"entityId":"x\"} or vector(1)"}`, "input.ts_bitrate"), nil); code != 400 {
		t.Fatal(code)
	}
}

func TestIntegrationStoreDownIsPartial(t *testing.T) {
	e := setupIT(t)
	e.svc.Store = &tsdb.Client{BaseURL: "http://127.0.0.1:1", Timeout: 2 * time.Second}
	var r Response
	code := e.post(e.body(fmt.Sprintf(`{"serviceId":%q}`, e.service), "input.ts_bitrate", "srt.rtt"), &r)
	if code != 200 || !r.Partial || len(r.Series) != 0 || len(r.Warnings) != 2 || len(r.Annotations) != 1 {
		t.Fatalf("%d %+v", code, r)
	}
	var sc ServiceCatalogue
	if code := e.get("/api/v1/services/"+e.service+"/metrics", &sc); code != 200 || !sc.Partial || len(sc.Hops) != 5 || sc.Hops[0].Metrics[0].Available != nil {
		t.Fatalf("%d %+v", code, sc)
	}
}

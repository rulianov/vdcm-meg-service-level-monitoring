//go:build integration

package tsdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

// These tests need a VictoriaMetrics instance: VDCM_TEST_TSDB_URL, for example
// an SSH tunnel to the lab host. Every series carries a unique vdcm_id of the
// form it-<tag> and is deleted afterwards (the admin delete API must be on,
// which it is by default on a single node).

func testStore(t *testing.T) (*Client, string) {
	t.Helper()
	u := os.Getenv("VDCM_TEST_TSDB_URL")
	if u == "" {
		t.Skip("VDCM_TEST_TSDB_URL not set")
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	tag := "it-" + hex.EncodeToString(b)
	c := &Client{BaseURL: u}
	t.Cleanup(func() {
		flush(u) // pending rows must be indexed, or the delete would miss them
		form := url.Values{"match[]": {fmt.Sprintf(`{vdcm_id=%q}`, tag)}}
		res, err := http.PostForm(u+"/api/v1/admin/tsdb/delete_series", form)
		if err != nil {
			t.Logf("cleanup of %s failed: %v (the series expire with the retention)", tag, err)
			return
		}
		res.Body.Close()
		if res.StatusCode/100 != 2 {
			t.Logf("cleanup of %s: status %d", tag, res.StatusCode)
		}
	})
	return c, tag
}

// flush makes VictoriaMetrics index everything it has received.
func flush(u string) {
	if res, err := http.Get(u + "/internal/force_flush"); err == nil {
		res.Body.Close()
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func loadReduced(t *testing.T, ip, port string, src scrape.Source, vdcmID string) []scrape.Sample {
	t.Helper()
	b, err := os.ReadFile("../../reference/captures/" + ip + "/metrics-" + port + ".prom")
	if err != nil {
		t.Skipf("capture not available: %v", err)
	}
	fams, _, err := scrape.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return scrape.Reduce(&scrape.Snapshot{Source: src, Families: fams}, vdcmID)
}

func TestIntegrationScrapeIsQueryableWithLabels(t *testing.T) {
	c, tag := testStore(t)
	svc := loadReduced(t, "192.0.2.103", "9123", scrape.SourceService, tag)
	host := loadReduced(t, "192.0.2.103", "9103", scrape.SourceHost, tag)

	// VictoriaMetrics hides the newest 30 s of data from queries
	// (-search.latencyOffset), so the samples are stamped two minutes back.
	w := NewWriter(Config{URLs: []string{c.BaseURL}, FlushInterval: 100 * time.Millisecond, Clock: clock.NewFake(time.Now().Add(-2 * time.Minute))})
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx)
	w.Samples(tag, svc)
	w.Samples(tag, host)
	want := 0
	{
		uniq := map[string]bool{}
		for _, s := range append(append([]scrape.Sample{}, svc...), host...) {
			if math.IsNaN(s.Value) || math.IsInf(s.Value, 0) {
				continue // never stored
			}
			l := make([]string, 0, len(s.Labels))
			for k, v := range s.Labels {
				l = append(l, k+"="+v)
			}
			sort.Strings(l)
			uniq[s.Name+"{"+strings.Join(l, ",")+"}"] = true
		}
		want = len(uniq)
	}
	waitFor(t, "all samples sent", func() bool { return w.Stats().SamplesSent >= uint64(len(svc)+len(host))-w.Stats().SamplesInvalid })
	cancel()
	w.Close()
	flush(c.BaseURL)
	if st := w.Stats(); st.SamplesDropped != 0 || st.SamplesRejected != 0 || !st.Healthy() {
		t.Fatalf("%+v", st)
	}

	// Samples that carry their own (old) timestamp, such as the decoder's
	// vdcm_bbo gauges, fall outside the default look-back: widen it.
	q := fmt.Sprintf(`count(last_over_time({vdcm_id=%q}[30d]))`, tag)
	var got float64
	defer func() { t.Logf("distinct series: want %d, got %v", want, got) }()
	waitFor(t, "series visible", func() bool {
		rs, err := c.Query(context.Background(), q, time.Now())
		if err != nil || len(rs) != 1 {
			return false
		}
		got = rs[0].Point.V
		return int(got) == want
	})

	// Kept series of one simulated service stay within the sizing estimate
	// (docs/TECH_DECISIONS.md §5): 39 output services, 1451 + 762 series.
	if per := got / 39; per > 60 {
		t.Errorf("%.0f series for 39 services (%.1f per service)", got, per)
	}
	t.Logf("%d samples -> %v distinct series", len(svc)+len(host), got)

	// Labels: vdcm_id and source on every series; the device's own labels survive.
	rs, err := c.Query(context.Background(), fmt.Sprintf(`count by (source) ({vdcm_id=%q})`, tag), time.Now())
	if err != nil || len(rs) != 2 {
		t.Fatalf("%v %v", rs, err)
	}
	rs, err = c.Query(context.Background(), fmt.Sprintf(`vdcm_ts_in_bitrate_gauge{vdcm_id=%q,source="svc",TS=":25000"}`, tag), time.Now())
	if err != nil || len(rs) != 1 || rs[0].Labels["channel_id"] != "Soccer" || rs[0].Labels["host_id"] != "vDCM-Source-01" || rs[0].Point.V < 1e6 {
		t.Fatalf("%+v %v", rs, err)
	}
	// Per-CPU time is summed per mode.
	rs, err = c.Query(context.Background(), fmt.Sprintf(`count(node_cpu_seconds_total{vdcm_id=%q})`, tag), time.Now())
	if err != nil || len(rs) != 1 || rs[0].Point.V > 12 {
		t.Fatalf("cpu series: %+v %v", rs, err)
	}
	// Dropped families are absent.
	rs, _ = c.Query(context.Background(), fmt.Sprintf(`count({vdcm_id=%q,__name__=~"go_.*|python_.*|node_softnet_.*"})`, tag), time.Now())
	if len(rs) != 0 {
		t.Fatalf("dropped families were stored: %+v", rs)
	}
	if err := c.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationStoreDownKeepsTheBound(t *testing.T) {
	// Nothing listens on port 1: every attempt fails, the queue must hold at
	// its bound, count the drops, and Samples must never block.
	svc := loadReduced(t, "192.0.2.103", "9123", scrape.SourceService, "it-down")
	one, _ := appendSample(nil, svc[0].Name, svc[0].Labels, 1, 1)
	_ = one
	w := NewWriter(Config{URLs: []string{"http://127.0.0.1:1"}, BufferBytes: 2 << 20, FlushInterval: 50 * time.Millisecond, BackoffMin: 50 * time.Millisecond, BackoffMax: 100 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx)
	start := time.Now()
	for i := 0; i < 40; i++ { // 40 scrapes of 1451 series, far more than 2 MiB
		w.Samples("it-down", svc)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("Samples took %v", time.Since(start))
	}
	waitFor(t, "failures", func() bool { return w.Stats().ConsecutiveFails > 0 })
	st := w.Stats()
	if st.QueuedBytes > 2<<20 || st.SamplesDropped == 0 || st.SamplesSent != 0 || w.Check(context.Background()) == nil {
		t.Fatalf("%+v", st)
	}
	if st.SamplesDropped+uint64(st.QueuedChunks*len(svc)) != uint64(40*len(svc)) {
		t.Fatalf("every sample is either queued or counted as dropped: %+v", st)
	}
	cancel()
	w.Close()
}

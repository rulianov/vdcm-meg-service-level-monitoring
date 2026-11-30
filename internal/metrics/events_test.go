package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/tsdb"
)

// pts builds samples on a 15 s grid starting at t0; NaN stands for a step the
// store has no sample for (it is left out, as the store does).
func pts(t0 int64, vals ...float64) []tsdb.Point {
	var out []tsdb.Point
	for i, v := range vals {
		if math.IsNaN(v) {
			continue
		}
		out = append(out, tsdb.Point{T: t0 + int64(i)*15, V: v})
	}
	return out
}

func vals(ps []tsdb.Point) string {
	var b strings.Builder
	for _, p := range ps {
		fmt.Fprintf(&b, "%d:%g ", p.T, p.V)
	}
	return strings.TrimSpace(b.String())
}

func TestEventDeltas(t *testing.T) {
	nan := math.NaN()
	cases := []struct {
		name string
		in   []tsdb.Point
		from int64
		want string
	}{
		{"difference to the previous step, the baseline step gives no event",
			pts(1000, 5, 5, 8, 8, 9), 1015, "1015:0 1030:3 1045:0 1060:1"},
		{"a flat counter is all zeros, not absent",
			pts(1000, 7, 7, 7), 1015, "1015:0 1030:0"},
		{"reset to a small value: the events since the restart",
			pts(1000, 500, 600, 4, 6), 1015, "1015:100 1030:4 1045:2"},
		{"reset to a large value is not believed",
			pts(1000, 5000, 5100, 4000, 4010), 1015, "1015:100 1045:10"},
		{"a counter never gives a negative number",
			pts(1000, 10, 9, 8), 1015, "1015:9 1030:8"},
		{"a gap rebaselines: the errors of the outage are not put on one step",
			pts(1000, 10, 12, nan, nan, 90, 91), 1015, "1015:2 1075:1"},
		{"a series that appears after the baseline counts from zero",
			pts(1030, 3, 4), 1015, "1030:3 1045:1"},
		{"a late series with a huge value is a counter we lost sight of",
			pts(1030, 123456, 123457), 1015, "1045:1"},
		{"a series that exists at the baseline step is not new",
			pts(1000, 123456, 123457), 1015, "1015:1"},
		{"non-finite and negative samples are a gap",
			[]tsdb.Point{{T: 1000, V: 5}, {T: 1015, V: math.NaN()}, {T: 1030, V: 9}, {T: 1045, V: 10}}, 1015, "1045:1"},
		{"nothing before from is returned", pts(1000, 1, 2, 3), 1030, "1030:1"},
		{"no samples", nil, 1000, ""},
	}
	for _, c := range cases {
		if got := vals(eventDeltas(c.in, 15, c.from)); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// ---- through the service ---------------------------------------------------------

// Query window of newSvc: the last hour of the fake clock, 15 s steps.
var (
	evTo   = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC).Unix()
	evFrom = evTo - 3600
)

func ccLabels(pid string, extra ...string) map[string]string {
	l := map[string]string{"TS": "233.1.1.1:5000", "board": "1", "channel_id": "c1", "host_id": "gw", "port": "1"}
	if pid != "" {
		l["pid"] = pid
	}
	for i := 0; i+1 < len(extra); i += 2 {
		l[extra[i]] = extra[i+1]
	}
	return l
}

func queryEvents(t *testing.T, rs []tsdb.Series, keys ...string) (*Response, *fakeStore) {
	t.Helper()
	st := &fakeStore{rng: func(string) ([]tsdb.Series, error) { return rs, nil }}
	s := newSvc(st, &fakeInv{ents: testEnts(), svcID: svc1})
	if len(keys) == 0 {
		keys = []string{"input.cc_errors"}
	}
	resp, err := s.Query(context.Background(), Request{Subject: Subject{EntityID: entSrc1}, Metrics: keys})
	if err != nil {
		t.Fatal(err)
	}
	return resp, st
}

func pidOf(s Series) string { return s.Labels["pid"] }

func TestEventsPerPID(t *testing.T) {
	t0 := evFrom - 15 // the query starts one step early, for the baseline
	resp, st := queryEvents(t, []tsdb.Series{
		{Labels: ccLabels("256"), Points: pts(t0, 10, 10, 13, 13, 14)},
		{Labels: ccLabels("481"), Points: pts(t0, 0, 0, 0, 0, 0)}, // never an error: not sent
		{Labels: ccLabels("32"), Points: pts(t0, 4, 4, 4, 7, 7)},
		{Labels: ccLabels(""), Points: pts(t0, 14, 14, 17, 20, 21)}, // the per-TS counter saw all of it
	})
	if resp.Partial || len(resp.Warnings) != 0 {
		t.Fatalf("%+v", resp.Warnings)
	}
	// The store is asked from one step before the window and returns raw counters.
	c := st.calls[0]
	if !c.start.Equal(time.Unix(evFrom-15, 0)) || !strings.HasPrefix(c.q, "last_over_time(vdcm_cc_error_sum_total{") || !strings.Contains(c.q, " or last_over_time(vdcm_cc_error_per_ts_sum_total{") {
		t.Fatalf("%v %s", c.start, c.q)
	}
	if resp.From.Unix() != evFrom || resp.Step != 15 {
		t.Fatalf("%v %d", resp.From, resp.Step)
	}
	if len(resp.Series) != 2 {
		t.Fatalf("%d series: %+v", len(resp.Series), resp.Series)
	}
	a, b := resp.Series[0], resp.Series[1] // PIDs in numeric order
	if pidOf(a) != "32" || pidOf(b) != "256" || a.Kind != "events" || a.Unit != "CC errors" || a.Entity.ID != entSrc1 {
		t.Fatalf("%+v %+v", a, b)
	}
	js, _ := json.Marshal(b.Points)
	if got := fmt.Sprintf("%s", js); got != fmt.Sprintf(`[[%d,0],[%d,3],[%d,0],[%d,1]]`, evFrom, evFrom+15, evFrom+30, evFrom+45) {
		t.Fatalf("pid 256: %s", got)
	}
	js, _ = json.Marshal(a.Points)
	if got := fmt.Sprintf("%s", js); got != fmt.Sprintf(`[[%d,0],[%d,0],[%d,3],[%d,0]]`, evFrom, evFrom+15, evFrom+30, evFrom+45) {
		t.Fatalf("pid 32: %s", got)
	}
}

func TestEventsKeepTheCounterAsOfTheTotal(t *testing.T) {
	t0 := evFrom - 15
	// The per-TS counter saw 2 more than the PIDs explain at the second step.
	resp, _ := queryEvents(t, []tsdb.Series{
		{Labels: ccLabels("256"), Points: pts(t0, 0, 1, 1)},
		{Labels: ccLabels(""), Points: pts(t0, 0, 3, 3)},
	})
	if len(resp.Series) != 2 || pidOf(resp.Series[0]) != "256" || pidOf(resp.Series[1]) != pidUnattributed {
		t.Fatalf("%+v", resp.Series)
	}
	if v := resp.Series[1].Points[0].V; v != 2 {
		t.Fatalf("unattributed: %+v", resp.Series[1].Points)
	}

	// No per-PID series at all: the per-TS counter is the answer, without a pid label.
	resp, _ = queryEvents(t, []tsdb.Series{{Labels: ccLabels(""), Points: pts(t0, 0, 2, 2)}})
	if len(resp.Series) != 1 || len(resp.Series[0].Labels) != 0 || resp.Series[0].Points[0].V != 2 {
		t.Fatalf("%+v", resp.Series)
	}
}

func TestEventsQuietBlockIsZerosNotNoData(t *testing.T) {
	t0 := evFrom - 15
	resp, _ := queryEvents(t, []tsdb.Series{
		{Labels: ccLabels("256"), Points: pts(t0, 3, 3, 3)},
		{Labels: ccLabels("257"), Points: pts(t0, 0, 0, 0)},
		{Labels: ccLabels(""), Points: pts(t0, 3, 3, 3)},
	})
	if len(resp.Series) != 1 || len(resp.Series[0].Labels) != 0 || len(resp.Series[0].Points) != 2 {
		t.Fatalf("%+v", resp.Series)
	}
	for _, p := range resp.Series[0].Points {
		if p.V != 0 {
			t.Fatalf("%+v", resp.Series[0].Points)
		}
	}
	// No samples at all: no series, which the chart shows as missing data.
	resp, _ = queryEvents(t, nil)
	if len(resp.Series) != 0 {
		t.Fatalf("%+v", resp.Series)
	}
}

func TestEventsAreBoundedByPIDCount(t *testing.T) {
	t0 := evFrom - 15
	var rs []tsdb.Series
	for pid := 1; pid <= 40; pid++ { // pid n has n errors in the second step
		rs = append(rs, tsdb.Series{Labels: ccLabels(fmt.Sprint(pid)), Points: pts(t0, 0, float64(pid))})
	}
	resp, _ := queryEvents(t, rs)
	if len(resp.Series) != eventSeriesCap+1 {
		t.Fatalf("%d series", len(resp.Series))
	}
	var total float64
	var other *Series
	for i, s := range resp.Series {
		total += s.Points[0].V
		if pidOf(s) == pidOther {
			other = &resp.Series[i]
		}
	}
	// The 12 busiest PIDs are kept by name (29..40), the other 28 are summed.
	if other == nil || other != &resp.Series[len(resp.Series)-1] || other.Points[0].V != float64(28*29/2) {
		t.Fatalf("other: %+v", other)
	}
	if total != float64(40*41/2) {
		t.Fatalf("the bucket lost events: %v", total)
	}
	if pidOf(resp.Series[0]) != "29" || pidOf(resp.Series[eventSeriesCap-1]) != "40" {
		t.Fatalf("kept: %s..%s", pidOf(resp.Series[0]), pidOf(resp.Series[eventSeriesCap-1]))
	}
}

func TestEventsResetOfOneSeriesDoesNotTouchTheOthers(t *testing.T) {
	t0 := evFrom - 15
	// Two device series share a PID (two ports): one restarts, the sum must not collapse or explode.
	resp, _ := queryEvents(t, []tsdb.Series{
		{Labels: ccLabels("256", "port", "1"), Points: pts(t0, 5000, 5004, 2)},
		{Labels: ccLabels("256", "port", "2"), Points: pts(t0, 10, 10, 12)},
	})
	if len(resp.Series) != 1 {
		t.Fatalf("%+v", resp.Series)
	}
	p := resp.Series[0].Points
	if len(p) != 2 || p[0].V != 4 || p[1].V != 4 { // 4+0, then 2 (restart) + 2
		t.Fatalf("%+v", p)
	}
}

func TestEventsOfAMetricWithoutPIDs(t *testing.T) {
	t0 := evFrom - 15
	resp, st := queryEvents(t, []tsdb.Series{
		{Labels: map[string]string{"TS": "233.1.1.1:5000", "host_id": "gw"}, Points: pts(t0, 1, 1, 4)},
		{Labels: map[string]string{"TS": "9.9.9.9:1"}, Points: pts(t0, 1, 9, 9)}, // not ours
	}, "input.pcr_resets")
	if len(resp.Series) != 1 || resp.Series[0].Kind != "events" || resp.Series[0].Points[1].V != 3 || len(resp.Series[0].Labels) != 0 {
		t.Fatalf("%+v", resp.Series)
	}
	if strings.Contains(st.calls[0].q, "rate(") || strings.Contains(st.calls[0].q, " or ") {
		t.Fatal(st.calls[0].q)
	}
}

func TestRawEventsStayCumulative(t *testing.T) {
	st := &fakeStore{rng: func(string) ([]tsdb.Series, error) {
		return []tsdb.Series{{Labels: map[string]string{"TS": "233.1.1.1:5000", "pid": "256"}, Points: pts(evFrom, 100, 105)}}, nil
	}}
	s := newSvc(st, &fakeInv{ents: testEnts(), svcID: svc1})
	resp, err := s.Query(context.Background(), Request{Subject: Subject{EntityID: entSrc1}, Metrics: []string{"input.cc_errors"}, Raw: true})
	if err != nil {
		t.Fatal(err)
	}
	if !st.calls[0].start.Equal(time.Unix(evFrom, 0)) || len(resp.Series) != 1 || resp.Series[0].Kind != "counter" || resp.Series[0].Points[1].V != 105 {
		t.Fatalf("%+v %v", resp.Series, st.calls[0].start)
	}
}

func TestEventsCatalogueDecisions(t *testing.T) {
	c := Default()
	// Counts of occurrences are events: what Grafana draws with clamp_min(x - x offset $__interval, 0) ...
	events := []string{
		"input.cc_errors", "input.pcr_resets", "input.pcr_discontinuities", "input.errored_seconds",
		"fec.fixed", "fec.duplicate", "fec.reordered", "fec.out_of_range", "fec.missing_pre", "fec.missing_post",
		"output.dropped_packets",
		"srt.lost", "srt.retransmitted", "srt.dropped", "srt.belated", "srt.dropped_err_secs",
		"rist.retransmitted", "rist.recovered", "rist.dropped",
		"zixi.lost", "zixi.not_recovered", "zixi.fec_recovered", "zixi.arq_recovered", "zixi.arq_packets", "zixi.overflow",
		"zixi.out_of_order", "zixi.duplicate",
		"abr2ts.cc_errors", "abr2ts.download_errors", "abr2ts.download_retries", "abr2ts.download_timeouts", "abr2ts.cdn_switches",
		"abr2ts.download_rate_low", "abr2ts.download_time_long", "abr2ts.packet_send_errors", "abr2ts.late_schedules",
		"abr2ts.timeline_restarts", "abr2ts.negative_pcr_skipped", "abr2ts.injected_pcr", "abr2ts.short_pcr_skipped", "abr2ts.alternate_downloads",
		"processing.frame_injections", "processing.frame_drops", "processing.black_frames", "processing.pts_offset_changes",
		"processing.input_underflows", "processing.input_overflows", "processing.video_discontinuities",
		"packager.origin_tx_failures", "packager.origin_tx_retries", "packager.origin_drops",
		"host.net_rx_errors", "host.net_tx_errors", "host.net_rx_drops", "host.net_tx_drops", "host.nic_rx_discards",
		"host.net_carrier_changes", "host.edac_uncorrectable",
		"host.tcp_retransmits", "host.udp_in_errors", "host.udp_rcvbuf_errors", "host.udp_sndbuf_errors",
		"tsohttp.drops", "tsohttp.failures", "tsohttp.retries",
	}
	// SMPTE ST 2022-6 / 2110: every counter is an event (drops, recovered, missing, too late, reordered, resets ...)
	// except the valid-packet count, which is a flow.
	for _, g := range c.Groups {
		if g.Key == "smpte2022" || g.Key == "smpte2110" {
			for _, m := range g.Metrics {
				if m.Kind == KindCounter && !strings.HasSuffix(m.Key, ".valid_packets") {
					events = append(events, m.Key)
				}
			}
		}
	}
	isEvent := map[string]bool{}
	for _, k := range events {
		isEvent[k] = true
		m, ok := c.Lookup(k)
		if !ok || !m.Events() {
			t.Errorf("%s should be served as events", k)
		}
	}
	// ... and flows stay rates, so are not accidentally converted: bytes, frames, packets per second, time.
	for _, k := range []string{"srt.packets", "srt.fec", "srt.fec_recovered", "rist.packets",
		"packager.frames", "packager.segment_bytes", "packager.origin_tx_successes", "host.cpu", "host.net_rx", "host.net_tx", "host.log_rate",
		"process.cpu_user", "process.cpu_system", "smpte2022.valid_packets", "smpte2110.valid_packets", "tsohttp.bitrate", "tsohttp.successes"} {
		if m, ok := c.Lookup(k); !ok || m.Kind != KindCounter || m.Events() {
			t.Errorf("%s should stay a rate", k)
		}
	}
	for _, m := range c.Metrics() {
		if m.Events() && !isEvent[m.Key] {
			t.Errorf("%s is served as events but the decision list does not know it", m.Key)
		}
		if m.Events() && (strings.HasSuffix(m.Unit, "/s") || m.Unit == "") {
			t.Errorf("%s: an events metric names what it counts, not a rate: %q", m.Key, m.Unit)
		}
	}
	if e := entry(mustMetric(t, c, "input.cc_errors")); e.Kind != "events" || e.Unit != "CC errors" {
		t.Fatalf("%+v", e)
	}
}

func mustMetric(t *testing.T, c *Catalogue, key string) *Metric {
	t.Helper()
	m, ok := c.Lookup(key)
	if !ok {
		t.Fatal(key)
	}
	return m
}

func TestCatalogueRejectsBadEventRows(t *testing.T) {
	const tmpl = `groups:
  - key: g
    kinds: [source]
    join: ts
    source: svc
    metrics:
      - {key: a, ROW}
`
	for name, row := range map[string]string{
		"events on a gauge":     `unit: things, family: f, kind: gauge, mode: events`,
		"unknown mode":          `unit: things, family: f, kind: counter, mode: bursts`,
		"fallback on a rate":    `unit: things/s, family: f, kind: counter, fallback: g, labels: [pid]`,
		"fallback without pid":  `unit: things, family: f, kind: counter, mode: events, fallback: g`,
		"fallback not a family": `unit: things, family: f, kind: counter, mode: events, fallback: 'g{x="1"}', labels: [pid]`,
		"events without a unit": `family: f, kind: counter, mode: events`,
		"events as a rate unit": `unit: things/s, family: f, kind: counter, mode: events`,
	} {
		if _, err := Parse([]byte(strings.Replace(tmpl, "ROW", row, 1))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Parse([]byte(strings.Replace(tmpl, "ROW", `unit: things, family: f, kind: counter, mode: events, fallback: g, labels: [pid]`, 1))); err != nil {
		t.Fatal(err)
	}
}

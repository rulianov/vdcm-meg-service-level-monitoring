package metrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/tsdb"
)

func TestCatalogueParses(t *testing.T) {
	c := Default()
	if len(c.Metrics()) < 100 {
		t.Fatalf("only %d metrics", len(c.Metrics()))
	}
	// The groups and keys the docs promise (API_SPEC §8.1, M3-04).
	for _, k := range []string{"input.ts_bitrate", "input.svc_bitrate", "input.cc_errors", "input.errored_seconds", "output.svc_bitrate",
		"srt.rtt", "srt.retransmit_rate", "rist.rtt", "zixi.up", "processing.throttle", "codec.throttle", "codec.normalised_throttle", "codec.lt_delay", "packager.alarmed", "host.cpu", "process.rss",
		"status.ts", "status.svc", "app.heartbeat"} {
		if _, ok := c.Lookup(k); !ok {
			t.Errorf("missing %s", k)
		}
	}
	m, _ := c.Lookup("input.cc_errors")
	if m.Kind != KindCounter || !m.Events() || m.Family != "vdcm_cc_error_sum_total" || m.Fallback != "vdcm_cc_error_per_ts_sum_total" ||
		!slices.Equal(m.Labels, []string{"pid"}) || m.Unit != "CC errors" || !m.AppliesTo("source") || m.AppliesTo("output_ts") {
		t.Fatalf("%+v", m)
	}
}

func TestCatalogueRejectsBadRows(t *testing.T) {
	good := `groups:
  - key: g
    kinds: [source]
    join: ts
    source: svc
    metrics:
      - {key: a, family: f, kind: gauge}
`
	if _, err := Parse([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]string{
		"family injection": `family: 'f{x="1"} or vector(1) #'`,
		"label injection":  `family: f, labels: ['a"b']`,
		"unknown kind":     `family: f, kind: histogram`,
		"ratio no den":     `family: f, kind: ratio`,
		"bad entity kind":  `family: f, kinds: [bogus]`,
		"bad agg":          `family: f, agg: sum`,
		"bad key":          `key: 'a b'`,
	} {
		bad := strings.Replace(good, "{key: a, family: f, kind: gauge}", "{key: a, kind: gauge, "+mut+"}", 1)
		if strings.Contains(mut, "kind: ") && !strings.HasPrefix(mut, "key") {
			bad = strings.Replace(good, "{key: a, family: f, kind: gauge}", "{key: a, "+mut+"}", 1)
		}
		if strings.HasPrefix(mut, "key") {
			bad = strings.Replace(good, "{key: a, family: f, kind: gauge}", "{"+mut+", family: f, kind: gauge}", 1)
		}
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestQuoteEscapesEverythingThatCanBreakALiteral(t *testing.T) {
	cases := map[string]string{
		`plain`:             `"plain"`,
		`a"b`:               `"a\"b"`,
		`a\b`:               `"a\\b"`,
		"a\nb":              `"a\nb"`,
		`}or{x="1"`:         `"}or{x=\"1\""`,
		`"} or vector(1) #`: `"\"} or vector(1) #"`,
		"é日本":               `"é日本"`,
		"\x00\x1f":          `"\x00\x1f"`,
	}
	for in, want := range cases {
		if got := quote(in); got != want {
			t.Errorf("quote(%q) = %s, want %s", in, got, want)
		}
	}
}

// parseSelector is a minimal reader for what selector() writes, used to check
// that hostile values survive a round trip as one matcher value.
var matcherRE = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)(=~|=)"((?:[^"\\]|\\.)*)"`)

func TestHostileValuesStayInsideTheirMatcher(t *testing.T) {
	hostile := []string{`x"} or vector(1) #`, `a\"b`, "line\nbreak", `:25000`, `10.0.0.1:5000|evil`, `.*`, `a{b}`, `\`}
	for _, v := range hostile {
		m := regexMatcher(labelTS, []string{v, "233.1.1.1:5000"})
		sel := selector("fam", []matcher{eq(labelVDCM, v), m})
		got := matcherRE.FindAllStringSubmatch(sel, -1)
		if len(got) != 2 || !strings.HasPrefix(sel, "fam{") || !strings.HasSuffix(sel, "}") {
			t.Fatalf("%q: %s -> %v", v, sel, got)
		}
		// Reassembling the matchers from the parse covers the whole selector.
		var rebuilt []string
		for _, g := range got {
			rebuilt = append(rebuilt, g[0])
		}
		if "fam{"+strings.Join(rebuilt, ",")+"}" != sel {
			t.Fatalf("%q left text outside the matchers: %s", v, sel)
		}
		// The regex metacharacters of the value are escaped.
		if v == ".*" && !strings.Contains(sel, `\\.\\*`) {
			t.Fatalf("regex not quoted: %s", sel)
		}
	}
}

func metric(t *testing.T, key string) *Metric {
	t.Helper()
	m, ok := Default().Lookup(key)
	if !ok {
		t.Fatal(key)
	}
	return m
}

func TestExpressions(t *testing.T) {
	step := 30 * time.Second
	e1 := Entity{MetricTS: "233.1.1.1:5000", ServiceID: "1", Kind: "source"}
	e2 := Entity{MetricTS: ":25005", ServiceID: "2", Kind: "source"}

	got := metric(t, "input.ts_bitrate").Expr("v-1", joinMatchers(JoinTS, []Entity{e1, e2}), step, false)
	want := `avg by (TS) (avg_over_time(vdcm_ts_in_bitrate_gauge{vdcm_id="v-1",source="svc",TS=~"233\\.1\\.1\\.1:5000|:25005"}[45s]))`
	if got != want {
		t.Errorf("gauge:\n got %s\nwant %s", got, want)
	}
	got = metric(t, "input.cc_errors").Expr("v-1", joinMatchers(JoinTS, []Entity{e1}), 5*time.Minute, false)
	want = `last_over_time(vdcm_cc_error_sum_total{vdcm_id="v-1",source="svc",TS=~"233\\.1\\.1\\.1:5000"}[300s]) or ` +
		`last_over_time(vdcm_cc_error_per_ts_sum_total{vdcm_id="v-1",source="svc",TS=~"233\\.1\\.1\\.1:5000"}[300s])`
	if got != want {
		t.Errorf("events with fallback:\n got %s\nwant %s", got, want)
	}
	got = metric(t, "input.cc_errors").Expr("v-1", joinMatchers(JoinTS, []Entity{e1}), step, true)
	want = `max by (TS,pid) (last_over_time(vdcm_cc_error_sum_total{vdcm_id="v-1",source="svc",TS=~"233\\.1\\.1\\.1:5000"}[60s])) or ` +
		`max by (TS) (last_over_time(vdcm_cc_error_per_ts_sum_total{vdcm_id="v-1",source="svc",TS=~"233\\.1\\.1\\.1:5000"}[60s]))`
	if got != want {
		t.Errorf("raw events:\n got %s\nwant %s", got, want)
	}
	got = metric(t, "input.pcr_resets").Expr("v-1", joinMatchers(JoinTS, []Entity{e1}), step, false)
	want = `last_over_time(vdcm_pcr_reset_count_total{vdcm_id="v-1",source="svc",TS=~"233\\.1\\.1\\.1:5000"}[60s])`
	if got != want {
		t.Errorf("events:\n got %s\nwant %s", got, want)
	}
	// A flow stays a rate.
	got = metric(t, "srt.packets").Expr("v-1", joinMatchers(JoinTS, []Entity{e2}), 5*time.Minute, false)
	want = `sum by (TS,direction,srt_config,client_id,client_ip) (rate(vdcm_srt_packets_sum_total{vdcm_id="v-1",source="svc",TS=~":25005"}[300s]))`
	if got != want {
		t.Errorf("counter:\n got %s\nwant %s", got, want)
	}
	got = metric(t, "srt.retransmit_rate").Expr("v-1", joinMatchers(JoinTS, []Entity{e2}), step, false)
	want = `sum by (TS,direction,srt_config) (rate(vdcm_srt_packets_retransmitted_sum_total{vdcm_id="v-1",source="svc",TS=~":25005"}[60s])) / ` +
		`(sum by (TS,direction,srt_config) (rate(vdcm_srt_packets_sum_total{vdcm_id="v-1",source="svc",TS=~":25005"}[60s])) > 0)`
	if got != want {
		t.Errorf("ratio:\n got %s\nwant %s", got, want)
	}
	got = metric(t, "status.svc").Expr("v-1", joinMatchers(JoinTSService, []Entity{e1, e2}), step, false)
	if !strings.Contains(got, `max_over_time(vdcm_service_status_gauge{vdcm_id="v-1",source="svc",TS=~"233\\.1\\.1\\.1:5000|:25005",service_id=~"1|2"}[45s])`) ||
		!strings.HasPrefix(got, "max by (TS,service_id,type,direction) (") {
		t.Errorf("status: %s", got)
	}
	got = metric(t, "host.cpu").Expr("v-1", nil, step, false)
	want = `sum by (mode) (rate(node_cpu_seconds_total{vdcm_id="v-1",source="host"}[120s]))`
	if got != want {
		t.Errorf("host:\n got %s\nwant %s", got, want)
	}
	// CPU as the Grafana CPU Load reads it: busy is "not idle", the denominator keeps every mode, the core count is the
	// stored count gauge, and the percentage is the ratio times 100.
	const hostSel = `{vdcm_id="v-1",source="host"`
	for _, c := range []struct{ key, want string }{
		{"host.cpu_busy", `sum by () (rate(node_cpu_seconds_total` + hostSel + `,mode!="idle"}[120s]))`},
		{"host.cpu_active", `sum by (mode) (rate(node_cpu_seconds_total` + hostSel + `,mode!="idle"}[120s]))`},
		// The core count is the reducer's gauge: node_cpu_seconds_total is stored summed over cpu, with no cpu label to count.
		{"host.cpu_cores", `max by () (max_over_time(vdcm_host_cpu_count` + hostSel + `}[90s]))`},
		{"host.load_cores", `max by () (max_over_time(vdcm_host_cpu_count` + hostSel + `}[90s]))`},
		{"host.cpu_util", `(sum by () (rate(node_cpu_seconds_total` + hostSel + `,mode!="idle"}[120s])) / (sum by () (rate(node_cpu_seconds_total` + hostSel + `}[120s])) > 0)) * 100`},
	} {
		if got := metric(t, c.key).Expr("v-1", nil, step, false); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.key, got, c.want)
		}
	}
	got = metric(t, "packager.origin_tx_failures").Expr("v-1", joinMatchers(JoinGroup, []Entity{{Group: `my"pkg`}}), step, false)
	if !strings.Contains(got, `group_id=~"my\"pkg"`) || !strings.Contains(got, `type="txFailures"`) {
		t.Errorf("packager: %s", got)
	}
}

// TestGoldenExpressions pins the expression of the rows whose presentation was decided against the Grafana
// panels: events, scale, min/max reductions, fixed matchers and the labels that name a connection. A change here is a
// change of what the charts show.
func TestGoldenExpressions(t *testing.T) {
	step := 30 * time.Second
	src := []Entity{{MetricTS: ":25005", ServiceID: "2", Kind: "source"}}
	out := []Entity{{MetricTS: ":26001", Kind: "output_ts"}}
	svc := []Entity{{MetricTS: "235.1.1.1:50000", ServiceID: "1", Kind: "output_service"}}
	pkg := []Entity{{Group: "pk1", Kind: "packager"}}
	const sel = `{vdcm_id="v-1",source="svc",TS=~":25005"}`
	const selOut = `{vdcm_id="v-1",source="svc",TS=~":26001"}`
	cases := []struct {
		key  string
		join []Entity
		raw  bool
		want string
	}{
		// SRT: loss, belated, dropped, retransmitted are events (the per-step delta of Grafana); the lost rate gauge is a line.
		{"srt.lost", src, false, `last_over_time(vdcm_srt_packets_lost_sum_total` + sel + `[60s])`},
		{"srt.belated", src, false, `last_over_time(vdcm_srt_packets_belated_sum_total` + sel + `[60s])`},
		{"srt.dropped", src, false, `last_over_time(vdcm_srt_packets_dropped_sum_total` + sel + `[60s])`},
		{"srt.retransmitted", out, false, `last_over_time(vdcm_srt_packets_retransmitted_sum_total` + selOut + `[60s])`},
		{"srt.dropped_err_secs", src, false, `last_over_time(vdcm_srt_packets_dropped_err_secs_total` + sel + `[60s])`},
		{"srt.loss_rate", out, false, `avg by (TS,direction,srt_config,client_id,client_ip) (avg_over_time(vdcm_srt_packets_lost_rate_gauge` + selOut + `[45s]))`},
		{"srt.packets", out, false, `sum by (TS,direction,srt_config,client_id,client_ip) (rate(vdcm_srt_packets_sum_total` + selOut + `[60s]))`},
		{"srt.fec", out, false, `sum by (TS,direction,srt_config,client_id,client_ip) (rate(vdcm_srt_packets_fec_total` + selOut + `[60s]))`},
		{"srt.buffer_level", src, false, `avg by (TS,direction,srt_config,client_id,client_ip) (avg_over_time(vdcm_srt_buffer_lvl_gauge` + sel + `[45s]))`},
		// SRT uptime: the device counts milliseconds, the catalogue serves seconds.
		{"srt.uptime", out, false, `(max by (TS,direction,srt_config,client_id,client_ip) (max_over_time(vdcm_srt_uptime_total` + selOut + `[45s]))) * 0.001`},
		// A raw counter is never scaled.
		{"srt.packets", out, true, `max by (TS,direction,srt_config,client_id,client_ip) (last_over_time(vdcm_srt_packets_sum_total` + selOut + `[60s]))`},
		{"packager.origin_tx_successes", pkg, true, `max by (group_id,format,DestinationURL) (last_over_time(origin_connect_count_total{vdcm_id="v-1",source="svc",group_id=~"pk1",type="txSuccesses"}[60s]))`},
		// RIST and Zixi.
		{"rist.packets", out, false, `sum by (TS,direction,rist_config,client_id,client_name) (rate(vdcm_rist_packets_sum_total` + selOut + `[60s]))`},
		{"rist.dropped", src, false, `last_over_time(vdcm_rist_packets_dropped_sum_total` + sel + `[60s])`},
		{"zixi.arq_packets", out, false, `last_over_time(vdcm_zixi_arq_packets_sum_total` + selOut + `[60s])`},
		{"zixi.not_recovered", src, false, `last_over_time(vdcm_zixi_not_recovered_packets_sum_total` + sel + `[60s])`},
		{"zixi.up_time", out, false, `max by (TS,direction) (max_over_time(vdcm_zixi_connection_up_time_sum_total` + selOut + `[45s]))`},
		// RTP/FEC and TS output.
		{"fec.missing_pre", src, false, `last_over_time(vdcm_fec_missing_packets_pre_sum_total` + sel + `[60s])`},
		{"output.dropped_packets", out, false, `last_over_time(vdcm_ts_out_dropped_packets_sum_total` + selOut + `[60s])`},
		// De-jitter: the four statistics, / 1000 (a multiplication by 0.001).
		{"input.dejitter_beta", src, false, `(avg by (TS) (avg_over_time(vdcm_dejitter_stats{vdcm_id="v-1",source="svc",TS=~":25005",type="beta"}[45s]))) * 0.001`},
		{"input.dejitter_gamma", src, false, `(avg by (TS) (avg_over_time(vdcm_dejitter_stats{vdcm_id="v-1",source="svc",TS=~":25005",type="gamma"}[45s]))) * 0.001`},
		{"input.dejitter_driftadj", src, false, `(avg by (TS) (avg_over_time(vdcm_dejitter_stats{vdcm_id="v-1",source="svc",TS=~":25005",type="driftadj"}[45s]))) * 0.001`},
		{"input.dejitter_minerr", src, false, `(avg by (TS) (avg_over_time(vdcm_dejitter_stats{vdcm_id="v-1",source="svc",TS=~":25005",type="minerr"}[45s]))) * 0.001`},
		// Packager: successes per minute (x60), PCR delta min/max/avg by ref.
		{"packager.origin_tx_successes", pkg, false, `(sum by (group_id,format,DestinationURL) (rate(origin_connect_count_total{vdcm_id="v-1",source="svc",group_id=~"pk1",type="txSuccesses"}[60s]))) * 60`},
		{"packager.origin_tx_failures", pkg, false, `last_over_time(origin_connect_count_total{vdcm_id="v-1",source="svc",group_id=~"pk1",type="txFailures"}[60s])`},
		{"packager.pcr_delta_min", pkg, false, `min by (group_id,ref) (min_over_time(vdcm_packager_pcr_delta_gauge{vdcm_id="v-1",source="svc",group_id=~"pk1",type="min_pcr_delta"}[45s]))`},
		{"packager.pcr_delta_max", pkg, false, `max by (group_id,ref) (max_over_time(vdcm_packager_pcr_delta_gauge{vdcm_id="v-1",source="svc",group_id=~"pk1",type="max_pcr_delta"}[45s]))`},
		{"packager.pcr_delta_avg", pkg, false, `avg by (group_id,ref) (avg_over_time(vdcm_packager_pcr_delta_gauge{vdcm_id="v-1",source="svc",group_id=~"pk1",type="avg_pcr_delta"}[45s]))`},
		// ABR2TS and the scrambled flag of an output service.
		{"abr2ts.rtt_min", src, false, `min by (TS) (min_over_time(vdcm_abr2ts_rtt_min` + sel + `[45s]))`},
		{"abr2ts.download_rate_low", src, false, `last_over_time(vdcm_abr2ts_download_rate_low_errors_sum_total` + sel + `[60s])`},
		{"output.scrambled", svc, false, `max by (TS,service_id,type,direction) (max_over_time(vdcm_service_status_gauge{vdcm_id="v-1",source="svc",TS=~"235\\.1\\.1\\.1:50000",service_id=~"1",type="Output_Svc_Scrambled"}[45s]))`},
		// Host: bit rates are bits (x8), NIC counters events, CPU time of a process in cores, the packager process by fixed name.
		{"host.net_rx", nil, false, `(sum by (device) (rate(node_network_receive_bytes_total{vdcm_id="v-1",source="host"}[120s]))) * 8`},
		{"host.net_rx_drops", nil, false, `last_over_time(node_network_receive_drop_total{vdcm_id="v-1",source="host"}[120s])`},
		{"host.nic_rx_discards", nil, false, `last_over_time(node_vn_nic_rx_discards_phy{vdcm_id="v-1",source="host"}[120s])`},
		{"process.cpu_user", nil, false, `(sum by (process_name) (rate(node_vn_processes_cpu_usertime{vdcm_id="v-1",source="host"}[120s]))) * 0.001`},
		{"process.packager_rss", nil, false, `avg by (process_name) (avg_over_time(node_vn_processes_mem_rss{vdcm_id="v-1",source="host",process_name="proc_DCM_PACKAGER"}[90s]))`},
		// The encoding load limiter (Grafana "Codec Statistics"): raw gauges per usertag, in the entity form of the
		// service tab and in the vDCM form (every processing service of the vDCM) of the vDCM tab and the health tile.
		{"codec.throttle", nil, false, `avg by (usertag) (avg_over_time(vdcm_mfp_throttle{vdcm_id="v-1",source="svc"}[45s]))`},
		{"codec.normalised_throttle", nil, false, `avg by (usertag) (avg_over_time(vdcm_mfp_normallized_throttle{vdcm_id="v-1",source="svc"}[45s]))`},
		{"codec.lt_delay", nil, false, `avg by (usertag) (avg_over_time(vdcm_mfp_ltdelay{vdcm_id="v-1",source="svc"}[45s]))`},
		{"processing.throttle", []Entity{{Usertag: "ULTRA Champions League#1", Kind: "processing_service"}}, false, `avg by (usertag) (avg_over_time(vdcm_mfp_throttle{vdcm_id="v-1",source="svc",usertag=~"ULTRA Champions League#1"}[45s]))`},
		{"app.xgress_load_min", nil, false, `min by (pooltype) (min_over_time(vdcm_thread_pool_stats{vdcm_id="v-1",source="svc",type="MinLoad"}[45s]))`},
		{"app.packager_encryption_start_delay", nil, false, `max by () (max_over_time(vdcm_packager_max_encryption_start_delay_gauge{vdcm_id="v-1",source="svc"}[45s]))`},
	}
	for _, c := range cases {
		m := metric(t, c.key)
		got := m.Expr("v-1", joinMatchers(m.Join, c.join), step, c.raw)
		if got != c.want {
			t.Errorf("%s raw=%v:\n got %s\nwant %s", c.key, c.raw, got, c.want)
		}
	}
}

// TestEveryRowIsWellFormed holds each catalogue row to the rules of its kind: a unit from the known set, events
// named by what they count, a scale only where it means something, an expression that is balanced and carries the
// scale exactly once.
func TestEveryRowIsWellFormed(t *testing.T) {
	known := map[string]bool{"": true, "bit/s": true, "bytes": true, "bytes/s": true, "%": true, "ratio": true, "s": true, "ms": true, "us": true,
		"C": true, "ppm": true, "cores": true, "clients": true, "members": true, "processes": true, "packets/s": true, "frames/s": true,
		"lines/s": true, "transfers/min": true, "transmissions/min": true}
	step := 30 * time.Second
	for _, m := range Default().Metrics() {
		switch {
		case m.Events():
			if m.Unit == "" || strings.HasSuffix(m.Unit, "/s") || known[m.Unit] {
				t.Errorf("%s: an events row names what it counts, not %q", m.Key, m.Unit)
			}
			if m.Scale != 0 {
				t.Errorf("%s: events are not scaled", m.Key)
			}
		default:
			if !known[m.Unit] {
				t.Errorf("%s: unit %q is not one of the known units (the UI shows an unknown unit as plain text with k/M prefixes; ladders for s, ms, us, bit/s, bytes ... are in web/src/features/metrics/units.ts); add it here if it is intended", m.Key, m.Unit)
			}
		}
		if m.Kind == KindCounter && !m.Events() && m.Unit == "" {
			t.Errorf("%s: a rate needs a unit", m.Key)
		}
		if m.Kind == KindRatio && (m.Unit == "ratio") != (m.Scale == 0) {
			t.Errorf("%s: a ratio is either unscaled in the unit ratio or scaled into a named unit (%% for x 100)", m.Key)
		}
		if m.Scale != 0 && (m.Scale <= 0 || m.Scale == 1) {
			t.Errorf("%s: scale %v does nothing or is invalid", m.Key, m.Scale)
		}
		if m.Agg != "" && m.Kind != KindGauge {
			t.Errorf("%s: agg applies to gauges", m.Key)
		}
		if strings.TrimSpace(m.Title) == "" {
			t.Errorf("%s: no title", m.Key)
		}
		var join []Entity
		switch m.Join {
		case JoinTS:
			join = []Entity{{MetricTS: ":1"}}
		case JoinTSService:
			join = []Entity{{MetricTS: ":1", ServiceID: "1"}}
		case JoinUsertag:
			join = []Entity{{Usertag: "u"}}
		case JoinGroup:
			join = []Entity{{Group: "g"}}
		}
		for _, raw := range []bool{false, true} {
			e := m.Expr("v-1", joinMatchers(m.Join, join), step, raw)
			if strings.Count(e, "(") != strings.Count(e, ")") || strings.Count(e, "{") != strings.Count(e, "}") {
				t.Errorf("%s: unbalanced %s", m.Key, e)
			}
			if !strings.Contains(e, m.Family) {
				t.Errorf("%s: %s does not name the family", m.Key, e)
			}
			scaled := strings.Contains(e, ") * ")
			want := m.Scale != 0 && m.Scale != 1 && !(raw && m.Kind == KindCounter) && !m.Events() // raw serves a counter as it is; a gauge is the same either way
			if scaled != want {
				t.Errorf("%s raw=%v: scale applied=%v, want %v: %s", m.Key, raw, scaled, want, e)
			}
		}
		for k, v := range m.Match {
			if !strings.Contains(m.Expr("v-1", nil, step, false), k+"="+quote(v)) {
				t.Errorf("%s: matcher %s=%s is not in the expression", m.Key, k, v)
			}
		}
		for k, v := range m.MatchNot {
			if !strings.Contains(m.Expr("v-1", nil, step, false), k+"!="+quote(v)) {
				t.Errorf("%s: exclusion %s!=%s is not in the expression", m.Key, k, v)
			}
		}
	}
}

func TestCatalogueScaleUnitAndMode(t *testing.T) {
	const tmpl = `groups:
  - key: g
    kinds: [source]
    join: ts
    source: svc
    metrics:
      - {key: a, ROW}
`
	ok := func(row string) error { _, err := Parse([]byte(strings.Replace(tmpl, "ROW", row, 1))); return err }
	for name, row := range map[string]string{
		"scaled gauge":     `family: f, kind: gauge, unit: ppm, scale: 0.001`,
		"scaled rate":      `family: f, kind: counter, unit: transfers/min, scale: 60`,
		"min gauge":        `family: f, kind: gauge, unit: ms, agg: min`,
		"events with unit": `family: f, kind: counter, mode: events, unit: lost packets`,
		"rate with a unit": `family: f, kind: counter, unit: packets/s`,
		"unscaled gauge":   `family: f, kind: gauge`,
		"explicit scale 1": `family: f, kind: gauge, unit: ms, scale: 1`,
		"a fraction scale": `family: f, kind: gauge, unit: s, scale: 0.000001`,
		"scaled ratio":     `family: f, denominator: g, kind: ratio, unit: "%", scale: 100`,
		"exclusion":        `family: f, kind: counter, unit: cores, match_not: {mode: idle}`,
		"match and not":    `family: f, kind: gauge, match: {type: a}, match_not: {mode: idle}`,
	} {
		if err := ok(row); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, row := range map[string]string{
		"negative scale":        `family: f, kind: gauge, unit: ms, scale: -1`,
		"nan scale":             `family: f, kind: gauge, unit: ms, scale: .nan`,
		"infinite scale":        `family: f, kind: gauge, unit: ms, scale: .inf`,
		"scale on events":       `family: f, kind: counter, mode: events, unit: things, scale: 60`,
		"scale on a ratio":      `family: f, denominator: g, kind: ratio, unit: ratio, scale: 100`,
		"label twice":           `family: f, kind: gauge, match: {mode: idle}, match_not: {mode: idle}`,
		"exclusion injection":   `family: f, kind: gauge, match_not: {'a"b': x}`,
		"scale without a unit":  `family: f, kind: gauge, scale: 0.001`,
		"rate without a unit":   `family: f, kind: counter`,
		"events as a rate":      `family: f, kind: counter, mode: events, unit: things/s`,
		"events without a unit": `family: f, kind: counter, mode: events`,
		"agg sum":               `family: f, kind: gauge, agg: sum`,
		"mode on a gauge":       `family: f, kind: gauge, mode: events, unit: x`,
		"unknown mode":          `family: f, kind: counter, mode: delta, unit: x`,
	} {
		if err := ok(row); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The scale never comes from a request: the Request type has no such field and the expression holds only a
	// number formatted from the catalogue.
	m := metric(t, "packager.origin_tx_successes")
	if m.Factor() != 60 || !strings.HasSuffix(m.Expr("v", nil, time.Minute, false), ") * 60") {
		t.Fatalf("%v %s", m.Factor(), m.Expr("v", nil, time.Minute, false))
	}
	if metric(t, "input.ts_bitrate").Factor() != 1 {
		t.Fatal("an unscaled row has factor 1")
	}
}

func TestSeriesLabelsNameTheConnection(t *testing.T) {
	// The labels the UI names a connection from reach the series: direction, srt_config, client_id, client_ip (SRT),
	// client_name (RIST), pid, type, ref.
	want := map[string][]string{
		"srt.rtt": {"direction", "srt_config", "client_id", "client_ip"}, "srt.bitrate": {"direction", "srt_config", "client_id", "client_ip"},
		"srt.loss_rate": {"direction", "srt_config", "client_id", "client_ip"}, "srt.dropped": {"direction", "srt_config", "client_id", "client_ip"},
		"srt.lost": {"direction", "srt_config"}, "srt.retransmitted": {"direction", "srt_config"},
		"rist.rtt": {"direction", "rist_config", "client_id", "client_name"}, "rist.retransmitted": {"direction", "rist_config", "client_id", "client_name"},
		"rist.dropped": {"direction", "rist_config", "client_id", "client_name"},
		"zixi.lost":    {"direction"}, "input.cc_errors": {"pid"}, "fec.missing_pre": {"type"}, "packager.pcr_delta_min": {"ref"},
	}
	for k, labels := range want {
		if m := metric(t, k); !slices.Equal(m.Labels, labels) {
			t.Errorf("%s labels %v, want %v", k, m.Labels, labels)
		}
	}
	// And through a query: an output SRT series arrives with client_ip, a RIST one with client_name.
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{rng: func(q string) ([]tsdb.Series, error) {
		return []tsdb.Series{ser(map[string]string{"TS": "235.1.1.1:50000", "direction": "output", "srt_config": "listener :3700", "client_id": "1", "client_ip": "192.0.2.107",
			"client_name": "probe", "Addr": "x", "DstPort": "3700"}, 5)}, nil
	}}
	resp, err := newSvc(st, inv).Query(context.Background(), Request{Subject: Subject{EntityID: entOut}, Metrics: []string{"srt.rtt", "rist.rtt"}})
	if err != nil || len(resp.Series) != 2 {
		t.Fatalf("%+v %v", resp, err)
	}
	for _, se := range resp.Series {
		switch se.Metric {
		case "srt.rtt":
			if se.Labels["client_ip"] != "192.0.2.107" || se.Labels["direction"] != "output" || se.Labels["srt_config"] != "listener :3700" || se.Labels["client_name"] != "" || se.Labels["Addr"] != "" {
				t.Errorf("%+v", se.Labels)
			}
		case "rist.rtt":
			if se.Labels["client_name"] != "probe" || se.Labels["client_ip"] != "" || se.Labels["direction"] != "output" {
				t.Errorf("%+v", se.Labels)
			}
		}
	}
}

func TestWindowPlanning(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 7, 0, time.UTC)
	s := &Service{Clock: clock.NewFake(now)}
	tp := func(t time.Time) *time.Time { return &t }

	_, _, step, err := s.window(Request{})
	if err != nil || step != 15*time.Second { // 1 h / 600 points = 6 s, raised to the minimum
		t.Fatalf("default: %v %v", step, err)
	}
	start, end, step, err := s.window(Request{From: tp(now.Add(-24 * time.Hour)), To: tp(now)})
	if err != nil || step != 5*time.Minute { // 24 h / 600 = 144 s -> 5 min
		t.Fatalf("24h: %v %v", step, err)
	}
	if start.Unix()%300 != 0 || end.Unix()%300 != 0 || end.After(now) {
		t.Fatalf("not aligned: %v %v", start, end)
	}
	_, _, step, _ = s.window(Request{From: tp(now.Add(-24 * time.Hour)), To: tp(now), MaxPoints: 100000})
	if step != 1*time.Minute { // clamped to 2000 points: 43 s -> 1 min
		t.Fatalf("max points: %v", step)
	}
	_, _, step, _ = s.window(Request{From: tp(now.Add(-time.Hour)), To: tp(now), StepSeconds: 3})
	if step != 15*time.Second {
		t.Fatalf("min step: %v", step)
	}
	_, _, step, _ = s.window(Request{From: tp(now.Add(-30 * 24 * time.Hour)), To: tp(now), StepSeconds: 15})
	if step <= 15*time.Second || (30*24*time.Hour)/step > hardMaxSteps {
		t.Fatalf("hard cap: %v", step)
	}
	for name, r := range map[string]Request{
		"reversed": {From: tp(now), To: tp(now.Add(-time.Hour))},
		"too long": {From: tp(now.Add(-32 * 24 * time.Hour)), To: tp(now)},
		"empty":    {From: tp(now), To: tp(now)},
	} {
		if _, _, _, err := s.window(r); err == nil {
			t.Errorf("%s accepted", name)
		} else {
			var re *RequestError
			if !errors.As(err, &re) {
				t.Errorf("%s: %T", name, err)
			}
		}
	}
}

// ---- fakes ----------------------------------------------------------------

const (
	vdcmA   = "11111111-1111-1111-1111-111111111111"
	vdcmB   = "22222222-2222-2222-2222-222222222222"
	svc1    = "aaaaaaaa-0000-0000-0000-000000000001"
	entSrc1 = "eeeeeeee-0000-0000-0000-000000000001"
	entSrc2 = "eeeeeeee-0000-0000-0000-000000000002"
	entOut  = "eeeeeeee-0000-0000-0000-000000000003"
	entSvc  = "eeeeeeee-0000-0000-0000-000000000004"
)

type fakeInv struct {
	ents  []Entity
	incs  []Annotation
	svcID string
	last  Subject
}

func (f *fakeInv) Entity(_ context.Context, id string) (Entity, error) {
	for _, e := range f.ents {
		if e.ID == id {
			return e, nil
		}
	}
	return Entity{}, ErrNotFound
}
func (f *fakeInv) ServiceEntities(_ context.Context, id string) ([]Entity, string, error) {
	if id != f.svcID {
		return nil, "", ErrNotFound
	}
	return f.ents, "Channel 1", nil
}
func (f *fakeInv) VDCM(_ context.Context, id string) (VDCM, error) {
	if id == vdcmA {
		return VDCM{ID: id, Name: "gw-1"}, nil
	}
	return VDCM{}, ErrNotFound
}
func (f *fakeInv) Incidents(_ context.Context, s Subject, _, _ time.Time, _ int) ([]Annotation, error) {
	f.last = s
	return f.incs, nil
}

type call struct {
	q          string
	start, end time.Time
	step       time.Duration
}

type fakeStore struct {
	mu    sync.Mutex
	calls []call
	// range handles a query_range; instant an instant query.
	rng     func(q string) ([]tsdb.Series, error)
	instant func(q string) ([]tsdb.Sample, error)
}

func (f *fakeStore) QueryRange(_ context.Context, q string, start, end time.Time, step time.Duration) ([]tsdb.Series, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call{q, start, end, step})
	f.mu.Unlock()
	return f.rng(q)
}
func (f *fakeStore) Query(_ context.Context, q string, _ time.Time) ([]tsdb.Sample, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call{q: q})
	f.mu.Unlock()
	return f.instant(q)
}

func testEnts() []Entity {
	return []Entity{
		{ID: entSrc1, VDCMID: vdcmA, VDCMName: "gw-1", Kind: "source", Label: "UDP 233.1.1.1:5000", MetricTS: "233.1.1.1:5000"},
		{ID: entSrc2, VDCMID: vdcmA, VDCMName: "gw-1", Kind: "source", Label: "SRT :25005", Protocol: "SRT", MetricTS: ":25005"},
		{ID: entSvc, VDCMID: vdcmA, VDCMName: "gw-1", Kind: "output_service", Label: "Channel 1", MetricTS: "235.1.1.1:50000", ServiceID: "1"},
		{ID: entOut, VDCMID: vdcmA, VDCMName: "gw-1", Kind: "output_ts", Label: "UDP", MetricTS: "235.1.1.1:50000"},
	}
}

func newSvc(st *fakeStore, inv *fakeInv) *Service {
	return &Service{Inv: inv, Store: st, Clock: clock.NewFake(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)), Limits: Limits{}}
}

func ser(labels map[string]string, vals ...float64) tsdb.Series {
	s := tsdb.Series{Labels: labels}
	for i, v := range vals {
		s.Points = append(s.Points, tsdb.Point{T: 1000 + int64(i)*15, V: v})
	}
	return s
}

func TestQueryServiceSubject(t *testing.T) {
	inv := &fakeInv{ents: testEnts(), svcID: svc1, incs: []Annotation{{IncidentID: "i-1", Severity: "major", Title: "TS loss", State: "open", From: time.Unix(1000, 0)}}}
	st := &fakeStore{rng: func(q string) ([]tsdb.Series, error) {
		switch {
		case strings.Contains(q, "vdcm_ts_in_bitrate_gauge"):
			return []tsdb.Series{ // out of order on purpose
				ser(map[string]string{"TS": ":25005"}, 2e7, math.NaN()),
				ser(map[string]string{"TS": "233.1.1.1:5000"}, 1e7, 1.1e7),
				ser(map[string]string{"TS": "9.9.9.9:1"}, 5), // not ours: dropped
			}, nil
		case strings.Contains(q, "vdcm_srt_rtt_gauge"):
			return []tsdb.Series{ser(map[string]string{"TS": ":25005", "client_id": "0", "srt_config": "caller 10.0.0.1:34001", "direction": "input"}, 0.2)}, nil
		}
		return nil, nil
	}}
	s := newSvc(st, inv)
	resp, err := s.Query(context.Background(), Request{Subject: Subject{ServiceID: svc1}, Metrics: []string{"input.ts_bitrate", "srt.rtt", "output.svc_bitrate", "host.cpu"}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Partial {
		t.Fatalf("partial: %v", resp.Warnings)
	}
	if len(resp.Series) != 3 {
		t.Fatalf("%d series: %+v", len(resp.Series), resp.Series)
	}
	// Entity order (inventory order), not store order; labels trimmed to the catalogue's.
	a, b, c := resp.Series[0], resp.Series[1], resp.Series[2]
	if a.Entity.ID != entSrc1 || a.Metric != "input.ts_bitrate" || a.Unit != "bit/s" || a.Kind != "gauge" || len(a.Labels) != 0 {
		t.Fatalf("%+v", a)
	}
	if b.Entity.ID != entSrc2 || b.Entity.Label != "SRT :25005" {
		t.Fatalf("%+v", b)
	}
	if c.Metric != "srt.rtt" || c.Labels["client_id"] != "0" || c.Labels["srt_config"] != "caller 10.0.0.1:34001" || c.Entity.ID != entSrc2 {
		t.Fatalf("%+v", c)
	}
	// host.cpu is for a vDCM; output.svc_bitrate found nothing in the store: only the first is a warning.
	if len(resp.Warnings) != 1 || !strings.Contains(resp.Warnings[0], "host.cpu") {
		t.Fatalf("%v", resp.Warnings)
	}
	if resp.Step != 15 || len(resp.Annotations) != 1 || resp.Annotations[0].IncidentID != "i-1" || inv.last.ServiceID != svc1 {
		t.Fatalf("%+v %+v", resp, inv.last)
	}
	// NaN serialises as null.
	js, _ := json.Marshal(a.Points)
	if string(js) != `[[1000,1e+07],[1015,1.1e+07]]` {
		t.Fatalf("%s", js)
	}
	js, _ = json.Marshal(resp.Series[1].Points)
	if string(js) != `[[1000,2e+07],[1015,null]]` {
		t.Fatalf("%s", js)
	}
	// One store query per metric: both sources in one expression.
	if len(st.calls) != 3 {
		t.Fatalf("%d store calls", len(st.calls))
	}
	for _, c := range st.calls {
		if strings.Contains(c.q, "ts_in_bitrate") && !strings.Contains(c.q, `TS=~"233\\.1\\.1\\.1:5000|:25005"`) {
			t.Fatalf("%s", c.q)
		}
	}
}

func TestQueryEntityAndVDCMSubjects(t *testing.T) {
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{rng: func(q string) ([]tsdb.Series, error) {
		if strings.Contains(q, "node_cpu_seconds_total") {
			return []tsdb.Series{ser(map[string]string{"mode": "user"}, 0.5), ser(map[string]string{"mode": "idle"}, 20)}, nil
		}
		return []tsdb.Series{ser(map[string]string{"TS": "235.1.1.1:50000", "service_id": "1"}, 1e7)}, nil
	}}
	s := newSvc(st, inv)
	r, err := s.Query(context.Background(), Request{Subject: Subject{EntityID: entSvc}, Metrics: []string{"output.svc_bitrate"}})
	if err != nil || len(r.Series) != 1 || r.Series[0].Entity.ID != entSvc {
		t.Fatalf("%+v %v", r, err)
	}
	if !strings.Contains(st.calls[0].q, `service_id=~"1"`) {
		t.Fatal(st.calls[0].q)
	}
	r, err = s.Query(context.Background(), Request{Subject: Subject{VDCMID: vdcmA}, Metrics: []string{"host.cpu", "input.ts_bitrate"}, Raw: true})
	if err != nil || len(r.Series) != 2 || r.Series[0].VDCM.Name != "gw-1" || r.Series[0].Entity != nil || r.Series[0].Kind != "counter" {
		t.Fatalf("%+v %v", r, err)
	}
	if r.Series[0].Labels["mode"] != "idle" || len(r.Warnings) != 1 {
		t.Fatalf("%+v", r)
	}
}

// The vDCM tab and the health tile ask for the load limiter of every processing service of a vDCM at once: one series
// per usertag, named by the usertag label, on the vDCM subject.
func TestQueryVDCMCodecSeriesCarryUsertag(t *testing.T) {
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{rng: func(q string) ([]tsdb.Series, error) {
		return []tsdb.Series{
			ser(map[string]string{"usertag": "ULTRA Champions League", "host_id": "CX vDCM-xCoder-03", "vdcm_id": vdcmA}, 10),
			ser(map[string]string{"usertag": "ULTRA Champions League#1", "host_id": "CX vDCM-xCoder-03", "vdcm_id": vdcmA}, 24),
		}, nil
	}}
	s := newSvc(st, inv)
	r, err := s.Query(context.Background(), Request{Subject: Subject{VDCMID: vdcmA}, Metrics: []string{"codec.throttle", "codec.normalised_throttle", "codec.lt_delay"}})
	if err != nil || len(r.Series) != 6 || len(r.Warnings) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, se := range r.Series {
		if se.VDCM == nil || se.VDCM.ID != vdcmA || se.Entity != nil || se.Labels["usertag"] == "" || se.Kind != "gauge" {
			t.Fatalf("%+v", se)
		}
		if _, leaked := se.Labels["host_id"]; leaked {
			t.Fatalf("device labels are not returned: %+v", se.Labels)
		}
	}
	if r.Series[0].Metric != "codec.throttle" || r.Series[0].Unit != "%" || r.Series[4].Metric != "codec.lt_delay" || r.Series[4].Unit != "s" {
		t.Fatalf("%+v", r.Series)
	}
	if !strings.Contains(st.calls[0].q, `vdcm_id="`+vdcmA+`"`) || strings.Contains(st.calls[0].q, "usertag=~") {
		t.Fatal(st.calls[0].q)
	}
}

func TestQueryRefusesBadInput(t *testing.T) {
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{rng: func(string) ([]tsdb.Series, error) { t.Error("the store must not be asked"); return nil, nil }}
	s := newSvc(st, inv)
	cases := map[string]Request{
		"no subject":     {Metrics: []string{"input.ts_bitrate"}},
		"bad id":         {Subject: Subject{EntityID: `x"} or vector(1)`}, Metrics: []string{"input.ts_bitrate"}},
		"mixed":          {Subject: Subject{VDCMID: vdcmA, ServiceID: svc1}, Metrics: []string{"host.cpu"}},
		"no metrics":     {Subject: Subject{ServiceID: svc1}},
		"unknown metric": {Subject: Subject{ServiceID: svc1}, Metrics: []string{"input.ts_bitrate", `vdcm_ts_in_bitrate_gauge{}`, "up"}},
		"too many":       {Subject: Subject{ServiceID: svc1}, Metrics: make([]string, 41)},
	}
	for name, r := range cases {
		_, err := s.Query(context.Background(), r)
		var re *RequestError
		if !errors.As(err, &re) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.Query(context.Background(), Request{Subject: Subject{ServiceID: "bbbbbbbb-0000-0000-0000-000000000001"}, Metrics: []string{"input.ts_bitrate"}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown service: %v", err)
	}
	if _, err := s.Query(context.Background(), Request{Subject: Subject{ServiceID: svc1, EntityID: "eeeeeeee-0000-0000-0000-0000000000ff"}, Metrics: []string{"input.ts_bitrate"}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("entity outside the service: %v", err)
	}
}

func TestStoreFailureIsPartialNotAnError(t *testing.T) {
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{rng: func(q string) ([]tsdb.Series, error) {
		if strings.Contains(q, "srt_rtt") {
			return nil, fmt.Errorf("%w: dial tcp 10.1.2.3:8428: refused", tsdb.ErrUnavailable)
		}
		return []tsdb.Series{ser(map[string]string{"TS": ":25005"}, 1)}, nil
	}}
	s := newSvc(st, inv)
	r, err := s.Query(context.Background(), Request{Subject: Subject{ServiceID: svc1}, Metrics: []string{"input.ts_bitrate", "srt.rtt"}})
	if err != nil || !r.Partial || len(r.Series) != 1 || len(r.Warnings) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if strings.Contains(r.Warnings[0], "10.1.2.3") || !strings.Contains(r.Warnings[0], "srt.rtt") {
		t.Fatalf("the warning must name the metric and hide the address: %v", r.Warnings)
	}
	s.Store = nil
	r, err = s.Query(context.Background(), Request{Subject: Subject{ServiceID: svc1}, Metrics: []string{"input.ts_bitrate"}})
	if err != nil || !r.Partial || len(r.Series) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestSeriesLimit(t *testing.T) {
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{rng: func(q string) ([]tsdb.Series, error) {
		var out []tsdb.Series
		for i := 0; i < 10; i++ {
			out = append(out, ser(map[string]string{"TS": ":25005", "client_id": fmt.Sprint(i)}, 1))
		}
		return out, nil
	}}
	s := newSvc(st, inv)
	s.Limits.MaxSeries = 4
	r, err := s.Query(context.Background(), Request{Subject: Subject{ServiceID: svc1}, Metrics: []string{"srt.rtt"}})
	if err != nil || len(r.Series) != 4 || !r.Partial || len(r.Warnings) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestCatalogues(t *testing.T) {
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{instant: func(q string) ([]tsdb.Sample, error) {
		l := func(name string, kv ...string) tsdb.Sample {
			m := map[string]string{"__name__": name}
			for i := 0; i < len(kv); i += 2 {
				m[kv[i]] = kv[i+1]
			}
			return tsdb.Sample{Labels: m}
		}
		switch {
		case strings.Contains(q, "service_id"):
			return []tsdb.Sample{l("vdcm_svc_out_bitrate_gauge", "TS", "235.1.1.1:50000", "service_id", "1")}, nil
		case strings.Contains(q, "by (__name__,TS)"):
			return []tsdb.Sample{l("vdcm_ts_in_bitrate_gauge", "TS", "233.1.1.1:5000"), l("vdcm_srt_rtt_gauge", "TS", ":25005"), l("vdcm_ts_out_bitrate_gauge", "TS", "235.1.1.1:50000")}, nil
		default:
			return []tsdb.Sample{l("node_load1"), l("vdcm_heartbeat")}, nil
		}
	}}
	s := newSvc(st, inv)
	c, err := s.ServiceCatalogue(context.Background(), svc1)
	if err != nil || c.Partial || len(c.Hops) != 4 {
		t.Fatalf("%+v %v", c, err)
	}
	avail := func(h Hop, key string) string {
		for _, m := range h.Metrics {
			if m.Key == key {
				if m.Available == nil {
					return "unknown"
				}
				return fmt.Sprint(*m.Available)
			}
		}
		return "absent"
	}
	if avail(c.Hops[0], "input.ts_bitrate") != "true" || avail(c.Hops[0], "srt.rtt") != "false" || avail(c.Hops[0], "output.ts_bitrate") != "absent" {
		t.Fatalf("hop 0: %+v", c.Hops[0].Metrics[:3])
	}
	if avail(c.Hops[1], "srt.rtt") != "true" || avail(c.Hops[1], "input.ts_bitrate") != "false" {
		t.Fatalf("hop 1")
	}
	if avail(c.Hops[2], "output.svc_bitrate") != "true" || avail(c.Hops[2], "input.ts_bitrate") != "absent" {
		t.Fatalf("hop 2")
	}
	if avail(c.Hops[3], "output.ts_bitrate") != "true" {
		t.Fatalf("hop 3")
	}

	v, err := s.VDCMCatalogue(context.Background(), vdcmA)
	if err != nil || v.VDCM.Name != "gw-1" || len(v.Groups) != 7 { // host, process, app, codec, tsohttp, realignment, scramble
		t.Fatalf("groups %d: %v", len(v.Groups), err)
	}
	for _, g := range v.Groups {
		for _, m := range g.Metrics {
			if m.Scope != "vdcm" || m.Available == nil {
				t.Fatalf("%+v", m)
			}
			if (m.Key == "host.load1" || m.Key == "app.heartbeat") != *m.Available {
				t.Fatalf("availability of %s: %v", m.Key, *m.Available)
			}
		}
	}

	// Store down: the lists still come back, with availability unknown.
	st.instant = func(string) ([]tsdb.Sample, error) { return nil, tsdb.ErrUnavailable }
	c, err = s.ServiceCatalogue(context.Background(), svc1)
	if err != nil || !c.Partial || c.Hops[0].Metrics[0].Available != nil {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := s.ServiceCatalogue(context.Background(), "bbbbbbbb-0000-0000-0000-000000000001"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.VDCMCatalogue(context.Background(), "not-an-id"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

// ---- HTTP -----------------------------------------------------------------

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

func do(t *testing.T, mux *http.ServeMux, method, path, body, role string, out any) int {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if out != nil && rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s: %v\n%s", path, err, rec.Body)
		}
	}
	return rec.Code
}

func TestHandlers(t *testing.T) {
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{
		rng: func(q string) ([]tsdb.Series, error) {
			return []tsdb.Series{ser(map[string]string{"TS": ":25005"}, 1, 2)}, nil
		},
		instant: func(q string) ([]tsdb.Sample, error) { return nil, nil },
	}
	mux := http.NewServeMux()
	(&Handlers{Service: newSvc(st, inv), Auth: fakeGuard{}}).Register(mux)

	if c := do(t, mux, "GET", "/api/v1/metrics/catalogue", "", "", nil); c != 401 {
		t.Fatalf("anonymous: %d", c)
	}
	var cat struct{ Groups []CatalogueGroup }
	if c := do(t, mux, "GET", "/api/v1/metrics/catalogue", "", "viewer", &cat); c != 200 || len(cat.Groups) < 10 {
		t.Fatalf("%d %+v", c, cat)
	}

	body := fmt.Sprintf(`{"subject":{"entityId":%q},"metrics":["input.ts_bitrate"],"from":"2026-11-06T11:00:00Z","to":"2026-11-06T12:00:00Z","maxPoints":100}`, entSrc2)
	var resp Response
	if c := do(t, mux, "POST", "/api/v1/metrics/query", body, "viewer", &resp); c != 200 || len(resp.Series) != 1 || resp.Step != 60 {
		t.Fatalf("%d %+v", c, resp)
	}
	got := fmt.Sprintf("%d", len(st.calls))
	if got != "1" || st.calls[0].step != time.Minute || st.calls[0].end.Sub(st.calls[0].start) != time.Hour {
		t.Fatalf("%+v", st.calls)
	}
	// Unknown JSON fields are refused, so a "query" field cannot slip through.
	if c := do(t, mux, "POST", "/api/v1/metrics/query", `{"subject":{"vdcmId":"`+vdcmA+`"},"metrics":["host.cpu"],"query":"up"}`, "viewer", nil); c != 400 {
		t.Fatalf("unknown field: %d", c)
	}

	q := "/api/v1/metrics/query?entityId=" + entSrc2 + "&metric=input.ts_bitrate,srt.rtt&metric=input.cc_errors&from=1793941200&to=2026-11-06T12:00:00Z&step=60&raw=true"
	st.calls = nil
	if c := do(t, mux, "GET", q, "", "viewer", &resp); c != 200 || len(st.calls) != 3 || resp.Step != 60 {
		t.Fatalf("%d %d", c, len(st.calls))
	}
	for name, u := range map[string]string{
		"bad time":   "/api/v1/metrics/query?vdcmId=" + vdcmA + "&metric=host.cpu&from=yesterday",
		"bad step":   "/api/v1/metrics/query?vdcmId=" + vdcmA + "&metric=host.cpu&step=-1",
		"bad metric": "/api/v1/metrics/query?vdcmId=" + vdcmA + "&metric=nope",
		"bad id":     "/api/v1/metrics/query?vdcmId=1%27or%271&metric=host.cpu",
		"no subject": "/api/v1/metrics/query?metric=host.cpu",
	} {
		if c := do(t, mux, "GET", u, "", "viewer", nil); c != 400 {
			t.Errorf("%s: %d", name, c)
		}
	}
	if c := do(t, mux, "GET", "/api/v1/metrics/query?vdcmId=33333333-3333-3333-3333-333333333333&metric=host.cpu", "", "viewer", nil); c != 404 {
		t.Errorf("unknown vdcm: %d", c)
	}
	var sc ServiceCatalogue
	if c := do(t, mux, "GET", "/api/v1/services/"+svc1+"/metrics", "", "viewer", &sc); c != 200 || len(sc.Hops) != 4 {
		t.Fatalf("%d", c)
	}
	var vc VDCMCatalogue
	if c := do(t, mux, "GET", "/api/v1/vdcms/"+vdcmA+"/metrics", "", "viewer", &vc); c != 200 || vc.VDCM.Name != "gw-1" {
		t.Fatalf("%d", c)
	}
	if c := do(t, mux, "GET", "/api/v1/services/nope/metrics", "", "viewer", nil); c != 404 {
		t.Fatal(c)
	}
}

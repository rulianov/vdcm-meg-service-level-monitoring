package scrape

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// reduceExpect bounds the kept series per capture: the measured results (see
// the log of TestReduceKeptVersusRaw) with about 5% room.
var reduceExpect = map[string]struct{ svcMin, svcMax, hostMin, hostMax int }{
	"192.0.2.103":   {1380, 1530, 720, 800},   // sizing table: 1451 / 750
	"203.0.113.104": {3050, 3380, 900, 990},   // sizing table: 3230 / 940
	"192.0.2.101":   {495, 550, 1050, 1170},   // sizing table: 521 / 1106
	"203.0.113.103": {1140, 1270, 1000, 1120}, // not in the sizing table
	"192.0.2.100":   {590, 660, 1030, 1150},   // not in the sizing table
}

func TestReduceKeptVersusRaw(t *testing.T) {
	var table strings.Builder
	fmt.Fprintf(&table, "\n%-15s %-5s %6s %6s %6s\n", "device", "ep", "raw", "kept", "ratio")
	for _, ip := range labDevices {
		for _, ep := range []struct {
			port string
			src  Source
		}{{"9123", SourceService}, {"9103", SourceHost}} {
			snap := snapshotOf(t, ip, ep.port, ep.src)
			raw := len(rawParse(t, loadCapture(t, ip, ep.port)))
			kept := Reduce(snap, "vdcm-1")
			fmt.Fprintf(&table, "%-15s %-5s %6d %6d %5.0f%%\n", ip, ep.src, raw, len(kept), 100*float64(len(kept))/float64(raw))

			if len(kept) >= raw {
				t.Errorf("%s %s: kept %d, raw %d", ip, ep.src, len(kept), raw)
			}
			lo, hi := reduceExpect[ip].svcMin, reduceExpect[ip].svcMax
			if ep.src == SourceHost {
				lo, hi = reduceExpect[ip].hostMin, reduceExpect[ip].hostMax
			}
			if len(kept) < lo || len(kept) > hi {
				t.Errorf("%s %s: kept %d outside [%d,%d]", ip, ep.src, len(kept), lo, hi)
			}
			checkKept(t, kept, ep.src)
		}
	}
	t.Log(table.String())
}

func checkKept(t *testing.T, kept []Sample, src Source) {
	t.Helper()
	seen := map[string]bool{}
	for _, s := range kept {
		if Dropped(s.Name) {
			t.Fatalf("dropped family kept: %s", s.Name)
		}
		if s.Labels[LabelVDCMID] != "vdcm-1" || s.Labels[LabelSource] != string(src) {
			t.Fatalf("identity labels missing on %s: %v", s.Name, s.Labels)
		}
		id := rawSample{name: s.Name, labels: s.Labels, ts: s.TimestampMs}.id()
		if seen[id] {
			t.Fatalf("duplicate series after reduction: %s", id)
		}
		seen[id] = true
	}
}

func TestReduceExamples(t *testing.T) {
	// 192.0.2.101 service: 1351 raw lines; Go internals and noise go.
	snap := snapshotOf(t, "192.0.2.101", "9123", SourceService)
	byName := map[string]int{}
	for _, s := range Reduce(snap, "v") {
		byName[s.Name]++
	}
	for _, gone := range []string{"vdcm_performance_total", "vdcm_diagnose_time_sum", "vdcm_diagnose_time_count",
		"vdcm_diagnose_time_created", "vdcm_local_origin_stats", "vdcm_license_count",
		"python_info", "python_gc_objects_collected_total", "process_cpu_seconds_total"} {
		if byName[gone] != 0 {
			t.Errorf("%s kept", gone)
		}
	}
	for _, kept := range []string{"vdcm_ts_status_gauge", "alarms_active_gauge", "vdcm_ts_in_bitrate_gauge"} {
		if byName[kept] == 0 {
			t.Errorf("%s dropped", kept)
		}
	}
}

func TestReduceThrottleInternalUsageIsKept(t *testing.T) {
	snap := parseText(t, `vdcm_throttle_internal_usage{x="1"} 5
vdcm_throttle_internal_other{x="1"} 6
vdcm_throttle_internal_total 7
go_goroutines 9
promhttp_metric_handler_requests_total{code="200"} 3
node_cooling_device_cur_state{name="0"} 1
node_hwmon_power_average_watt{chip="c"} 1
node_hwmon_temp_celsius{chip="c"} 40
`)
	snap.Source = SourceService
	got := map[string]bool{}
	for _, s := range Reduce(snap, "v") {
		got[s.Name] = true
	}
	want := map[string]bool{"vdcm_throttle_internal_usage": true, "node_hwmon_temp_celsius": true}
	if len(got) != len(want) {
		t.Fatalf("kept %v", got)
	}
	for k := range want {
		if !got[k] {
			t.Errorf("%s dropped", k)
		}
	}
}

func TestReduceAggregatesCPUPerMode(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			snap := snapshotOf(t, ip, "9103", SourceHost)
			raw := rawParse(t, loadCapture(t, ip, "9103"))
			wantSum := map[string]float64{}
			cpus := map[string]bool{}
			for _, r := range raw {
				if r.name == "node_cpu_seconds_total" {
					wantSum[r.labels["mode"]] += r.value
					cpus[r.labels["cpu"]] = true
				}
			}
			got := map[string]float64{}
			for _, s := range Reduce(snap, "v") {
				if s.Name == "node_cpu_seconds_total" {
					if _, has := s.Labels["cpu"]; has || len(s.Labels) != 3 {
						t.Fatalf("aggregated sample labels = %v", s.Labels)
					}
					got[s.Labels["mode"]] = s.Value
				}
			}
			if len(got) != len(wantSum) || len(wantSum) != 8 || len(cpus) < 2 {
				t.Fatalf("modes: got %d want %d (cpus %d)", len(got), len(wantSum), len(cpus))
			}
			for m, w := range wantSum {
				if math.Abs(got[m]-w) > 1e-6*math.Max(1, w) {
					t.Errorf("mode %s: %v, want %v", m, got[m], w)
				}
			}
		})
	}
}

func TestReduceKeepsTimestampsAndDoesNotMutate(t *testing.T) {
	snap := snapshotOf(t, "192.0.2.100", "9123", SourceService)
	before := snap.SampleCount()
	var stamped int
	for _, s := range Reduce(snap, "dec") {
		if strings.HasPrefix(s.Name, "vdcm_bbo_") {
			if s.TimestampMs == 0 {
				t.Fatalf("timestamp lost on %s", s.Name)
			}
			if s.Labels["host_id"] != `CS\ vDCM-xCoder-02` {
				t.Fatalf("host_id = %q", s.Labels["host_id"])
			}
			stamped++
		}
	}
	wantBBO := 0
	for _, r := range rawParse(t, loadCapture(t, "192.0.2.100", "9123")) {
		if strings.HasPrefix(r.name, "vdcm_bbo_") {
			wantBBO++
		}
	}
	if stamped != wantBBO || stamped == 0 {
		t.Errorf("bbo samples kept = %d, raw %d", stamped, wantBBO)
	}
	for _, s := range snap.Samples("vdcm_heartbeat") {
		if _, has := s.Labels[LabelVDCMID]; has {
			t.Fatal("Reduce mutated the snapshot labels")
		}
	}
	if snap.SampleCount() != before {
		t.Fatal("snapshot changed")
	}
}

func TestReduceReplacesDeviceVDCMIDLabel(t *testing.T) {
	snap := parseText(t, `m{vdcm_id="evil",source="x"} 1`+"\n")
	snap.Source = SourceHost
	s := Reduce(snap, "real")[0]
	if s.Labels[LabelVDCMID] != "real" || s.Labels[LabelSource] != "host" {
		t.Fatalf("labels = %v", s.Labels)
	}
}

// The reducer stores the number of logical CPUs next to the summed CPU counters: the stored counters have no cpu label,
// so the count cannot be recovered from the store later (the first catalogue row counted cpu labels there and read 1).
func TestReduceStoresTheCPUCountBeforeSumming(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			snap := snapshotOf(t, ip, "9103", SourceHost)
			cpus := map[string]bool{}
			for _, r := range rawParse(t, loadCapture(t, ip, "9103")) {
				if r.name == "node_cpu_seconds_total" {
					cpus[r.labels["cpu"]] = true
				}
			}
			var counts []Sample
			for _, s := range Reduce(snap, "v") {
				if s.Name == FamilyCPUCount {
					counts = append(counts, s)
				}
			}
			if len(counts) != 1 || int(counts[0].Value) != len(cpus) || len(cpus) < 2 {
				t.Fatalf("count samples %+v for %d CPUs", counts, len(cpus))
			}
			if l := counts[0].Labels; len(l) != 2 || l[LabelVDCMID] != "v" || l[LabelSource] != "host" {
				t.Errorf("labels %v: one series per host, vdcm_id and source only", l)
			}
		})
	}
	if Dropped(FamilyCPUCount) {
		t.Error("the CPU count gauge matches a drop prefix and would never be stored")
	}
}

func TestReduceCPUCountFollowsTheCPUsOfTheScrape(t *testing.T) {
	snap := parseText(t, "node_cpu_seconds_total{cpu=\"0\",mode=\"idle\"} 5 1700000000000\nnode_cpu_seconds_total{cpu=\"0\",mode=\"user\"} 1 1700000001000\nnode_cpu_seconds_total{cpu=\"7\",mode=\"idle\"} 6 1700000002000\n")
	var got []Sample
	for _, s := range Reduce(snap, "v") {
		if s.Name == FamilyCPUCount {
			got = append(got, s)
		}
	}
	if len(got) != 1 || got[0].Value != 2 || got[0].TimestampMs != 1700000002000 {
		t.Fatalf("%+v: 2 distinct cpu labels, the newest timestamp of the family", got)
	}
	// No cpu label at all, or no CPU family: no count is stored (unknown, never 1).
	for _, text := range []string{"node_cpu_seconds_total{mode=\"idle\"} 5\n", "node_load1 1\n"} {
		for _, s := range Reduce(parseText(t, text), "v") {
			if s.Name == FamilyCPUCount {
				t.Errorf("count stored for %q: %+v", text, s)
			}
		}
	}
}

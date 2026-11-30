package scrape

import (
	"context"
	"sync/atomic"
	"testing"
)

func TestDropRuleNamesTheEntry(t *testing.T) {
	for name, want := range map[string]string{
		"vdcm_performance_total":        "vdcm_performance_total",
		"vdcm_diagnose_time_sum":        "vdcm_diagnose_time",
		"process_resident_memory_bytes": "process_",
		"vdcm_ts_in_bitrate_gauge":      "",
		"vdcm_throttle_internal_usage":  "", // a keep exception
	} {
		if got := DropRule(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
		if Dropped(name) != (want != "") {
			t.Errorf("%s: Dropped disagrees with DropRule", name)
		}
	}
}

func TestReduceKeepingStoresWhatTheCallerNames(t *testing.T) {
	snap := parseText(t, `vdcm_performance_total{type="a"} 5
vdcm_license_count{type="b"} 6
vdcm_ts_in_bitrate_gauge{TS=":1"} 1000
`)
	snap.Source = SourceService
	names := func(keep func(string) bool) map[string]bool {
		out := map[string]bool{}
		for _, s := range ReduceKeeping(snap, "v", keep) {
			out[s.Name] = true
		}
		return out
	}
	if got := names(nil); len(got) != 1 || !got["vdcm_ts_in_bitrate_gauge"] {
		t.Errorf("no keep: %v", got)
	}
	if got := names(func(f string) bool { return f == "vdcm_performance_total" }); len(got) != 2 || !got["vdcm_performance_total"] || got["vdcm_license_count"] {
		t.Errorf("keep one: %v", got)
	}
	// Reduce is ReduceKeeping with nothing kept.
	if len(Reduce(snap, "v")) != 1 {
		t.Error("Reduce changed")
	}
}

// The loop asks on every scrape, so a family is stored from the scrape after a custom metric starts reading it, and
// is dropped again after the last one stops.
func TestLoopKeepFollowsTheAnswerOfEachScrape(t *testing.T) {
	r := newLoopRig(t, "vdcm_performance_total{type=\"a\"} 5\nvdcm_ts_in_bitrate_gauge{TS=\":1\"} 1000\n", "node_time_seconds 1\n")
	var on atomic.Bool
	r.loop.cfg.Keep = func(f string) bool { return on.Load() && f == "vdcm_performance_total" }
	run := r.loop.ServiceRun()
	count := func() int {
		calls := r.sink.SampleCalls()
		return len(calls[len(calls)-1].Samples)
	}
	if err := run(context.Background()); err != nil || count() != 1 {
		t.Fatalf("%v %d", err, count())
	}
	on.Store(true)
	if err := run(context.Background()); err != nil || count() != 2 {
		t.Fatalf("%v %d", err, count())
	}
	on.Store(false)
	if err := run(context.Background()); err != nil || count() != 1 {
		t.Fatalf("%v %d", err, count())
	}
}

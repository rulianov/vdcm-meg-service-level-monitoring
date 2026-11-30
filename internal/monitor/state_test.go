package monitor

import (
	"errors"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

var t0 = time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC)

func reach(rest, svc, host collector.State) map[string]collector.ClassStatus {
	return map[string]collector.ClassStatus{
		collector.ClassREST:        {State: rest, Since: t0},
		collector.ClassSvcMetrics:  {State: svc, Since: t0},
		collector.ClassHostMetrics: {State: host, Since: t0},
	}
}

// names returns the alarm names (with the key's endpoint suffix) of the
// conditions, for comparison.
func names(cs []alarm.Condition) map[string]alarm.Severity {
	out := map[string]alarm.Severity{}
	for _, c := range cs {
		out[c.Key] = c.Severity
	}
	return out
}

func healthyView(now time.Time) view {
	return view{
		started: now.Add(-time.Hour), appKnown: true, appState: "Ready", discoveryKnown: true,
		scrapes: map[scrape.Source]scrapeState{
			scrape.SourceService: {lastOK: now.Add(-5 * time.Second)},
			scrape.SourceHost:    {lastOK: now.Add(-5 * time.Second)},
		},
	}
}

func TestNothingWrongNothingRaised(t *testing.T) {
	now := t0.Add(time.Hour)
	desired, keep := monitorConditions(now, reach("up", "up", "up"), healthyView(now), true)
	if len(desired) != 0 || len(keep) != 0 {
		t.Fatalf("%+v keep %v", desired, keep)
	}
}

func TestReachabilityAlarms(t *testing.T) {
	now := t0.Add(time.Hour)
	for _, tc := range []struct {
		name string
		r    map[string]collector.ClassStatus
		want map[string]alarm.Severity
	}{
		{"REST and metrics down: unreachable, critical", reach("down", "down", "down"), map[string]alarm.Severity{"vdcm_unreachable": alarm.SevCritical}},
		{"REST down, service metrics up: partial, a warning", reach("down", "up", "up"), map[string]alarm.Severity{"vdcm_unreachable": alarm.SevWarning}},
		{"credentials rejected", reach("auth_failed", "up", "up"), map[string]alarm.Severity{"vdcm_auth_failed": alarm.SevMajor}},
		{"certificate mismatch", reach("tls_error", "up", "up"), map[string]alarm.Severity{"vdcm_tls_changed": alarm.SevMajor}},
		{"up", reach("up", "up", "up"), map[string]alarm.Severity{}},
	} {
		desired, keep := monitorConditions(now, tc.r, healthyView(now), true)
		got := names(desired)
		if len(got) != len(tc.want) || len(keep) != 0 {
			t.Errorf("%s: got %v keep %v, want %v", tc.name, got, keep, tc.want)
			continue
		}
		for k, sev := range tc.want {
			if got[k] != sev {
				t.Errorf("%s: %s is %q, want %q", tc.name, k, got[k], sev)
			}
		}
	}
}

func TestReachabilityNotKnownYetIsLeftAlone(t *testing.T) {
	now := t0.Add(time.Hour)
	for _, r := range []map[string]collector.ClassStatus{nil, reach("unknown", "up", "up")} {
		desired, keep := monitorConditions(now, r, healthyView(now), true)
		if len(desired) != 0 || len(keep) != 3 {
			t.Fatalf("%+v keep %v: a vDCM not yet probed must neither raise nor clear its reachability alarms", desired, keep)
		}
	}
	if _, keep := monitorConditions(now, reach("down", "down", "down"), healthyView(now), false); len(keep) != 3 {
		t.Fatalf("without a reachability source nothing may change: keep %v", keep)
	}
}

func TestNotReady(t *testing.T) {
	now := t0.Add(time.Hour)
	v := healthyView(now)
	v.appState = "NotReady"
	desired, _ := monitorConditions(now, reach("up", "up", "up"), v, true)
	c := names(desired)
	if len(c) != 1 || c["vdcm_not_ready"] != alarm.SevMajor || desired[0].Category != alarm.CatEquipment {
		t.Fatalf("%+v", desired)
	}
	// A failed probe is not "not ready": the unreachable alarm speaks for it.
	v.appState = ""
	if desired, keep := monitorConditions(now, reach("up", "up", "up"), v, true); len(desired) != 0 || len(keep) != 0 {
		t.Fatalf("%+v %v", desired, keep)
	}
	// Not probed yet since start-up: leave the alarm as it is.
	v.appKnown = false
	if desired, keep := monitorConditions(now, reach("up", "up", "up"), v, true); len(desired) != 0 || len(keep) != 1 || keep[0] != "vdcm_not_ready" {
		t.Fatalf("%+v %v", desired, keep)
	}
}

func TestMetricsStalePerEndpoint(t *testing.T) {
	now := t0.Add(time.Hour)
	v := healthyView(now)
	// Service metrics every 15 s: stale after 45 s. Host metrics every 30 s: stale after 90 s.
	v.scrapes[scrape.SourceService] = scrapeState{lastOK: now.Add(-50 * time.Second), lastErr: "vdcm unreachable"}
	v.scrapes[scrape.SourceHost] = scrapeState{lastOK: now.Add(-80 * time.Second)}
	desired, _ := monitorConditions(now, reach("up", "up", "up"), v, true)
	if got := names(desired); len(got) != 1 || got["metrics_stale|svc"] != alarm.SevWarning {
		t.Fatalf("only the service endpoint is stale: %v", got)
	}
	if d := desired[0].Detail; d["endpoint"] != "svc" || d["lastError"] != "vdcm unreachable" {
		t.Fatalf("%v", d)
	}
	v.scrapes[scrape.SourceHost] = scrapeState{lastOK: now.Add(-100 * time.Second)}
	desired, _ = monitorConditions(now, reach("up", "up", "up"), v, true)
	if got := names(desired); len(got) != 2 || got["metrics_stale|host"] == "" {
		t.Fatalf("%v", got)
	}
}

func TestMetricsStaleCountsFromStartUp(t *testing.T) {
	now := t0.Add(time.Hour)
	v := healthyView(now)
	v.started = now.Add(-20 * time.Second)
	v.scrapes = map[scrape.Source]scrapeState{}
	desired, keep := monitorConditions(now, reach("up", "up", "up"), v, true)
	if len(desired) != 0 || len(keep) != 2 {
		t.Fatalf("20 s after start-up with no scrape yet is not stale, and an old alarm stays: %v keep %v", names(desired), keep)
	}
	v.started = now.Add(-100 * time.Second)
	desired, _ = monitorConditions(now, reach("up", "up", "up"), v, true)
	if got := names(desired); len(got) != 2 {
		t.Fatalf("an endpoint that never answered is stale after three intervals: %v", got)
	}
}

func TestDiscoveryPartial(t *testing.T) {
	now := t0.Add(time.Hour)
	v := healthyView(now)
	v.discoveryPartial, v.warnings = true, []string{"GET /api/v2/LinearTranscodeServices: 500"}
	desired, _ := monitorConditions(now, reach("up", "up", "up"), v, true)
	if got := names(desired); len(got) != 1 || got["discovery_partial"] != alarm.SevWarning {
		t.Fatalf("%v", got)
	}
	if !desired[0].RefreshDetail {
		t.Fatal("the detail lists the current failed calls and must follow them while the alarm is open")
	}
	v.discoveryKnown = false
	if desired, keep := monitorConditions(now, reach("up", "up", "up"), v, true); len(desired) != 0 || len(keep) != 1 {
		t.Fatalf("before the first discovery the alarm is left alone: %v %v", desired, keep)
	}
}

func TestObservedFeedsTheConditions(t *testing.T) {
	clk := clock.NewFake(t0)
	o := NewObserved(clk)
	o.Start("v1")
	o.AppState("v1", "NotReady")
	o.ScrapeResult("v1", scrape.SourceService, errors.New("boom"))
	o.Discovery("v1", discovery.Result{Partial: true, Degraded: true, Warnings: []string{"w"}, Faults: []string{"w"}})
	v := o.view("v1")
	if !v.appKnown || v.appState != "NotReady" || !v.discoveryKnown || !v.discoveryPartial || v.scrapes[scrape.SourceService].lastErr != "boom" {
		t.Fatalf("%+v", v)
	}
	clk.Advance(time.Minute)
	o.ScrapeResult("v1", scrape.SourceService, nil)
	if s := o.view("v1").scrapes[scrape.SourceService]; !s.lastOK.Equal(t0.Add(time.Minute)) || s.lastErr != "" {
		t.Fatalf("%+v", s)
	}
	// A restart of the loops starts the freshness clock over; a nil Observed is harmless.
	o.Start("v1")
	if len(o.view("v1").scrapes) != 0 {
		t.Fatal("Start must forget the scrape results")
	}
	var none *Observed
	none.Start("x")
	none.AppState("x", "Ready")
	none.ScrapeResult("x", scrape.SourceHost, nil)
	none.Discovery("x", discovery.Result{})
	if v := none.view("x"); v.appKnown {
		t.Fatal("a nil Observed knows nothing")
	}
}

// A list that the account does not offer (DecodeServices for a guest) is not a reason to raise discovery_partial; a
// device fault is.
func TestOnlyADegradedDiscoveryIsReported(t *testing.T) {
	o := NewObserved(clock.NewFake(t0))
	o.Discovery("v1", discovery.Result{Partial: true, Warnings: []string{"inventory list /api/v2/DecodeServices failed: 403"}})
	v := o.view("v1")
	if !v.discoveryKnown || v.discoveryPartial || len(v.warnings) != 0 {
		t.Fatalf("a 403 on a list the account lacks raised the condition: %+v", v)
	}
	o.Discovery("v1", discovery.Result{Partial: true, Degraded: true,
		Warnings: []string{"inventory list /api/v2/DecodeServices failed: 403", "inventory list /api/v2/LinearTranscodeServices failed: 500"},
		Faults:   []string{"inventory list /api/v2/LinearTranscodeServices failed: 500"}})
	v = o.view("v1")
	if !v.discoveryPartial || len(v.warnings) != 1 || !strings.Contains(v.warnings[0], "LinearTranscodeServices") {
		t.Fatalf("a device fault must be reported with only the fault: %+v", v)
	}
}

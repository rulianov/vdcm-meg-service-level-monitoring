package diskhealth

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

type recAlarms struct {
	mu    sync.Mutex
	calls [][]alarm.Condition
	vdcm  string
	scope alarm.Scope
}

func (r *recAlarms) Reconcile(_ context.Context, vdcmID string, sc alarm.Scope, wanted []alarm.Condition) (alarm.MonitorResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.vdcm, r.scope = vdcmID, sc
	r.calls = append(r.calls, wanted)
	return alarm.MonitorResult{}, nil
}

func (r *recAlarms) last() []alarm.Condition {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) == 0 {
		return nil
	}
	return r.calls[len(r.calls)-1]
}

type recSink struct {
	mu      sync.Mutex
	samples []scrape.Sample
}

func (s *recSink) Samples(_ string, ss []scrape.Sample) {
	s.mu.Lock()
	s.samples = append(s.samples, ss...)
	s.mu.Unlock()
}

type rig struct {
	svc   *Service
	fs    fakeFS
	alarm *recAlarms
	sink  *recSink
	clk   *clock.Fake
}

func newRig(t *testing.T, tsdbURL string) *rig {
	t.Helper()
	fs := fakeFS{"/mnt/pg": fsStat(100, 50, "fs1"), "/mnt/vm": fsStat(100, 50, "fs1")}
	clk := clock.NewFake(time.Unix(1_700_000_000, 0))
	r := &rig{fs: fs, alarm: &recAlarms{}, sink: &recSink{}, clk: clk}
	r.svc = &Service{
		Measurer: &Measurer{Paths: map[string]string{"postgres": "/mnt/pg", "victoriametrics": "/mnt/vm"}, TSDBURL: tsdbURL, Stat: func(p string) (FSStat, error) { return fs.stat(p) }},
		Settings: &SettingsStore{}, Alarms: r.alarm, Sink: r.sink, Clock: clk, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return r
}

func (r *rig) setFree(freeGiB float64) {
	r.fs["/mnt/pg"] = fsStat(100, freeGiB, "fs1")
	r.fs["/mnt/vm"] = fsStat(100, freeGiB, "fs1")
}

func (r *rig) tick(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		r.clk.Advance(time.Minute)
		if err := r.svc.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func names(cs []alarm.Condition) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

func TestTickRaisesAndClearsWithSoakAndHysteresis(t *testing.T) {
	deadVM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer deadVM.Close()
	// The metrics store is down the whole time: the alarm engine works from the in-memory sample only.
	r := newRig(t, deadVM.URL)
	r.tick(t, 3)
	if len(r.alarm.last()) != 0 {
		t.Fatalf("a healthy disk: %v", names(r.alarm.last()))
	}
	if r.alarm.vdcm != SystemVDCMID || r.alarm.scope.Prefix != alarm.SystemPrefix {
		t.Fatalf("raised on %q with scope %+v", r.alarm.vdcm, r.alarm.scope)
	}

	r.setFree(8) // 8 %: critical
	r.tick(t, RaiseCriticalSamples-1)
	if len(r.alarm.last()) != 0 {
		t.Fatalf("one sample is not enough: %v", names(r.alarm.last()))
	}
	r.tick(t, 1)
	got := r.alarm.last()
	if len(got) != 1 || got[0].Name != AlarmCritical || got[0].Severity != alarm.SevCritical {
		t.Fatalf("critical: %v", names(got))
	}
	if got[0].Subject == "" || got[0].Detail["disks"] == nil {
		t.Errorf("subject and detail: %+v", got[0])
	}

	r.setFree(12) // inside the margin of the critical level
	r.tick(t, 10)
	if g := r.alarm.last(); len(g) != 1 || g[0].Name != AlarmCritical {
		t.Fatalf("inside the margin it stays: %v", names(g))
	}
	r.setFree(15) // clear of critical, still below 20 %: low
	r.tick(t, ClearSamples)
	if g := r.alarm.last(); len(g) != 1 || g[0].Name != AlarmLow {
		t.Fatalf("after recovery: %v", names(g))
	}
	r.setFree(60)
	r.tick(t, ClearSamples)
	if g := r.alarm.last(); len(g) != 0 {
		t.Fatalf("recovered: %v", names(g))
	}
}

func TestTickRaisesUnknownWhenTheDiskCannotBeReadForLong(t *testing.T) {
	r := newRig(t, "")
	r.tick(t, 2)
	delete(r.fs, "/mnt/pg")
	delete(r.fs, "/mnt/vm")
	r.tick(t, 9)
	if len(r.alarm.last()) != 0 {
		t.Fatalf("too early: %v", names(r.alarm.last()))
	}
	r.tick(t, 2)
	if g := r.alarm.last(); len(g) != 1 || g[0].Name != AlarmUnknown || g[0].Severity != alarm.SevWarning {
		t.Fatalf("unknown: %v", names(g))
	}
	r.fs["/mnt/pg"], r.fs["/mnt/vm"] = fsStat(100, 50, "fs1"), fsStat(100, 50, "fs1")
	r.tick(t, UnknownGoodSamples)
	if len(r.alarm.last()) != 0 {
		t.Fatalf("readable again: %v", names(r.alarm.last()))
	}
}

func TestTickWritesTheGaugesAndKeepsTheFamilyName(t *testing.T) {
	r := newRig(t, "")
	r.tick(t, 1)
	r.sink.mu.Lock()
	defer r.sink.mu.Unlock()
	seen := map[string]bool{}
	for _, s := range r.sink.samples {
		seen[s.Name] = true
		if len(s.Name) < 18 || s.Name[:18] != "vdcm_monitor_disk_" {
			t.Errorf("%s is outside the monitor-owned family", s.Name)
		}
		if s.Labels["disk"] != "postgres+victoriametrics" {
			t.Errorf("%s labels %v", s.Name, s.Labels)
		}
	}
	for _, n := range []string{"vdcm_monitor_disk_total_bytes", "vdcm_monitor_disk_free_bytes", "vdcm_monitor_disk_component_bytes", "vdcm_monitor_disk_level"} {
		if !seen[n] {
			t.Errorf("%s was not written", n)
		}
	}
}

func TestIssuesComeFromMemoryAndNameThePostgresGap(t *testing.T) {
	r := newRig(t, "")
	r.tick(t, 1)
	if is := r.svc.Issues(context.Background()); len(is) != 0 {
		t.Fatalf("%+v", is)
	}
	r.setFree(4)
	r.tick(t, RaiseCriticalSamples)
	is := r.svc.Issues(context.Background())
	if len(is) != 1 || is[0].Code != AlarmCritical || is[0].Severity != "critical" {
		t.Fatalf("%+v", is)
	}
	// PostgreSQL without a mounted data directory is said, as a warning.
	m := &Service{Measurer: &Measurer{}, Settings: &SettingsStore{}, Clock: r.clk, Log: r.svc.Log}
	got := m.Issues(context.Background())
	if len(got) != 1 || got[0].Code != "disk_postgres_unmeasured" || got[0].Severity != "warning" {
		t.Fatalf("%+v", got)
	}
}

func TestReportWithoutDatabaseOrHistory(t *testing.T) {
	r := newRig(t, "")
	r.tick(t, 2)
	rep := r.svc.Report(context.Background())
	if rep.Source != "sampler" || rep.Level != "ok" || len(rep.Disks) != 1 || rep.Disks[0].Forecast == nil || rep.Disks[0].Forecast.Note == "" {
		t.Fatalf("%+v", rep)
	}
	if rep.Alarms == nil || rep.Issues == nil || rep.Notices == nil || rep.Unmeasured == nil {
		t.Error("lists are never null in the JSON")
	}
	if rep.Thresholds.WarnFreeGiB != 10 || rep.ClearMarginPercent != ClearMarginPercent {
		t.Errorf("%+v", rep.Thresholds)
	}
	// Two samples are not enough history for a trend: the page says so.
	if rep.Disks[0].Forecast.DaysUntilFull != nil {
		t.Error("no estimate without history")
	}
}

func TestOnDemandReportInAProcessWithoutTheLoop(t *testing.T) {
	r := newRig(t, "")
	r.setFree(8)
	rep := r.svc.Report(context.Background())
	if rep.Source != "on-demand" || rep.Level != "critical" || len(rep.Notices) == 0 {
		t.Fatalf("source %s level %s notices %v", rep.Source, rep.Level, rep.Notices)
	}
}

func TestRingFeedsTheForecastWhenTheStoreHasNoHistory(t *testing.T) {
	r := newRig(t, "")
	// 24 hours of samples, free space shrinking 10 GiB a day from 80 GiB.
	for i := 0; i <= 24*60; i += 15 {
		free := 80 - 10*float64(i)/(24*60)
		r.setFree(free)
		r.clk.Advance(15 * time.Minute)
		r.svc.mu.Lock()
		snap := r.svc.Measurer.Measure(context.Background(), r.clk.Now())
		r.svc.push(snap)
		r.svc.snap, r.svc.have = snap, true
		r.svc.mu.Unlock()
	}
	rep := r.svc.Report(context.Background())
	f := rep.Disks[0].Forecast
	if f == nil || f.DaysUntilFull == nil || *f.DaysUntilFull < 6.5 || *f.DaysUntilFull > 7.5 {
		t.Fatalf("expected about 7 days (70 GiB at 10 GiB a day), got %+v", f)
	}
}

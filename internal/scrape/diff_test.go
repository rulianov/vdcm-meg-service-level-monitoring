package scrape

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

var epoch = time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)

func changesOf(obs []Observation, c Change) []Observation {
	var out []Observation
	for _, o := range obs {
		if o.Change == c {
			out = append(out, o)
		}
	}
	return out
}

func TestDifferFirstScrapeIsFullAndUnchangedRescrapeIsEmpty(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			snap := snapshotOf(t, ip, "9123", SourceService)
			facts := ExtractService(snap)
			d := NewDiffer(clock.NewFake(epoch), 0)

			obs, full := d.Diff("v1", SourceService, facts)
			// Duplicated identities collapse, but the captures have none.
			if !full || len(obs) != len(facts) || len(changesOf(obs, ChangeAdded)) != len(facts) {
				t.Fatalf("first: full=%v obs=%d facts=%d", full, len(obs), len(facts))
			}
			obs, full = d.Diff("v1", SourceService, ExtractService(snap))
			if full || len(obs) != 0 {
				t.Fatalf("unchanged re-scrape: full=%v changes=%d (%v)", full, len(obs), obs)
			}
		})
	}
}

func TestDifferChangedGaugeYieldsExactlyOneChange(t *testing.T) {
	d := NewDiffer(clock.NewFake(epoch), 0)
	build := func(loss string) []Fact {
		snap := parseText(t, fmt.Sprintf(`vdcm_ts_status_gauge{TS="233.31.1.1:50000",board="1",channel_id="c",direction="in",port="1",type="Input_TSLoss"} %s
vdcm_ts_status_gauge{TS="233.31.1.1:50000",board="1",channel_id="c",direction="in",port="1",type="Input_InBackup"} 0
vdcm_service_status_gauge{SvcName="a",TS="233.31.1.1:50000",direction="in",service_id="1",type="Input_Svc_Loss"} 0
`, loss))
		snap.Source = SourceService
		return ExtractService(snap)
	}
	d.Diff("v1", SourceService, build("0"))
	obs, full := d.Diff("v1", SourceService, build("1"))
	if full || len(obs) != 1 {
		t.Fatalf("full=%v obs=%v", full, obs)
	}
	o := obs[0]
	if o.Change != ChangeChanged || o.Kind() != KindTSStatus || !o.Fact.(TSStatus).Set() {
		t.Fatalf("observation = %+v", o)
	}
	if !o.ObservedAt.Equal(epoch) || o.Source != SourceService {
		t.Fatalf("observed at %v source %v", o.ObservedAt, o.Source)
	}
	// Back to 0: again exactly one change.
	if obs, _ = d.Diff("v1", SourceService, build("0")); len(obs) != 1 || obs[0].Fact.(TSStatus).Set() {
		t.Fatalf("revert = %v", obs)
	}
}

func TestDifferVanishedSeriesAreRemoved(t *testing.T) {
	d := NewDiffer(clock.NewFake(epoch), 0)
	full := []Fact{
		ProcessState{Name: "DCM_REST", Count: 1},
		ProcessState{Name: "DCM_MFP", Count: 1},
		InterfaceState{Device: "eth0", Up: true},
	}
	d.Diff("v1", SourceHost, full)
	obs, _ := d.Diff("v1", SourceHost, full[:2])
	if len(obs) != 1 || obs[0].Change != ChangeRemoved || obs[0].Fact.(InterfaceState).Device != "eth0" {
		t.Fatalf("obs = %+v", obs)
	}
	// A reappearing series is added again.
	obs, _ = d.Diff("v1", SourceHost, full)
	if len(obs) != 1 || obs[0].Change != ChangeAdded {
		t.Fatalf("obs = %+v", obs)
	}
}

func TestDifferAlarmHistoryEventsAreNeverRemoved(t *testing.T) {
	d := NewDiffer(clock.NewFake(epoch), 0)
	h := func(ts int64) Fact {
		return AlarmHistoryEntry{AlarmLabels: AlarmLabels{Name: "PID Error", Severity: "Major"}, Raised: true, TimestampMs: ts}
	}
	d.Diff("v1", SourceService, []Fact{h(1000), h(2000)})
	obs, _ := d.Diff("v1", SourceService, []Fact{h(2000), h(3000)}) // 1000 rolled off
	if len(obs) != 1 || obs[0].Change != ChangeAdded || obs[0].DeviceTime.UnixMilli() != 3000 {
		t.Fatalf("obs = %+v", obs)
	}
}

func TestDifferFullSnapshotCadence(t *testing.T) {
	clk := clock.NewFake(epoch)
	d := NewDiffer(clk, 0) // default 5 minutes
	facts := []Fact{ProcessState{Name: "a", Count: 1}, ProcessState{Name: "b", Count: 1}}
	steps := []struct {
		advance  time.Duration
		wantFull bool
		wantObs  int
	}{
		{0, true, 2},
		{15 * time.Second, false, 0},
		{4*time.Minute + 30*time.Second, false, 0}, // 4m45s since the full one
		{14 * time.Second, false, 0},               // 4m59s
		{time.Second, true, 2},                     // 5m00s: unchanged facts listed
		{15 * time.Second, false, 0},
		{5 * time.Minute, true, 2},
	}
	for i, s := range steps {
		clk.Advance(s.advance)
		obs, full := d.Diff("v1", SourceHost, facts)
		if full != s.wantFull || len(obs) != s.wantObs {
			t.Fatalf("step %d: full=%v obs=%d, want %v/%d", i, full, len(obs), s.wantFull, s.wantObs)
		}
		if full {
			if n := len(changesOf(obs, ChangeUnchanged)); i > 0 && n != 2 {
				t.Fatalf("step %d: %d unchanged in full snapshot", i, n)
			}
		}
	}
}

func TestDifferFullSnapshotAlsoCarriesRemovalsAndChanges(t *testing.T) {
	clk := clock.NewFake(epoch)
	d := NewDiffer(clk, time.Minute)
	d.Diff("v1", SourceHost, []Fact{ProcessState{Name: "a", Count: 1}, ProcessState{Name: "b", Count: 1}, ProcessState{Name: "c", Count: 1}})
	clk.Advance(time.Minute)
	obs, full := d.Diff("v1", SourceHost, []Fact{ProcessState{Name: "a", Count: 1}, ProcessState{Name: "b", Count: 2}})
	if !full || len(obs) != 3 {
		t.Fatalf("full=%v obs=%v", full, obs)
	}
	got := map[string]Change{}
	for _, o := range obs {
		got[o.Fact.(ProcessState).Name] = o.Change
	}
	if got["a"] != ChangeUnchanged || got["b"] != ChangeChanged || got["c"] != ChangeRemoved {
		t.Fatalf("changes = %v", got)
	}
}

func TestDifferIsolatesVDCMsAndSources(t *testing.T) {
	d := NewDiffer(clock.NewFake(epoch), 0)
	svc := []Fact{ServiceCount{Type: "output", Count: 3}}
	host := []Fact{ProcessState{Name: "a", Count: 1}}
	d.Diff("v1", SourceService, svc)
	d.Diff("v1", SourceHost, host)
	// The host scrape did not make the service facts "removed", and another
	// vDCM starts with its own full snapshot.
	if obs, full := d.Diff("v1", SourceService, svc); full || len(obs) != 0 {
		t.Fatalf("svc: full=%v obs=%v", full, obs)
	}
	if obs, full := d.Diff("v2", SourceService, svc); !full || len(obs) != 1 {
		t.Fatalf("v2: full=%v obs=%v", full, obs)
	}
	d.Forget("v1")
	if _, full := d.Diff("v1", SourceHost, host); !full {
		t.Fatal("after Forget the next scrape must be full")
	}
}

func TestDifferHostTimeIgnoresClockAndTracksReboot(t *testing.T) {
	d := NewDiffer(clock.NewFake(epoch), 0)
	ht := func(now int64, boot int64) Fact {
		return HostTime{NodeTime: time.Unix(now, 0), Skew: time.Duration(now) * time.Millisecond,
			ZoneName: "EST", ZoneOffset: -18000, HasZone: true, BootTime: time.Unix(boot, 0)}
	}
	d.Diff("v1", SourceHost, []Fact{ht(1000, 500)})
	if obs, _ := d.Diff("v1", SourceHost, []Fact{ht(1030, 500)}); len(obs) != 0 {
		t.Fatalf("device clock ticking is not a change: %v", obs)
	}
	if obs, _ := d.Diff("v1", SourceHost, []Fact{ht(1060, 1055)}); len(obs) != 1 {
		t.Fatalf("reboot must be one change: %v", obs)
	}
}

func TestDifferNaNDoesNotFlap(t *testing.T) {
	snap := parseText(t, `vdcm_ts_status_gauge{TS=":1",direction="in",port="1",channel_id="c",type="Input_TSStatus"} NaN
`)
	d := NewDiffer(clock.NewFake(epoch), 0)
	d.Diff("v1", SourceService, ExtractService(snap))
	if obs, _ := d.Diff("v1", SourceService, ExtractService(snap)); len(obs) != 0 {
		t.Fatalf("NaN flapped: %v", obs)
	}
}

func TestDifferRealCaptureOneGaugeFlips(t *testing.T) {
	snap := snapshotOf(t, "203.0.113.104", "9123", SourceService)
	d := NewDiffer(clock.NewFake(epoch), 0)
	d.Diff("v1", SourceService, ExtractService(snap))

	// Flip one output service-loss gauge in the parsed snapshot.
	flipped := false
	for i, s := range snap.Families["vdcm_service_status_gauge"].Samples {
		if s.Label("type") == "Output_Svc_Loss" && !flipped {
			snap.Families["vdcm_service_status_gauge"].Samples[i].Value = 1
			flipped = true
		}
	}
	obs, _ := d.Diff("v1", SourceService, ExtractService(snap))
	if len(obs) != 1 || obs[0].Change != ChangeChanged || obs[0].Fact.(ServiceStatus).Type != "Output_Svc_Loss" {
		t.Fatalf("obs = %v", obs)
	}
}

func TestDifferConcurrentUse(t *testing.T) {
	d := NewDiffer(clock.NewFake(epoch), 0)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			id := fmt.Sprintf("v%d", g%3)
			for i := 0; i < 200; i++ {
				src := SourceService
				if i%2 == 0 {
					src = SourceHost
				}
				d.Diff(id, src, []Fact{ProcessState{Name: "p", Count: i % 5}})
				if i%50 == 0 {
					d.Forget(id)
				}
			}
		}(g)
	}
	wg.Wait()
}

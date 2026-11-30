package health

import (
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

var bootA = time.Date(2026, 10, 26, 4, 39, 48, 0, time.UTC)

func obs(count int, cpu float64) []ProcObs {
	return []ProcObs{{Name: "DCM_MFP", Count: count, CPU: cpu}, {Name: "DCM_GUI", Count: 1, CPU: 500}}
}

func kinds(evs []Event) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind+":"+e.Subject)
	}
	return out
}

func eq(t *testing.T, got []Event, want ...string) {
	t.Helper()
	g := kinds(got)
	if len(g) != len(want) {
		t.Fatalf("events = %v, want %v", g, want)
	}
	for i := range want {
		if g[i] != want[i] {
			t.Fatalf("events = %v, want %v", g, want)
		}
	}
}

func TestTrackerFirstObservationReportsNothing(t *testing.T) {
	clk := clock.NewFake(t0)
	tr := NewTracker()
	eq(t, tr.Observe(clk.Now(), bootA, obs(1, 1000)))
	rows := tr.Rows([]ProcessRow{{Name: "DCM_MFP", Running: true}, {Name: "DCM_GUI", Running: true}})
	if rows[0].UpSince == nil || !rows[0].UpSince.Equal(t0) || rows[0].UpSinceExact {
		t.Errorf("first sight: upSince %v exact %v; the monitor did not see the start, so it is a lower bound", rows[0].UpSince, rows[0].UpSinceExact)
	}
}

func TestTrackerStopAndReturnIsOneRestart(t *testing.T) {
	clk := clock.NewFake(t0)
	tr := NewTracker()
	tr.Observe(clk.Now(), bootA, obs(1, 1000))

	clk.Advance(30 * time.Second)
	evs := tr.Observe(clk.Now(), bootA, obs(0, 0))
	eq(t, evs, "process_stopped:DCM_MFP")
	if evs[0].Detail["reason"] != "count_zero" || !evs[0].At.Equal(t0.Add(30*time.Second)) {
		t.Errorf("stop = %+v", evs[0])
	}
	// Still down: nothing more is reported.
	clk.Advance(30 * time.Second)
	eq(t, tr.Observe(clk.Now(), bootA, obs(0, 0)))

	clk.Advance(30 * time.Second)
	evs = tr.Observe(clk.Now(), bootA, obs(1, 12))
	eq(t, evs, "process_restart:DCM_MFP")
	if evs[0].Detail["reason"] != "reappeared" || evs[0].Detail["downSeconds"] != int64(60) || !evs[0].At.Equal(t0.Add(90*time.Second)) {
		t.Errorf("restart = %+v, want reappeared after 60 s at 00:01:30", evs[0])
	}
	rows := tr.Rows([]ProcessRow{{Name: "DCM_MFP", Running: true}, {Name: "DCM_GUI", Running: true}})
	if !rows[1].UpSince.Equal(t0.Add(90*time.Second)) || !rows[1].UpSinceExact || rows[1].StoppedAt != nil {
		t.Errorf("after the restart: %+v", rows[1])
	}
}

func TestTrackerSeriesVanishingIsAStop(t *testing.T) {
	clk := clock.NewFake(t0)
	tr := NewTracker()
	tr.Observe(clk.Now(), bootA, obs(1, 1000))
	clk.Advance(30 * time.Second)
	// DCM_MFP is not in the table at all.
	eq(t, tr.Observe(clk.Now(), bootA, []ProcObs{{Name: "DCM_GUI", Count: 1, CPU: 500}}), "process_stopped:DCM_MFP")
	rows := tr.Rows([]ProcessRow{{Name: "DCM_GUI", Running: true}})
	if len(rows) != 2 || rows[0].Name != "DCM_GUI" && rows[1].Name != "DCM_GUI" {
		t.Fatalf("rows = %+v", rows)
	}
	var gone ProcessRow
	for _, r := range rows {
		if r.Name == "DCM_MFP" {
			gone = r
		}
	}
	if gone.Running || gone.StoppedAt == nil || !gone.Core {
		t.Errorf("a missing group stays in the table as stopped: %+v", gone)
	}
	clk.Advance(30 * time.Second)
	eq(t, tr.Observe(clk.Now(), bootA, obs(1, 3)), "process_restart:DCM_MFP")
}

func TestTrackerCPUTimeResetIsARestartBetweenScrapes(t *testing.T) {
	clk := clock.NewFake(t0)
	tr := NewTracker()
	tr.Observe(clk.Now(), bootA, obs(1, 183983170))
	clk.Advance(30 * time.Second)
	eq(t, tr.Observe(clk.Now(), bootA, obs(1, 183983900)))
	clk.Advance(30 * time.Second)
	evs := tr.Observe(clk.Now(), bootA, obs(1, 40))
	eq(t, evs, "process_restart:DCM_MFP")
	if evs[0].Detail["reason"] != "cpu_time_reset" || !evs[0].At.Equal(t0.Add(time.Minute)) {
		t.Errorf("restart = %+v", evs[0])
	}
}

func TestTrackerDoesNotMistakeNoiseOrWorkerChurnForARestart(t *testing.T) {
	clk := clock.NewFake(t0)
	tr := NewTracker()
	tr.Observe(clk.Now(), bootA, []ProcObs{{Name: "DCM_Nginx", Count: 91, CPU: 30830.000000000004}})
	clk.Advance(30 * time.Second)
	// Float noise: the same total, 1e-11 lower.
	eq(t, tr.Observe(clk.Now(), bootA, []ProcObs{{Name: "DCM_Nginx", Count: 91, CPU: 30830.00000000000}}))
	// A worker exits: fewer processes, less CPU time in the total.
	clk.Advance(30 * time.Second)
	eq(t, tr.Observe(clk.Now(), bootA, []ProcObs{{Name: "DCM_Nginx", Count: 90, CPU: 30700}}))
	// A worker is added: more processes.
	clk.Advance(30 * time.Second)
	eq(t, tr.Observe(clk.Now(), bootA, []ProcObs{{Name: "DCM_Nginx", Count: 91, CPU: 30710}}))
}

func TestTrackerNewGroupAfterStartIsNotARestart(t *testing.T) {
	clk := clock.NewFake(t0)
	tr := NewTracker()
	tr.Observe(clk.Now(), bootA, obs(1, 1000))
	clk.Advance(30 * time.Second)
	eq(t, tr.Observe(clk.Now(), bootA, append(obs(1, 1100), ProcObs{Name: "proc_cdc7", Count: 1, CPU: 5})))
	rows := tr.Rows([]ProcessRow{{Name: "DCM_GUI", Running: true}, {Name: "DCM_MFP", Running: true}, {Name: "proc_cdc7", Running: true}})
	if rows[2].UpSince == nil || !rows[2].UpSince.Equal(t0.Add(30*time.Second)) || !rows[2].UpSinceExact {
		t.Errorf("a group that appears while watched started when it appeared: %+v", rows[2])
	}
}

func TestTrackerRebootResetsEverythingWithoutRestartEvents(t *testing.T) {
	clk := clock.NewFake(t0)
	tr := NewTracker()
	tr.Observe(clk.Now(), bootA, obs(1, 183983170))
	// Boot-time jitter of a second or two is not a reboot.
	clk.Advance(30 * time.Second)
	eq(t, tr.Observe(clk.Now(), bootA.Add(2*time.Second), obs(1, 183983999)))

	clk.Advance(30 * time.Second)
	boot2 := t0.Add(50 * time.Second)
	evs := tr.Observe(clk.Now(), boot2, obs(1, 120))
	eq(t, evs, "reboot:")
	if !evs[0].At.Equal(clk.Now()) || !evs[0].Detail["boot"].(time.Time).Equal(boot2) {
		t.Errorf("reboot = %+v", evs[0])
	}
	rows := tr.Rows([]ProcessRow{{Name: "DCM_GUI", Running: true}, {Name: "DCM_MFP", Running: true}})
	if !rows[0].UpSince.Equal(clk.Now()) || rows[0].UpSinceExact {
		t.Errorf("after a reboot upSince is the first sight, not exact: %+v", rows[0])
	}
	// The reboot does not leave a stopped process behind.
	clk.Advance(30 * time.Second)
	eq(t, tr.Observe(clk.Now(), boot2, []ProcObs{{Name: "DCM_GUI", Count: 1, CPU: 600}}), "process_stopped:DCM_MFP")
}

func TestTrackerSurvivesAMonitorRestart(t *testing.T) {
	clk := clock.NewFake(t0)
	tr := NewTracker()
	tr.Observe(clk.Now(), bootA, obs(1, 183983170))
	raw, err := tr.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}

	// The monitor is down for an hour; DCM_MFP restarted meanwhile.
	clk.Advance(time.Hour)
	tr2 := LoadTracker(raw)
	evs := tr2.Observe(clk.Now(), bootA, obs(1, 900))
	eq(t, evs, "process_restart:DCM_MFP")

	// Nothing stored (or garbage): an empty tracker that reports nothing.
	for _, bad := range [][]byte{nil, []byte("not json"), []byte(`{"boot":"2026-01-01T00:00:00Z"}`)} {
		eq(t, LoadTracker(bad).Observe(clk.Now(), bootA, obs(1, 1)))
	}
}

func TestTrackerForgetsLongStoppedProcesses(t *testing.T) {
	clk := clock.NewFake(t0)
	tr := NewTracker()
	tr.Observe(clk.Now(), bootA, obs(1, 1000))
	clk.Advance(30 * time.Second)
	tr.Observe(clk.Now(), bootA, []ProcObs{{Name: "DCM_GUI", Count: 1, CPU: 500}})
	clk.Advance(25 * time.Hour)
	tr.Forget(clk.Now(), 24*time.Hour)
	if rows := tr.Rows([]ProcessRow{{Name: "DCM_GUI", Running: true}}); len(rows) != 1 {
		t.Errorf("rows = %+v, want the stopped process forgotten", rows)
	}
}

// End to end on a real capture: the reference host's table is the baseline,
// then DCM_MFP is "restarted" (SYNTHETIC: its CPU time falls back to a small
// value) and the Recorder reports the restart with the scrape time and feeds
// the alarm input.
func TestRecorderReportsASimulatedRestart(t *testing.T) {
	clk := clock.NewFake(t0)
	rec := &Recorder{Clock: clk}
	first := labSamples(t, referenceHost)
	rec.Samples("v1", first)
	if in := rec.Input(t.Context(), "v1"); len(in.Restarts) != 0 || in.Snapshot == nil {
		t.Fatalf("after the first scrape: %+v", in.Restarts)
	}

	clk.Advance(30 * time.Second)
	restarted := make([]scrape.Sample, len(first))
	copy(restarted, first)
	for i, s := range restarted {
		if s.Labels["process_name"] == "DCM_MFP" && (s.Name == "node_vn_processes_cpu_usertime" || s.Name == "node_vn_processes_cpu_systemtime") {
			restarted[i].Value = 12
		}
	}
	rec.Samples("v1", restarted)

	in := rec.Input(t.Context(), "v1")
	got := in.Restarts["DCM_MFP"]
	if len(got) != 1 || !got[0].Equal(t0.Add(30*time.Second)) {
		t.Fatalf("restarts = %v, want one at %v", in.Restarts, t0.Add(30*time.Second))
	}
	for _, p := range in.Snapshot.Processes.Processes {
		if p.Name == "DCM_MFP" && (p.UpSince == nil || !p.UpSince.Equal(t0.Add(30*time.Second)) || !p.UpSinceExact) {
			t.Errorf("DCM_MFP row = %+v", p)
		}
		if p.Name != "DCM_MFP" && p.UpSince != nil && p.UpSince.After(t0) {
			t.Errorf("%s was not restarted but upSince = %v", p.Name, p.UpSince)
		}
	}

	// The restart keeps its alarm for ten minutes and then lets go.
	desired, _ := Conditions(in, DefaultThresholds())
	if !hasKey(desired, KeyProcessRestart+"DCM_MFP") {
		t.Errorf("no process_restart alarm for a restart seconds ago: %v", keysOf(desired))
	}
	clk.Advance(11 * time.Minute)
	rec.Samples("v1", restarted)
	desired, _ = Conditions(rec.Input(t.Context(), "v1"), DefaultThresholds())
	if hasKey(desired, KeyProcessRestart+"DCM_MFP") {
		t.Errorf("the restart alarm should have ended after 10 minutes: %v", keysOf(desired))
	}
}

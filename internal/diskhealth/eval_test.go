package diskhealth

import (
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
)

func g(gibs float64) uint64 { return uint64(gibs * float64(gib)) }

func disk(id string, totalGiB, freeGiB float64) Disk {
	total, free := g(totalGiB), g(freeGiB)
	d := Disk{ID: id, Volumes: strings.Split(id, "+"), TotalBytes: total, FreeBytes: free, UsedBytes: total - free,
		Components: []Slice{{CompPostgres, 400 << 20}, {CompVM, g(9.1)}, {CompOther, 1 << 30}}}
	d.PercentFree = float64(free) / float64(total) * 100
	return d
}

func stepN(tr *Tracker, d Disk, n int) Level {
	var l Level
	for i := 0; i < n; i++ {
		l = tr.Step(d, DefaultSettings().Thresholds)
	}
	return l
}

func TestRawLevelIsPercentOrBytes(t *testing.T) {
	th := DefaultSettings().Thresholds // low below 20 % or 10 GiB, critical below 10 % or 5 GiB
	cases := []struct {
		name        string
		total, free float64
		want        Level
	}{
		{"plenty", 1000, 500, LevelOK},
		{"big disk at 7.5 % is critical by percent although 300 GiB are free", 4000, 300, LevelCritical},
		{"small disk at 20 % is critical by bytes: 4 GiB are free", 20, 4, LevelCritical},
		{"9 % of 100 GiB is critical by percent", 100, 9, LevelCritical},
		{"warning by percent: 15 % and 30 GiB", 200, 30, LevelLow},
		{"warning by bytes only: 23.7 % but 9.5 GiB", 40, 9.5, LevelLow},
		{"critical by percent: 8 %", 500, 40, LevelCritical},
		{"exactly at the warning percentage is not low", 100, 20, LevelOK},
	}
	for _, c := range cases {
		if got := rawLevel(disk("postgres", c.total, c.free), th); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	ro := disk("victoriametrics", 100, 90)
	ro.ReadOnly = true
	if rawLevel(ro, th) != LevelCritical {
		t.Error("a read-only metrics store is critical whatever the percentage")
	}
	if rawLevel(Disk{}, th) != LevelOK {
		t.Error("a disk with no size says nothing")
	}
}

func TestTrackerRaisesOnlyAfterTheSoak(t *testing.T) {
	var tr Tracker
	low := disk("postgres", 100, 15) // 15 %: low, not critical
	if l := stepN(&tr, low, RaiseLowSamples-1); l != LevelOK {
		t.Fatalf("after %d samples: %v, want ok", RaiseLowSamples-1, l)
	}
	if l := stepN(&tr, low, 1); l != LevelLow {
		t.Fatalf("after %d samples: %v, want low", RaiseLowSamples, l)
	}
	crit := disk("postgres", 100, 8)
	if l := stepN(&tr, crit, RaiseCriticalSamples-1); l != LevelLow {
		t.Fatalf("one critical sample: %v, want still low", l)
	}
	if l := stepN(&tr, crit, 1); l != LevelCritical {
		t.Fatalf("critical soak met: %v", l)
	}
}

func TestTrackerIgnoresABlip(t *testing.T) {
	var tr Tracker
	good, bad := disk("postgres", 100, 50), disk("postgres", 100, 8)
	for i := 0; i < 20; i++ {
		tr.Step(good, DefaultSettings().Thresholds)
		tr.Step(good, DefaultSettings().Thresholds)
		if l := tr.Step(bad, DefaultSettings().Thresholds); l != LevelOK {
			t.Fatalf("a single bad sample between good ones raised %v", l)
		}
	}
}

func TestTrackerHysteresisClearsOnlyAtMarginAndAfterSoak(t *testing.T) {
	var tr Tracker
	stepN(&tr, disk("postgres", 100, 8), RaiseCriticalSamples) // critical
	if tr.Level() != LevelCritical {
		t.Fatal("not critical")
	}
	// 10.5 %: above the 10 % threshold but inside the 3-point margin: stays critical for any length of time.
	if l := stepN(&tr, disk("postgres", 100, 10.5), 50); l != LevelCritical {
		t.Fatalf("inside the margin: %v, want critical", l)
	}
	// 13.5 % and 13.5 GiB: clear of critical (and still low: below 20 %) -> low after the clear soak, not before.
	clear := disk("postgres", 100, 13.5)
	if l := stepN(&tr, clear, ClearSamples-1); l != LevelCritical {
		t.Fatalf("before the clear soak: %v", l)
	}
	if l := stepN(&tr, clear, 1); l != LevelLow {
		t.Fatalf("after the clear soak: %v, want low", l)
	}
	// 21 % is above 20 % but inside the margin of the warning: stays low.
	if l := stepN(&tr, disk("postgres", 100, 21), 50); l != LevelLow {
		t.Fatalf("inside the warning margin: %v, want low", l)
	}
	if l := stepN(&tr, disk("postgres", 100, 40), ClearSamples); l != LevelOK {
		t.Fatalf("well above: %v, want ok", l)
	}
}

func TestTrackerDoesNotFlapAroundTheThreshold(t *testing.T) {
	var tr Tracker
	th := DefaultSettings().Thresholds
	stepN(&tr, disk("postgres", 100, 19), RaiseLowSamples) // low
	changes, prev := 0, tr.Level()
	// The free space wobbles between 19 % and 22 %: inside the margin the level must not change at all.
	for i := 0; i < 200; i++ {
		f := 19.0
		if i%2 == 1 {
			f = 22.0
		}
		if l := tr.Step(disk("postgres", 100, f), th); l != prev {
			changes++
			prev = l
		}
	}
	if changes != 0 {
		t.Fatalf("the level changed %d times while the free space wobbled inside the margin", changes)
	}
}

func TestBytesThresholdHasItsOwnMargin(t *testing.T) {
	th := DefaultSettings().Thresholds
	d := disk("postgres", 40, 9.5) // 23.7 %: low by bytes only
	if rawLevel(d, th) != LevelLow {
		t.Fatal("expected low by bytes")
	}
	if clearOf(disk("postgres", 40, 10.5), th, LevelLow) { // 26 % but 10.5 GiB < 11 GiB
		t.Error("10.5 GiB is inside the 10 % byte margin of 10 GiB")
	}
	if !clearOf(disk("postgres", 40, 11.5), th, LevelLow) {
		t.Error("11.5 GiB and 28 % is clear")
	}
}

func TestEvaluatorKeepsTheStateOfADiskThatCannotBeRead(t *testing.T) {
	var e Evaluator
	set := DefaultSettings()
	now := time.Unix(1_700_000_000, 0)
	snap := Snapshot{Disks: []Disk{disk("postgres+victoriametrics", 100, 6)}, Readings: []Reading{{Volume: "postgres"}, {Volume: "victoriametrics"}}}
	var v Verdict
	for i := 0; i < RaiseCriticalSamples; i++ {
		v = e.Evaluate(now, snap, []string{"postgres", "victoriametrics"}, set)
	}
	if v.Level != LevelCritical || v.Worst == nil {
		t.Fatalf("verdict %+v", v)
	}
	// The next samples cannot read the disk at all: the level must stay critical (the alarm must not clear), with the last numbers.
	gap := Snapshot{Readings: []Reading{{Volume: "postgres", Err: "x"}, {Volume: "victoriametrics", Err: "y"}}}
	for i := 0; i < 20; i++ {
		v = e.Evaluate(now.Add(time.Duration(i)*time.Minute), gap, []string{"postgres", "victoriametrics"}, set)
	}
	if v.Level != LevelCritical || v.Worst == nil || v.Worst.FreeBytes != g(6) {
		t.Fatalf("after a long gap: %+v", v)
	}
	if !v.Unknown {
		t.Error("a disk unreadable for 20 minutes must raise unknown")
	}
}

func TestUnknownRaisesAfterTheLimitAndClearsAfterGoodReadings(t *testing.T) {
	var u UnknownTracker
	t0 := time.Unix(1_700_000_000, 0)
	exp := []string{"postgres", "victoriametrics"}
	bad := map[string]bool{"victoriametrics": true} // PostgreSQL is never readable
	for m := 0; m < 9; m++ {
		if on, _ := u.Step(t0.Add(time.Duration(m)*time.Minute), exp, bad, 10*time.Minute); on {
			t.Fatalf("raised after %d minutes", m)
		}
	}
	on, vols := u.Step(t0.Add(10*time.Minute), exp, bad, 10*time.Minute)
	if !on || len(vols) != 1 || vols[0] != "postgres" {
		t.Fatalf("at 10 minutes: on=%v volumes=%v", on, vols)
	}
	good := map[string]bool{"postgres": true, "victoriametrics": true}
	for i := 0; i < UnknownGoodSamples-1; i++ {
		if on, _ := u.Step(t0.Add(time.Duration(11+i)*time.Minute), exp, good, 10*time.Minute); !on {
			t.Fatal("cleared too early")
		}
	}
	if on, _ := u.Step(t0.Add(30*time.Minute), exp, good, 10*time.Minute); on {
		t.Fatal("must clear after the good readings")
	}
	// A volume that is not expected (PostgreSQL without a path) never raises it.
	var u2 UnknownTracker
	for m := 0; m < 60; m++ {
		if on, _ := u2.Step(t0.Add(time.Duration(m)*time.Minute), nil, nil, 10*time.Minute); on {
			t.Fatal("nothing is expected, nothing can be unknown")
		}
	}
}

func TestSubjectReadsLikeTheSpecExample(t *testing.T) {
	d := disk("postgres+victoriametrics", 23, 2.8)
	d.PercentFree = 12.2
	d.Components = []Slice{{CompPostgres, g(0.4)}, {CompVM, g(9.1)}, {CompOther, 10 * gib}}
	want := "Disk 12 % free (2.8 GiB of 23 GiB): PostgreSQL 0.4 GiB, VictoriaMetrics 9.1 GiB"
	if got := Subject(d); got != want {
		t.Fatalf("\n got %q\nwant %q", got, want)
	}
	only := disk("victoriametrics", 100, 8)
	if got := Subject(only); !strings.HasPrefix(got, "Disk 8 % free (8.0 GiB of 100 GiB): VictoriaMetrics") || strings.Contains(got, "PostgreSQL") {
		t.Fatalf("a disk with one component names only it: %q", got)
	}
}

func TestBytesFormat(t *testing.T) {
	for in, want := range map[uint64]string{0: "0 B", 100: "100 B", 5 << 20: "5 MiB", gib / 2: "0.5 GiB", g(2.84): "2.8 GiB", 23 * gib: "23 GiB", 2048 * gib: "2.0 TiB"} {
		if got := Bytes(in); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestConditionsAreExclusiveAndCarryTheNumbers(t *testing.T) {
	set := DefaultSettings()
	snap := Snapshot{Disks: []Disk{disk("postgres+victoriametrics", 23, 2.8)}}
	w := snap.Disks[0]
	crit := Conditions(Verdict{Level: LevelCritical, Worst: &w}, snap, set)
	if len(crit) != 1 || crit[0].Name != AlarmCritical || crit[0].Severity != alarm.SevCritical || crit[0].Category != CategorySystem {
		t.Fatalf("critical: %+v", crit)
	}
	for _, k := range []string{"disks", "thresholds", "postgres", "victoriametrics", "worstDisk"} {
		if _, ok := crit[0].Detail[k]; !ok {
			t.Errorf("detail lacks %q", k)
		}
	}
	low := Conditions(Verdict{Level: LevelLow, Worst: &w}, snap, set)
	if len(low) != 1 || low[0].Name != AlarmLow || low[0].Severity != alarm.SevWarning {
		t.Fatalf("low: %+v", low)
	}
	both := Conditions(Verdict{Level: LevelLow, Worst: &w, Unknown: true, UnknownVolumes: []string{"postgres"}}, snap, set)
	if len(both) != 2 || both[1].Name != AlarmUnknown || both[1].Severity != alarm.SevWarning {
		t.Fatalf("low + unknown: %+v", both)
	}
	if got := Conditions(Verdict{}, snap, set); len(got) != 0 {
		t.Fatalf("ok: %+v", got)
	}
	// The alarm keys must live under the scope prefix of their own, never under another scope's.
	for _, c := range append(crit, low...) {
		if strings.HasPrefix(alarm.SystemPrefix+c.Key, alarm.StatusPrefix) || strings.HasPrefix(alarm.SystemPrefix+c.Key, alarm.MonitorPrefix) || strings.HasPrefix(alarm.SystemPrefix+c.Key, alarm.HostPrefix) {
			t.Errorf("%s collides with another scope", c.Key)
		}
	}
}

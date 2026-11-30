package diskhealth

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharedFromEnv(t *testing.T) {
	got, err := SharedFromEnv(" postgres=victoriametrics ,")
	if err != nil || got["postgres"] != "victoriametrics" || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := SharedFromEnv(""); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	for _, bad := range []string{"postgres", "postgres=", "=victoriametrics", "mysql=victoriametrics", "postgres=mysql", "postgres=postgres"} {
		if _, err := SharedFromEnv(bad); err == nil {
			t.Errorf("%q must be refused: a typo must not silently measure nothing", bad)
		}
	}
}

// PostgreSQL and VictoriaMetrics on one disk, in different folders, with nothing mounted: the one disk is shown with
// both volumes and the free space of the metrics store's own report, and PostgreSQL is no longer "not monitored".
func TestSharedDiskTakesTheOtherVolumesReading(t *testing.T) {
	srv := vmServer(t, 20, 87, false, nil)
	defer srv.Close()
	m := &Measurer{TSDBURL: srv.URL, Shared: map[string]string{"postgres": "victoriametrics"}}
	snap := m.Measure(context.Background(), time.Now())
	if len(snap.Disks) != 1 {
		t.Fatalf("one disk, got %+v", snap.Disks)
	}
	d := snap.Disks[0]
	if d.ID != "postgres+victoriametrics" || d.FreeBytes != g(20) || d.TotalBytes != g(87) {
		t.Fatalf("%+v", d)
	}
	if len(d.Assumed) != 1 || d.Assumed[0] != "postgres" {
		t.Errorf("only PostgreSQL is taken from the setting: %v", d.Assumed)
	}
	if len(snap.Unmeasured) != 0 {
		t.Errorf("nothing is unmeasured now: %+v", snap.Unmeasured)
	}
	if exp := strings.Join(m.Expected(), ","); exp != "postgres,victoriametrics" {
		t.Errorf("both are expected, so a lost reading is noticed: %s", exp)
	}
}

// Without the setting nothing changes: PostgreSQL stays unmeasured and not configured (the calm notice).
func TestWithoutTheSettingPostgresStaysUnmeasured(t *testing.T) {
	srv := vmServer(t, 20, 87, false, nil)
	defer srv.Close()
	snap := (&Measurer{TSDBURL: srv.URL}).Measure(context.Background(), time.Now())
	if len(snap.Disks) != 1 || snap.Disks[0].ID != "victoriametrics" || len(snap.Disks[0].Assumed) != 0 {
		t.Fatalf("%+v", snap.Disks)
	}
	if len(snap.Unmeasured) != 1 || snap.Unmeasured[0].Volume != "postgres" || snap.Unmeasured[0].Configured {
		t.Fatalf("%+v", snap.Unmeasured)
	}
}

// A real measurement beats the setting, and a configured directory that cannot be read is a failure, not a quiet
// fall-back to the setting.
func TestOwnPathBeatsTheSettingAndABrokenOneIsNotHidden(t *testing.T) {
	srv := vmServer(t, 20, 87, false, nil)
	defer srv.Close()
	shared := map[string]string{"postgres": "victoriametrics"}
	m := &Measurer{Paths: map[string]string{"postgres": "/mnt/pg"}, Shared: shared, TSDBURL: srv.URL, Stat: fakeFS{"/mnt/pg": fsStat(83, 20, "fs1")}.stat}
	snap := m.Measure(context.Background(), time.Now())
	if len(snap.Disks) != 1 || len(snap.Disks[0].Assumed) != 0 || snap.Disks[0].Method != "statfs" {
		t.Fatalf("a measured volume is not assumed: %+v", snap.Disks)
	}
	m.Stat = fakeFS{}.stat
	snap = m.Measure(context.Background(), time.Now())
	var pg *Unmeasured
	for i := range snap.Unmeasured {
		if snap.Unmeasured[i].Volume == "postgres" {
			pg = &snap.Unmeasured[i]
		}
	}
	if pg == nil || !pg.Configured || !strings.Contains(pg.Reason, "/mnt/pg") {
		t.Fatalf("a broken configured path must show, got %+v", pg)
	}
}

// When the disk the setting points at cannot be read, the shared volume is a failed reading too (disk_unknown), and
// the reason says why, instead of the calm "no directory is mounted".
func TestSharedVolumeFailsWithItsSource(t *testing.T) {
	var code atomic.Int32
	code.Store(500)
	srv := vmServer(t, 20, 87, false, &code)
	defer srv.Close()
	m := &Measurer{TSDBURL: srv.URL, Shared: map[string]string{"postgres": "victoriametrics"}}
	snap := m.Measure(context.Background(), time.Now())
	var pg *Unmeasured
	for i := range snap.Unmeasured {
		if snap.Unmeasured[i].Volume == "postgres" {
			pg = &snap.Unmeasured[i]
		}
	}
	if pg == nil || !pg.Configured || !strings.Contains(pg.Reason, "shares the disk of victoriametrics") {
		t.Fatalf("%+v", snap.Unmeasured)
	}
	failed := 0
	for _, r := range snap.Readings {
		if r.Volume == "postgres" && r.Err != "" {
			failed++
		}
	}
	if failed != 1 {
		t.Errorf("a failed reading for the evaluator: %+v", snap.Readings)
	}
}

// The notice "The disk of PostgreSQL is not monitored" (the Degraded status) is gone once the setting is on.
func TestNoUnmonitoredIssueWithTheSetting(t *testing.T) {
	srv := vmServer(t, 20, 87, false, nil)
	defer srv.Close()
	for _, tc := range []struct {
		shared map[string]string
		want   bool
	}{{nil, true}, {map[string]string{"postgres": "victoriametrics"}, false}} {
		snap := (&Measurer{TSDBURL: srv.URL, Shared: tc.shared}).Measure(context.Background(), time.Now())
		got := false
		for _, u := range snap.Unmeasured {
			if !u.Configured && u.Volume == CompPostgres {
				got = true // exactly the condition Service.Issues turns into disk_postgres_unmeasured
			}
		}
		if got != tc.want {
			t.Errorf("shared %v: unmonitored notice %v, want %v", tc.shared, got, tc.want)
		}
	}
}

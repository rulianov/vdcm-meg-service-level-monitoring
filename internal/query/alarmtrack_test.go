package query

import (
	"testing"
	"time"
)

func TestDurationSeconds(t *testing.T) {
	at := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	later, earlier := at.Add(75*time.Second+900*time.Millisecond), at.Add(-time.Second)
	if durationSeconds(at, nil) != nil {
		t.Fatal("an alarm that is not cleared has no duration")
	}
	if d := durationSeconds(at, &later); d == nil || *d != 75 {
		t.Fatalf("whole seconds, rounded down: %v", d)
	}
	if d := durationSeconds(at, &at); d == nil || *d != 0 {
		t.Fatalf("a raise and a clear in the same second: %v", d)
	}
	if d := durationSeconds(at, &earlier); d == nil || *d != 0 {
		t.Fatalf("never negative, whatever the row holds: %v", d)
	}
}

func TestClearedBy(t *testing.T) {
	for _, c := range []struct {
		origin           string
		inferred         bool
		reason, mergedIn string
		want             string
	}{
		{"vdcm", false, "", "", "device"},
		{"vdcm", true, "", "", "inferred"},
		{"vdcm", false, "masked", "", "mask"},
		{"monitor", false, "", "", "monitor"},
		{"monitor", false, "", "9f1c", "merged"},
	} {
		if got := clearedBy(c.origin, c.inferred, c.reason, c.mergedIn); got != c.want {
			t.Errorf("%+v = %q, want %q", c, got, c.want)
		}
	}
}

func TestActivityText(t *testing.T) {
	opened := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	cleared := opened.Add(193 * time.Second)
	for _, c := range []struct {
		name, where string
		pids        []string
		kind, n     string
		cleared     *time.Time
		want        string
	}{
		{"PTS Error", "Board 1, Port 1, TS 1", []string{"481"}, "raised", "", nil, "PTS Error (PID 481) — Board 1, Port 1, TS 1"},
		{"PTS Error", "Board 1, Port 1, TS 1", []string{"481"}, "cleared", "", &cleared, "PTS Error (PID 481) — Board 1, Port 1, TS 1 (lasted 3 min 13 s)"},
		{"PID Error", "Board 2, Service 153, PID 503", []string{"503"}, "raised", "", nil, "PID Error — Board 2, Service 153, PID 503"},
		{"PID Error", "x", []string{"100", "200"}, "raised", "", nil, "PID Error (PIDs 100, 200) — x"},
		{"TS Loss", "Source 1", nil, "flap_start", "6", nil, "TS Loss — Source 1 (flapping, 6 changes)"},
		{"TS Loss", "Source 1", nil, "flap_start", "", nil, "TS Loss — Source 1 (flapping, several changes)"},
	} {
		got := activityText(c.name, c.where, c.pids, c.kind, c.n, &opened, c.cleared)
		if got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestFormatSpan(t *testing.T) {
	for s, want := range map[int64]string{0: "0 s", 59: "59 s", 60: "1 min 0 s", 3599: "59 min 59 s", 3600: "1 h 0 min", 7500: "2 h 5 min"} {
		if got := formatSpan(s); got != want {
			t.Errorf("%d = %q, want %q", s, got, want)
		}
	}
}

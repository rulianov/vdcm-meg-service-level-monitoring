package maintenance

import (
	"testing"
	"time"
)

func at(t *testing.T, tz, s string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(tz)
	if err != nil {
		t.Fatal(err)
	}
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOneOffWindow(t *testing.T) {
	w := Window{Start: at(t, "UTC", "2026-11-10 22:00"), End: at(t, "UTC", "2026-11-11 02:00"), TZ: "UTC", Scope: Scope{Tags: []string{"x"}}}
	for _, tc := range []struct {
		when  string
		want  bool
		state string
	}{
		{"2026-11-10 21:59", false, "upcoming"},
		{"2026-11-10 22:00", true, "active"},
		{"2026-11-11 01:59", true, "active"},
		{"2026-11-11 02:00", false, "ended"},
	} {
		got := w.ActiveAt(at(t, "UTC", tc.when))
		if got != tc.want || w.State(at(t, "UTC", tc.when)) != tc.state {
			t.Errorf("%s: active=%v state=%s, want %v %s", tc.when, got, w.State(at(t, "UTC", tc.when)), tc.want, tc.state)
		}
	}
}

func TestDailyRecurrenceAcrossMidnightAndDST(t *testing.T) {
	// Every night from 23:30 to 01:30 Berlin time. The first occurrence is on
	// 2026-10-24; the clocks go back on Sunday 2026-10-25 at 03:00.
	w := Window{Start: at(t, "Europe/Berlin", "2026-10-24 23:30"), End: at(t, "Europe/Berlin", "2026-10-25 01:30"),
		TZ: "Europe/Berlin", Recurrence: &Recurrence{Freq: "daily"}, Scope: Scope{Tags: []string{"x"}}}
	for _, tc := range []struct {
		when string
		want bool
	}{
		{"2026-10-24 23:29", false},
		{"2026-10-24 23:30", true},
		{"2026-10-25 01:29", true},
		{"2026-10-25 01:30", false},
		{"2026-10-25 12:00", false},
		// The night the clocks change back: 23:30 local is 21:30 UTC on both sides.
		{"2026-10-25 23:30", true},
		{"2026-10-26 01:29", true},
		{"2026-10-26 01:30", false},
		{"2026-10-23 23:45", false}, // before the first occurrence
	} {
		if got := w.ActiveAt(at(t, "Europe/Berlin", tc.when)); got != tc.want {
			t.Errorf("%s: active=%v, want %v", tc.when, got, tc.want)
		}
	}
	// The same wall-clock window starts one hour later in UTC after the change.
	before := w.Occurrences(at(t, "UTC", "2026-10-24 12:00"), at(t, "UTC", "2026-10-25 12:00"))
	after := w.Occurrences(at(t, "UTC", "2026-10-25 12:00"), at(t, "UTC", "2026-10-26 12:00"))
	if len(before) != 1 || len(after) != 1 {
		t.Fatalf("occurrences: %v %v", before, after)
	}
	if h := before[0].Start.UTC().Hour(); h != 21 {
		t.Errorf("summer-time start = %02d:00 UTC, want 21:00", h)
	}
	if h := after[0].Start.UTC().Hour(); h != 22 {
		t.Errorf("winter-time start = %02d:00 UTC, want 22:00", h)
	}
	if d := after[0].End.Sub(after[0].Start); d != 2*time.Hour {
		t.Errorf("duration = %s", d)
	}
}

func TestWeeklyRecurrenceOnChosenDays(t *testing.T) {
	// Tuesdays and Thursdays 06:00-08:00 UTC, from Tuesday 2026-11-10.
	w := Window{Start: at(t, "UTC", "2026-11-10 06:00"), End: at(t, "UTC", "2026-11-10 08:00"), TZ: "UTC",
		Recurrence: &Recurrence{Freq: "weekly", Days: []int{2, 4}}, Scope: Scope{Tags: []string{"x"}}}
	for _, tc := range []struct {
		when string
		want bool
	}{
		{"2026-11-10 07:00", true},  // Tuesday
		{"2026-11-11 07:00", false}, // Wednesday
		{"2026-11-12 07:00", true},  // Thursday
		{"2026-11-17 07:59", true},  // next Tuesday
		{"2026-11-17 08:00", false},
		{"2026-11-03 07:00", false}, // the Tuesday before the first occurrence
	} {
		if got := w.ActiveAt(at(t, "UTC", tc.when)); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.when, got, tc.want)
		}
	}
	// No days listed: the weekday of the first occurrence.
	w.Recurrence = &Recurrence{Freq: "weekly"}
	if !w.ActiveAt(at(t, "UTC", "2026-11-24 07:00")) || w.ActiveAt(at(t, "UTC", "2026-11-25 07:00")) {
		t.Error("a weekly window without days should repeat on the weekday it starts")
	}
}

func TestRecurrenceUntilStopsTheSeries(t *testing.T) {
	until := at(t, "UTC", "2026-11-12 00:00")
	w := Window{Start: at(t, "UTC", "2026-11-10 06:00"), End: at(t, "UTC", "2026-11-10 08:00"), TZ: "UTC",
		Recurrence: &Recurrence{Freq: "daily", Until: &until}, Scope: Scope{Tags: []string{"x"}}}
	if !w.ActiveAt(at(t, "UTC", "2026-11-11 07:00")) {
		t.Error("inside the series")
	}
	if w.ActiveAt(at(t, "UTC", "2026-11-12 07:00")) {
		t.Error("after until")
	}
	if got := w.State(at(t, "UTC", "2026-11-13 00:00")); got != "ended" {
		t.Errorf("state after the series = %s", got)
	}
	if next, ok := w.NextStart(at(t, "UTC", "2026-11-10 09:00")); !ok || !next.Equal(at(t, "UTC", "2026-11-11 06:00")) {
		t.Errorf("next start = %v %v", next, ok)
	}
}

func TestValidate(t *testing.T) {
	ok := Window{Start: at(t, "UTC", "2026-11-10 06:00"), End: at(t, "UTC", "2026-11-10 08:00"), TZ: "UTC", Scope: Scope{Tags: []string{"x"}}}
	if p := ok.Validate(); len(p) != 0 {
		t.Fatalf("valid window rejected: %v", p)
	}
	for name, mut := range map[string]func(*Window){
		"empty scope":        func(w *Window) { w.Scope = Scope{} },
		"end before start":   func(w *Window) { w.End = w.Start },
		"too long":           func(w *Window) { w.End = w.Start.AddDate(0, 0, 40) },
		"bad zone":           func(w *Window) { w.TZ = "Mars/Olympus" },
		"bad freq":           func(w *Window) { w.Recurrence = &Recurrence{Freq: "hourly"} },
		"bad weekday":        func(w *Window) { w.Recurrence = &Recurrence{Freq: "weekly", Days: []int{0}} },
		"daily with days":    func(w *Window) { w.Recurrence = &Recurrence{Freq: "daily", Days: []int{1}} },
		"daily over 24 h":    func(w *Window) { w.End = w.Start.Add(30 * time.Hour); w.Recurrence = &Recurrence{Freq: "daily"} },
		"until before start": func(w *Window) { u := w.Start; w.Recurrence = &Recurrence{Freq: "daily", Until: &u} },
	} {
		w := ok
		mut(&w)
		if len(w.Validate()) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRRuleRoundTrip(t *testing.T) {
	until := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	for _, r := range []*Recurrence{nil, {Freq: "daily"}, {Freq: "weekly", Days: []int{1, 3, 7}}, {Freq: "weekly", Days: []int{5}, Until: &until}} {
		got, err := ParseRRule(r.RRule())
		if err != nil {
			t.Fatalf("%v: %v", r, err)
		}
		if (r == nil) != (got == nil) {
			t.Fatalf("nil mismatch for %v", r)
		}
		if r != nil && (got.Freq != r.Freq || len(got.Days) != len(r.Days) || (r.Until == nil) != (got.Until == nil)) {
			t.Errorf("round trip %v -> %q -> %v", r, r.RRule(), got)
		}
	}
	if (&Recurrence{Freq: "weekly", Days: []int{3, 1}}).RRule() != "FREQ=WEEKLY;BYDAY=MO,WE" {
		t.Error("days should be written sorted")
	}
	for _, bad := range []string{"FREQ=YEARLY", "BYDAY=MO", "FREQ=DAILY;COUNT=3", "FREQ=WEEKLY;BYDAY=XX", "nonsense"} {
		if _, err := ParseRRule(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestScopeCoverage(t *testing.T) {
	s := Scope{ServiceIDs: []string{"s1"}, VDCMIDs: []string{"v1"}, HAGroupIDs: []string{"g1"}, Tags: []string{"Premium"}}
	if !s.CoversService("s1", nil) || !s.CoversService("other", []string{"premium"}) || s.CoversService("other", []string{"basic"}) {
		t.Error("service coverage by id and tag (tags ignore case)")
	}
	if !s.CoversVDCM("v1", "") || !s.CoversVDCM("v9", "g1") || s.CoversVDCM("v9", "g9") || s.CoversVDCM("v9", "") {
		t.Error("vDCM coverage directly and by HA group")
	}
}

type fakeGroups map[string][]string

func (g fakeGroups) Expand(ids []string) []string {
	out := []string{}
	for _, id := range ids {
		if m, ok := g[id]; ok {
			out = append(out, m...)
		} else {
			out = append(out, id)
		}
	}
	return out
}

func TestScopeExpandedWidensListedServices(t *testing.T) {
	sc := Scope{ServiceIDs: []string{"a", "z"}, VDCMIDs: []string{"v"}, Tags: []string{"t"}}
	got := sc.Expanded(fakeGroups{"a": {"a", "b"}})
	if !contains(got.ServiceIDs, "b") || !contains(got.ServiceIDs, "z") || len(got.ServiceIDs) != 3 {
		t.Errorf("services %v", got.ServiceIDs)
	}
	if !got.CoversVDCM("v", "") || !got.CoversService("x", []string{"T"}) {
		t.Error("the other parts of the scope are kept")
	}
	if len(sc.ServiceIDs) != 2 {
		t.Error("Expanded must not change the stored scope")
	}
	if same := sc.Expanded(nil); len(same.ServiceIDs) != 2 {
		t.Error("no grouping: unchanged")
	}
}

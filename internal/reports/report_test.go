package reports

import (
	"encoding/csv"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/sla"
)

func TestFilterMatch(t *testing.T) {
	s := sla.Subject{ID: "s1", Name: "Skiff News HD", ChannelID: "ch-77", Tags: []string{"Premium", "uk"},
		VDCMs: []sla.VDCMRef{{ID: "v1", HAGroupID: "g1"}, {ID: "v2"}}}
	for _, tc := range []struct {
		f    Filter
		want bool
	}{
		{Filter{}, true},
		{Filter{Tag: "premium"}, true},
		{Filter{Tag: "us"}, false},
		{Filter{VDCMID: "v2"}, true},
		{Filter{VDCMID: "v3"}, false},
		{Filter{HAGroupID: "g1"}, true},
		{Filter{HAGroupID: "g2"}, false},
		{Filter{ServiceID: "s1"}, true},
		{Filter{ServiceID: "s2"}, false},
		{Filter{Text: "news"}, true},
		{Filter{Text: "CH-77"}, true},
		{Filter{Text: "sport"}, false},
		{Filter{Tag: "uk", VDCMID: "v1", Text: "skiff"}, true},
	} {
		if got := tc.f.match(s); got != tc.want {
			t.Errorf("%+v: got %v", tc.f, got)
		}
	}
}

func TestWorstKeepsTheThreeLongestAndCountsAll(t *testing.T) {
	t0 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	mk := func(id string, dur int64, svc ...string) incidentRow {
		return incidentRow{Incident: Incident{ID: id, DurationSeconds: dur, OpenedAt: t0}, subjectIDs: svc}
	}
	all := []incidentRow{mk("a", 10, "s1"), mk("b", 50, "s1", "s2"), mk("c", 30, "s2"), mk("d", 40, "s1"), mk("e", 5, "s3"), mk("f", 20, "s1")}
	n, top := worst(all, []string{"s1"})
	if n != 4 || len(top) != 3 || top[0].ID != "b" || top[1].ID != "d" || top[2].ID != "f" {
		t.Fatalf("%d %+v", n, top)
	}
	n, top = worst(all, []string{"s9"})
	if n != 0 || top == nil || len(top) != 0 {
		t.Fatalf("an empty list must be [] not null: %d %#v", n, top)
	}
	// An incident seen through two of the members counts once.
	n, _ = worst(all, []string{"s1", "s2"})
	if n != 5 {
		t.Fatalf("%d", n)
	}
}

func TestRowOfNeverShowsAFigureWithoutData(t *testing.T) {
	r := rowOf("k", "n", 1, sla.Figures{PeriodSeconds: 86400, Summary: sla.Summary{Unmonitored: 86400}}, sla.Policy{})
	if r.Availability != nil || r.HasData || r.Coverage != 0 {
		t.Fatalf("%+v", r)
	}
	r = rowOf("k", "n", 1, sla.Figures{PeriodSeconds: 1000, Summary: sla.Summary{OK: 400, Alarm: 100, Unmonitored: 500, Outages: 1, Restored: 1, RestoredSeconds: 100}}, sla.Policy{})
	if r.Availability == nil || *r.Availability != 0.8 || r.Coverage != 0.5 || r.MTTRSeconds == nil || *r.MTTRSeconds != 100 {
		t.Fatalf("%+v", r)
	}
}

func TestLessAvailPutsWorstFirstAndRowsWithoutDataLast(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	rows := []Row{{Name: "c"}, {Name: "b", Availability: f(0.99)}, {Name: "a", Availability: f(0.5)}, {Name: "d", Availability: f(0.99)}}
	for i := range rows {
		for j := i + 1; j < len(rows); j++ {
			if lessAvail(rows[j], rows[i]) {
				rows[i], rows[j] = rows[j], rows[i]
			}
		}
	}
	got := rows[0].Name + rows[1].Name + rows[2].Name + rows[3].Name
	if got != "abdc" {
		t.Fatal(got)
	}
}

func TestCSVCellsCannotRunAsFormulas(t *testing.T) {
	for in, want := range map[string]string{"plain": "plain", "=1+1": "'=1+1", "+cmd": "'+cmd", "-x": "'-x", "@SUM": "'@SUM", "": ""} {
		if got := cell(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestAvailabilityCSV(t *testing.T) {
	a := 0.995
	m := 120.0
	res := Availability{Rows: []Row{{Key: "k1", Name: "=evil", Count: 1, Availability: &a, HasData: true, PeriodSeconds: 100, MonitoredSeconds: 100, Coverage: 1, MTTRSeconds: &m}},
		Totals: Row{Name: "All", Count: 1}}
	w := httptest.NewRecorder()
	writeCSV(w, "x.csv", availabilityCSV(res))
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatal(ct)
	}
	rows, err := csv.NewReader(w.Body).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatalf("%v %v", err, rows)
	}
	head, first := rows[0], rows[1]
	if len(head) != len(first) {
		t.Fatalf("columns %d vs %d", len(head), len(first))
	}
	if first[1] != "'=evil" || first[3] != "99.5000" || first[18] != "120.0" {
		t.Fatalf("%v", first)
	}
	if rows[2][3] != "" {
		t.Fatalf("no data, no figure: %v", rows[2])
	}
}

func TestFilterByDeviceTag(t *testing.T) {
	s := sla.Subject{ID: "s1", Name: "Skiff", VDCMs: []sla.VDCMRef{{ID: "v1", Tags: []string{"Dallas"}}, {ID: "v2"}}}
	sel := func(none bool, tags []string, ids ...string) *devicetag.Selection {
		return &devicetag.Selection{Active: true, None: none, Tags: tags, DeviceIDs: ids}
	}
	for name, tc := range map[string]struct {
		f    Filter
		want bool
	}{
		"no filter":                 {Filter{}, true},
		"device of the service":     {Filter{DeviceTag: sel(false, []string{"dallas"}, "v1", "v9")}, true},
		"second device":             {Filter{DeviceTag: sel(true, nil, "v2")}, true},
		"other devices":             {Filter{DeviceTag: sel(false, []string{"austin"}, "v9")}, false},
		"unknown tag, no device":    {Filter{DeviceTag: sel(false, []string{"nope"})}, false},
		"inactive selection":        {Filter{DeviceTag: &devicetag.Selection{}}, true},
		"combined with other terms": {Filter{DeviceTag: sel(false, []string{"dallas"}, "v1"), Text: "skiff"}, true},
		"combined, text fails":      {Filter{DeviceTag: sel(false, []string{"dallas"}, "v1"), Text: "sport"}, false},
	} {
		if got := tc.f.match(s); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
	// Rows of a deviceTag report under a filter: only the selected tags, and Untagged only with none.
	f := Filter{DeviceTag: sel(false, []string{"Dallas", "Edge Site"})}
	if !f.keepTagRow("dallas") || !f.keepTagRow("edge site") || f.keepTagRow("austin") || f.keepUntaggedRow() {
		t.Error("only the selected tags have rows")
	}
	f = Filter{DeviceTag: sel(true, nil)}
	if f.keepTagRow("dallas") || !f.keepUntaggedRow() {
		t.Error("none selects the Untagged row only")
	}
	if f = (Filter{}); !f.keepTagRow("anything") || !f.keepUntaggedRow() {
		t.Error("without a filter every row stays")
	}
}

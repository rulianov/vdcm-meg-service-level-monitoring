package timeline

import (
	"fmt"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)

func sample() []Item {
	return []Item{
		{ID: "1", At: t0.Add(1 * time.Hour), Kind: KindState, Title: "OK → ALARM", Severity: "major"},
		{ID: "2", At: t0.Add(1 * time.Hour), Kind: KindAlarm, Sub: "raised", Title: "TS Loss", Severity: "critical", EntityID: "e1", Entity: "Output 1", VDCMName: "edge-a"},
		{ID: "3", At: t0.Add(2 * time.Hour), Kind: KindAlarm, Sub: "cleared", Title: "TS Loss", Severity: "critical", EntityID: "e1", Entity: "Output 1", VDCMName: "edge-a"},
		{ID: "4", At: t0.Add(3 * time.Hour), Kind: KindAlarm, Sub: "raised", Title: "CC Error", Severity: "minor", EntityID: "e2", Entity: "Input 7", VDCMName: "edge-b"},
		{ID: "5", At: t0.Add(4 * time.Hour), Kind: KindFailover, Title: "Failover", Severity: "warning"},
		{ID: "6", At: t0.Add(5 * time.Hour), Kind: KindConfigChange, Title: "added output_service News", Actor: "discovery"},
	}
}

func ids(items []Item) string {
	s := ""
	for _, it := range items {
		s += it.ID
	}
	return s
}

func TestSelectOrdersNewestFirstWithStableTies(t *testing.T) {
	got, total := Select(sample(), Query{})
	if total != 6 || ids(got) != "654312" {
		t.Fatalf("%d %s", total, ids(got))
	}
	// Same instant: by ID, so a page boundary never swaps them.
	if got[4].ID != "1" || got[5].ID != "2" {
		t.Fatalf("%s", ids(got))
	}
	asc, _ := Select(sample(), Query{Ascending: true})
	if ids(asc) != "123456" {
		t.Fatalf("%s", ids(asc))
	}
}

func TestSelectFilters(t *testing.T) {
	for _, tc := range []struct {
		name string
		q    Query
		want string
	}{
		{"kind", Query{Kinds: []string{KindAlarm}}, "432"},
		{"two kinds", Query{Kinds: []string{KindFailover, KindConfigChange}}, "65"},
		{"severity", Query{Severities: []string{"critical"}}, "32"},
		{"severity and kind", Query{Severities: []string{"critical", "minor"}, Kinds: []string{KindAlarm}}, "432"},
		{"entity", Query{EntityID: "e2"}, "4"},
		{"text in title", Query{Text: "cc err"}, "4"},
		{"text in entity", Query{Text: "output 1"}, "32"},
		{"text in vDCM name", Query{Text: "EDGE-B"}, "4"},
		{"text in actor", Query{Text: "discovery"}, "6"},
		{"nothing", Query{Text: "zzz"}, ""},
	} {
		got, total := Select(sample(), tc.q)
		if ids(got) != tc.want || total != len(tc.want) {
			t.Errorf("%s: got %q (%d) want %q", tc.name, ids(got), total, tc.want)
		}
	}
}

func TestSelectPagesAndTotalIsBeforePaging(t *testing.T) {
	got, total := Select(sample(), Query{Limit: 4, Offset: 0})
	if total != 6 || ids(got) != "6543" {
		t.Fatalf("%d %s", total, ids(got))
	}
	got, total = Select(sample(), Query{Limit: 4, Offset: 4})
	if total != 6 || ids(got) != "12" {
		t.Fatalf("%d %s", total, ids(got))
	}
	got, total = Select(sample(), Query{Limit: 4, Offset: 40})
	if total != 6 || len(got) != 0 {
		t.Fatalf("%d %v", total, got)
	}
}

func TestSelectTenThousandItemsPagesWithoutLoss(t *testing.T) {
	var items []Item
	for i := 0; i < 10000; i++ {
		items = append(items, Item{ID: fmt.Sprintf("%05d", i), At: t0.Add(time.Duration(i) * time.Second), Kind: KindAlarm, Title: "x"})
	}
	seen := map[string]bool{}
	for off := 0; ; off += 1000 {
		page, total := Select(items, Query{Limit: 1000, Offset: off})
		if total != 10000 {
			t.Fatal(total)
		}
		if len(page) == 0 {
			break
		}
		for _, it := range page {
			seen[it.ID] = true
		}
	}
	if len(seen) != 10000 {
		t.Fatalf("%d", len(seen))
	}
}

func TestDescribeEvent(t *testing.T) {
	title, _ := describeEvent("config_change", "News", "edge-a", []byte(`{"change":"added","kind":"output_service","name":"News HD"}`))
	if title != "added output service News HD" {
		t.Fatal(title)
	}
	title, _ = describeEvent("config_change", "Entity", "edge-a", []byte(`{"change":"modified","kind":"source"}`))
	if title != "modified source Entity" {
		t.Fatal(title)
	}
	title, detail := describeEvent("ack", "", "", []byte(`{"comment":"known issue"}`))
	if title != "Acknowledged" || detail != "known issue" {
		t.Fatal(title, detail)
	}
}

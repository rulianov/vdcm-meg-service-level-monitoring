package query

import (
	"fmt"
	"testing"
	"time"
)

var g0 = time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)

func row(id, health string, sinceMin int) unhealthyRow {
	return unhealthyRow{ID: id, Name: "svc-" + id, Health: health, Since: g0.Add(time.Duration(sinceMin) * time.Minute)}
}

func inIncident(r unhealthyRow, inc, sev string, acked bool) unhealthyRow {
	r.Incident, r.IncidentSev, r.IncidentAcked = inc, sev, acked
	return r
}

func withAlarm(r unhealthyRow, sev string, acked bool) unhealthyRow {
	r.AlarmSev, r.AlarmAcked = sev, acked
	return r
}

func ids(g groupDraft) string {
	s := ""
	for _, m := range g.Members {
		s += m.ID + " "
	}
	return s
}

func TestServicesOfOneIncidentCollapseIntoOneGroup(t *testing.T) {
	var rows []unhealthyRow
	for i := 0; i < 14; i++ {
		rows = append(rows, withAlarm(inIncident(row(fmt.Sprintf("s%02d", i), "ALARM", i), "inc-1", "critical", false), "critical", false))
	}
	rows = append(rows, withAlarm(row("lone", "ALARM", 3), "major", false))
	gs := groupUnhealthy(rows)
	if len(gs) != 2 {
		t.Fatalf("groups = %d, want 2 (the incident and the lone service)", len(gs))
	}
	if gs[0].Incident != "inc-1" || len(gs[0].Members) != 14 {
		t.Fatalf("%+v", gs[0])
	}
	if gs[1].Incident != "" || gs[1].Members[0].ID != "lone" {
		t.Fatalf("%+v", gs[1])
	}
	// Every service is in exactly one group: the counts add up.
	n := 0
	for _, g := range gs {
		n += len(g.Members)
	}
	if n != len(rows) {
		t.Fatalf("%d services in groups, %d unhealthy", n, len(rows))
	}
	// The lead is the worst/longest member: the earliest start among equals.
	if gs[0].Members[0].ID != "s00" {
		t.Fatalf("lead %s", gs[0].Members[0].ID)
	}
}

func TestLeadIsTheWorstService(t *testing.T) {
	rows := []unhealthyRow{
		withAlarm(inIncident(row("warn", "WARNING", 0), "i", "critical", false), "warning", false),
		withAlarm(inIncident(row("alarm-minor", "ALARM", 5), "i", "critical", false), "minor", false),
		withAlarm(inIncident(row("alarm-crit", "ALARM", 9), "i", "critical", false), "critical", false),
		inIncident(row("unknown", "UNKNOWN", 0), "i", "critical", false),
	}
	g := groupUnhealthy(rows)[0]
	if got := ids(g); got != "alarm-crit alarm-minor warn unknown " {
		t.Fatalf("order %q", got)
	}
}

func TestGroupOrderFollowsTheDesign(t *testing.T) {
	// UI_DESIGN §4.1: state, then highest severity, then unacknowledged first, then longest duration.
	rows := []unhealthyRow{
		withAlarm(row("unk", "UNKNOWN", 0), "", false),
		withAlarm(row("warn-major", "WARNING", 0), "major", false),
		withAlarm(row("alarm-minor-new", "ALARM", 50), "minor", false),
		withAlarm(row("alarm-minor-old", "ALARM", 10), "minor", false),
		withAlarm(row("alarm-minor-acked", "ALARM", 1), "minor", true),
		withAlarm(row("alarm-crit", "ALARM", 40), "critical", false),
		inIncident(withAlarm(row("grp-a", "ALARM", 60), "major", false), "inc", "critical", false), // incident severity wins
		inIncident(withAlarm(row("grp-b", "ALARM", 61), "minor", false), "inc", "critical", false),
	}
	var got []string
	for _, g := range groupUnhealthy(rows) {
		got = append(got, g.Members[0].ID)
	}
	want := []string{"alarm-crit", "grp-a", "alarm-minor-old", "alarm-minor-new", "alarm-minor-acked", "warn-major", "unk"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("order\n got %v\nwant %v", got, want)
	}
}

func TestAcknowledgedIncidentSortsAfterUnacknowledged(t *testing.T) {
	rows := []unhealthyRow{
		inIncident(row("acked", "ALARM", 0), "i1", "major", true),
		inIncident(row("open", "ALARM", 30), "i2", "major", false),
	}
	gs := groupUnhealthy(rows)
	if gs[0].Members[0].ID != "open" {
		t.Fatalf("an unacknowledged incident comes first even though the other lasted longer: %s", gs[0].Members[0].ID)
	}
}

func TestGroupingIsStable(t *testing.T) {
	// Equal in every respect: name and ID break the tie, whatever the input order.
	a := []unhealthyRow{row("b", "WARNING", 0), row("a", "WARNING", 0), row("c", "WARNING", 0)}
	b := []unhealthyRow{a[2], a[0], a[1]}
	ga, gb := groupUnhealthy(a), groupUnhealthy(b)
	for i := range ga {
		if ga[i].Members[0].ID != gb[i].Members[0].ID {
			t.Fatalf("order depends on input order: %v vs %v", ga, gb)
		}
	}
	if ga[0].Members[0].ID != "a" {
		t.Fatalf("%s", ga[0].Members[0].ID)
	}
}

func TestNoServicesNoGroups(t *testing.T) {
	if gs := groupUnhealthy(nil); len(gs) != 0 {
		t.Fatalf("%v", gs)
	}
}

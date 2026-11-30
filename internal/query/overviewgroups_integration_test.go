//go:build integration

package query

import (
	"context"
	"fmt"
	"testing"
	"time"
)

type ovGroups struct {
	Services  map[string]int
	Unhealthy struct {
		Items []struct{ ID, Name, Health string }
		Total int
		// Groups is the grouped form of the same services.
		Groups []struct {
			Incident *struct {
				ID, Title, Severity, State string
				AffectedServices           struct{ Count int }
			}
			Lead struct {
				ID, Name, Health string
				Protected        bool
				Notes            []string
			}
			Others           int
			Members          []struct{ ID, Name string }
			MembersTruncated bool
		}
		GroupTotal      int
		GroupedServices int
	}
}

func TestOverviewGroupsServicesByIncident(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	id := func(sql string, args ...any) string {
		t.Helper()
		var v string
		if err := e.pool.QueryRow(ctx, sql, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return v
	}
	base := time.Now().Add(-3 * time.Hour)
	var svcIDs []string
	svc := func(name, health string, startMin int) string {
		sid := id(`INSERT INTO service (name, health, health_since, anchor_key) VALUES ($1,$2,$3,$4) RETURNING id::text`,
			name+"-"+e.tag, health, base.Add(time.Duration(startMin)*time.Minute), e.id+":ovg-"+name)
		svcIDs = append(svcIDs, sid)
		return sid
	}
	inc := func(title, sev, state string, openedMin int) string {
		return id(`INSERT INTO incident (title, severity, state, opened_at) VALUES ($1,$2,$3,$4) RETURNING id::text`,
			title+"-"+e.tag, sev, state, base.Add(time.Duration(openedMin)*time.Minute))
	}
	link := func(incID, sid, impact string, open bool) {
		var until any
		if !open {
			until = base
		}
		exec(`INSERT INTO incident_service (incident_id, service_id, impact, until) VALUES ($1::uuid,$2::uuid,$3,$4)`, incID, sid, impact, until)
	}
	t.Cleanup(func() {
		for _, sid := range svcIDs {
			_, _ = e.pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, sid)
		}
		_, _ = e.pool.Exec(ctx, `DELETE FROM incident WHERE title LIKE '%-'||$1`, e.tag)
	})

	i1 := inc("Input TS loss", "critical", "open", 1)
	i2 := inc("Backup input down", "warning", "open", 2)
	i3 := inc("Redundancy note", "warning", "open", 3)
	i4 := inc("Old failure", "critical", "resolved", 0)

	var a []string
	for n := 1; n <= 4; n++ {
		s := svc(fmt.Sprintf("ovg-a%d", n), "ALARM", n)
		link(i1, s, "service", true)
		a = append(a, s)
	}
	both := svc("ovg-a5", "ALARM", 9) // in a critical incident on the service itself and a minor one on its redundancy
	link(i1, both, "service", true)
	link(i3, both, "redundancy", true)
	healthy := svc("ovg-ok", "OK", 0) // affected, but not unhealthy: not in any group
	link(i1, healthy, "service", true)
	old := svc("ovg-resolved", "ALARM", 5) // only a resolved incident: a row of its own
	link(i4, old, "service", true)
	gone := svc("ovg-gone", "ALARM", 6) // its link to the open incident has ended
	link(i1, gone, "service", false)
	w1 := svc("ovg-w1", "WARNING", 7)
	link(i2, w1, "redundancy", true)
	prot := svc("ovg-prot", "WARNING", 8) // protected, no incident
	exec(`UPDATE service SET protected = true WHERE id::text=$1`, prot)
	unk := svc("ovg-unk", "UNKNOWN", 4)

	var ov ovGroups
	if code := e.get("/api/v1/overview", &ov); code != 200 {
		t.Fatalf("%d", code)
	}
	u := ov.Unhealthy
	mine := map[string]bool{}
	for _, s := range svcIDs {
		mine[s] = true
	}

	// The totals of the grouped form add up to the unhealthy services.
	sum := 0
	for _, g := range u.Groups {
		sum += 1 + g.Others
		if g.Others != len(g.Members) && !g.MembersTruncated {
			t.Fatalf("others %d but %d members listed", g.Others, len(g.Members))
		}
	}
	if sum != u.GroupedServices {
		t.Fatalf("groupedServices %d, groups hold %d", u.GroupedServices, sum)
	}
	if u.GroupTotal <= len(u.Groups) && u.GroupedServices != u.Total {
		t.Fatalf("every group is returned but %d of %d unhealthy services are grouped", u.GroupedServices, u.Total)
	}
	if u.GroupTotal > u.Total {
		t.Fatalf("%d groups for %d services", u.GroupTotal, u.Total)
	}

	// Find the rows of this test, in the order the response has them.
	var rows []int
	for i, g := range u.Groups {
		if mine[g.Lead.ID] {
			rows = append(rows, i)
		}
	}
	if len(rows) != 6 {
		t.Fatalf("%d rows of this test, want 6 (incident 1, the resolved one, the one whose link ended, incident 2, protected, unknown)", len(rows))
	}
	g1 := u.Groups[rows[0]]
	if g1.Incident == nil || g1.Incident.ID != i1 || g1.Others != 4 || len(g1.Members) != 4 {
		t.Fatalf("the five services of incident 1 are one row: %+v", g1)
	}
	if g1.Incident.Severity != "critical" || g1.Incident.State != "open" || g1.Incident.AffectedServices.Count != 6 {
		t.Fatalf("the incident carries what the row needs: %+v", g1.Incident)
	}
	if g1.Lead.ID != a[0] {
		t.Fatalf("the lead is the one that has been in ALARM the longest, got %s", g1.Lead.Name)
	}
	listed := map[string]bool{g1.Lead.ID: true}
	for _, m := range g1.Members {
		listed[m.ID] = true
	}
	for _, want := range append(append([]string{}, a...), both) {
		if !listed[want] {
			t.Fatalf("service %s missing from the group", want)
		}
	}
	if listed[healthy] || listed[gone] {
		t.Fatalf("a healthy service and one whose link to the incident ended are not members")
	}
	// A service in two incidents is grouped under the one that hits the service itself.
	for _, g := range u.Groups {
		if g.Incident != nil && g.Incident.ID == i3 {
			t.Fatalf("the redundancy-only incident must not take a service the critical one has")
		}
	}

	g2 := u.Groups[rows[1]]
	if g2.Lead.ID != old || g2.Incident != nil || g2.Others != 0 {
		t.Fatalf("a service whose incident is resolved stands alone: %+v", g2)
	}
	if g := u.Groups[rows[2]]; g.Lead.ID != gone || g.Incident != nil {
		t.Fatalf("a service whose link to the incident ended stands alone: %+v", g)
	}
	g3 := u.Groups[rows[3]]
	if g3.Lead.ID != w1 || g3.Incident == nil || g3.Incident.ID != i2 || g3.Others != 0 {
		t.Fatalf("%+v", g3)
	}
	g4 := u.Groups[rows[4]]
	if g4.Lead.ID != prot || g4.Incident != nil || !g4.Lead.Protected {
		t.Fatalf("%+v", g4)
	}
	if u.Groups[rows[5]].Lead.ID != unk {
		t.Fatalf("UNKNOWN comes last: %+v", u.Groups[rows[5]])
	}

	// The flat list is as before: one entry per service, no groups in it.
	seen := 0
	for _, it := range u.Items {
		if mine[it.ID] {
			seen++
		}
	}
	if seen != 10 { // every unhealthy service of this test, once, whatever the grouping
		t.Fatalf("flat items: %d of this test's 10 unhealthy services", seen)
	}
}

package incident

import (
	"fmt"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)

func at(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func mkAlarm(id, entity, vdcm, name, cat, sev string, open int) Alarm {
	return Alarm{ID: id, EntityID: entity, VDCMID: vdcm, Name: name, Category: cat, Severity: sev, State: "open", Origin: "vdcm", OpenedAt: at(open)}
}

// chain builds the upstream map of a straight line of entities e0 -> e1 -> ...
func chain(n int) map[string][]Upstream {
	up := map[string][]Upstream{}
	for i := 1; i < n; i++ {
		for d := 1; d <= i; d++ {
			up[fmt.Sprintf("e%d", i)] = append(up[fmt.Sprintf("e%d", i)], Upstream{EntityID: fmt.Sprintf("e%d", i-d), VDCMID: fmt.Sprintf("v%d", (i-d)/2), Depth: d})
		}
	}
	return up
}

func active(svc string) []Position { return []Position{{ServiceID: svc, Active: true}} }

func positions(n int, svc string) map[string][]Position {
	m := map[string][]Position{}
	for i := 0; i < n; i++ {
		m[fmt.Sprintf("e%d", i)] = active(svc)
	}
	return m
}

func TestChainLossAtStageOneIsOneIncident(t *testing.T) { // INC-01, S-CHAIN
	in := Input{
		Upstream:  chain(6),
		Positions: positions(6, "svc"),
		Alarms: []Alarm{
			mkAlarm("a0", "e0", "v0", "Input Loss", "loss", "critical", 0),
			mkAlarm("a2", "e2", "v1", "TS Loss", "loss", "critical", 2),
			mkAlarm("a4", "e4", "v2", "Service Loss", "loss", "critical", 3),
			mkAlarm("a5", "e5", "v2", "TS Out Loss", "loss", "critical", 4),
		},
	}
	r := Compute(in)
	if len(r.Incidents) != 1 {
		t.Fatalf("incidents = %+v", r.Incidents)
	}
	p := r.Incidents[0]
	if p.RootAlarmID != "a0" || len(p.Members) != 4 || p.Members[0] != "a0" {
		t.Fatalf("root %s members %v", p.RootAlarmID, p.Members)
	}
	if len(p.Services) != 1 || p.Services["svc"] != ImpactService || p.Severity != "critical" {
		t.Fatalf("services %v severity %s: the three hops' service is listed once", p.Services, p.Severity)
	}
	if r.Alarms["a0"].Role != RoleRoot || r.Alarms["a4"].Role != RoleConsequential || r.Alarms["a4"].RootID != "a0" {
		t.Fatalf("roles %+v", r.Alarms)
	}
}

func TestSourceLossWithTenServices(t *testing.T) { // INC-03, S-MPTS
	in := Input{Upstream: map[string][]Upstream{}, Positions: map[string][]Position{}}
	in.Alarms = append(in.Alarms, mkAlarm("src", "src", "v0", "TS Loss", "loss", "critical", 0))
	for i := 0; i < 10; i++ {
		sid := fmt.Sprintf("s%d", i)
		in.Positions["src"] = append(in.Positions["src"], Position{ServiceID: sid, Active: true})
		ent := fmt.Sprintf("in%d", i)
		in.Positions[ent] = active(sid)
		in.Upstream[ent] = []Upstream{{EntityID: "src", VDCMID: "v0", Depth: 1}}
		in.Alarms = append(in.Alarms, mkAlarm(fmt.Sprintf("a%d", i), ent, "v0", "Service Loss", "loss", "critical", 1))
	}
	r := Compute(in)
	if len(r.Incidents) != 1 || len(r.Incidents[0].Services) != 10 || len(r.Incidents[0].Members) != 11 {
		t.Fatalf("%d incidents, %+v", len(r.Incidents), r.Incidents)
	}
}

func TestRootClearsButDownstreamAlarmStays(t *testing.T) { // INC-02
	in := Input{Upstream: chain(3), Positions: positions(3, "svc")}
	root, down := mkAlarm("root", "e0", "v0", "Input Loss", "loss", "critical", 0), mkAlarm("down", "e2", "v1", "Service Loss", "loss", "critical", 1)
	r := Compute(Input{Upstream: in.Upstream, Positions: in.Positions, Alarms: []Alarm{root, down}})
	if len(r.Incidents) != 1 {
		t.Fatal(r.Incidents)
	}
	ex := Existing{ID: "I1", RootAlarmID: "root", OpenedAt: at(0), PeakSeverity: "critical", ServiceCount: 1}
	root.IncidentID, down.IncidentID = "I1", "I1"

	// The root has cleared a moment ago: it keeps its place so that the rest can follow.
	root.Ghost = true
	r = Compute(Input{Upstream: in.Upstream, Positions: in.Positions, Alarms: []Alarm{root, down}, Incidents: []Existing{ex}})
	if len(r.Incidents) != 1 || r.Incidents[0].ID != "I1" || len(r.Resolved) != 0 {
		t.Fatalf("during the grace the incident continues: %+v %+v", r.Incidents, r.Resolved)
	}

	// The grace has passed: the leftover is promoted to an incident of its own.
	r = Compute(Input{Upstream: in.Upstream, Positions: in.Positions, Alarms: []Alarm{down}, Incidents: []Existing{ex}})
	if len(r.Incidents) != 1 || r.Incidents[0].ID != "" || r.Incidents[0].RootAlarmID != "down" {
		t.Fatalf("promotion: %+v", r.Incidents)
	}
	if len(r.Resolved) != 1 || r.Resolved[0].ID != "I1" || r.Resolved[0].MergedInto != "" {
		t.Fatalf("the old incident ends: %+v", r.Resolved)
	}
	if r.Alarms["down"].Role != RoleRoot {
		t.Fatal("the leftover is a root now")
	}
}

func TestQualityAlarmsAreNeverRootsOfLossAlarms(t *testing.T) { // INC-07
	in := Input{Upstream: chain(3), Positions: positions(3, "svc"), Alarms: []Alarm{
		mkAlarm("q", "e0", "v0", "PTS Error", "etr290_p2", "minor", 0),
		mkAlarm("l", "e2", "v1", "Service Loss", "loss", "critical", 1),
	}}
	r := Compute(in)
	if len(r.Incidents) != 2 {
		t.Fatalf("a quality alarm upstream does not explain a loss: %+v", r.Incidents)
	}
	if r.Alarms["q"].Role != RoleRoot || r.Alarms["l"].Role != RoleRoot {
		t.Fatal("both are roots of their own incidents")
	}
}

func TestTimeWindow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		upstream int // seconds after the downstream alarm
		one      bool
	}{
		{"upstream 9 s later", 9, true},
		{"upstream exactly at the window", 10, true},
		{"upstream 11 s later", 11, false},
		{"upstream long before", -600, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Compute(Input{Upstream: chain(2), Positions: positions(2, "svc"), Alarms: []Alarm{
				mkAlarm("down", "e1", "v0", "TS Loss", "loss", "critical", 100),
				mkAlarm("up", "e0", "v0", "Input Loss", "loss", "critical", 100+tc.upstream),
			}})
			if (len(r.Incidents) == 1) != tc.one {
				t.Fatalf("%d incidents", len(r.Incidents))
			}
		})
	}
}

func TestImpactOfRedundancyAndUnroutedEntities(t *testing.T) { // INC-04, INC-05, S-PAIR
	pos := map[string][]Position{
		"main":   {{ServiceID: "svc", Active: false}}, // failed over: the main leg is standby
		"backup": {{ServiceID: "svc", Active: true}},
	}
	main := mkAlarm("m", "main", "v0", "Input Loss", "loss", "critical", 0)
	r := Compute(Input{Positions: pos, Alarms: []Alarm{main}})
	if r.Alarms["m"].Impact != ImpactRedundancy || r.Incidents[0].Severity != "warning" || r.Incidents[0].Services["svc"] != ImpactRedundancy {
		t.Fatalf("main fails, backup carries: %+v %+v", r.Alarms["m"], r.Incidents)
	}
	both := Compute(Input{Positions: pos, Alarms: []Alarm{main, mkAlarm("b", "backup", "v1", "Input Loss", "loss", "critical", 5)}})
	if both.Alarms["b"].Impact != ImpactService {
		t.Fatalf("%+v", both.Alarms["b"])
	}
	var worst string
	for _, p := range both.Incidents {
		if sevRank(p.Severity) > sevRank(worst) {
			worst = p.Severity
		}
		if p.Services["svc"] == ImpactService && p.Severity != "critical" {
			t.Fatalf("backup also failed: %+v", p)
		}
	}
	if worst != "critical" {
		t.Fatalf("worst = %s", worst)
	}

	unrouted := Compute(Input{Alarms: []Alarm{mkAlarm("u", "orphan", "v0", "Input Loss", "loss", "critical", 0)}})
	if unrouted.Alarms["u"].Impact != ImpactNone || unrouted.Alarms["u"].Role != RoleStandalone || len(unrouted.Incidents) != 0 {
		t.Fatalf("an alarm on an unrouted input has no impact and no incident: %+v", unrouted)
	}
	red := Compute(Input{Positions: map[string][]Position{"e": active("svc")}, Alarms: []Alarm{mkAlarm("r", "e", "v0", "Bond Degraded", "redundancy", "warning", 0)}})
	if red.Alarms["r"].Impact != ImpactRedundancy {
		t.Fatalf("a redundancy alarm is redundancy impact: %+v", red.Alarms["r"])
	}
}

func unreachable(id, vdcm string, open int) Alarm {
	return Alarm{ID: id, VDCMID: vdcm, Name: "vdcm_unreachable", Category: "equipment", Severity: "major", State: "open", Origin: "monitor", OpenedAt: at(open)}
}

func TestUnreachableVDCMs(t *testing.T) { // INC-10, INC-11
	vs := map[string][]string{"v1": {"s1", "s2"}, "v2": {"s2"}, "v3": {"s3"}, "v4": {"s4"}}
	one := Compute(Input{VDCMServices: vs, Alarms: []Alarm{unreachable("u1", "v1", 0)}})
	if len(one.Incidents) != 1 || len(one.Incidents[0].Services) != 2 {
		t.Fatalf("%+v", one.Incidents)
	}
	two := Compute(Input{VDCMServices: vs, Alarms: []Alarm{unreachable("u1", "v1", 0), unreachable("u2", "v2", 1)}})
	if len(two.Incidents) != 2 {
		t.Fatalf("two unreachable vDCMs stay two incidents: %d", len(two.Incidents))
	}
	four := Compute(Input{VDCMServices: vs, Alarms: []Alarm{unreachable("u1", "v1", 0), unreachable("u2", "v2", 1), unreachable("u3", "v3", 2), unreachable("u4", "v4", 2)}})
	if len(four.Incidents) != 1 || four.Incidents[0].Kind != "connectivity" || four.Incidents[0].Title != "4 devices unreachable" ||
		len(four.Incidents[0].Services) != 4 || four.Incidents[0].RootAlarmID != "u1" {
		t.Fatalf("%+v", four.Incidents)
	}
}

func TestUnreachableExplainsAlarmsOnAndDownstreamOfIt(t *testing.T) {
	up := map[string][]Upstream{"far": {{EntityID: "near", VDCMID: "v1", Depth: 1}}}
	pos := map[string][]Position{"near": active("s"), "far": active("s"), "own": active("s")}
	r := Compute(Input{
		Upstream: up, Positions: pos, VDCMServices: map[string][]string{"v1": {"s"}},
		Alarms: []Alarm{
			unreachable("u", "v1", 0),
			mkAlarm("own", "own", "v1", "Service Loss", "loss", "critical", 2),
			mkAlarm("far", "far", "v2", "TS Loss", "loss", "critical", 3),
		},
	})
	if len(r.Incidents) != 1 || r.Incidents[0].RootAlarmID != "u" || len(r.Incidents[0].Members) != 3 {
		t.Fatalf("%+v", r.Incidents)
	}
	// An alarm that was open long before the vDCM went away is not explained by it.
	r = Compute(Input{Positions: pos, VDCMServices: map[string][]string{"v1": {"s"}}, Alarms: []Alarm{
		unreachable("u", "v1", 600), mkAlarm("own", "own", "v1", "Service Loss", "loss", "critical", 0)}})
	if len(r.Incidents) != 2 {
		t.Fatalf("%+v", r.Incidents)
	}
}

func TestIncidentContinuesAndEscalates(t *testing.T) {
	a := mkAlarm("a", "e0", "v0", "Input Loss", "loss", "major", 0)
	a.IncidentID = "I1"
	ex := Existing{ID: "I1", RootAlarmID: "a", OpenedAt: at(0), PeakSeverity: "major", ServiceCount: 1}
	r := Compute(Input{Positions: positions(1, "s1"), Alarms: []Alarm{a}, Incidents: []Existing{ex}})
	if r.Incidents[0].ID != "I1" || r.Incidents[0].Escalated {
		t.Fatalf("nothing changed: %+v", r.Incidents[0])
	}
	pos := positions(1, "s1")
	pos["e0"] = append(pos["e0"], Position{ServiceID: "s2", Active: true})
	r = Compute(Input{Positions: pos, Alarms: []Alarm{a}, Incidents: []Existing{ex}})
	if !r.Incidents[0].Escalated {
		t.Fatal("a service was added")
	}
	a.Severity = "critical"
	r = Compute(Input{Positions: positions(1, "s1"), Alarms: []Alarm{a}, Incidents: []Existing{ex}})
	if !r.Incidents[0].Escalated {
		t.Fatal("the severity rose")
	}
}

func TestLateUpstreamAlarmTakesOverTheIncident(t *testing.T) {
	down := mkAlarm("down", "e1", "v0", "TS Loss", "loss", "critical", 5)
	down.IncidentID = "I1"
	up := mkAlarm("up", "e0", "v0", "Input Loss", "loss", "critical", 8) // 3 s later: inside the window
	ex := Existing{ID: "I1", RootAlarmID: "down", OpenedAt: at(5), PeakSeverity: "critical", ServiceCount: 1}
	r := Compute(Input{Upstream: chain(2), Positions: positions(2, "s"), Alarms: []Alarm{down, up}, Incidents: []Existing{ex}})
	if len(r.Incidents) != 1 || r.Incidents[0].ID != "I1" || r.Incidents[0].RootAlarmID != "up" || len(r.Resolved) != 0 {
		t.Fatalf("the incident goes on with the new root: %+v %+v", r.Incidents, r.Resolved)
	}
}

func TestFlappingAlarmMarksTheIncident(t *testing.T) {
	a := mkAlarm("a", "e0", "v0", "PTS Discontinuity", "etr290_p2", "minor", 0)
	a.State = "flapping"
	r := Compute(Input{Positions: positions(1, "s"), Alarms: []Alarm{a}})
	if len(r.Incidents) != 1 || !r.Incidents[0].Flapping || r.Incidents[0].Severity != "minor" {
		t.Fatalf("%+v", r.Incidents)
	}
}

func TestSiblingAlarmsOnOneEntityAreOneIncident(t *testing.T) {
	in := Input{Positions: map[string][]Position{"ts": {{ServiceID: "s1", Active: true}, {ServiceID: "s2", Active: true}, {ServiceID: "s3", Active: true}}, "ts2": active("s9")}}
	in.Alarms = []Alarm{
		mkAlarm("p2", "ts", "v0", "PID Error", "etr290 p1", "major", 5),
		mkAlarm("p1", "ts", "v0", "PID Error", "etr290 p1", "major", 0),
		mkAlarm("p3", "ts", "v0", "PID Error", "etr290 p1", "major", 7),
		mkAlarm("other", "ts", "v0", "CC Error", "etr290 p1", "major", 1),
		mkAlarm("elsewhere", "ts2", "v0", "PID Error", "etr290 p1", "major", 2),
	}
	r := Compute(in)
	if len(r.Incidents) != 3 {
		t.Fatalf("want the PID Errors on ts, the CC Error on ts and the PID Error on ts2 as three incidents: %+v", r.Incidents)
	}
	var pid *Planned
	for i := range r.Incidents {
		if r.Incidents[i].RootAlarmID == "p1" {
			pid = &r.Incidents[i]
		}
	}
	if pid == nil || len(pid.Members) != 3 || pid.Members[0] != "p1" {
		t.Fatalf("PID Errors on ts: %+v", pid)
	}
	if len(pid.Services) != 3 || pid.Title != "PID Error" {
		t.Fatalf("services %v title %q: the incident lists every service on the entity", pid.Services, pid.Title)
	}
	if r.Alarms["p1"].Role != RoleRoot || r.Alarms["p3"].Role != RoleConsequential || r.Alarms["p3"].RootID != "p1" {
		t.Fatalf("roles %+v", r.Alarms)
	}
}

func TestSiblingIncidentsMergeIntoTheOldestExistingOne(t *testing.T) {
	in := Input{Positions: map[string][]Position{"ts": {{ServiceID: "s1", Active: true}, {ServiceID: "s2", Active: true}}}}
	a, b := mkAlarm("p1", "ts", "v0", "PID Error", "etr290 p1", "major", 0), mkAlarm("p2", "ts", "v0", "PID Error", "etr290 p1", "major", 5)
	a.IncidentID, b.IncidentID = "i1", "i2"
	in.Alarms = []Alarm{a, b}
	in.Incidents = []Existing{
		{ID: "i1", RootAlarmID: "p1", Kind: "alarm", OpenedAt: at(0), PeakSeverity: "major", ServiceCount: 1},
		{ID: "i2", RootAlarmID: "p2", Kind: "alarm", OpenedAt: at(5), PeakSeverity: "major", ServiceCount: 1},
	}
	r := Compute(in)
	if len(r.Incidents) != 1 || r.Incidents[0].ID != "i1" || !r.Incidents[0].Escalated {
		t.Fatalf("incidents %+v: i1 continues and grows to two services", r.Incidents)
	}
	if len(r.Resolved) != 1 || r.Resolved[0].ID != "i2" || r.Resolved[0].MergedInto != "i1" {
		t.Fatalf("resolved %+v", r.Resolved)
	}
}

func TestRunningOnBackupNeverOpensAnIncident(t *testing.T) {
	note := mkAlarm("n", "e0", "v0", "running_on_backup", "redundancy", "info", 0)
	note.Origin = "monitor"
	lost := mkAlarm("l", "e1", "v0", "redundancy_lost", "redundancy", "warning", 0)
	lost.Origin = "monitor"
	r := Compute(Input{Positions: positions(2, "svc"), Alarms: []Alarm{note, lost}})
	if len(r.Incidents) != 1 || r.Incidents[0].RootAlarmID != "l" {
		t.Fatalf("only redundancy_lost is an incident: %+v", r.Incidents)
	}
	if a := r.Alarms["n"]; a.Impact != ImpactRedundancy || a.Role != RoleStandalone {
		t.Fatalf("the state note still has its impact on the service and no incident: %+v", a)
	}
	if got := r.Incidents[0].Services["svc"]; got != ImpactRedundancy || r.Incidents[0].Severity != "warning" {
		t.Fatalf("%+v", r.Incidents[0])
	}
}

package incident

import (
	"testing"
	"time"

	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/service"
)

func rel(main, backup, entity string, active bool) service.BackupRelation {
	return service.BackupRelation{MainID: main, BackupID: backup, MainEntity: "m-" + main, BackupEntity: entity, VDCMID: "vx", Index: 1, Active: active, Kind: service.RelKindTSBackup}
}

func TestHeldRelationsHoldDownAndDrop(t *testing.T) {
	seen := map[relKey]time.Time{}
	r := rel("X", "Y", "B", true)
	k := keyOf(r)

	// Active and carried: it counts, and the time is noted.
	got := heldRelations(seen, []service.BackupRelation{r}, map[relKey]bool{k: true}, at(0), backupHold)
	if len(got) != 1 || !seen[k].Equal(at(0)) {
		t.Fatalf("active: %v seen %v", got, seen)
	}
	// The flag alone is not enough: the main's path must carry the input.
	fresh := map[relKey]time.Time{}
	if got := heldRelations(fresh, []service.BackupRelation{r}, map[relKey]bool{k: false}, at(0), backupHold); len(got) != 0 || len(fresh) != 0 {
		t.Fatalf("edge active but the device does not carry: %v", got)
	}
	// Standby for less than the hold: still counts. Past it: gone.
	r.Active = false
	if got := heldRelations(seen, []service.BackupRelation{r}, nil, at(20), backupHold); len(got) != 1 {
		t.Fatalf("within the hold: %v", got)
	}
	if got := heldRelations(seen, []service.BackupRelation{r}, nil, at(31), backupHold); len(got) != 0 {
		t.Fatalf("after the hold: %v", got)
	}
	// A flip back to active inside the hold restarts it.
	r.Active = true
	heldRelations(seen, []service.BackupRelation{r}, map[relKey]bool{k: true}, at(40), backupHold)
	r.Active = false
	if got := heldRelations(seen, []service.BackupRelation{r}, nil, at(65), backupHold); len(got) != 1 {
		t.Fatalf("the hold restarted at 40: %v", got)
	}
	// The relation disappears (edge removed, service retired): nothing is held.
	if got := heldRelations(seen, nil, nil, at(66), backupHold); len(got) != 0 || len(seen) != 0 {
		t.Fatalf("relation gone: %v %v", got, seen)
	}
}

// backupGraphs is the stored path of the backup service Y: a hop on the source device with two outputs (j_out live,
// j_alt on a standby leg), a receive-only hop on the xCoder with the backup input B, and edges into B.
func backupGraphs() map[string]*path.Graph {
	node := func(id, vdcm string, active bool) path.Node {
		return path.Node{Entity: path.EntityRef{EntityID: id, VDCMID: vdcm}, Active: active}
	}
	g := &path.Graph{
		Stages: []path.Stage{
			{Index: 1, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: "vs"}, Active: true, Outputs: []path.Node{node("j_out", "vs", true), node("j_alt", "vs", false)}}}},
			{Index: 2, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: "vx"}, Active: true, Inputs: []path.Node{node("B", "vx", true)}}}},
		},
		Edges: []path.Edge{
			{FromEntity: "j_up", ToEntity: "j_out"}, {FromEntity: "j_out", ToEntity: "B"}, {FromEntity: "j_alt", ToEntity: "B"},
		},
	}
	return map[string]*path.Graph{"Y": g}
}

func TestDerivedPositions(t *testing.T) {
	ents := []string{"j_up", "j_out", "j_alt", "B", "m_only", "other", "both"}
	memberOf := map[string][]string{
		"j_up": {"Y"}, "j_out": {"Y"}, "j_alt": {"Y"}, "B": {"X", "Y"}, "m_only": {"X"}, "other": {"Z"}, "both": {"X", "Y"},
	}
	receiverOf := map[[2]string]bool{{"B", "Y"}: true}
	vdcmOf := map[string]string{"j_up": "vs", "j_out": "vs", "j_alt": "vs", "B": "vx"}
	graphs := backupGraphs()
	// "both" is a member of X as well: it is in the chain only if the graph says so, which it does not here.
	rels := []service.BackupRelation{rel("X", "Y", "B", true)}
	got := derivedPositions(rels, ents, memberOf, receiverOf, graphs, vdcmOf)

	// The live chain of Y hits X: the output, and what is upstream of it (not placed in the graph, the device is live).
	for _, en := range []string{"j_out", "j_up"} {
		if len(got[en]) != 1 || got[en][0] != (Position{ServiceID: "X", Active: true}) {
			t.Errorf("%s: %+v", en, got[en])
		}
	}
	for _, en := range []string{
		"j_alt",  // on the backup's own standby leg: it does not hit Y, so it does not hit X
		"B",      // a receive-only input of Y and a real member of X: its own position stands, nothing is derived
		"m_only", // not in Y's chain
		"other",  // not in Y
		"both",
	} {
		if len(got[en]) != 0 {
			t.Errorf("%s must get no derived position: %+v", en, got[en])
		}
	}

	// No relation, no position (the regression of the same-name case and of a standby backup).
	if got := derivedPositions(nil, ents, memberOf, receiverOf, graphs, vdcmOf); len(got) != 0 {
		t.Errorf("no relation: %+v", got)
	}
	// The backup's path is unknown: nothing can be derived.
	if got := derivedPositions(rels, ents, memberOf, receiverOf, map[string]*path.Graph{}, vdcmOf); len(got) != 0 {
		t.Errorf("no graph: %+v", got)
	}

	// Two mains of one backup (a merged FIESTA, or two services on the same device): each gets its position, once,
	// also when a twin edge repeats the relation.
	rels = []service.BackupRelation{rel("X", "Y", "B", true), rel("X2", "Y", "B", true), rel("X", "Y", "B", true)}
	got = derivedPositions(rels, ents, memberOf, receiverOf, graphs, vdcmOf)
	if len(got["j_out"]) != 2 || got["j_out"][0].ServiceID != "X" || got["j_out"][1].ServiceID != "X2" {
		t.Errorf("two mains: %+v", got["j_out"])
	}
}

// The same alarm set with and without the derived position forms the same incident; the main is one more affected
// service and the incident escalates once for it.
func TestDerivedPositionAddsTheMainToTheSameIncident(t *testing.T) {
	alarms := []Alarm{
		mkAlarm("a1", "j_up", "vs", "Input Loss", "loss", "critical", 0),
		mkAlarm("a2", "j_out", "vs", "Output Loss", "loss", "critical", 1),
	}
	up := map[string][]Upstream{
		"j_out": {{EntityID: "j_up", VDCMID: "vs", Depth: 1}},
	}
	base := func() map[string][]Position {
		return map[string][]Position{
			"j_up": active("Y"), "j_out": active("Y"),
			"B": {{ServiceID: "Y", Active: true, Receiver: true}, {ServiceID: "X", Active: false}}, // standby: the real membership
		}
	}
	existing := []Existing{{ID: "inc", RootAlarmID: "a1", Kind: "alarm", OpenedAt: at(0), PeakSeverity: "critical", ServiceCount: 1, Title: "Input Loss", Severity: "critical"}}
	for i := range alarms {
		alarms[i].IncidentID = "inc"
	}

	without := Compute(Input{Alarms: alarms, Upstream: up, Positions: base(), Incidents: existing})
	pos := base()
	pos["j_up"] = append(pos["j_up"], Position{ServiceID: "X", Active: true})
	pos["j_out"] = append(pos["j_out"], Position{ServiceID: "X", Active: true})
	with := Compute(Input{Alarms: alarms, Upstream: up, Positions: pos, Incidents: existing})

	if len(without.Incidents) != 1 || len(with.Incidents) != 1 {
		t.Fatalf("incidents: %d without, %d with", len(without.Incidents), len(with.Incidents))
	}
	a, b := without.Incidents[0], with.Incidents[0]
	if a.ID != "inc" || b.ID != "inc" || a.RootAlarmID != "a1" || b.RootAlarmID != "a1" || len(a.Members) != 2 || len(b.Members) != 2 {
		t.Fatalf("one incident, one root cause: %+v / %+v", a, b)
	}
	if a.Services["X"] != "" || b.Services["X"] != ImpactService || b.Services["Y"] != ImpactService {
		t.Fatalf("services: without %v with %v", a.Services, b.Services)
	}
	if a.Escalated {
		t.Fatalf("standby: nothing new for the incident %+v", a)
	}
	if !b.Escalated {
		t.Fatalf("the main is one more affected service: the incident escalates %+v", b)
	}
	if with.Alarms["a2"].Services["X"] != ImpactService || without.Alarms["a2"].Services["X"] != "" {
		t.Fatalf("alarm impact: with %v without %v", with.Alarms["a2"].Services, without.Alarms["a2"].Services)
	}
	// Once the incident knows X, a steady state does not escalate again.
	existing[0].ServiceCount = 2
	if again := Compute(Input{Alarms: alarms, Upstream: up, Positions: pos, Incidents: existing}); again.Incidents[0].Escalated {
		t.Fatal("a steady state escalates once")
	}
}

// A lost backup input on standby still only warns the main: no derived position, the real one gives 'redundancy'.
func TestStandbyKeepsRedundancyImpact(t *testing.T) {
	in := Input{
		Alarms:    []Alarm{mkAlarm("a1", "B", "vx", "TS Loss", "loss", "critical", 0)},
		Positions: map[string][]Position{"B": {{ServiceID: "Y", Active: true, Receiver: true}, {ServiceID: "X", Active: false}}},
	}
	r := Compute(in)
	if r.Alarms["a1"].Services["X"] != ImpactRedundancy || r.Alarms["a1"].Services["Y"] != ImpactReceiver {
		t.Fatalf("%v", r.Alarms["a1"].Services)
	}
}

func TestChainDevices(t *testing.T) {
	node := func(id string, active bool) path.Node {
		return path.Node{Entity: path.EntityRef{EntityID: id}, Active: active}
	}
	g := &path.Graph{Stages: []path.Stage{
		{Index: 1, Hops: []path.Hop{
			{VDCM: path.VDCMRef{ID: "vs"}, Active: true, Outputs: []path.Node{node("out", true)}},
			{VDCM: path.VDCMRef{ID: "v_alt"}, Active: true, Outputs: []path.Node{node("alt", false)}}, // a standby output
			{VDCM: path.VDCMRef{ID: "v_down"}, Active: false, Outputs: []path.Node{node("out", true)}},
			{VDCM: path.VDCMRef{ID: "v_blk"}, Active: true, Blocks: []path.Block{{ID: "blk"}}},
			{VDCM: path.VDCMRef{ID: "v_far"}, Active: true, Outputs: []path.Node{node("far", true)}}, // not in the chain
		}},
		{Index: 2, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: "vx"}, Active: true, Inputs: []path.Node{node("B", true)}}}},
	}}
	chain := map[string]bool{"out": true, "alt": true, "blk": true, "B": true}
	got := chainDevices(g, chain)
	want := []string{"v_blk", "vs", "vx"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("chain devices %v, want %v", got, want)
	}
	if got := chainDevices(g, map[string]bool{}); len(got) != 0 {
		t.Fatalf("empty chain: %v", got)
	}
}

func TestDerivedDevices(t *testing.T) {
	graphs := backupGraphs() // Y: the output j_out on device vs (live), the backup input B on device vx
	rels := []service.BackupRelation{rel("X", "Y", "B", true)}
	services := func() map[string][]string { return map[string][]string{"vs": {"Y"}, "vx": {"X"}} }
	receivers := func() map[string][]string { return map[string][]string{"vx": {"Y"}} }

	// The source device of the chain hits the main; the device that takes the backup input has a member of the main.
	got := derivedDevices(rels, graphs, services(), receivers())
	if len(got) != 1 || len(got["vs"]) != 1 || got["vs"][0] != "X" {
		t.Fatalf("the chain's device: %v", got)
	}

	// No relation (a standby backup is not in rels), no graph, nothing loaded: nothing.
	if got := derivedDevices(nil, graphs, services(), receivers()); len(got) != 0 {
		t.Errorf("no relation: %v", got)
	}
	if got := derivedDevices(rels, map[string]*path.Graph{}, services(), receivers()); len(got) != 0 {
		t.Errorf("no graph: %v", got)
	}
	if got := derivedDevices(rels, graphs, nil, nil); len(got) != 0 {
		t.Errorf("no device with an alarm: %v", got)
	}

	// The main already has a member on the device: it is hit already (or warned as a receiver): no duplicate.
	svc := services()
	svc["vs"] = []string{"X", "Y"}
	if got := derivedDevices(rels, graphs, svc, receivers()); len(got) != 0 {
		t.Errorf("the main is a live member of the device: %v", got)
	}
	rcv := receivers()
	rcv["vs"] = []string{"X"}
	if got := derivedDevices(rels, graphs, services(), rcv); len(got) != 0 {
		t.Errorf("the main is a receiver on the device: %v", got)
	}
	// The backup service has no live member on the device: the alarm does not hit it, so it does not hit the main.
	svc = services()
	svc["vs"] = []string{"Z"}
	if got := derivedDevices(rels, graphs, svc, receivers()); len(got) != 0 {
		t.Errorf("the backup service is not on the device: %v", got)
	}

	// Two mains, and a twin edge that repeats a relation: each main once.
	rels = []service.BackupRelation{rel("X", "Y", "B", true), rel("X2", "Y", "B", true), rel("X", "Y", "B", true)}
	got = derivedDevices(rels, graphs, services(), receivers())
	if len(got["vs"]) != 2 || got["vs"][0] != "X" || got["vs"][1] != "X2" {
		t.Errorf("two mains: %v", got)
	}
}

// An alarm on the device itself that hits the backup chain reaches the main through the device's services: the main
// is one more affected service of the same incident (the incident escalates once), with the impact 'service'.
func TestDerivedDeviceJoinsTheMainToTheIncident(t *testing.T) {
	alarms := []Alarm{unreachable("u1", "vs", 0)}
	alarms[0].IncidentID = "inc"
	existing := []Existing{{ID: "inc", RootAlarmID: "u1", Kind: "alarm", OpenedAt: at(0), PeakSeverity: "major", ServiceCount: 1, Title: "vdcm_unreachable", Severity: "major"}}
	without := Compute(Input{Alarms: alarms, VDCMServices: map[string][]string{"vs": {"Y"}}, Incidents: existing})
	with := Compute(Input{Alarms: alarms, VDCMServices: map[string][]string{"vs": {"Y", "X"}}, Incidents: existing})
	if len(without.Incidents) != 1 || len(with.Incidents) != 1 || with.Incidents[0].ID != "inc" {
		t.Fatalf("one incident: %+v / %+v", without.Incidents, with.Incidents)
	}
	if without.Incidents[0].Escalated || !with.Incidents[0].Escalated {
		t.Fatalf("escalation: without %v with %v", without.Incidents[0].Escalated, with.Incidents[0].Escalated)
	}
	if with.Alarms["u1"].Services["X"] != ImpactService || without.Alarms["u1"].Services["X"] != "" {
		t.Fatalf("impact: with %v without %v", with.Alarms["u1"].Services, without.Alarms["u1"].Services)
	}
}

func TestDerivedKey(t *testing.T) {
	if derivedKey("e", "v", "s") != ([2]string{"e", "s"}) || derivedKey("", "v", "s") != ([2]string{"vdcm:v", "s"}) {
		t.Fatal("key")
	}
	if derivedKey("", "v1", "s") == derivedKey("", "v2", "s") {
		t.Fatal("two devices, one key")
	}
}

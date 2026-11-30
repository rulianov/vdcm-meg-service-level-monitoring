package incident

import (
	"testing"
	"time"

	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/service"
)

// The impact an alarm on a leg endpoint has for the service, from the live state of the group (redgroup.LegImpact),
// and what Compute makes of it: a service impact opens an incident and lands in incident_service, a redundancy impact
// caps the alarm at a warning, none leaves the service and the incident table alone.

var gNow = time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)

func bp(i int) *int   { return &i }
func bt(b bool) *bool { return &b }

func okFacts() redgroup.LegFacts {
	return redgroup.LegFacts{Reachable: true, Loss: bt(false), FlagsAt: gNow.Add(-5 * time.Second)}
}
func lostFacts() redgroup.LegFacts {
	return redgroup.LegFacts{Reachable: true, Loss: bt(true), FlagsAt: gNow.Add(-5 * time.Second), Alarms: []string{"alarm TS Loss (critical)"}}
}

func leg(id string, role redgroup.Role, idx int, parent *int, active *bool) redgroup.Leg {
	return redgroup.Leg{EntityID: id, Role: role, Index: idx, Parent: parent, Active: active}
}

func mkGroup(level redgroup.Level, sel redgroup.Selection, mode string, legs ...redgroup.Leg) redgroup.Group {
	return redgroup.Group{ID: "own:" + string(level), VDCMID: "v", OwnerEntityID: "own", Level: level, Selection: sel,
		Policy: redgroup.Policy{Mode: mode}, Legs: legs, ObservedAt: gNow.Add(-5 * time.Second)}
}

func evalGroup(g redgroup.Group, facts ...redgroup.LegFacts) redgroup.GroupState {
	return redgroup.Evaluate(redgroup.GroupFacts{Now: gNow, Group: g, Legs: facts})
}

// impactOfLeg runs the whole chain for one alarm on the endpoint of leg pos: groupImpacts, then Compute.
func impactOfLeg(g redgroup.Group, st redgroup.GroupState, pos int) (position string, res Result) {
	en := g.Legs[pos].EntityID
	im := groupImpacts([]redgroup.Group{g}, map[string]redgroup.GroupState{g.ID: st}, map[string][]string{"own": {"svc"}},
		map[string]bool{en: true}, nil, map[string][]string{en: {"svc"}, "own": {"svc"}})
	position = im[[2]string{en, "svc"}]
	res = Compute(Input{
		Alarms:    []Alarm{{ID: "a", EntityID: en, VDCMID: "v", Name: "TS Loss", Category: "loss", Severity: "critical", State: "open", Origin: "vdcm", OpenedAt: gNow}},
		Positions: map[string][]Position{en: {{ServiceID: "svc", Active: true, Impact: position}}},
	})
	return position, res
}

func TestLegImpactCases(t *testing.T) {
	main := leg("main", redgroup.RoleMain, 0, nil, bt(true))
	standby := func(active bool) redgroup.Leg { return leg("bk", redgroup.RoleBackup, 1, bp(0), bt(active)) }
	cases := []struct {
		name    string
		g       redgroup.Group
		st      redgroup.GroupState
		pos     int
		want    string
		wantSvc string // the service's impact in the Compute result ("" none listed)
		incOpen bool   // an incident opens for the alarm
	}{
		{
			name: "carrying leg lost: service",
			g:    mkGroup(redgroup.LevelInputTS, redgroup.SelectionSelect, "Floating", main, standby(false)),
			st:   evalGroup(mkGroup(redgroup.LevelInputTS, redgroup.SelectionSelect, "Floating", main, standby(false)), lostFacts(), okFacts()),
			pos:  0, want: "service", wantSvc: ImpactService, incOpen: true,
		},
		{
			name: "standby leg lost with a healthy other: redundancy",
			g:    mkGroup(redgroup.LevelInputTS, redgroup.SelectionSelect, "Floating", main, standby(false)),
			st:   evalGroup(mkGroup(redgroup.LevelInputTS, redgroup.SelectionSelect, "Floating", main, standby(false)), okFacts(), lostFacts()),
			pos:  1, want: "redundancy", wantSvc: ImpactRedundancy, incOpen: true,
		},
		{
			name: "both lost, alarm on the standby: service",
			g:    mkGroup(redgroup.LevelInputTS, redgroup.SelectionSelect, "Floating", main, standby(false)),
			st:   evalGroup(mkGroup(redgroup.LevelInputTS, redgroup.SelectionSelect, "Floating", main, standby(false)), lostFacts(), lostFacts()),
			pos:  1, want: "service", wantSvc: ImpactService, incOpen: true,
		},
		{
			name: "backup carries, the former main lost: the main is the standby with a healthy other, redundancy",
			g:    mkGroup(redgroup.LevelInputTS, redgroup.SelectionSelect, "Floating", leg("main", redgroup.RoleMain, 0, nil, bt(false)), standby(true)),
			st:   evalGroup(mkGroup(redgroup.LevelInputTS, redgroup.SelectionSelect, "Floating", leg("main", redgroup.RoleMain, 0, nil, bt(false)), standby(true)), lostFacts(), okFacts()),
			pos:  0, want: "redundancy", wantSvc: ImpactRedundancy, incOpen: true,
		},
		{
			name: "merge: one leg lost, the other healthy: redundancy",
			g:    mkGroup(redgroup.LevelInputMerge, redgroup.SelectionMerge, "", leg("a", redgroup.RoleMain, 0, nil, nil), leg("b", redgroup.RoleBackup, 1, bp(0), nil)),
			st: evalGroup(mkGroup(redgroup.LevelInputMerge, redgroup.SelectionMerge, "", leg("a", redgroup.RoleMain, 0, nil, nil), leg("b", redgroup.RoleBackup, 1, bp(0), nil)),
				lostFacts(), okFacts()),
			pos: 0, want: "redundancy", wantSvc: ImpactRedundancy, incOpen: true,
		},
		{
			name: "merge: both lost: service",
			g:    mkGroup(redgroup.LevelInputMerge, redgroup.SelectionMerge, "", leg("a", redgroup.RoleMain, 0, nil, nil), leg("b", redgroup.RoleBackup, 1, bp(0), nil)),
			st: evalGroup(mkGroup(redgroup.LevelInputMerge, redgroup.SelectionMerge, "", leg("a", redgroup.RoleMain, 0, nil, nil), leg("b", redgroup.RoleBackup, 1, bp(0), nil)),
				lostFacts(), lostFacts()),
			pos: 1, want: "service", wantSvc: ImpactService, incOpen: true,
		},
		{
			name: "merge: the healthy leg alone is on air: service",
			g:    mkGroup(redgroup.LevelInputMerge, redgroup.SelectionMerge, "", leg("a", redgroup.RoleMain, 0, nil, nil), leg("b", redgroup.RoleBackup, 1, bp(0), nil)),
			st: evalGroup(mkGroup(redgroup.LevelInputMerge, redgroup.SelectionMerge, "", leg("a", redgroup.RoleMain, 0, nil, nil), leg("b", redgroup.RoleBackup, 1, bp(0), nil)),
				lostFacts(), okFacts()),
			pos: 1, want: "service", wantSvc: ImpactService, incOpen: true,
		},
		{
			name: "idle alternate: none, no row for the incident",
			g:    mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "NonRevertive", leg("is1", redgroup.RoleMain, 0, nil, bt(true)), leg("is2", redgroup.RoleAlternate, 1, nil, bt(false))),
			st: evalGroup(mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "NonRevertive", leg("is1", redgroup.RoleMain, 0, nil, bt(true)), leg("is2", redgroup.RoleAlternate, 1, nil, bt(false))),
				okFacts(), lostFacts()),
			pos: 1, want: "none", wantSvc: ImpactNone, incOpen: false,
		},
		{
			name: "active alternate: service",
			g:    mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "NonRevertive", leg("is1", redgroup.RoleMain, 0, nil, bt(false)), leg("is2", redgroup.RoleAlternate, 1, nil, bt(true))),
			st: evalGroup(mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "NonRevertive", leg("is1", redgroup.RoleMain, 0, nil, bt(false)), leg("is2", redgroup.RoleAlternate, 1, nil, bt(true))),
				okFacts(), lostFacts()),
			pos: 1, want: "service", wantSvc: ImpactService, incOpen: true,
		},
		{
			name: "the main became the idle one when the alternate is on air: none",
			g:    mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "NonRevertive", leg("is1", redgroup.RoleMain, 0, nil, bt(false)), leg("is2", redgroup.RoleAlternate, 1, nil, bt(true))),
			st: evalGroup(mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "NonRevertive", leg("is1", redgroup.RoleMain, 0, nil, bt(false)), leg("is2", redgroup.RoleAlternate, 1, nil, bt(true))),
				lostFacts(), okFacts()),
			pos: 0, want: "none", wantSvc: ImpactNone, incOpen: false,
		},
		{
			name: "merged leg: carries on air, service",
			g:    mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "", leg("is1", redgroup.RoleMain, 0, nil, bt(true)), leg("im", redgroup.RoleMerged, 1, nil, nil)),
			st: evalGroup(mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "", leg("is1", redgroup.RoleMain, 0, nil, bt(true)), leg("im", redgroup.RoleMerged, 1, nil, nil)),
				okFacts(), lostFacts()),
			pos: 1, want: "service", wantSvc: ImpactService, incOpen: true,
		},
		{
			name: "a virtual alternate has no entity and gives nothing: the real alternate is none",
			g: mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "", leg("is1", redgroup.RoleMain, 0, nil, bt(true)),
				redgroup.Leg{Role: redgroup.RoleVirtual, Index: 1}, leg("is3", redgroup.RoleAlternate, 2, nil, bt(false))),
			st: evalGroup(mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "", leg("is1", redgroup.RoleMain, 0, nil, bt(true)),
				redgroup.Leg{Role: redgroup.RoleVirtual, Index: 1}, leg("is3", redgroup.RoleAlternate, 2, nil, bt(false))),
				okFacts(), redgroup.LegFacts{}, lostFacts()),
			pos: 2, want: "none", wantSvc: ImpactNone, incOpen: false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, res := impactOfLeg(c.g, c.st, c.pos)
			if got != c.want {
				t.Fatalf("leg impact %q, want %q (state %+v)", got, c.want, c.st)
			}
			ar := res.Alarms["a"]
			if ar.Services["svc"] != c.wantSvc {
				t.Fatalf("services %v, want svc=%q", ar.Services, c.wantSvc)
			}
			if (len(res.Incidents) == 1) != c.incOpen {
				t.Fatalf("incidents %+v, want open=%v", res.Incidents, c.incOpen)
			}
			for _, p := range res.Incidents {
				for s, im := range p.Services {
					if im == ImpactNone {
						t.Fatalf("an impact none reaches incident_service for %s", s)
					}
				}
				if c.wantSvc == ImpactRedundancy && p.Severity != "warning" {
					t.Fatalf("redundancy caps at warning, got %s", p.Severity)
				}
			}
		})
	}
}

// The alarm of an idle alternate does not count: the incident of another alarm does not list the service for it.
func TestNoneImpactNeverReachesTheIncidentServices(t *testing.T) {
	in := Input{
		Alarms: []Alarm{
			{ID: "idle", EntityID: "alt", VDCMID: "v", Name: "TS Loss", Category: "loss", Severity: "critical", State: "open", Origin: "vdcm", OpenedAt: at(0)},
			{ID: "live", EntityID: "main", VDCMID: "v", Name: "TS Loss", Category: "loss", Severity: "major", State: "open", Origin: "vdcm", OpenedAt: at(1)},
		},
		Upstream: map[string][]Upstream{"main": {{EntityID: "alt", VDCMID: "v", Depth: 1}}},
		Positions: map[string][]Position{
			"alt":  {{ServiceID: "svc", Active: true, Impact: ImpactNone}, {ServiceID: "other", Active: true}},
			"main": {{ServiceID: "svc", Active: true, Impact: ImpactService}},
		},
	}
	r := Compute(in)
	if r.Alarms["idle"].Services["svc"] != ImpactNone || r.Alarms["idle"].Services["other"] != ImpactService {
		t.Fatalf("idle: %v", r.Alarms["idle"].Services)
	}
	if r.Alarms["idle"].Impact != ImpactService { // it counts for the other service
		t.Fatalf("alarm impact %s", r.Alarms["idle"].Impact)
	}
	for _, p := range r.Incidents {
		if p.Services["svc"] == ImpactNone {
			t.Fatalf("none in the incident: %v", p.Services)
		}
	}
	// Alone, on one service, it is no incident at all and the alarm's own impact is none.
	solo := Compute(Input{Alarms: in.Alarms[:1], Positions: map[string][]Position{"alt": {{ServiceID: "svc", Active: true, Impact: ImpactNone}}}})
	if len(solo.Incidents) != 0 || solo.Alarms["idle"].Impact != ImpactNone {
		t.Fatalf("solo: %+v %+v", solo.Incidents, solo.Alarms["idle"])
	}
}

// Position.Impact replaces the active/standby rule; the category rule and the receiver rule stay above it.
func TestPositionImpactPrecedence(t *testing.T) {
	alarm := func(cat string) Alarm {
		return Alarm{ID: "a", EntityID: "e", VDCMID: "v", Name: "x", Category: cat, Severity: "critical", State: "open", Origin: "vdcm", OpenedAt: at(0)}
	}
	for _, c := range []struct {
		name string
		cat  string
		p    Position
		want string
	}{
		{"no group, active", "loss", Position{ServiceID: "s", Active: true}, ImpactService},
		{"no group, standby", "loss", Position{ServiceID: "s", Active: false}, ImpactRedundancy},
		{"group says service on a standby node", "loss", Position{ServiceID: "s", Active: false, Impact: ImpactService}, ImpactService},
		{"group says redundancy on an active node", "loss", Position{ServiceID: "s", Active: true, Impact: ImpactRedundancy}, ImpactRedundancy},
		{"group says none", "loss", Position{ServiceID: "s", Active: true, Impact: ImpactNone}, ImpactNone},
		{"a redundancy alarm stays redundancy", "redundancy", Position{ServiceID: "s", Active: true, Impact: ImpactService}, ImpactRedundancy},
		{"none wins over the category", "redundancy", Position{ServiceID: "s", Active: true, Impact: ImpactNone}, ImpactNone},
		{"receiver wins", "loss", Position{ServiceID: "s", Active: true, Receiver: true, Impact: ImpactService}, ImpactReceiver},
	} {
		r := Compute(Input{Alarms: []Alarm{alarm(c.cat)}, Positions: map[string][]Position{"e": {c.p}}})
		if got := r.Alarms["a"].Services["s"]; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// Two positions of one service: the strongest.
	r := Compute(Input{Alarms: []Alarm{alarm("loss")}, Positions: map[string][]Position{"e": {{ServiceID: "s", Impact: ImpactNone}, {ServiceID: "s", Impact: ImpactRedundancy}}}})
	if r.Alarms["a"].Services["s"] != ImpactRedundancy {
		t.Fatalf("%v", r.Alarms["a"].Services)
	}
}

// An alarm on the source that contains a leg's input service is an alarm on the leg (the facts loader of the group
// counts the parent's alarms for the leg the same way); an entity that is no leg of a group the service holds keeps
// today's rule (it is absent from the result).
func TestGroupImpactsMapping(t *testing.T) {
	g := mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "NonRevertive", leg("is1", redgroup.RoleMain, 0, nil, bt(true)), leg("is2", redgroup.RoleAlternate, 1, nil, bt(false)))
	st := evalGroup(g, okFacts(), lostFacts())
	states := map[string]redgroup.GroupState{g.ID: st}
	owners := map[string][]string{"own": {"svc"}}
	member := map[string][]string{"src2": {"svc"}, "is2": {"svc"}, "src1": {"svc"}, "stranger": {"svc"}, "is1": {"svc", "other"}}

	// the parent source of the idle alternate
	got := groupImpacts([]redgroup.Group{g}, states, owners, map[string]bool{"src2": true}, map[string][]string{"is2": {"src2"}}, member)
	if got[[2]string{"src2", "svc"}] != ImpactNone {
		t.Fatalf("parent of the idle alternate: %v", got)
	}
	// an entity that is no leg, and a leg whose service does not hold the group
	got = groupImpacts([]redgroup.Group{g}, states, owners, map[string]bool{"stranger": true, "is1": true}, nil, member)
	if _, ok := got[[2]string{"stranger", "svc"}]; ok {
		t.Fatalf("a stranger has no group impact: %v", got)
	}
	if got[[2]string{"is1", "svc"}] != ImpactService {
		t.Fatalf("the main leg carries: %v", got)
	}
	if _, ok := got[[2]string{"is1", "other"}]; ok {
		t.Fatalf("a service that does not hold the group's owner has no impact from it: %v", got)
	}
	// a group with no state is skipped
	if got := groupImpacts([]redgroup.Group{g}, nil, owners, map[string]bool{"is1": true}, nil, member); len(got) != 0 {
		t.Fatalf("no state: %v", got)
	}
	// one entity, two groups of the service: the strongest
	g2 := g
	g2.ID, g2.OwnerEntityID, g2.Level = "own2:svc_alternate", "own2", redgroup.LevelOutAlternate
	g2.Legs = []redgroup.Leg{leg("x", redgroup.RoleMain, 0, nil, bt(true)), leg("is2", redgroup.RoleAlternate, 1, nil, bt(true))}
	st2 := evalGroup(g2, okFacts(), okFacts())
	got = groupImpacts([]redgroup.Group{g, g2}, map[string]redgroup.GroupState{g.ID: st, g2.ID: st2}, map[string][]string{"own": {"svc"}, "own2": {"svc"}},
		map[string]bool{"is2": true}, nil, member)
	if got[[2]string{"is2", "svc"}] != ImpactService {
		t.Fatalf("idle in one group, on air in the other: %v", got)
	}
}

// A switched group never protects; a protected one does.
func TestGroupProtects(t *testing.T) {
	for _, c := range []struct {
		name string
		st   redgroup.GroupState
		want bool
	}{
		{"on a backup the mode calls abnormal", redgroup.GroupState{Protected: true, State: redgroup.StateOnBackup}, true},
		{"not protected", redgroup.GroupState{State: redgroup.StateOK}, false},
		{"switched, flagged", redgroup.GroupState{Protected: true, Switched: true, State: redgroup.StateSwitched}, false},
		{"switched whatever the other fields say", redgroup.GroupState{Protected: true, Switched: true, State: redgroup.StateOnBackup}, false},
	} {
		if got := groupProtects(c.st); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	// With the real rules: an alternate on air is a switched group and is never protected, even with its own backup
	// carrying (Revertive would protect a plain on-backup group).
	g := mkGroup(redgroup.LevelSvcAlternate, redgroup.SelectionSelect, "Revertive",
		leg("m", redgroup.RoleMain, 0, nil, bt(false)), leg("alt", redgroup.RoleAlternate, 1, nil, bt(false)), leg("altbk", redgroup.RoleBackup, 1, bp(1), bt(true)))
	st := evalGroup(g, okFacts(), okFacts(), okFacts())
	if !st.Switched || groupProtects(st) {
		t.Fatalf("switched group protects: %+v", st)
	}
	plain := mkGroup(redgroup.LevelInputTS, redgroup.SelectionSelect, "Revertive", leg("m", redgroup.RoleMain, 0, nil, bt(false)), leg("b", redgroup.RoleBackup, 1, bp(0), bt(true)))
	if st := evalGroup(plain, okFacts(), okFacts()); !groupProtects(st) {
		t.Fatalf("Revertive on its backup must protect: %+v", st)
	}
	floating := mkGroup(redgroup.LevelInputTS, redgroup.SelectionSelect, "Floating", leg("m", redgroup.RoleMain, 0, nil, bt(false)), leg("b", redgroup.RoleBackup, 1, bp(0), bt(true)))
	if st := evalGroup(floating, okFacts(), okFacts()); groupProtects(st) {
		t.Fatalf("Floating on its backup with all legs healthy is in order: %+v", st)
	}
}

// The legacy filter keeps only ts_backup rows; the keys of two relations differ by group.
func TestRelKeyIncludesTheGroup(t *testing.T) {
	a, b := rel("X", "Y", "B", true), rel("X", "Y", "B", true)
	a.GroupID, b.GroupID = "g1", "g2"
	if keyOf(a) == keyOf(b) {
		t.Fatal("the same backup input in two groups is two relations")
	}
	withKind := func(r service.BackupRelation, kind string) service.BackupRelation { r.Kind = kind; return r }
	rels := tsBackupOnly([]service.BackupRelation{a, b, withKind(a, service.RelKindSvcAlternate), withKind(b, service.RelKindOutAlternate),
		withKind(b, ""), withKind(a, service.RelKindSvcBackup)})
	if len(rels) != 3 {
		t.Fatalf("legacy keeps ts_backup and the legacy kind: %d", len(rels))
	}
}

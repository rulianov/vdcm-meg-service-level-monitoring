package path

import (
	"reflect"
	"testing"

	"vdcm-monitor/internal/redgroup"
)

// lab is the owner's service: a Source device (stage 1) and the pair MUX 01 (main) and MUX 02 (backup) in stage 2, each MUX
// with an output-alternate group, leg A the main input and leg B the backup input.
type labOpts struct {
	mux1, mux2         *redgroup.GroupState // the state of the output-alternate group of each MUX
	mux1Active, mux2On bool                 // hop.Active of MUX 01 / MUX 02
	mux1Health         string
	mux2Health         string
	mux2Reachable      bool
	mode               string
}

func legsAB(carryB bool, health redgroup.LegHealth) []redgroup.LegState {
	return []redgroup.LegState{
		{Pos: 0, Role: redgroup.RoleMain, Health: redgroup.LegOK, Carrying: !carryB},
		{Pos: 1, Role: redgroup.RoleBackup, Health: health, Carrying: carryB},
	}
}

func groupState(state redgroup.State, onBackup bool, legs []redgroup.LegState) *redgroup.GroupState {
	return &redgroup.GroupState{State: state, ActiveKnown: true, OnBackup: onBackup, Legs: legs}
}

func labGraph(o labOpts) Graph {
	mk := func(id, name, leg string, active bool, health string, reachable bool, st *redgroup.GroupState, mode string) Hop {
		return Hop{
			VDCM: VDCMRef{ID: id, Name: name, Reachable: reachable}, Leg: leg, Active: active, Health: health,
			Inputs: []Node{
				{Entity: EntityRef{EntityID: id + "-a", Label: "IN 233.32.1.8:50000"}},
				{Entity: EntityRef{EntityID: id + "-b", Label: "IN 233.33.1.2:50000"}},
			},
			Groups: []RGroup{{
				ID: id + ":out_alternate", Level: redgroup.LevelOutAlternate, Selection: redgroup.SelectionSelect,
				Policy: redgroup.Policy{Mode: mode}, State: st,
				Legs: []RLeg{{Entity: id + "-a", Role: "main", Index: 0}, {Entity: id + "-b", Role: "backup", Index: 1}},
			}},
		}
	}
	return Graph{Stages: []Stage{
		{Index: 1, Hops: []Hop{{VDCM: VDCMRef{ID: "src", Name: "Source", Reachable: true}, Leg: LegMain, Active: true, Health: "WARNING"}}},
		{Index: 2, Redundancy: "1:1", Hops: []Hop{
			mk("m1", "MUX 01", LegMain, o.mux1Active, o.mux1Health, true, o.mux1, o.mode),
			mk("m2", "MUX 02", LegBackup, o.mux2On, o.mux2Health, o.mux2Reachable, o.mux2, o.mode),
		}},
	}}
}

func okLab() labOpts {
	return labOpts{
		mux1: groupState(redgroup.StateOK, false, legsAB(false, redgroup.LegOK)), mux2: groupState(redgroup.StateOK, false, legsAB(false, redgroup.LegOK)),
		mux1Active: true, mux2On: true, mux1Health: "OK", mux2Health: "OK", mux2Reachable: true, mode: "NonRevertive",
	}
}

func device(t *testing.T, v *ProtectionView, name string) ProtectionDevice {
	t.Helper()
	for _, d := range v.Devices {
		if d.Name == name {
			return d
		}
	}
	t.Fatalf("no device %s in %+v", name, v.Devices)
	return ProtectionDevice{}
}

// Main on air, both legs of both devices fine: protected, on main; the pair says main on air and standby.
func TestProtectionMainOnAir(t *testing.T) {
	v := Protection(labGraph(okLab()))
	if v == nil || v.Status != ProtectionProtected || v.OnAir != OnAirMain || v.Backups != 2 {
		t.Fatalf("%+v", v)
	}
	if len(v.By) != 0 {
		t.Errorf("nothing carries by a backup: %v", v.By)
	}
	m1, m2 := device(t, v, "MUX 01"), device(t, v, "MUX 02")
	if m1.Role != LegMain || !m1.Carrying || m1.Input != OnAirMain {
		t.Errorf("%+v", m1)
	}
	if m2.Role != LegBackup || m2.Carrying { // active but a hot standby next to the carrying main
		t.Errorf("%+v", m2)
	}
	if len(m1.Legs) != 2 || m1.Legs[0].Label != "233.32.1.8:50000" || !m1.Legs[0].Carrying {
		t.Errorf("legs %+v", m1.Legs)
	}
}

// The owner's case: MUX 01 switched to the backup input (NonRevertive). The service is on a backup, still protected (leg A
// is the standby now), and the header can name what carries. MUX 02 says its own thing.
func TestProtectionOnBackupInput(t *testing.T) {
	o := okLab()
	o.mux1 = groupState(redgroup.StateOnBackup, true, legsAB(true, redgroup.LegOK))
	o.mux1Health, o.mux2Health = "WARNING", "WARNING"
	v := Protection(labGraph(o))
	if v.OnAir != OnAirBackup || v.Status != ProtectionProtected || v.Mode != "NonRevertive" {
		t.Fatalf("%+v", v)
	}
	if !reflect.DeepEqual(v.By, []string{"MUX 01: backup input 233.33.1.2:50000"}) {
		t.Errorf("by %v", v.By)
	}
	m1, m2 := device(t, v, "MUX 01"), device(t, v, "MUX 02")
	if m1.Input != OnAirBackup || !m1.Carrying || m1.Health != "WARNING" {
		t.Errorf("%+v", m1)
	}
	if m2.Input != OnAirMain || m2.Carrying || m2.Health != "WARNING" {
		t.Errorf("MUX 02 is its own state: %+v", m2)
	}
}

// The devices are independent: a standby device that is itself on its backup input does not move the service off its main.
func TestProtectionStandbyDeviceOnBackupDoesNotMoveTheService(t *testing.T) {
	o := okLab()
	o.mux2 = groupState(redgroup.StateOnBackup, true, legsAB(true, redgroup.LegOK))
	v := Protection(labGraph(o))
	if v.OnAir != OnAirMain || len(v.By) != 0 {
		t.Fatalf("%+v", v)
	}
	if d := device(t, v, "MUX 02"); d.Input != OnAirBackup || d.Carrying {
		t.Errorf("%+v", d)
	}
}

// Only the standby device has a problem: the main is on air and protected as before (the health of the service is not
// touched here); the device chip carries the warning.
func TestProtectionStandbyDeviceWarning(t *testing.T) {
	o := okLab()
	o.mux2Health = "WARNING"
	o.mux2 = groupState(redgroup.StateOK, false, legsAB(false, redgroup.LegDegraded))
	o.mux2.BackupIssue = redgroup.BackupIssueDegraded
	v := Protection(labGraph(o))
	if v.OnAir != OnAirMain || v.Status != ProtectionProtected {
		t.Fatalf("%+v", v)
	}
	if d := device(t, v, "MUX 02"); d.Health != "WARNING" || d.Status != ProtectionDegraded {
		t.Errorf("%+v", d)
	}
}

// A backup input of the carrying device that is lost or degraded: the protection is degraded, the service is on its main.
func TestProtectionDegradedWhenTheStandbyLegIsLost(t *testing.T) {
	o := okLab()
	o.mux1 = groupState(redgroup.StateRedundancyLost, false, legsAB(false, redgroup.LegLost))
	if v := Protection(labGraph(o)); v.Status != ProtectionDegraded || v.OnAir != OnAirMain {
		t.Fatalf("%+v", v)
	}
	o = okLab()
	o.mux1 = groupState(redgroup.StateOK, false, legsAB(false, redgroup.LegDegraded))
	o.mux1.BackupIssue = redgroup.BackupIssueDegraded
	if v := Protection(labGraph(o)); v.Status != ProtectionDegraded {
		t.Fatalf("%+v", v)
	}
}

// Both legs lost: protection lost. An unreachable standby device is not a backup to count on.
func TestProtectionLostAndUnreachableStandby(t *testing.T) {
	o := okLab()
	o.mux1 = groupState(redgroup.StateBothLost, false, []redgroup.LegState{{Pos: 0, Health: redgroup.LegLost}, {Pos: 1, Health: redgroup.LegLost}})
	if v := Protection(labGraph(o)); v.Status != ProtectionLost {
		t.Fatalf("%+v", v)
	}
	o = okLab()
	o.mux2Reachable = false
	if v := Protection(labGraph(o)); v.Status != ProtectionDegraded {
		t.Fatalf("an unreachable standby device: %+v", v)
	}
	o = okLab()
	o.mux2 = groupState(redgroup.StateBothLost, false, []redgroup.LegState{{Pos: 0, Health: redgroup.LegLost}, {Pos: 1, Health: redgroup.LegLost}})
	if v := Protection(labGraph(o)); v.Status != ProtectionDegraded {
		t.Fatalf("a standby device that has lost every input: %+v", v)
	}
}

// No state (the facts could not be read) is never protected.
func TestProtectionWithoutStateIsUnknown(t *testing.T) {
	o := okLab()
	o.mux1, o.mux2 = nil, nil
	v := Protection(labGraph(o))
	if v.Status != ProtectionUnknown || v.OnAir != OnAirUnknown {
		t.Fatalf("%+v", v)
	}
}

// A service with no group and a single device is not protected: no view.
func TestProtectionNoneForAnUnprotectedService(t *testing.T) {
	g := Graph{Stages: []Stage{{Index: 1, Hops: []Hop{{VDCM: VDCMRef{ID: "x", Name: "X", Reachable: true}, Leg: LegMain, Active: true, Health: "OK"}}}}}
	if v := Protection(g); v == nil || v.Status != ProtectionNone || v.OnAir != "" || v.Backups != 0 || v.Layers == nil || v.Devices == nil {
		t.Fatalf("%+v", v)
	}
	// A group of alternates only is a program switch, not protection.
	g.Stages[0].Hops[0].Groups = []RGroup{{ID: "g", Selection: redgroup.SelectionSelect, Legs: []RLeg{{Role: "main"}, {Role: "alternate"}}}}
	if v := Protection(g); v == nil || v.Status != ProtectionNone {
		t.Fatalf("%+v", v)
	}
	// A service that has no path yet has no view at all.
	if Protection(Graph{}) != nil {
		t.Error("no stages, no view")
	}
}

// The backup device alone (an HA pair, no groups) is the protection; the backup device carrying is on backup.
func TestProtectionOfAnHAPair(t *testing.T) {
	g := Graph{Stages: []Stage{{Index: 1, Redundancy: "1:1", Hops: []Hop{
		{VDCM: VDCMRef{ID: "a", Name: "Enc A", Reachable: true}, Leg: LegMain, Active: true, Health: "OK"},
		{VDCM: VDCMRef{ID: "b", Name: "Enc B", Reachable: true}, Leg: LegBackup, Active: false, Health: "OK"},
	}}}}
	v := Protection(g)
	if v == nil || v.Status != ProtectionProtected || v.OnAir != OnAirMain || v.Backups != 1 || len(v.Devices) != 2 {
		t.Fatalf("%+v", v)
	}
	g.Stages[0].Hops[0].Active, g.Stages[0].Hops[1].Active = false, true
	v = Protection(g)
	if v.OnAir != OnAirBackup || !reflect.DeepEqual(v.By, []string{"backup device Enc B"}) {
		t.Fatalf("%+v", v)
	}
}

func TestMergeProtection(t *testing.T) {
	a := Protection(labGraph(okLab()))
	o := okLab()
	o.mux1 = groupState(redgroup.StateOnBackup, true, legsAB(true, redgroup.LegOK))
	b := Protection(labGraph(o))
	m := MergeProtection([]*ProtectionView{nil, a, b})
	if m.OnAir != OnAirBackup || m.Status != ProtectionProtected || len(m.Devices) != 2 || len(m.By) != 1 {
		t.Fatalf("%+v", m)
	}
	if MergeProtection([]*ProtectionView{nil, nil}) != nil {
		t.Error("nothing to merge is nil")
	}
	none := &ProtectionView{Status: ProtectionNone, Layers: []ProtectionLayer{}, Devices: []ProtectionDevice{}}
	if x := MergeProtection([]*ProtectionView{none, a}); x.Status != ProtectionProtected {
		t.Errorf("a member with no backup does not hide the others: %+v", x)
	}
	if x := MergeProtection([]*ProtectionView{none, none}); x.Status != ProtectionNone {
		t.Errorf("all without a backup: %+v", x)
	}
	// The input views are not changed by the merge.
	if a.OnAir != OnAirMain {
		t.Errorf("%+v", a)
	}
}

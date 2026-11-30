package actions

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/path"
)

func TestPlanLabCase(t *testing.T) {
	as := Plan(labFixture())
	titles := map[string]bool{}
	for _, a := range as {
		titles[a.Title] = true
	}
	for _, want := range []string{
		"Use input 233.32.1.8:50000 on MUX 01",
		"Use input 233.33.1.2:50000 on MUX 01",
		"Switch output 235.10.1.1:50000 to backup input 233.33.1.2:50000 on MUX 02",
		"Switch output 235.10.1.1:50000 to main input 233.32.1.8:50000 on MUX 02",
		"Switch processing Transcode HD to backup input 233.33.1.2:50000 on MUX 02",
		"Switch output to backup (MUX 02)",
	} {
		if !titles[want] {
			t.Errorf("missing action %q in %v", want, titles)
		}
	}
	if len(as) != 7 {
		t.Errorf("%d actions: %v", len(as), titles)
	}
}

func TestPlanInputActionsOnMux01(t *testing.T) {
	as := Plan(labFixture())
	main := byTitle(as, "Use input 233.32.1.8:50000 on MUX 01")
	bk := byTitle(as, "Use input 233.33.1.2:50000 on MUX 01")
	if main == nil || bk == nil {
		t.Fatal("missing")
	}
	if main.Kind != KindActivateInput || main.Level != LevelInput || !main.Available || main.CurrentlyActive {
		t.Errorf("main: %+v", main)
	}
	if main.From.Role != "backup" || main.From.Label != "IN 233.33.1.2:50000" || main.To.Role != "main" || main.To.Label != "IN 233.32.1.8:50000" {
		t.Errorf("from/to: %+v %+v", main.From, main.To)
	}
	if main.VDCMName != "MUX 01" || main.VDCMID != vMux1 || main.HopLeg != "main" || !main.HopActive {
		t.Errorf("device: %+v", main)
	}
	if main.plan.mechanism != mechTS || main.plan.ownerNative != nM1 || main.plan.targetNative != nM1 {
		t.Errorf("plan: %+v", main.plan)
	}
	if bk.plan.targetNative != nB1 || bk.plan.ownerNative != nM1 {
		t.Errorf("plan: %+v", bk.plan)
	}
	if bk.Available || !bk.CurrentlyActive || bk.ReasonCode != ReasonAlreadyActive || bk.Reason == "" {
		t.Errorf("active backup must be unavailable as already active: %+v", bk)
	}
	if main.Description == "" || !strings.Contains(main.Description, "MUX 01") {
		t.Errorf("description: %q", main.Description)
	}
}

func TestPlanOutputAndProcessingLegsOnMux02(t *testing.T) {
	as := Plan(labFixture())
	bk := byTitle(as, "Switch output 235.10.1.1:50000 to backup input 233.33.1.2:50000 on MUX 02")
	if bk == nil || bk.Kind != KindSwitchLeg || bk.Level != LevelOutput || !bk.Available {
		t.Fatalf("%+v", bk)
	}
	if bk.From.Role != "main" || bk.To.Role != "backup" || bk.plan.mechanism != mechOutput || bk.plan.ownerNative != nOS2 || bk.plan.targetNative != nIB2 {
		t.Errorf("%+v", bk)
	}
	if bk.HopLeg != "backup" || bk.HopActive {
		t.Errorf("MUX 02 is the standby device: %+v", bk)
	}
	main := byTitle(as, "Switch output 235.10.1.1:50000 to main input 233.32.1.8:50000 on MUX 02")
	if main == nil || main.Available || main.ReasonCode != ReasonAlreadyActive {
		t.Fatalf("%+v", main)
	}
	ps := byTitle(as, "Switch processing Transcode HD to backup input 233.33.1.2:50000 on MUX 02")
	if ps == nil || ps.Kind != KindSwitchProcessing || ps.Level != LevelProcessing || !ps.Available || ps.plan.mechanism != mechProcessing {
		t.Fatalf("%+v", ps)
	}
	// With no activeState reported, the main leg is the active one.
	if ps.From.Role != "main" {
		t.Errorf("from: %+v", ps.From)
	}
}

func TestPlanDeviceSwitchIsNeverAvailable(t *testing.T) {
	as := Plan(labFixture())
	var dev []Action
	for _, a := range as {
		if a.Level == LevelDevice {
			dev = append(dev, a)
		}
	}
	if len(dev) != 1 {
		t.Fatalf("one hand-over to the standby device: %+v", dev)
	}
	d := dev[0]
	if d.Available || d.ReasonCode != ReasonNotSupported || d.Kind != KindSwitchLeg || d.VDCMName != "MUX 02" || d.To.Role != "backup" || d.From.Label != "MUX 01" {
		t.Errorf("%+v", d)
	}
	if !strings.Contains(d.Reason, "backup.currentActivation") {
		t.Errorf("the reason must say what is missing from the documentation: %q", d.Reason)
	}
}

func TestPlanDeviceAvailability(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*PlanInput)
		code string
	}{
		{"unreachable hop", func(in *PlanInput) { in.Graph.Stages[1].Hops[0].VDCM.Reachable = false }, ReasonDeviceUnreachable},
		{"REST down", func(in *PlanInput) {
			in.Devices[vMux1] = DeviceStatus{Enabled: true, RESTState: "down", HasPrivileged: true}
		}, ReasonDeviceUnreachable},
		{"disabled", func(in *PlanInput) {
			in.Devices[vMux1] = DeviceStatus{Enabled: false, RESTState: "up", HasPrivileged: true}
		}, ReasonDeviceDisabled},
		{"no privileged credential", func(in *PlanInput) { in.Devices[vMux1] = DeviceStatus{Enabled: true, RESTState: "up"} }, ReasonNoCredential},
		{"unknown device", func(in *PlanInput) { delete(in.Devices, vMux1) }, ReasonDeviceUnreachable},
	}
	for _, tc := range cases {
		in := labFixture()
		tc.mut(&in)
		a := byTitle(Plan(in), "Use input 233.32.1.8:50000 on MUX 01")
		if a == nil || a.Available || a.ReasonCode != tc.code || a.Reason == "" {
			t.Errorf("%s: %+v", tc.name, a)
		}
		// The other device is unaffected.
		if o := byTitle(Plan(in), "Switch output 235.10.1.1:50000 to backup input 233.33.1.2:50000 on MUX 02"); o == nil || !o.Available {
			t.Errorf("%s: MUX 02 must stay available: %+v", tc.name, o)
		}
	}
}

func TestPlanAmbiguousLegs(t *testing.T) {
	in := labFixture()
	// The same input service is both the main and a backup leg of the output service.
	in.Facts.Edges = append(in.Facts.Edges, path.DeviceEdge{From: "e-is2", To: "e-os2", Kind: "backup"})
	a := byTitle(Plan(in), "Switch output 235.10.1.1:50000 to main input 233.32.1.8:50000 on MUX 02")
	if a == nil || a.Available || a.ReasonCode != ReasonAmbiguous {
		t.Errorf("%+v", a)
	}
	// The other leg is still unambiguous.
	if o := byTitle(Plan(in), "Switch output 235.10.1.1:50000 to backup input 233.33.1.2:50000 on MUX 02"); o == nil || !o.Available {
		t.Errorf("%+v", o)
	}
}

func TestPlanRevertiveWarning(t *testing.T) {
	in := labFixture()
	in.Facts.Members[0].Attrs["tsBackupMode"] = "Revertive"
	a := byTitle(Plan(in), "Use input 233.32.1.8:50000 on MUX 01")
	if a == nil || len(a.Warnings) != 1 || !strings.Contains(a.Warnings[0], "Revertive") {
		t.Fatalf("%+v", a)
	}
}

func TestPlanIDsAreStableAndUnique(t *testing.T) {
	a, b := Plan(labFixture()), Plan(labFixture())
	if len(a) != len(b) {
		t.Fatal("size")
	}
	seen := map[string]string{}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Title != b[i].Title {
			t.Errorf("not deterministic at %d: %s %s", i, a[i].ID, b[i].ID)
		}
		if !strings.HasPrefix(a[i].ID, "act_") {
			t.Errorf("id %q", a[i].ID)
		}
		if prev, dup := seen[a[i].ID]; dup {
			t.Errorf("duplicate id %s: %q and %q", a[i].ID, prev, a[i].Title)
		}
		seen[a[i].ID] = a[i].Title
	}
	// The ID does not depend on the current state: it survives a switch.
	in := labFixture()
	for i := range in.Facts.Edges {
		if in.Facts.Edges[i].Kind == "ts_backup" {
			in.Facts.Edges[i].Active = bp(false)
		}
	}
	c := Plan(in)
	if x, y := byTitle(a, "Use input 233.32.1.8:50000 on MUX 01"), byTitle(c, "Use input 233.32.1.8:50000 on MUX 01"); x.ID != y.ID {
		t.Errorf("id changed with the state")
	}
	if y := byTitle(c, "Use input 233.32.1.8:50000 on MUX 01"); !y.CurrentlyActive || y.Available {
		t.Errorf("main must now be the active one: %+v", y)
	}
}

func TestPlanWithoutRedundancyHasNoActions(t *testing.T) {
	in := labFixture()
	in.Facts.Edges = in.Facts.Edges[:0]
	in.Graph.Stages = in.Graph.Stages[:1]
	if as := Plan(in); as == nil || len(as) != 0 {
		t.Fatalf("%+v", as)
	}
}

// The path graph draws the switch of a leg on the input row of that leg (web/src/features/path, "Make active"): the
// UI finds the row by the action's vdcmId and to.entityId. Every leg action the planner offers must therefore name an
// input node of its own device, or the action stays in the panel only.
func TestLegActionsMapToPathInputRows(t *testing.T) {
	in := labFixture()
	inputs := map[string]bool{}
	for _, st := range in.Graph.Stages {
		for _, h := range st.Hops {
			for _, n := range h.Inputs {
				inputs[h.VDCM.ID+"|"+n.Entity.EntityID] = true
			}
		}
	}
	legs := 0
	for _, a := range Plan(in) {
		if a.Level == LevelDevice {
			continue // a whole device has no input row; panel only
		}
		legs++
		if !inputs[a.VDCMID+"|"+a.To.EntityID] {
			t.Errorf("%q: to.entityId %q is not an input row of %s", a.Title, a.To.EntityID, a.VDCMName)
		}
	}
	if legs != 6 {
		t.Errorf("%d leg actions, want 6", legs)
	}
}

// In an active/active pair there is no active leg to hand over: every device is listed with the reason, none can
// run, and the leg actions inside the devices (inputs, output services) stay as they were.
func TestPlanActiveActivePairHasNoDeviceSwitch(t *testing.T) {
	in := labFixture()
	st := &in.Graph.Stages[1]
	st.HAGroup = &path.GroupRef{ID: "g", Name: "MUX pair", Type: "pair", Mode: path.HAModeActiveActive}
	st.Hops[1].Active = true // both devices carry
	as := Plan(in)
	var dev []Action
	for _, a := range as {
		if a.Level == LevelDevice {
			dev = append(dev, a)
		}
	}
	if len(dev) != 2 {
		t.Fatalf("both devices are listed so the reason is visible: %+v", dev)
	}
	for _, d := range dev {
		if d.Available || d.ReasonCode != ReasonActiveActive || d.HAMode != path.HAModeActiveActive || !strings.Contains(d.Reason, "Both devices are active in this pair") {
			t.Errorf("%+v", d)
		}
	}
	for _, a := range as {
		if a.Level != LevelDevice && (a.VDCMID == vMux1 || a.VDCMID == vMux2) && a.HAMode != path.HAModeActiveActive {
			t.Errorf("an action of a device of the pair does not say so: %+v", a)
		}
	}
	// The input-level actions of MUX 01 are still available.
	if a := byTitle(as, "Use input 233.32.1.8:50000 on MUX 01"); a == nil || !a.Available {
		t.Errorf("the switch of an input inside a device of the pair is unaffected: %+v", a)
	}
	// The same pair as active/standby keeps its old single not_supported hand-over.
	plain := Plan(labFixture())
	for _, a := range plain {
		if a.HAMode != "" || a.ReasonCode == ReasonActiveActive {
			t.Errorf("%+v", a)
		}
	}
}

// After a switch the inventory's edges are up to one inventory interval behind the device; the live state of the groups
// (the header of the Path tab) is not. Where the live state names the legs of a switch it decides which one carries:
// the carrying input is ACTIVE and not clickable, the other is available, and the "already carries" note moves with it.
func TestPlanLiveCarryBeatsTheStoredEdges(t *testing.T) {
	in := labFixture() // the edges say: MUX 01 on its backup input, MUX 02's output on its main input
	in.Carry = []path.CarryView{
		{GroupID: "e-m1:input_ts", Level: "input_ts", Owner: "e-m1", Basis: "gauge", Legs: map[string]bool{"e-m1": true, "e-b1": false}},
		{GroupID: "e-os2:out_alternate", Level: "out_alternate", Owner: "e-ots2", Basis: "rest",
			Legs: map[string]bool{"e-m2": false, "e-is2": false, "e-b2": true, "e-ib2": true}},
	}
	as := Plan(in)
	main := byTitle(as, "Use input 233.32.1.8:50000 on MUX 01")
	bk := byTitle(as, "Use input 233.33.1.2:50000 on MUX 01")
	if main == nil || bk == nil {
		t.Fatal("missing")
	}
	if !main.CurrentlyActive || main.Available || main.ReasonCode != ReasonAlreadyActive || main.ActiveBasis != "gauge" {
		t.Errorf("the main input carries now: %+v", main)
	}
	if bk.CurrentlyActive || !bk.Available || bk.ActiveBasis != "gauge" || bk.From.Role != "main" {
		t.Errorf("the backup input is the one to switch to: %+v", bk)
	}
	outBk := byTitle(as, "Switch output 235.10.1.1:50000 to backup input 233.33.1.2:50000 on MUX 02")
	outMain := byTitle(as, "Switch output 235.10.1.1:50000 to main input 233.32.1.8:50000 on MUX 02")
	if outBk == nil || outMain == nil || !outBk.CurrentlyActive || outBk.Available || !outMain.Available || outMain.CurrentlyActive || outBk.ActiveBasis != "rest" {
		t.Errorf("output alternate: backup %+v main %+v", outBk, outMain)
	}
	// The processing service has no group in the live state: its edge still decides, and says so.
	if ps := byTitle(as, "Switch processing Transcode HD to backup input 233.33.1.2:50000 on MUX 02"); ps == nil || ps.ActiveBasis != BasisEdge || ps.From.Role != "main" {
		t.Errorf("processing: %+v", ps)
	}
	// A state that names only some legs of a switch is not enough: the edges decide that switch.
	in.Carry = []path.CarryView{{GroupID: "e-m1:input_ts", Level: "input_ts", Owner: "e-m1", Basis: "gauge", Legs: map[string]bool{"e-m1": true}}}
	if bk := byTitle(Plan(in), "Use input 233.33.1.2:50000 on MUX 01"); bk == nil || !bk.CurrentlyActive || bk.ActiveBasis != BasisEdge {
		t.Errorf("a partial live state changed the plan: %+v", bk)
	}
	// Without a live state (the legacy model) the plan is what it always was.
	in.Carry = nil
	if main := byTitle(Plan(in), "Use input 233.32.1.8:50000 on MUX 01"); main == nil || main.CurrentlyActive || !main.Available || main.ActiveBasis != BasisEdge {
		t.Errorf("legacy plan: %+v", main)
	}
}

package redgroup

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)

func bp(i int) *int     { return &i }
func bt(b bool) *bool   { return &b }
func fresh() time.Time  { return t0.Add(-5 * time.Second) } // a REST read 5 s before the evaluation
func nowAt() time.Time  { return t0 }
func noLoss() *bool     { return bt(false) }
func hasLoss() *bool    { return bt(true) }
func leg(id string) Leg { return Leg{EntityID: id} }

// facts of one leg
func okLeg() LegFacts   { return LegFacts{Reachable: true, Loss: noLoss(), FlagsAt: fresh()} }
func lossLeg() LegFacts { return LegFacts{Reachable: true, Loss: hasLoss(), FlagsAt: fresh()} }
func alarmLeg() LegFacts {
	return LegFacts{Reachable: true, Loss: hasLoss(), FlagsAt: fresh(), Alarms: []string{"alarm TS Loss (critical)"}}
}
func downLeg() LegFacts { return LegFacts{Reachable: false} }
func unkLeg() LegFacts  { return LegFacts{Reachable: true} }

const (
	pOK   = "ok"
	pLoss = "loss"
	pAlm  = "alarm"
	pDown = "down"
	pUnk  = "unknown"
)

func spec(s string) LegFacts {
	switch s {
	case pOK:
		return okLeg()
	case pLoss:
		return lossLeg()
	case pAlm:
		return alarmLeg()
	case pDown:
		return downLeg()
	case pUnk:
		return unkLeg()
	}
	panic("spec " + s)
}

// tsGroup is an input_ts group: a main (position 0) and n backups (positions 1..n, Parent 0, Index k). active is the
// position the device says carries (-1: the device says nothing).
func tsGroup(mode, activation string, n, active int) Group {
	g := Group{ID: "g:input_ts", VDCMID: "v", OwnerEntityID: "g", Level: LevelInputTS, Selection: SelectionSelect,
		Policy: Policy{Mode: mode, Activation: activation}, ObservedAt: fresh()}
	for i := 0; i <= n; i++ {
		l := Leg{EntityID: fmt.Sprintf("e%d", i), Role: RoleBackup, Index: i, Parent: bp(0)}
		if i == 0 {
			l.Role, l.Parent = RoleMain, nil
		}
		if active >= 0 {
			l.Active = bt(i == active)
		}
		g.Legs = append(g.Legs, l)
	}
	return g
}

func factsOf(g Group, legs ...LegFacts) GroupFacts {
	return GroupFacts{Now: nowAt(), Group: g, Legs: legs}
}

func specs(g Group, s ...string) GroupFacts {
	var lf []LegFacts
	for _, x := range s {
		lf = append(lf, spec(x))
	}
	return factsOf(g, lf...)
}

func TestEvaluateTSRows(t *testing.T) {
	rows := []struct {
		name       string
		mode, act  string
		n, active  int
		legs       []string
		state      State
		health     string
		onBackup   bool
		protected  bool
		redundancy bool
		fallback   bool
		note       string
	}{
		{name: "main carries, healthy standby", mode: "Floating", n: 1, active: 0, legs: []string{pOK, pOK}, state: StateOK, health: "OK"},
		{name: "main carries, standby lost by alarm", mode: "Floating", n: 1, active: 0, legs: []string{pOK, pAlm}, state: StateRedundancyLost, health: "WARNING", redundancy: true},
		{name: "main carries, standby lost by gauge", mode: "Revertive", n: 1, active: 0, legs: []string{pOK, pLoss}, state: StateRedundancyLost, health: "WARNING", redundancy: true},
		{name: "main carries, standby device down", mode: "Revertive", n: 1, active: 0, legs: []string{pOK, pDown}, state: StateRedundancyLost, health: "WARNING", redundancy: true},
		{name: "carrying main lost, standby healthy", mode: "Revertive", n: 1, active: 0, legs: []string{pAlm, pOK}, state: StateCarryingLost, health: "WARNING", redundancy: true,
			note: "The carrying leg is lost; the device switches unless it is configured not to switch to a lost backup."},
		{name: "both lost", mode: "Floating", n: 1, active: 0, legs: []string{pAlm, pAlm}, state: StateBothLost, health: "ALARM", redundancy: true},
		{name: "both lost, one by device down", mode: "Floating", n: 1, active: 1, legs: []string{pDown, pAlm}, state: StateBothLost, health: "ALARM", onBackup: true, protected: true, redundancy: true},
		{name: "Floating on backup, all healthy", mode: "Floating", n: 1, active: 1, legs: []string{pOK, pOK}, state: StateOnBackup, health: "OK", onBackup: true,
			note: "Floating: running on backup #1; that is how this mode works."},
		{name: "NonRevertive on backup, all healthy", mode: "NonRevertive", n: 1, active: 1, legs: []string{pOK, pOK}, state: StateOnBackup, health: "OK", onBackup: true,
			note: "NonRevertive: running on backup #1; it returns to the main only by a manual 'Revert to Main' (the DCM itself marks this state with an exclamation mark)."},
		{name: "Revertive on backup, all healthy", mode: "Revertive", n: 1, active: 1, legs: []string{pOK, pOK}, state: StateOnBackup, health: "WARNING", onBackup: true, protected: true},
		{name: "mode not reported on backup", mode: "", n: 1, active: 1, legs: []string{pOK, pOK}, state: StateOnBackup, health: "OK", onBackup: true,
			note: "Redundancy mode not reported by the device: running on backup #1."},
		{name: "unrecognised mode on backup is no judgement", mode: "Whatever", n: 1, active: 1, legs: []string{pOK, pOK}, state: StateOnBackup, health: "OK", onBackup: true,
			note: `Redundancy mode "Whatever" is not known to the monitor: running on backup #1.`},
		{name: "Floating on backup, former main still lost keeps WARNING", mode: "Floating", n: 1, active: 1, legs: []string{pAlm, pOK}, state: StateRedundancyLost, health: "WARNING", onBackup: true, protected: true, redundancy: true},
		{name: "NonRevertive on backup, former main still lost keeps WARNING", mode: "NonRevertive", n: 1, active: 1, legs: []string{pLoss, pOK}, state: StateRedundancyLost, health: "WARNING", onBackup: true, protected: true, redundancy: true},
		{name: "Revertive on backup, former main lost", mode: "Revertive", n: 1, active: 1, legs: []string{pAlm, pOK}, state: StateRedundancyLost, health: "WARNING", onBackup: true, protected: true, redundancy: true},
		{name: "mode empty on backup, former main lost: still a state fact", mode: "", n: 1, active: 1, legs: []string{pAlm, pOK}, state: StateRedundancyLost, health: "WARNING", onBackup: true, protected: true, redundancy: true},
		{name: "Mixed on regular backup #1 of 3", mode: "Mixed", n: 3, active: 1, legs: []string{pOK, pOK, pOK, pOK}, state: StateOnBackup, health: "OK", onBackup: true,
			note: "Mixed: running on regular backup #1."},
		{name: "Mixed on regular backup #2 of 3", mode: "Mixed", n: 3, active: 2, legs: []string{pOK, pOK, pOK, pOK}, state: StateOnBackup, health: "OK", onBackup: true,
			note: "Mixed: running on regular backup #2."},
		{name: "Mixed on the fallback leg", mode: "Mixed", n: 3, active: 3, legs: []string{pOK, pOK, pOK, pOK}, state: StateOnBackup, health: "WARNING", onBackup: true, protected: true, fallback: true},
		{name: "Mixed with 2 backups: backup 2 is the fallback", mode: "Mixed", n: 2, active: 2, legs: []string{pOK, pOK, pOK}, state: StateOnBackup, health: "WARNING", onBackup: true, protected: true, fallback: true},
		{name: "Mixed with 2 backups: backup 1 is regular", mode: "Mixed", n: 2, active: 1, legs: []string{pOK, pOK, pOK}, state: StateOnBackup, health: "OK", onBackup: true,
			note: "Mixed: running on regular backup #1."},
		{name: "Mixed on regular leg, former main lost", mode: "Mixed", n: 3, active: 1, legs: []string{pAlm, pOK, pOK, pOK}, state: StateOnBackup, health: "OK", onBackup: true,
			note: "Mixed: running on regular backup #1."},
		{name: "three backups, main carries, one standby lost, redundancy remains", mode: "Revertive", n: 3, active: 0, legs: []string{pOK, pAlm, pOK, pOK}, state: StateOK, health: "WARNING",
			note: "Backup #1 lost: alarm TS Loss (critical)"},
		{name: "three backups, main carries, all standbys lost", mode: "Revertive", n: 3, active: 0, legs: []string{pOK, pAlm, pAlm, pLoss}, state: StateRedundancyLost, health: "WARNING", redundancy: true},
		{name: "seven backups, floating on backup 7", mode: "Floating", n: 7, active: 7, legs: []string{pOK, pOK, pOK, pOK, pOK, pOK, pOK, pOK}, state: StateOnBackup, health: "OK", onBackup: true,
			note: "Floating: running on backup #7; that is how this mode works."},
		{name: "seven backups, all lost", mode: "Floating", n: 7, active: 3, legs: []string{pAlm, pAlm, pAlm, pAlm, pAlm, pAlm, pAlm, pAlm}, state: StateBothLost, health: "ALARM", onBackup: true, protected: true, redundancy: true},
		{name: "eight backups (service limit), main carries", mode: "Revertive", n: 8, active: 0, legs: []string{pOK, pOK, pOK, pOK, pOK, pOK, pOK, pOK, pOK}, state: StateOK, health: "OK"},
		{name: "eight backups, Revertive on backup 8", mode: "Revertive", n: 8, active: 8, legs: []string{pOK, pOK, pOK, pOK, pOK, pOK, pOK, pOK, pOK}, state: StateOnBackup, health: "WARNING", onBackup: true, protected: true},
		{name: "no gauge anywhere is unknown, never OK", mode: "Floating", n: 1, active: 0, legs: []string{pUnk, pUnk}, state: StateUnknown, health: "UNKNOWN"},
		{name: "unknown standby does not raise redundancy_lost", mode: "Floating", n: 1, active: 0, legs: []string{pOK, pUnk}, state: StateOK, health: "OK"},
		{name: "main lost and standby unknown: carrying_lost", mode: "Floating", n: 1, active: 0, legs: []string{pAlm, pUnk}, state: StateCarryingLost, health: "WARNING", redundancy: true,
			note: "The carrying leg is lost; the device switches unless it is configured not to switch to a lost backup."},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			g := tsGroup(r.mode, r.act, r.n, r.active)
			st := Evaluate(specs(g, r.legs...))
			if st.State != r.state || st.Health != r.health || st.OnBackup != r.onBackup || st.Protected != r.protected || st.Redundancy != r.redundancy || st.Fallback != r.fallback {
				t.Fatalf("got state=%s health=%s onBackup=%v protected=%v redundancy=%v fallback=%v\nwant state=%s health=%s onBackup=%v protected=%v redundancy=%v fallback=%v",
					st.State, st.Health, st.OnBackup, st.Protected, st.Redundancy, st.Fallback, r.state, r.health, r.onBackup, r.protected, r.redundancy, r.fallback)
			}
			if st.Note != r.note {
				t.Fatalf("note %q, want %q", st.Note, r.note)
			}
			if st.GroupID != g.ID || len(st.Legs) != len(g.Legs) {
				t.Fatalf("%+v", st)
			}
			if r.active >= 0 && (!st.ActiveKnown || !reflect.DeepEqual(st.Active, []int{r.active}) || st.Basis != "rest") {
				t.Fatalf("active %v known=%v basis=%s", st.Active, st.ActiveKnown, st.Basis)
			}
			if st.Switched || st.Program != 0 {
				t.Fatalf("a TS group is never switched: %+v", st)
			}
			for _, l := range st.Legs {
				if l.Chain != 0 {
					t.Fatalf("every leg of a TS group is in chain 0: %+v", l)
				}
				if l.Carrying != (l.Pos == r.active) {
					t.Fatalf("carrying %+v", l)
				}
			}
		})
	}
}

func TestIdleStandbyAndInactiveNode(t *testing.T) {
	srt := func(rs, rm string, loss bool) LegFacts {
		return LegFacts{Reachable: true, Loss: bt(loss), FlagsAt: fresh(), Protocol: "SRT", ReceiveState: rs, ReceiveMode: rm}
	}
	rows := []struct {
		name   string
		mode   string
		act    string
		backup LegFacts
		health LegHealth
		idle   bool
		state  State
	}{
		// MEG Gridcast: backup SRT caller, activation Auto, receiveMode On, receiveState Inactive.
		{"MEG Gridcast backup, activation Auto, receiveState Inactive", "Floating", "Auto", srt("Inactive", "On", true), LegOK, true, StateOK},
		// A device that says nothing about receiveState: SRT is Auto-capable.
		{"SRT, activation Auto, no receiveState", "Floating", "Auto", srt("", "", true), LegOK, true, StateOK},
		{"RIST, activation Auto, no receiveState", "NonRevertive", "Auto", LegFacts{Reachable: true, Loss: hasLoss(), FlagsAt: fresh(), Protocol: "RIST"}, LegOK, true, StateOK},
		{"UDP is never idle even when activation says Auto", "Floating", "Auto", LegFacts{Reachable: true, Loss: hasLoss(), FlagsAt: fresh(), Protocol: "UDP"}, LegLost, false, StateRedundancyLost},
		{"Revertive refuses Auto: no inference without receiveState", "Revertive", "Auto", srt("", "", true), LegLost, false, StateRedundancyLost},
		{"Mixed refuses Auto: no inference without receiveState", "Mixed", "Auto", srt("", "", true), LegLost, false, StateRedundancyLost},
		{"activation Always, SRT, receiveState Active and no signal", "Floating", "Always", srt("Active", "On", true), LegLost, false, StateRedundancyLost},
		{"activation Always, receiveState Inactive but receiveMode On: lost", "Floating", "Always", srt("Inactive", "On", true), LegLost, false, StateRedundancyLost},
		{"receiveMode Auto and receiveState Inactive (MUX 02 style, activation Always)", "Floating", "Always", srt("Inactive", "Auto", true), LegOK, true, StateOK},
		{"activation empty (not reported), SRT without receiveState: lost", "Floating", "", srt("", "", true), LegLost, false, StateRedundancyLost},
		{"signal present on an Auto standby is plain ok, not idle", "Floating", "Auto", srt("Active", "Auto", false), LegOK, false, StateOK},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			g := tsGroup(r.mode, r.act, 1, 0)
			st := Evaluate(factsOf(g, okLeg(), r.backup))
			b := st.Legs[1]
			if b.Health != r.health || b.Idle != r.idle || st.State != r.state {
				t.Fatalf("leg %+v state %s", b, st.State)
			}
			if r.idle && (len(b.Reasons) != 1 || b.Reasons[0] != "standby idle (activation Auto)") {
				t.Fatalf("reasons %v", b.Reasons)
			}
		})
	}
	t.Run("a carrying leg is never idle", func(t *testing.T) {
		g := tsGroup("Floating", "Auto", 1, 1)
		st := Evaluate(factsOf(g, okLeg(), srt("Inactive", "Auto", true)))
		if st.Legs[1].Health != LegLost || st.Legs[1].Idle {
			t.Fatalf("%+v", st.Legs[1])
		}
	})
	t.Run("an alarm on an idle-looking standby is a loss", func(t *testing.T) {
		g := tsGroup("Floating", "Auto", 1, 0)
		b := srt("Inactive", "Auto", true)
		b.Alarms = []string{"alarm TS Loss (critical)"}
		st := Evaluate(factsOf(g, okLeg(), b))
		if st.Legs[1].Health != LegLost || st.State != StateRedundancyLost {
			t.Fatalf("%+v %s", st.Legs[1], st.State)
		}
	})
	t.Run("an unreachable device is a loss even when it is Auto and Inactive", func(t *testing.T) {
		g := tsGroup("Floating", "Auto", 1, 0)
		b := srt("Inactive", "Auto", true)
		b.Reachable = false
		if h, idle, _ := LegHealthOf(g, 1, b, false); h != LegLost || idle {
			t.Fatalf("%s %v", h, idle)
		}
	})
	t.Run("MUX 02: an HA backup node with SRT sources receiveMode Auto, receiveState Inactive is not evaluated", func(t *testing.T) {
		g := tsGroup("Floating", "Always", 1, -1)
		in := LegFacts{Reachable: true, Loss: hasLoss(), FlagsAt: fresh(), Protocol: "SRT", ReceiveState: "Inactive", ReceiveMode: "Auto", NodeInactive: true}
		st := Evaluate(factsOf(g, in, in))
		if st.State != StateOK || st.Health != "OK" || st.Redundancy || st.Protected {
			t.Fatalf("%+v", st)
		}
		for _, l := range st.Legs {
			if l.Health != LegNA || len(l.Reasons) != 1 || l.Reasons[0] != "device is an inactive HA node" {
				t.Fatalf("%+v", l)
			}
		}
		for pos := range g.Legs {
			if LegImpact(g, st, pos) != ImpactNone {
				t.Fatalf("an alarm on an inactive node has impact none, pos %d", pos)
			}
		}
		// the same legs on an active node and with the same fields: idle, not lost
		in.NodeInactive = false
		st = Evaluate(factsOf(tsGroup("Floating", "Always", 1, 0), okLeg(), in))
		if st.Legs[1].Health != LegOK || !st.Legs[1].Idle || st.State != StateOK {
			t.Fatalf("%+v %s", st.Legs[1], st.State)
		}
	})
}

func TestLegHealthOfRules(t *testing.T) {
	g := tsGroup("Floating", "", 1, 0)
	rows := []struct {
		name     string
		lf       LegFacts
		carrying bool
		want     LegHealth
	}{
		{"unreachable", downLeg(), false, LegLost},
		{"alarm", alarmLeg(), true, LegLost},
		{"loss gauge", lossLeg(), true, LegLost},
		{"loss gauge on a standby with no Auto: lost", lossLeg(), false, LegLost},
		{"gauge fine", okLeg(), false, LegOK},
		{"no gauge, no flags row", unkLeg(), false, LegUnknown},
		{"flags row without a loss gauge: ok", LegFacts{Reachable: true, FlagsAt: fresh()}, false, LegOK},
		{"inactive node", LegFacts{Reachable: true, NodeInactive: true, Loss: hasLoss()}, false, LegNA},
		{"inactive node and unreachable: not evaluated", LegFacts{NodeInactive: true}, false, LegNA},
	}
	for _, r := range rows {
		if h, _, _ := LegHealthOf(g, 1, r.lf, r.carrying); h != r.want {
			t.Errorf("%s: %s, want %s", r.name, h, r.want)
		}
	}
	if h, _, _ := LegHealthOf(g, 9, okLeg(), false); h != LegUnknown {
		t.Errorf("a position out of range is unknown, got %s", h)
	}
	// Alarms are copied, not shared.
	lf := alarmLeg()
	_, _, why := LegHealthOf(g, 0, lf, true)
	why[0] = "changed"
	if lf.Alarms[0] == "changed" {
		t.Error("the reasons share the facts' slice")
	}
}

func TestFallbackPosAndMixedChain(t *testing.T) {
	if got := fallbackPos(tsGroup("Mixed", "", 3, 0)); got != 3 {
		t.Errorf("fallback of Mixed with 3 backups = %d", got)
	}
	if got := fallbackPos(tsGroup("Mixed", "", 2, 0)); got != 2 {
		t.Errorf("fallback of Mixed with 2 backups = %d", got)
	}
	if got := fallbackPos(tsGroup("Mixed", "", 1, 0)); got != -1 {
		t.Errorf("Mixed with one backup has no fallback, got %d", got)
	}
	if got := fallbackPos(tsGroup("Floating", "", 3, 0)); got != -1 {
		t.Errorf("only Mixed has a fallback, got %d", got)
	}
	if got := fallbackPos(tsGroup("mixed", "", 4, 0)); got != 4 {
		t.Errorf("mode is case-insensitive, got %d", got)
	}
	// The highest Index wins, not the highest position.
	g := tsGroup("Mixed", "", 3, 0)
	g.Legs[1].Index, g.Legs[2].Index, g.Legs[3].Index = 3, 1, 2
	if got := fallbackPos(g); got != 1 {
		t.Errorf("fallback follows Index, got %d", got)
	}
	// Backups under an alternate do not make the main chain's fallback.
	sg := svcGroup("Mixed")
	if got := fallbackPos(sg); got != -1 {
		t.Errorf("main chain has one backup, got %d", got)
	}
}

// TestExportedFallbackPos tests the exported FallbackPos of types.go, which calls fallbackPos.
func TestExportedFallbackPos(t *testing.T) {
	g := tsGroup("Mixed", "", 3, 0)
	if got := FallbackPos(g); got != fallbackPos(g) || got != 3 {
		t.Fatalf("FallbackPos = %d", got)
	}
	if FallbackPos(tsGroup("Floating", "", 3, 0)) != -1 || FallbackPos(tsGroup("Mixed", "", 1, 0)) != -1 {
		t.Fatal("only Mixed with two backups has a fallback")
	}
}

// svcGroup is a svc_alternate group: 0 main, 1 backup of the main, 2 alternate, 3 backup of the alternate, 4 virtual alternate.
func svcGroup(mode string) Group {
	return Group{ID: "p:svc_alternate", VDCMID: "v", OwnerEntityID: "p", Level: LevelSvcAlternate, Selection: SelectionSelect,
		Policy: Policy{Mode: mode}, ObservedAt: fresh(),
		Legs: []Leg{
			{EntityID: "main", Role: RoleMain, Index: 0, Active: bt(true)},
			{EntityID: "main-bu", Role: RoleBackup, Index: 1, Parent: bp(0), Active: bt(false)},
			{EntityID: "alt", Role: RoleAlternate, Index: 1, Active: bt(false)},
			{EntityID: "alt-bu", Role: RoleBackup, Index: 1, Parent: bp(2), Active: bt(false)},
			{EntityID: "", Role: RoleVirtual, Index: 2, Active: bt(false)},
		}}
}

func setActive(g Group, pos ...int) Group {
	legs := append([]Leg(nil), g.Legs...)
	for i := range legs {
		legs[i].Active = bt(false)
	}
	for _, p := range pos {
		legs[p].Active = bt(true)
	}
	g.Legs = legs
	return g
}

func TestAlternatesAreSwitchingNotRedundancy(t *testing.T) {
	allOK := []LegFacts{okLeg(), okLeg(), okLeg(), okLeg(), {}}
	t.Run("main on air, alternates idle: not evaluated", func(t *testing.T) {
		g := svcGroup("NonRevertive")
		// alternate chain with lost legs does not matter while the main is on air
		facts := []LegFacts{okLeg(), okLeg(), alarmLeg(), alarmLeg(), {}}
		st := Evaluate(factsOf(g, facts...))
		if st.State != StateOK || st.Health != "OK" || st.Switched || st.Program != 0 {
			t.Fatalf("%+v", st)
		}
		for _, p := range []int{2, 3, 4} {
			if st.Legs[p].Health != LegNA || st.Legs[p].Carrying {
				t.Fatalf("leg %d: %+v", p, st.Legs[p])
			}
			if LegImpact(g, st, p) != ImpactNone {
				t.Fatalf("alarm on idle alternate leg %d must have impact none", p)
			}
		}
		if st.Legs[2].Chain != 2 || st.Legs[3].Chain != 2 || st.Legs[1].Chain != 0 {
			t.Fatalf("chains %+v", st.Legs)
		}
	})
	t.Run("alternate on air: switched, INFO, never protected, never redundancy_lost", func(t *testing.T) {
		g := setActive(svcGroup("Revertive"), 2)
		st := Evaluate(factsOf(g, allOK...))
		if st.State != StateSwitched || st.Health != "OK" || !st.Switched || st.Program != 2 || st.Protected || st.OnBackup || st.Redundancy {
			t.Fatalf("%+v", st)
		}
		if st.Note != "program switched to alternate #1; a deliberate switch" {
			t.Fatalf("note %q", st.Note)
		}
		if !reflect.DeepEqual(st.Active, []int{2}) || !st.ActiveKnown {
			t.Fatalf("active %v", st.Active)
		}
		// the main chain is idle now: all NA, and an alarm on it has no impact
		for _, p := range []int{0, 1, 4} {
			if st.Legs[p].Health != LegNA {
				t.Fatalf("leg %d %+v", p, st.Legs[p])
			}
		}
		if LegImpact(g, st, 0) != ImpactNone || LegImpact(g, st, 2) != ImpactService {
			t.Fatalf("impacts %s %s", LegImpact(g, st, 0), LegImpact(g, st, 2))
		}
	})
	t.Run("alternate on air and its own backup lost: redundancy lost on the alternate chain, the switch itself is not the problem", func(t *testing.T) {
		g := setActive(svcGroup("Floating"), 2)
		st := Evaluate(factsOf(g, okLeg(), okLeg(), okLeg(), alarmLeg(), LegFacts{}))
		if st.State != StateRedundancyLost || st.Health != "WARNING" || !st.Switched {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("alternate on air, running on its own backup", func(t *testing.T) {
		g := setActive(svcGroup("Floating"), 3)
		st := Evaluate(factsOf(g, allOK...))
		if st.State != StateOnBackup || !st.OnBackup || st.Program != 2 || !st.Switched || st.Health != "OK" {
			t.Fatalf("%+v", st)
		}
		if st.Note != "Floating: running on backup #1; that is how this mode works." {
			t.Fatalf("note %q", st.Note)
		}
		if !reflect.DeepEqual(st.Active, []int{3}) {
			t.Fatalf("active %v", st.Active)
		}
	})
	t.Run("both a root and its backup marked active: the deepest carries", func(t *testing.T) {
		g := setActive(svcGroup("Floating"), 2, 3)
		a := ActiveLegs(g, factsOf(g, allOK...))
		if !reflect.DeepEqual(a.Pos, []int{3}) || !a.Known || a.Basis != "rest" {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("virtual alternate on air: switched, nothing lost", func(t *testing.T) {
		g := setActive(svcGroup("Revertive"), 4)
		st := Evaluate(factsOf(g, okLeg(), okLeg(), okLeg(), okLeg(), LegFacts{}))
		if st.State != StateSwitched || st.Health != "OK" || st.Program != 4 || st.Protected {
			t.Fatalf("%+v", st)
		}
		if st.Legs[4].Health != LegNA || !st.Legs[4].Carrying || st.Legs[4].EntityID != "" {
			t.Fatalf("%+v", st.Legs[4])
		}
		if st.Note != "program switched to alternate #2; a deliberate switch" {
			t.Fatalf("note %q", st.Note)
		}
		// a virtual leg that carries: its alarm cannot exist, but the carrying NA leg is service by rule 1 exception
		if LegImpact(g, st, 4) != ImpactService && LegImpact(g, st, 4) != ImpactNone {
			t.Fatal("impact")
		}
	})
	t.Run("a missing alternate (not on air) is n/a, never lost", func(t *testing.T) {
		g := svcGroup("Floating")
		if h, _, _ := LegHealthOf(g, 2, downLeg(), false); h != LegNA {
			t.Fatalf("%s", h)
		}
		if h, _, _ := LegHealthOf(g, 4, downLeg(), false); h != LegNA {
			t.Fatalf("%s", h)
		}
		if h, _, _ := LegHealthOf(g, 2, downLeg(), true); h != LegLost {
			t.Fatalf("an alternate on air that is down is lost, got %s", h)
		}
	})
	t.Run("alternate chain with a lost leg while the main is lost: both_lost is about the main chain only", func(t *testing.T) {
		g := svcGroup("Floating")
		st := Evaluate(factsOf(g, alarmLeg(), alarmLeg(), okLeg(), okLeg(), LegFacts{}))
		if st.State != StateBothLost || st.Health != "ALARM" {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("REST stale: the main is inferred, alternates stay not evaluated", func(t *testing.T) {
		g := setActive(svcGroup("Floating"), 2)
		g.ObservedAt = t0.Add(-RESTFreshFor - time.Second)
		st := Evaluate(factsOf(g, allOK...))
		if st.Program != 0 || st.ActiveKnown || st.Basis != "inferred" || st.Switched {
			t.Fatalf("%+v", st)
		}
	})
}

func TestMergedChainsAreAlwaysOnAir(t *testing.T) {
	// 0 main, 1 merged root, 2 backup of the merged root.
	mk := func(active ...int) Group {
		g := Group{ID: "m:svc_alternate", Level: LevelSvcAlternate, Selection: SelectionSelect, Policy: Policy{Mode: "Floating"}, ObservedAt: fresh(),
			Legs: []Leg{
				{EntityID: "main", Role: RoleMain},
				{EntityID: "merged", Role: RoleMerged, Index: 0},
				{EntityID: "merged-bu", Role: RoleBackup, Index: 1, Parent: bp(1)},
			}}
		return setActive(g, active...)
	}
	g := mk(0)
	a := ActiveLegs(g, factsOf(g, okLeg(), okLeg(), okLeg()))
	if !reflect.DeepEqual(a.Pos, []int{0, 1}) || !a.Known {
		t.Fatalf("both the program and the merged root carry: %+v", a)
	}
	st := Evaluate(factsOf(g, okLeg(), okLeg(), okLeg()))
	if st.State != StateOK || !st.Legs[1].Carrying || st.Legs[1].Chain != 1 || st.Legs[2].Chain != 1 {
		t.Fatalf("%+v", st)
	}
	// the merged root is lost, its backup is healthy: the merged chain is carrying_lost
	st = Evaluate(factsOf(g, okLeg(), alarmLeg(), okLeg()))
	if st.State != StateCarryingLost || st.Health != "WARNING" {
		t.Fatalf("%+v", st)
	}
	// both legs of the merged chain lost: both_lost, even though the main is fine
	st = Evaluate(factsOf(g, okLeg(), alarmLeg(), alarmLeg()))
	if st.State != StateBothLost {
		t.Fatalf("%+v", st)
	}
	// merged backup carries: that chain is on backup, whatever chain(P) does
	g = mk(0, 2)
	st = Evaluate(factsOf(g, okLeg(), okLeg(), okLeg()))
	if st.State != StateOnBackup || !st.OnBackup || !reflect.DeepEqual(st.Active, []int{0, 2}) {
		t.Fatalf("%+v", st)
	}
	// impact: alarm on a merged leg is service (it carries) - decision G3; a standby backup of the merged chain with
	// its root healthy is redundancy
	g = mk(0)
	st = Evaluate(factsOf(g, okLeg(), okLeg(), okLeg()))
	if LegImpact(g, st, 1) != ImpactService || LegImpact(g, st, 2) != ImpactRedundancy {
		t.Fatalf("impacts %s %s", LegImpact(g, st, 1), LegImpact(g, st, 2))
	}
	st = Evaluate(factsOf(g, okLeg(), alarmLeg(), alarmLeg()))
	if LegImpact(g, st, 2) != ImpactService {
		t.Fatalf("a standby with no other healthy leg in its merged chain is service, got %s", LegImpact(g, st, 2))
	}
}

func TestActiveLegsConflictBranches(t *testing.T) {
	g := tsGroup("Floating", "", 1, 0) // REST says: main carries, observed 5 s ago
	at := func(g Group, inBackup *bool, gaugeAge time.Duration, fresh time.Duration) GroupFacts {
		f := factsOf(g, okLeg(), okLeg())
		f.InBackup = inBackup
		if inBackup != nil {
			f.InBackupAt = t0.Add(-gaugeAge)
		}
		f.InBackupFreshFor = fresh
		return f
	}
	rows := []struct {
		name     string
		g        Group
		f        GroupFacts
		pos      []int
		known    bool
		basis    string
		conflict bool
	}{
		{"REST only", g, at(g, nil, 0, 0), []int{0}, true, "rest", false},
		{"gauge agrees (not in backup)", g, at(g, bt(false), 2*time.Second, 0), []int{0}, true, "rest", false},
		{"REST newer than the gauge: REST wins", g, at(g, bt(true), 10*time.Second, 0), []int{0}, true, "rest", true},
		{"gauge newer, says in backup, one backup: that backup", g, at(g, bt(true), 2*time.Second, 0), []int{1}, true, "gauge", true},
		{"gauge stale (older than GaugeFreshFor): ignored", g, at(g, bt(true), GaugeFreshFor+time.Second, 0), []int{0}, true, "rest", false},
		{"gauge older than its own freshness but within a longer one", g, at(g, bt(true), 3*time.Second, 0), []int{1}, true, "gauge", true},
		{"REST says backup, gauge newer says not in backup: main", tsGroup("Floating", "", 1, 1), at(tsGroup("Floating", "", 1, 1), bt(false), 1*time.Second, 0), []int{0}, true, "gauge", true},
		{"REST says backup, gauge older says not in backup: REST wins", tsGroup("Floating", "", 1, 1), at(tsGroup("Floating", "", 1, 1), bt(false), 8*time.Second, 0), []int{1}, true, "rest", true},
		{"REST says backup 2 of 3, gauge agrees: REST names the leg", tsGroup("Floating", "", 3, 2), at(tsGroup("Floating", "", 3, 2), bt(true), 1*time.Second, 0), []int{2}, true, "rest", false},
		{"gauge newer in backup, 3 backups, REST says main: leg unknown", tsGroup("Floating", "", 3, 0), at(tsGroup("Floating", "", 3, 0), bt(true), 1*time.Second, 0), []int{}, false, "gauge", true},
		{"processing status freshness: a 2 minute old serviceInBackup still counts", g, at(g, bt(true), 2*time.Minute, ProcessingFreshFor), []int{0}, true, "rest", true},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			a := ActiveLegs(r.g, r.f)
			if !reflect.DeepEqual(a.Pos, r.pos) || a.Known != r.known || a.Basis != r.basis || a.Conflict != r.conflict {
				t.Fatalf("got %+v want pos=%v known=%v basis=%s conflict=%v", a, r.pos, r.known, r.basis, r.conflict)
			}
		})
	}
	t.Run("a gauge sample that is long fresh but older than REST loses", func(t *testing.T) {
		f := at(g, bt(true), 100*time.Second, ProcessingFreshFor)
		g2 := g
		g2.ObservedAt = t0.Add(-80 * time.Second) // REST fresh and newer than the gauge sample
		f.Group = g2
		a := ActiveLegs(g2, f)
		if !reflect.DeepEqual(a.Pos, []int{0}) || a.Basis != "rest" || !a.Conflict {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("REST stale", func(t *testing.T) {
		stale := g
		stale.ObservedAt = t0.Add(-RESTFreshFor - time.Second)
		cases := []struct {
			name  string
			f     GroupFacts
			pos   []int
			known bool
			basis string
		}{
			{"nothing: main inferred", at(stale, nil, 0, 0), []int{0}, false, "inferred"},
			{"gauge not in backup: main", at(stale, bt(false), time.Second, 0), []int{0}, true, "gauge"},
			{"gauge in backup, one backup: that backup", at(stale, bt(true), time.Second, 0), []int{1}, true, "gauge"},
			{"stale gauge: main inferred", at(stale, bt(true), time.Minute, 0), []int{0}, false, "inferred"},
		}
		for _, c := range cases {
			a := ActiveLegs(stale, c.f)
			if !reflect.DeepEqual(a.Pos, c.pos) || a.Known != c.known || a.Basis != c.basis || a.Conflict {
				t.Errorf("%s: %+v", c.name, a)
			}
		}
		many := tsGroup("Floating", "", 3, 0)
		many.ObservedAt = stale.ObservedAt
		a := ActiveLegs(many, at(many, bt(true), time.Second, 0))
		if len(a.Pos) != 0 || a.Known || a.Basis != "gauge" {
			t.Errorf("on backup, leg unknown: %+v", a)
		}
		st := Evaluate(at(many, bt(true), time.Second, 0))
		if !st.OnBackup || st.State != StateOnBackup || st.Note != "Floating: running on backup (leg unknown); that is how this mode works." || st.Protected {
			t.Errorf("%+v", st)
		}
		rev := many
		rev.Policy.Mode = "Revertive"
		st = Evaluate(at(rev, bt(true), time.Second, 0))
		if !st.OnBackup || !st.Protected || st.Health != "WARNING" {
			t.Errorf("%+v", st)
		}
	})
	t.Run("the device states nothing: main inferred", func(t *testing.T) {
		silent := tsGroup("Floating", "", 1, -1)
		a := ActiveLegs(silent, factsOf(silent, okLeg(), okLeg()))
		if !reflect.DeepEqual(a.Pos, []int{0}) || a.Known || a.Basis != "inferred" {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("REST never read (zero ObservedAt) is stale", func(t *testing.T) {
		z := tsGroup("Floating", "", 1, 1)
		z.ObservedAt = time.Time{}
		a := ActiveLegs(z, factsOf(z, okLeg(), okLeg()))
		if a.Basis != "inferred" || !reflect.DeepEqual(a.Pos, []int{0}) {
			t.Fatalf("%+v", a)
		}
	})
	t.Run("a gauge on a chain with no backup says nothing", func(t *testing.T) {
		one := tsGroup("Floating", "", 0, 0)
		f := factsOf(one, okLeg())
		f.InBackup, f.InBackupAt = bt(true), t0
		a := ActiveLegs(one, f)
		if !reflect.DeepEqual(a.Pos, []int{0}) || a.Conflict {
			t.Fatalf("%+v", a)
		}
	})
}

func mergeGroup() Group {
	return Group{ID: "s:input_merge", Level: LevelInputMerge, Selection: SelectionMerge, ObservedAt: fresh(),
		Legs: []Leg{{EntityID: "s", Role: RoleMain}, {EntityID: "s", Role: RoleBackup, Sub: "backup_socket", Index: 1, Parent: bp(0)}}}
}

func TestMergeGroups(t *testing.T) {
	g := mergeGroup()
	a := ActiveLegs(g, factsOf(g, okLeg(), okLeg()))
	if !reflect.DeepEqual(a.Pos, []int{0, 1}) || !a.Known || a.Basis != "merge" {
		t.Fatalf("%+v", a)
	}
	rows := []struct {
		name       string
		legs       [2]string
		mergeLost  bool
		state      State
		health     string
		note       string
		redundancy bool
	}{
		{"both received", [2]string{pOK, pOK}, false, StateOK, "OK", "", false},
		{"one leg not received by the gauge of that leg", [2]string{pOK, pAlm}, false, StateRedundancyLost, "WARNING", "", true},
		{"alarm 795 on the owner", [2]string{pOK, pOK}, true, StateRedundancyLost, "WARNING", "at least one stream not received (alarm 795)", true},
		{"alarm 795 and one leg lost", [2]string{pAlm, pOK}, true, StateRedundancyLost, "WARNING", "at least one stream not received (alarm 795)", true},
		{"both lost", [2]string{pAlm, pAlm}, false, StateBothLost, "ALARM", "", false},
		{"both lost with 795 open: still both_lost", [2]string{pAlm, pAlm}, true, StateBothLost, "ALARM", "", false},
		{"unreachable device: both legs lost", [2]string{pDown, pDown}, false, StateBothLost, "ALARM", "", false},
		{"no gauge", [2]string{pUnk, pUnk}, false, StateUnknown, "UNKNOWN", "", false},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			f := specs(g, r.legs[0], r.legs[1])
			f.MergeLost = r.mergeLost
			st := Evaluate(f)
			if st.State != r.state || st.Health != r.health || st.Note != r.note || st.Redundancy != r.redundancy {
				t.Fatalf("%+v", st)
			}
			if st.OnBackup || st.Protected || st.Switched || st.Basis != "merge" || !st.ActiveKnown || len(st.Active) != 2 {
				t.Fatalf("a merge group is never on backup: %+v", st)
			}
			for _, l := range st.Legs {
				if !l.Carrying {
					t.Fatalf("every leg of a merge group carries: %+v", l)
				}
			}
		})
	}
	t.Run("impact: one leg of two", func(t *testing.T) {
		st := Evaluate(specs(g, pAlm, pOK))
		if LegImpact(g, st, 0) != ImpactRedundancy {
			t.Fatalf("a lost merge leg with the other healthy is redundancy, got %s", LegImpact(g, st, 0))
		}
		if LegImpact(g, st, 1) != ImpactService {
			t.Fatalf("the healthy one has no healthy partner, got %s", LegImpact(g, st, 1))
		}
		st = Evaluate(specs(g, pOK, pOK))
		if LegImpact(g, st, 0) != ImpactRedundancy {
			t.Fatalf("an alarm on one leg of a healthy merge pair is redundancy, got %s", LegImpact(g, st, 0))
		}
		st = Evaluate(specs(g, pAlm, pAlm))
		if LegImpact(g, st, 0) != ImpactService || LegImpact(g, st, 1) != ImpactService {
			t.Fatal("both lost: service")
		}
	})
}

func TestLegImpactRules(t *testing.T) {
	g := tsGroup("Floating", "", 2, 0)
	rows := []struct {
		name string
		legs []string
		act  int
		pos  int
		want Impact
	}{
		{"carrying leg", []string{pAlm, pOK, pOK}, 0, 0, ImpactService},
		{"standby while the carrying leg is healthy", []string{pOK, pAlm, pOK}, 0, 1, ImpactRedundancy},
		{"standby with a healthy other standby", []string{pOK, pOK, pAlm}, 0, 2, ImpactRedundancy},
		{"standby, carrying leg lost, other standby healthy", []string{pAlm, pAlm, pOK}, 0, 1, ImpactRedundancy},
		{"standby with no other healthy leg", []string{pAlm, pAlm, pAlm}, 0, 1, ImpactService},
		{"standby whose only healthy partner is unknown", []string{pUnk, pAlm, pUnk}, 0, 1, ImpactService},
		{"former main while the backup carries and is healthy", []string{pAlm, pOK, pOK}, 1, 0, ImpactRedundancy},
		{"former main, backup carrying is lost too", []string{pAlm, pAlm, pAlm}, 1, 0, ImpactService},
		{"a position that is not in the group", []string{pOK, pOK, pOK}, 0, 9, ImpactService},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			gg := setActive(g, r.act)
			st := Evaluate(specs(gg, r.legs...))
			if got := LegImpact(gg, st, r.pos); got != r.want {
				t.Fatalf("got %s want %s", got, r.want)
			}
		})
	}
	t.Run("a state with no legs: service", func(t *testing.T) {
		if LegImpact(g, GroupState{}, 0) != ImpactService {
			t.Fatal("not found")
		}
	})
}

func TestPolicyRules(t *testing.T) {
	cases := []struct {
		mode     string
		fallback bool
		want     bool
	}{
		{"Revertive", false, true}, {"revertive", true, true},
		{"Floating", false, false}, {"Floating", true, false},
		{"NonRevertive", false, false}, {"NonRevertive", true, false},
		{"Mixed", false, false}, {"Mixed", true, true}, {"mixed", true, true},
		{"", false, false}, {"", true, false}, {"Other", true, false},
	}
	for _, c := range cases {
		if got := (Policy{Mode: c.mode}).OnBackupIsAbnormal(c.fallback); got != c.want {
			t.Errorf("OnBackupIsAbnormal(%q, %v) = %v", c.mode, c.fallback, got)
		}
	}
	if !(Policy{Mode: "nonrevertive"}).NeedsManualRevert() || (Policy{Mode: "Floating"}).NeedsManualRevert() {
		t.Error("NeedsManualRevert")
	}
	idle := []struct {
		mode, act, proto string
		want             bool
	}{
		{"Floating", "Auto", "SRT", true}, {"NonRevertive", "auto", "rist", true}, {"", "Auto", "SRT", true}, {"Floating", "Auto", "HLS", true},
		{"Floating", "Auto", "UDP", false}, {"Floating", "Auto", "", false}, {"Floating", "Always", "SRT", false},
		{"Revertive", "Auto", "SRT", false}, {"Mixed", "Auto", "SRT", false}, {"Floating", "", "SRT", false},
	}
	for _, c := range idle {
		if got := (Policy{Mode: c.mode, Activation: c.act}).StandbyMayBeIdle(c.proto); got != c.want {
			t.Errorf("StandbyMayBeIdle(%+v, %q) = %v", c, c.proto, got)
		}
	}
	for _, p := range []string{"SRT", "rist", "HLS", "DASH", "HTTP"} {
		if !AutoCapable(p) {
			t.Errorf("AutoCapable(%s)", p)
		}
	}
	for _, p := range []string{"UDP", "RTP", "ASI", "", "SDI"} {
		if AutoCapable(p) {
			t.Errorf("AutoCapable(%s)", p)
		}
	}
}

// randomGroup builds a random but well-formed group and facts.
func randomGroup(r *rand.Rand) GroupFacts {
	var g Group
	switch r.Intn(4) {
	case 0:
		g = tsGroup([]string{"Revertive", "NonRevertive", "Floating", "Mixed", ""}[r.Intn(5)], []string{"", "Auto", "Always"}[r.Intn(3)], r.Intn(8), r.Intn(9)-1)
		if g.Legs != nil && len(g.Legs) > 0 {
			// an active position beyond the group means the device says nothing
			if _, k := g.ActiveSet(); !k {
				for i := range g.Legs {
					g.Legs[i].Active = nil
				}
			}
		}
	case 1:
		g = svcGroup([]string{"Revertive", "Floating", "Mixed", ""}[r.Intn(4)])
		g = setActive(g, r.Intn(5))
	case 2:
		g = mergeGroup()
	default:
		g = svcGroup("Floating")
		g.Legs = append(g.Legs, Leg{EntityID: "merged", Role: RoleMerged}, Leg{EntityID: "merged-bu", Role: RoleBackup, Parent: bp(5), Index: 1})
		g = setActive(g, r.Intn(5), 5)
	}
	if r.Intn(5) == 0 {
		g.ObservedAt = t0.Add(-time.Hour)
	}
	f := GroupFacts{Now: t0, Group: g}
	for range g.Legs {
		f.Legs = append(f.Legs, spec([]string{pOK, pOK, pLoss, pAlm, pDown, pUnk}[r.Intn(6)]))
		if r.Intn(7) == 0 {
			f.Legs[len(f.Legs)-1].NodeInactive = true
		}
	}
	if r.Intn(2) == 0 {
		f.InBackup = bt(r.Intn(2) == 0)
		f.InBackupAt = t0.Add(-time.Duration(r.Intn(60)) * time.Second)
	}
	f.MergeLost = r.Intn(5) == 0
	return f
}

func TestPropertyEvaluateDeterministicAndImpactNeverFalsePositive(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 5000; i++ {
		f := randomGroup(r)
		a := Evaluate(f)
		b := Evaluate(f)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("Evaluate is not deterministic for %+v", f)
		}
		if !reflect.DeepEqual(ActiveLegs(f.Group, f), ActiveLegs(f.Group, f)) {
			t.Fatal("ActiveLegs is not deterministic")
		}
		if len(a.Legs) != len(f.Group.Legs) || a.GroupID != f.Group.ID || a.Health == "" {
			t.Fatalf("%+v", a)
		}
		for _, l := range a.Legs {
			imp := LegImpact(f.Group, a, l.Pos)
			if imp != ImpactRedundancy {
				continue
			}
			other := false
			for _, o := range a.Legs {
				if o.Pos != l.Pos && o.Health == LegOK && (f.Group.Selection == SelectionMerge || o.Chain == l.Chain) {
					other = true
				}
			}
			if !other {
				t.Fatalf("LegImpact returned redundancy for pos %d with no other healthy leg: %+v", l.Pos, a)
			}
			if l.Health == LegNA && !l.Carrying {
				t.Fatalf("an unevaluated leg must be none: %+v", l)
			}
		}
		// a state's own consistency
		if a.State == StateOK && ((a.Health != "OK" && a.BackupIssue == "") || a.Protected) {
			t.Fatalf("%+v", a)
		}
		if a.BackupIssue != "" && (a.Health != "WARNING" || a.State == StateBothLost || a.State == StateCarryingLost) {
			t.Fatalf("a backup issue is a WARNING and never on top of carrying_lost or both_lost: %+v", a)
		}
		if a.State == StateBothLost && a.Health != "ALARM" {
			t.Fatalf("%+v", a)
		}
		if a.Switched && a.Protected && !a.OnBackup {
			t.Fatalf("a switched group without a backup carrying is never protected: %+v", a)
		}
		if a.Protected && !a.OnBackup {
			t.Fatalf("%+v", a)
		}
		for _, p := range a.Active {
			if p < 0 || p >= len(a.Legs) {
				t.Fatalf("active out of range %+v", a)
			}
		}
	}
}

func TestEmptyAndSingleLegGroups(t *testing.T) {
	st := Evaluate(GroupFacts{Now: t0, Group: Group{ID: "x"}})
	if st.State != StateUnknown || st.Health != "UNKNOWN" || st.Legs == nil {
		t.Fatalf("%+v", st)
	}
	g := tsGroup("Floating", "", 0, 0)
	// a chain with a single leg is not a redundancy statement: its loss is the service's own loss
	st = Evaluate(factsOf(g, alarmLeg()))
	if st.State != StateOK || st.Redundancy || st.Protected {
		t.Fatalf("%+v", st)
	}
	if LegImpact(g, st, 0) != ImpactService {
		t.Fatal("the only leg carries")
	}
	// facts shorter than the legs: unknown, never lost, never a panic
	g2 := tsGroup("Floating", "", 2, 0)
	st = Evaluate(factsOf(g2, okLeg()))
	if st.State != StateOK || st.Legs[2].Health != LegUnknown || !strings.Contains(strings.Join(st.Legs[2].Reasons, ","), "no facts") {
		t.Fatalf("%+v", st)
	}
}

func TestChainLayoutIsRobust(t *testing.T) {
	// a backup with no Parent backs up the main root; a Parent cycle and an out-of-range Parent too
	g := Group{ID: "r", Selection: SelectionSelect, ObservedAt: fresh(), Legs: []Leg{
		{EntityID: "m", Role: RoleMain, Active: bt(true)},
		{EntityID: "b1", Role: RoleBackup, Index: 1, Active: bt(false)},
		{EntityID: "b2", Role: RoleBackup, Index: 2, Parent: bp(3), Active: bt(false)},
		{EntityID: "b3", Role: RoleBackup, Index: 3, Parent: bp(2), Active: bt(false)},
		{EntityID: "b4", Role: RoleBackup, Index: 4, Parent: bp(42), Active: bt(false)},
	}}
	lay := layoutOf(g)
	for i := 1; i < 5; i++ {
		if lay.root[i] != 0 {
			t.Errorf("leg %d root %d", i, lay.root[i])
		}
	}
	// only backups: no panic
	h := Group{ID: "h", Legs: []Leg{{Role: RoleBackup}, {Role: RoleBackup}}}
	_ = Evaluate(GroupFacts{Now: t0, Group: h, Legs: []LegFacts{okLeg(), okLeg()}})
	// a nested backup (backup of a backup) is in the chain of the root and is the deepest leg
	n := Group{ID: "n", Selection: SelectionSelect, ObservedAt: fresh(), Legs: []Leg{
		{EntityID: "m", Role: RoleMain, Active: bt(false)},
		{EntityID: "b1", Role: RoleBackup, Index: 1, Parent: bp(0), Active: bt(true)},
		{EntityID: "b2", Role: RoleBackup, Index: 1, Parent: bp(1), Active: bt(true)},
	}}
	a := ActiveLegs(n, factsOf(n, okLeg(), okLeg(), okLeg()))
	if !reflect.DeepEqual(a.Pos, []int{2}) {
		t.Errorf("%+v", a)
	}
}

// outGroup is the lab's out_alternate group of The Gold Plaza: the processed main (Alt 0) and its backup, an input service
// from another device (Soccer). n backups: 1 for the lab, 2 for a Mixed group with a fallback leg.
func outGroup(level Level, mode string, n int, active int) Group {
	g := Group{ID: "o:" + string(level), VDCMID: "v", OwnerEntityID: "o", Level: level, Selection: SelectionSelect,
		Policy: Policy{Mode: mode}, ObservedAt: fresh(),
		Legs: []Leg{{EntityID: "main", Role: RoleMain, Index: 0, AlternateID: bp(0), Name: "Alt 0"}}}
	for i := 1; i <= n; i++ {
		g.Legs = append(g.Legs, Leg{EntityID: fmt.Sprintf("bu%d", i), Role: RoleBackup, Index: i, Parent: bp(0), AlternateID: bp(0)})
	}
	for i := range g.Legs {
		g.Legs[i].Active = bt(i == active)
	}
	return g
}

// A mode that is now known for out_alternate is judged exactly as at every other level: the same owner rules, and nothing
// starts to alarm only because the mode is no longer unknown (docs/REDUNDANCY_DESIGN.md owner rules).
func TestOutAlternateKnownModeIsJudgedLikeTheOtherLevels(t *testing.T) {
	type row struct{ name, mode string }
	modes := []row{{"unknown", ""}, {"NonRevertive", "NonRevertive"}, {"Revertive", "Revertive"}, {"Floating", "Floating"}, {"Mixed", "Mixed"}}
	scenarios := []struct {
		name   string
		n      int
		active int
		legs   []string
	}{
		{"main carries, backup standing by", 1, 0, []string{pOK, pOK}},
		{"main carries, backup lost", 1, 0, []string{pOK, pLoss}},
		{"on the backup, main recovered", 1, 1, []string{pOK, pOK}},
		{"on the backup, main still lost", 1, 1, []string{pLoss, pOK}},
		{"both lost", 1, 0, []string{pLoss, pLoss}},
		{"mixed chain on a regular backup", 2, 1, []string{pOK, pOK, pOK}},
		{"mixed chain on the fallback", 2, 2, []string{pLoss, pLoss, pOK}},
	}
	for _, sc := range scenarios {
		for _, m := range modes {
			t.Run(sc.name+"/"+m.name, func(t *testing.T) {
				out := Evaluate(specs(outGroup(LevelOutAlternate, m.mode, sc.n, sc.active), sc.legs...))
				// The level makes no difference to the verdict: svc_alternate and out_alternate share the rules.
				svc := Evaluate(specs(outGroup(LevelSvcAlternate, m.mode, sc.n, sc.active), sc.legs...))
				out.GroupID, svc.GroupID = "", ""
				if !reflect.DeepEqual(out, svc) {
					t.Fatalf("out_alternate %+v\nsvc_alternate %+v", out, svc)
				}
				// A known mode never raises the health of a group that is on its main with a ready backup.
				if sc.active == 0 && sc.legs[1] == pOK && (out.State != StateOK || out.Health != "OK" || out.Protected || out.Note != "") {
					t.Fatalf("main on air, backup ready, mode %q: %+v", m.name, out)
				}
				// A mode never makes a lost backup or a lost main louder than the same group of unknown mode.
				base := Evaluate(specs(outGroup(LevelOutAlternate, "", sc.n, sc.active), sc.legs...))
				if m.mode != "Revertive" && m.mode != "Mixed" && (out.Health != base.Health || out.State != base.State) {
					t.Fatalf("mode %q changed the verdict: %s/%s against %s/%s unknown", m.name, out.State, out.Health, base.State, base.Health)
				}
			})
		}
	}
	// The owner rules on the lab's group, by name.
	onBackup := func(mode string) GroupState {
		return Evaluate(specs(outGroup(LevelOutAlternate, mode, 1, 1), pOK, pOK))
	}
	for mode, want := range map[string]string{"Floating": "Floating: running on backup #1; that is how this mode works."} {
		if st := onBackup(mode); st.State != StateOnBackup || st.Health != "OK" || st.Protected || st.Note != want {
			t.Errorf("%s: %+v", mode, st)
		}
	}
	if st := onBackup("NonRevertive"); st.State != StateOnBackup || st.Health != "OK" || st.Protected || !strings.HasPrefix(st.Note, "NonRevertive: running on backup #1") {
		t.Errorf("NonRevertive: %+v", st)
	}
	if st := onBackup("Revertive"); st.State != StateOnBackup || st.Health != "WARNING" || !st.Protected {
		t.Errorf("Revertive on a backup is a WARNING: %+v", st)
	}
	if st := onBackup(""); st.State != StateOnBackup || st.Health != "OK" || st.Protected || !strings.HasPrefix(st.Note, "Redundancy mode not reported") {
		t.Errorf("unknown mode: %+v", st)
	}
	if st := Evaluate(specs(outGroup(LevelOutAlternate, "Mixed", 2, 1), pOK, pOK, pOK)); st.Health != "OK" || st.Fallback || st.Protected {
		t.Errorf("Mixed on a regular backup is INFO: %+v", st)
	}
	if st := Evaluate(specs(outGroup(LevelOutAlternate, "Mixed", 2, 2), pLoss, pLoss, pOK)); st.Health != "WARNING" || !st.Fallback || !st.Protected {
		t.Errorf("Mixed on the fallback leg is a WARNING: %+v", st)
	}
}

// A group of alternates alone is program switching: a mode on it (an older stored path, a hand-made group) changes nothing.
func TestOutAlternateOfAlternatesOnlyIgnoresAnyMode(t *testing.T) {
	for _, mode := range []string{"", "Revertive", "NonRevertive", "Floating", "Mixed"} {
		g := Group{ID: "o:out_alternate", VDCMID: "v", OwnerEntityID: "o", Level: LevelOutAlternate, Selection: SelectionSelect,
			Policy: Policy{Mode: mode}, ObservedAt: fresh(),
			Legs: []Leg{{EntityID: "main", Role: RoleMain, Active: bt(false)}, {EntityID: "alt", Role: RoleAlternate, Index: 1, Active: bt(true)}}}
		st := Evaluate(specs(g, pOK, pOK))
		if st.State != StateSwitched || st.Health != "OK" || st.Protected || st.OnBackup {
			t.Errorf("mode %q: %+v", mode, st)
		}
	}
}

// An input_url group is never evaluated: no state, health, legs or flags, whatever its legs say (all four are the same lost
// source, and one is stated to carry).
func TestInputURLIsNotEvaluated(t *testing.T) {
	if LevelInputURL.Evaluated() {
		t.Error("input_url is evaluated")
	}
	for _, l := range []Level{LevelInputTS, LevelInputMerge, LevelSvcAlternate, LevelOutAlternate, LevelOutMerge} {
		if !l.Evaluated() {
			t.Errorf("%s is not evaluated", l)
		}
	}
	g := tsGroup("", "", 3, 2)
	g.ID, g.Level = "g:input_url", LevelInputURL
	st := Evaluate(specs(g, pAlm, pAlm, pAlm, pAlm))
	if st.GroupID != g.ID || st.State != "" || st.Health != "" || st.Basis != "" || st.BackupIssue != "" || st.Protected || st.OnBackup || st.Redundancy ||
		st.ActiveKnown || len(st.Active) != 0 || st.Active == nil || st.Legs == nil || len(st.Legs) != 0 {
		t.Errorf("%+v", st)
	}
	// The same legs as an input_ts group are evaluated.
	g.Level = LevelInputTS
	if st := Evaluate(specs(g, pAlm, pAlm, pAlm, pAlm)); st.State != StateBothLost {
		t.Errorf("%+v", st)
	}
}

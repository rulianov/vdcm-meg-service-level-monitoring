package redgroup

import (
	"encoding/json"
	"strings"
	"testing"
)

// The lab case of 2026-11-22 (an internal note that is not part of this repository): service "HD MPEG4 02" leaves through the
// out_alternate group of MUX 01 (HA Main, Active) and of MUX 02 (HA Backup, Inactive). Both devices report the same thing
// for their own selector: the main "Alt 0" Active, the backup Inactive, Output_InBackup 0, both inputs present. MUX 02 is
// the inactive node, so its legs are not judged (n/a, never lost, impact none, nothing carries on air) — that stays. What
// was lost is what the device itself says: its selector uses the main. LegState.Selected keeps it, NodeStandby says why
// the leg is not judged.
func muxGroup() Group {
	return outGroup(LevelOutAlternate, "NonRevertive", 1, 0)
}

func muxLeg(nodeInactive bool) LegFacts {
	return LegFacts{Reachable: true, Loss: noLoss(), FlagsAt: fresh(), Protocol: "UDP", NodeInactive: nodeInactive}
}

func muxFacts(g Group, nodeInactive bool, backup LegFacts) GroupFacts {
	f := factsOf(g, muxLeg(nodeInactive), backup)
	f.InBackup, f.InBackupAt = bt(false), fresh()
	return f
}

func TestStandbyNodeKeepsTheDeviceSelection(t *testing.T) {
	g := muxGroup()
	st := Evaluate(muxFacts(g, true, muxLeg(true)))
	if st.State != StateOK || st.Health != "OK" || st.OnBackup || st.Redundancy || st.Protected || st.BackupIssue != "" {
		t.Fatalf("an inactive node is not judged: %+v", st)
	}
	main, bu := st.Legs[0], st.Legs[1]
	for _, l := range st.Legs {
		if l.Health != LegNA || l.Carrying || !l.NodeStandby || len(l.Reasons) != 1 || l.Reasons[0] != "device is an inactive HA node" {
			t.Fatalf("leg on the inactive node: %+v", l)
		}
	}
	if !main.Selected || bu.Selected {
		t.Fatalf("the device's selector uses the main: main %+v backup %+v", main, bu)
	}
	for pos := range g.Legs {
		if LegImpact(g, st, pos) != ImpactNone {
			t.Fatalf("an alarm on an inactive node has impact none, pos %d", pos)
		}
	}
	b, _ := json.Marshal(main)
	if !strings.Contains(string(b), `"nodeStandby":true`) || !strings.Contains(string(b), `"selected":true`) {
		t.Fatalf("JSON contract (web/src/api/path.ts PathLegState): %s", b)
	}
	b, _ = json.Marshal(bu)
	if !strings.Contains(string(b), `"nodeStandby":true`) || strings.Contains(string(b), `"selected"`) {
		t.Fatalf("JSON contract, the backup is not selected: %s", b)
	}
}

func TestStandbyNodeSelectionFollowsTheDevice(t *testing.T) {
	t.Run("the standby device's selector is on its backup", func(t *testing.T) {
		g := outGroup(LevelOutAlternate, "NonRevertive", 1, 1)
		f := muxFacts(g, true, muxLeg(true))
		f.InBackup = bt(true)
		st := Evaluate(f)
		if st.Legs[0].Selected || !st.Legs[1].Selected || st.Legs[1].Carrying || st.Health != "OK" || st.Protected {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("the device says nothing (stale REST, no gauge): no leg is claimed selected", func(t *testing.T) {
		g := muxGroup()
		g.ObservedAt = t0.Add(-RESTFreshFor - 1)
		f := factsOf(g, muxLeg(true), muxLeg(true))
		st := Evaluate(f)
		for _, l := range st.Legs {
			if l.Selected || l.Carrying || !l.NodeStandby {
				t.Fatalf("%+v (active %v known %v basis %s)", l, st.Active, st.ActiveKnown, st.Basis)
			}
		}
	})
	t.Run("a degraded backup on the standby device is not judged there", func(t *testing.T) {
		bu := withFeed(muxLeg(true), feedOf("WARNING", "Source IN TSFILE :25016 WARNING"))
		st := Evaluate(muxFacts(muxGroup(), true, bu))
		if st.Legs[1].Health != LegNA || st.BackupIssue != "" || st.Health != "OK" || !st.Legs[0].Selected {
			t.Fatalf("%+v", st)
		}
	})
}

// The same group on the other devices is unchanged: no field appears where no node is inactive.
func TestNoStandbyNodeNoNewFields(t *testing.T) {
	t.Run("active node of the pair (MUX 01): main carries, degraded backup warns", func(t *testing.T) {
		bu := withFeed(muxLeg(false), feedOf("WARNING", "Source IN TSFILE :25016 WARNING"))
		st := Evaluate(muxFacts(muxGroup(), false, bu))
		if !st.Legs[0].Carrying || st.Legs[1].Health != LegDegraded || st.BackupIssue != "degraded" || st.Health != "WARNING" {
			t.Fatalf("%+v", st)
		}
		for _, l := range st.Legs {
			if l.NodeStandby || l.Selected {
				t.Fatalf("no standby marker on an active node: %+v", l)
			}
		}
	})
	t.Run("a device with no pair, revertive, on its backup", func(t *testing.T) {
		g := outGroup(LevelOutAlternate, "Revertive", 1, 1)
		f := muxFacts(g, false, muxLeg(false))
		f.InBackup = bt(true)
		st := Evaluate(f)
		if !st.Legs[1].Carrying || st.Legs[0].Carrying || st.State != StateOnBackup {
			t.Fatalf("%+v", st)
		}
		for _, l := range st.Legs {
			if l.NodeStandby || l.Selected {
				t.Fatalf("%+v", l)
			}
			b, _ := json.Marshal(l)
			if strings.Contains(string(b), "nodeStandby") || strings.Contains(string(b), "selected") {
				t.Fatalf("additive JSON only: %s", b)
			}
		}
	})
	t.Run("both devices active (Live-Live): the loader never sets NodeInactive, nothing changes", func(t *testing.T) {
		st := Evaluate(muxFacts(muxGroup(), false, muxLeg(false)))
		if !st.Legs[0].Carrying || st.Legs[0].NodeStandby || st.Legs[0].Selected || st.Legs[1].Health != LegOK {
			t.Fatalf("%+v", st)
		}
	})
	t.Run("an alternate not on air is n/a but not a standby device", func(t *testing.T) {
		g := svcGroup("")
		g = setActive(g, 0)
		st := Evaluate(specs(g, pOK, pOK, pOK, pOK, pOK))
		for _, l := range st.Legs {
			if l.NodeStandby || l.Selected {
				t.Fatalf("%+v", l)
			}
		}
	})
}

package path

import (
	"testing"

	"vdcm-monitor/internal/redgroup"
)

// stateOnBackup puts a live state on the one group of the graph that says the backup (position 1) carries, as the
// header of the Path tab reads it after a switch while the stored flags still name the main.
func stateOnBackup(g *Graph, known bool) {
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			h := &g.Stages[si].Hops[hi]
			for i := range h.Groups {
				h.Groups[i].State = &redgroup.GroupState{GroupID: h.Groups[i].ID, Active: []int{1}, ActiveKnown: known, Basis: "gauge", OnBackup: true}
			}
		}
	}
}

// After a switch the live state names the backup; the graph, built from the stored REST flag, still names the main.
// reconcileCarry makes the legs, the input nodes and the edges of the gateway follow the state, and a state that does
// not know the carrying leg changes nothing.
func TestReconcileCarryFollowsTheLiveState(t *testing.T) {
	g := Build(scenarioGroupsSameName())
	gw := hopsOf(g)["Gateway"]
	if !gw.Inputs[0].Active || gw.Inputs[1].Active {
		t.Fatalf("setup: the stored flags name the main: %+v", gw.Inputs)
	}
	mainIn, backupIn := gw.Inputs[0].Entity.EntityID, gw.Inputs[1].Entity.EntityID
	edgesFrom := func(g Graph, id string) (n, active int) {
		for _, e := range g.Edges {
			if e.FromEntity == id && e.LinkID == "" {
				n++
				if e.Active {
					active++
				}
			}
		}
		return
	}
	link := func(g Graph, to string) *Edge {
		for i := range g.Edges {
			if g.Edges[i].ToEntity == to && g.Edges[i].LinkID != "" {
				return &g.Edges[i]
			}
		}
		return nil
	}
	if e := link(g, mainIn); e == nil || !e.Active {
		t.Fatalf("setup: the link into the main is drawn active: %+v", e)
	}
	if e := link(g, backupIn); e == nil || e.Active {
		t.Fatalf("setup: the link into the backup is drawn standing by: %+v", e)
	}

	// A state that does not know the carrying leg is not believed.
	unknown := clone(g)
	stateOnBackup(&unknown, false)
	reconcileCarry(&unknown)
	if gw := hopsOf(unknown)["Gateway"]; !gw.Inputs[0].Active || gw.Inputs[1].Active {
		t.Errorf("an unknown carrying leg changed the graph: %+v", gw.Inputs)
	}
	if v := LiveCarry(unknown); len(v) != 0 {
		t.Errorf("LiveCarry lists a group whose carrying leg is unknown: %+v", v)
	}

	stateOnBackup(&g, true)
	reconcileCarry(&g)
	gw = hopsOf(g)["Gateway"]
	if gw.Inputs[0].Active || !gw.Inputs[1].Active {
		t.Errorf("inputs follow the state: %+v", gw.Inputs)
	}
	for _, rg := range groupsOf(g) {
		if rg.Legs[0].Active || !rg.Legs[1].Active {
			t.Errorf("legs follow the state: %+v", rg.Legs)
		}
	}
	if n, a := edgesFrom(g, mainIn); n == 0 || a != 0 {
		t.Errorf("edges out of the main input: %d, %d active", n, a)
	}
	if n, a := edgesFrom(g, backupIn); n == 0 || a != n {
		t.Errorf("edges out of the backup input: %d, %d active", n, a)
	}
	if e := link(g, mainIn); e == nil || e.Active {
		t.Errorf("the link into the main is still animated: %+v", e)
	}
	if e := link(g, backupIn); e == nil || !e.Active {
		t.Errorf("the link into the backup is not animated: %+v", e)
	}
	views := LiveCarry(g)
	if len(views) != 1 || views[0].Level != redgroup.LevelInputTS || views[0].Legs[mainIn] || !views[0].Legs[backupIn] || views[0].Basis != "gauge" {
		t.Errorf("LiveCarry: %+v", views)
	}
}

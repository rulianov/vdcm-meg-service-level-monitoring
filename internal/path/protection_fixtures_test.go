package path

import (
	"fmt"
	"math/rand"
)

// labPair builds the lab's redundant pair of "HD MPEG4 02": MUX 01 on the main leg and MUX 02 on the
// backup leg, each with a main and a backup input. The pair keeps its inputs opposite on purpose:
// mux01OnBackup puts MUX 01 on its backup input and MUX 02 on its main input, else the other way round.
func labPair(mainActive, backupActive, mux01OnBackup bool) Graph {
	hop := func(name, leg string, active, onBackup bool) Hop {
		return Hop{VDCM: VDCMRef{Name: name}, Leg: leg, Active: active, Inputs: []Node{
			{Entity: EntityRef{Label: "IN main"}, Role: RoleMain, Active: active && !onBackup},
			{Entity: EntityRef{Label: "IN backup"}, Role: RoleBackup, Active: active && onBackup},
		}}
	}
	return Graph{Stages: []Stage{{Index: 1, Redundancy: RedPair, Hops: []Hop{
		hop("MUX 01", LegMain, mainActive, mux01OnBackup),
		hop("MUX 02", LegBackup, backupActive, !mux01OnBackup),
	}}}}
}

// randomGraph generates a graph with 0..3 stages of 0..4 hops each, any leg, any activity, 0..3 inputs per
// hop with any role. Every key the SQL looks at is present, as in a graph the path engine stores.
func randomGraph(r *rand.Rand) Graph {
	legs := []string{LegMain, LegBackup, LegPool}
	roles := []string{RoleMain, RoleBackup, RoleAlternate, RoleMerged}
	g := Graph{Stages: []Stage{}}
	for si, ns := 0, r.Intn(4); si < ns; si++ {
		st := Stage{Index: si + 1, Redundancy: RedPair, Hops: []Hop{}}
		// One in four stages is an active/active pair, one in eight an active/standby one with its group named.
		switch r.Intn(8) {
		case 0, 1:
			st.HAGroup = &GroupRef{ID: "g", Name: "pair", Type: "pair", Mode: HAModeActiveActive}
		case 2:
			st.HAGroup = &GroupRef{ID: "g", Name: "pair", Type: "pair"}
		}
		for hi, nh := 0, r.Intn(5); hi < nh; hi++ {
			h := Hop{VDCM: VDCMRef{Name: fmt.Sprintf("D%d.%d", si, hi)}, Leg: legs[r.Intn(len(legs))], Active: r.Intn(3) > 0, Inputs: []Node{}}
			for ii, ni := 0, r.Intn(4); ii < ni; ii++ {
				h.Inputs = append(h.Inputs, Node{Entity: EntityRef{Label: fmt.Sprintf("IN %d", ii)}, Role: roles[r.Intn(len(roles))], Active: r.Intn(2) == 0})
			}
			st.Hops = append(st.Hops, h)
		}
		// One in five stages is a receive-only end stage: neither side may count it.
		st.ReceiveOnly = r.Intn(5) == 0
		for hi := range st.Hops {
			st.Hops[hi].ReceiveOnly = st.ReceiveOnly
		}
		g.Stages = append(g.Stages, st)
	}
	return g
}

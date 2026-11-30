package path

import "vdcm-monitor/internal/redgroup"

// The live state of a path (docs/REDUNDANCY_REBUILD.md A.8, "Live-state merge"). In model groups the stored version
// holds the topology and the state as of the write, but only the topology is hashed; the served path gets fresh state
// (Store.Current), and an incident keeps the picture it had through a StateSnapshot (table incident_path_state, written
// by the incident engine from SnapshotState and read back by the HTTP handler through OverlayState).

// SnapshotState takes the state of g: the health and reachability of its hops, the health, alarm counts and root-cause
// marks of its inputs, outputs and blocks, the health of its edges and the state of its groups. Version is left for the
// caller, which knows which stored version g is.
func SnapshotState(g Graph) StateSnapshot {
	s := StateSnapshot{Hops: []HopState{}, Nodes: map[string]NodeState{}, Blocks: map[string]NodeState{},
		Edges: map[string]string{}, Groups: map[string]redgroup.GroupState{}}
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			s.Hops = append(s.Hops, HopState{VDCMID: h.VDCM.ID, Stage: st.Index, Health: h.Health, Reachable: h.VDCM.Reachable})
			for _, ns := range [][]Node{h.Inputs, h.Outputs} {
				for _, n := range ns {
					s.Nodes[n.Entity.EntityID] = NodeState{Health: n.Health, AlarmCount: n.AlarmCount, RootCause: n.RootCause, AffectedBy: n.AffectedBy}
				}
			}
			for _, b := range h.Blocks {
				s.Blocks[b.ID] = NodeState{Health: b.Health, AlarmCount: b.AlarmCount, RootCause: b.RootCause, AffectedBy: b.AffectedBy}
			}
			for _, rg := range h.Groups {
				if rg.State != nil {
					s.Groups[rg.ID] = *rg.State
				}
			}
		}
	}
	for _, e := range g.Edges {
		s.Edges[e.ID] = e.Health
	}
	return s
}

// OverlayState returns a copy of g with the state of the snapshot laid over it: what the snapshot knows replaces the
// state of g (hops by device and stage, nodes and blocks by id, edges by id, groups by id); what it does not know is
// left as g has it, so a snapshot taken of another version still overlays what the two share. g is not touched.
func OverlayState(g Graph, s StateSnapshot) Graph {
	c := clone(g)
	hops := map[[2]string]HopState{}
	for _, h := range s.Hops {
		hops[[2]string{h.VDCMID, itoa(h.Stage)}] = h
	}
	for si := range c.Stages {
		st := &c.Stages[si]
		for hi := range st.Hops {
			h := &st.Hops[hi]
			if hs, ok := hops[[2]string{h.VDCM.ID, itoa(st.Index)}]; ok {
				h.Health, h.VDCM.Reachable = hs.Health, hs.Reachable
			}
			for _, ns := range []*[]Node{&h.Inputs, &h.Outputs} {
				for i := range *ns {
					n := &(*ns)[i]
					if v, ok := s.Nodes[n.Entity.EntityID]; ok {
						n.Health, n.AlarmCount, n.RootCause, n.AffectedBy = v.Health, v.AlarmCount, v.RootCause, v.AffectedBy
					}
				}
			}
			for i := range h.Blocks {
				b := &h.Blocks[i]
				if v, ok := s.Blocks[b.ID]; ok {
					b.Health, b.AlarmCount, b.RootCause, b.AffectedBy = v.Health, v.AlarmCount, v.RootCause, v.AffectedBy
				}
			}
			for i := range h.Groups {
				if v, ok := s.Groups[h.Groups[i].ID]; ok {
					v := v
					h.Groups[i].State = &v
				}
			}
		}
	}
	for i := range c.Edges {
		if v, ok := s.Edges[c.Edges[i].ID]; ok {
			c.Edges[i].Health = v
		}
	}
	return c
}

package path

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/splice"
)

// The live merge of model groups (docs/REDUNDANCY_REBUILD.md A.8): the graph the store serves is built fresh from the
// live inputs, and the two things the stored topology cannot hold are put on it here: the state of every group
// (redgroup.Evaluate over the live facts) and the splice state of the output nodes (splice.LoadForServices). Neither is
// hashed (TopologyHash zeroes both) and neither is stored in a version.

// FactsFunc reads the live facts of groups for redgroup.Evaluate (docs/REDUNDANCY_REBUILD.md A.3). Store.Facts replaces
// the loader of this package with the redundancy engine's, so that the state the path shows and the state the alarms
// are raised from come from one implementation.
type FactsFunc func(ctx context.Context, q Queryer, groups []redgroup.Group, now time.Time) (map[string]redgroup.GroupFacts, error)

// Queryer is what the live loaders read the database through (a pool or a transaction).
type Queryer = querier

// liveItem is a graph that is about to be served: the input it was built from, the graph and the stored version that
// holds its topology.
type liveItem struct {
	id         string
	in         *Input
	g          Graph
	hash       string
	version    int
	computedAt time.Time
}

// fillLive puts the group states and the splice state on the graphs of the items. A failure is logged and leaves the
// state out (a missing state draws neutral, never OK); it never fails the request.
func (s *Store) fillLive(ctx context.Context, items []*liveItem, now time.Time) {
	var groups []redgroup.Group
	seen := map[string]bool{}
	for _, it := range items {
		want := map[string]bool{}
		for _, st := range it.g.Stages {
			for _, h := range st.Hops {
				for _, rg := range h.Groups {
					want[rg.ID] = true
				}
			}
		}
		for _, g := range it.in.RGroups {
			id := g.ID
			if id == "" {
				id = redgroup.GroupID(g.OwnerEntityID, g.Level)
			}
			if want[id] && !seen[id] {
				seen[id] = true
				g.ID = id
				groups = append(groups, g)
			}
		}
	}
	var facts map[string]redgroup.GroupFacts
	if len(groups) > 0 {
		load := loadGroupFacts
		if s.Facts != nil {
			load = s.Facts
		}
		var err error
		if facts, err = load(ctx, s.Pool, groups, now); err != nil {
			s.log().Log(ctx, levelOf(ctx), "reading the facts of the redundancy groups", "error", err.Error())
			facts = nil
		}
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.id)
	}
	spliced, err := splice.LoadForServices(ctx, s.Pool, ids)
	if err != nil {
		s.log().Log(ctx, levelOf(ctx), "reading the splice state", "error", err.Error())
		spliced = nil
	}
	for _, it := range items {
		setGroupStates(&it.g, facts)
		if states := spliced[it.id]; len(states) > 0 {
			applySplice(&it.g, it.in, states)
		}
	}
}

// setGroupStates evaluates every group of g that has facts and sets RGroup.State. A group with no facts keeps no state,
// and neither does a group of a level that is not evaluated (input_url).
// levelOf is the level of a failed live read: a warning, or debug when the caller went away (the browser left the
// page), which is not a failure.
func levelOf(ctx context.Context) slog.Level {
	if errors.Is(ctx.Err(), context.Canceled) {
		return slog.LevelDebug
	}
	return slog.LevelWarn
}

func setGroupStates(g *Graph, facts map[string]redgroup.GroupFacts) {
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			h := &g.Stages[si].Hops[hi]
			for i := range h.Groups {
				f, ok := facts[h.Groups[i].ID]
				if !ok || !h.Groups[i].Level.Evaluated() {
					continue
				}
				st := redgroup.Evaluate(f)
				h.Groups[i].State = &st
			}
		}
	}
}

// applySplice puts the splice channels on the output nodes: a channel belongs to an output service, which an output
// node (its output TS) draws. A channel of an output service the graph does not draw is left out.
func applySplice(g *Graph, in *Input, states []redgroup.SpliceState) {
	kind := map[string]vdcm.Kind{}
	for _, m := range in.Members {
		kind[m.ID] = m.Kind
	}
	tsOf := map[string]string{} // output service -> its output TS
	for _, e := range in.Edges {
		if e.Kind == vdcm.EdgeContains && kind[e.To] == vdcm.KindOutputService && kind[e.From] == vdcm.KindOutputTS {
			tsOf[e.To] = e.From
		}
	}
	byTS := map[string][]redgroup.SpliceState{}
	for _, st := range states {
		if ts := tsOf[st.ServiceEntityID]; ts != "" {
			byTS[ts] = append(byTS[ts], st)
		}
	}
	if len(byTS) == 0 {
		return
	}
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			outs := g.Stages[si].Hops[hi].Outputs
			for i := range outs {
				if v := byTS[outs[i].Entity.EntityID]; len(v) > 0 {
					outs[i].Splice = append([]redgroup.SpliceState(nil), v...)
				}
			}
		}
	}
}

// CarryView is what the live state of one group says about the legs that carry the stream, for the readers that must
// agree with the header of the Path tab: the redundancy actions of internal/actions. Legs maps the node a leg is drawn
// by (RLeg.Entity, and RLeg.Via when there is one) to whether it carries now.
type CarryView struct {
	GroupID string
	Level   redgroup.Level
	Owner   string // RGroup.Owner: the node or block the group protects
	Legs    map[string]bool
	// Basis is how the carrying leg is known: "rest", "gauge" or "merge" (redgroup.GroupState.Basis).
	Basis string
}

// LiveCarry lists, for every group of g whose live state names the carrying legs (State.ActiveKnown), which legs carry
// now. A group without a state (a graph that was not served live, the legacy model) or whose carrying leg is unknown
// is left out: the reader falls back to the flags of the graph. A merge group is left out too, every leg carries.
func LiveCarry(g Graph) []CarryView {
	var out []CarryView
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, rg := range h.Groups {
				if rg.State == nil || !rg.State.ActiveKnown || rg.Selection == redgroup.SelectionMerge {
					continue
				}
				carry := map[int]bool{}
				for _, p := range rg.State.Active {
					carry[p] = true
				}
				v := CarryView{GroupID: rg.ID, Level: rg.Level, Owner: rg.Owner, Legs: map[string]bool{}, Basis: rg.State.Basis}
				for i, l := range rg.Legs {
					for _, k := range []string{l.Entity, l.Via} {
						if k != "" {
							v.Legs[k] = v.Legs[k] || (carry[i] && h.Active)
						}
					}
				}
				out = append(out, v)
			}
		}
	}
	return out
}

// reconcileCarry makes the carrying legs of a live graph the ones the live state names. The topology of a graph says
// which leg carries from the REST statement stored with the group (redundancy_leg.active, refreshed by the state loop
// every 30 s) and the "in backup" gauge; the state of a group (redgroup.Evaluate over the live facts) judges the
// freshness of each, so after a switch the header could say "on backup" while the legs, the inputs and the edges of the
// same graph still showed the main. Where the state knows the carrying leg and it differs from the graph, the legs of
// the group, the input nodes they are drawn by and the edges that leave or enter those nodes follow the state, with
// the hop's own activity applied as the builder does. A group whose carrying leg is unknown keeps the graph's flags.
func reconcileCarry(g *Graph) {
	hopActive := map[string]bool{} // entity of an input or output -> activity of its hop
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, ns := range [][]Node{h.Inputs, h.Outputs} {
				for _, n := range ns {
					hopActive[n.Entity.EntityID] = h.Active
				}
			}
		}
	}
	carryOf := map[string]bool{} // input node -> carries now, by the first group of its hop that draws it
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			h := &g.Stages[si].Hops[hi]
			seen := map[string]bool{}
			for gi := range h.Groups {
				rg := &h.Groups[gi]
				if rg.State == nil || !rg.State.ActiveKnown || rg.Selection == redgroup.SelectionMerge {
					continue
				}
				carry := map[int]bool{}
				for _, p := range rg.State.Active {
					carry[p] = true
				}
				for i := range rg.Legs {
					l := &rg.Legs[i]
					l.Active = carry[i] && h.Active
					if l.Role == string(redgroup.RoleVirtual) || l.Entity == "" || !isNodeIn(h, l.Entity) || seen[l.Entity] {
						continue
					}
					seen[l.Entity] = true
					carryOf[l.Entity] = carry[i]
				}
			}
			for ni := range h.Inputs {
				n := &h.Inputs[ni]
				if c, ok := carryOf[n.Entity.EntityID]; ok {
					n.Active = c && h.Active
				}
			}
		}
	}
	if len(carryOf) == 0 {
		return
	}
	inputActive := map[string]bool{}
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, n := range h.Inputs {
				inputActive[n.Entity.EntityID] = n.Active
			}
		}
	}
	for i := range g.Edges {
		e := &g.Edges[i]
		if c, ok := carryOf[e.FromEntity]; ok && e.LinkID == "" {
			e.Active = hopActive[e.FromEntity] && c // inside the hop, out of an input: the leg's own activity
			continue
		}
		if _, ok := carryOf[e.ToEntity]; ok && e.LinkID != "" {
			want := hopActive[e.FromEntity] && inputActive[e.ToEntity]
			if !want || !e.Ambiguous {
				e.Active = want // an ambiguous link that the correlation used stays as drawn when it was active
			}
		}
	}
}

func isNodeIn(h *Hop, id string) bool {
	for _, n := range h.Inputs {
		if n.Entity.EntityID == id {
			return true
		}
	}
	return false
}

// stripLive takes the live state off g in place (the state of every group, the splice state of the output nodes) and
// returns the function that puts it back. Those are served, never stored: TopologyHash leaves them out and a stored
// version does not carry them. Slices of g are shared with the caller's copies, so the restore matters.
func stripLive(g *Graph) (restore func()) {
	type undo func()
	var undos []undo
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			h := &g.Stages[si].Hops[hi]
			for i := range h.Groups {
				gr := &h.Groups[i]
				if st := gr.State; st != nil {
					gr.State = nil
					undos = append(undos, func() { gr.State = st })
				}
			}
			for i := range h.Outputs {
				o := &h.Outputs[i]
				if sp := o.Splice; sp != nil {
					o.Splice = nil
					undos = append(undos, func() { o.Splice = sp })
				}
			}
		}
	}
	return func() {
		for _, u := range undos {
			u()
		}
	}
}

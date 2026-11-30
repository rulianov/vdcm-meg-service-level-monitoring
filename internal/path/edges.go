package path

import (
	"sort"
	"strings"
)

// deviceEdges draws the flow inside a hop. Without lanes: every input into
// the first block, the blocks in order, the last block into the outputs and
// the packagers; a hop without blocks connects inputs to outputs directly.
// With lanes the same is drawn per lane (laneEdges), so an output is only
// connected to the blocks of the lane it comes from.
func (b *builder) deviceEdges(h *hopDraft, items *itemSet) []Edge {
	var edges []Edge
	add := func(from, to, lane, origin string) {
		f := items.byID[from]
		e := Edge{ID: "d:" + from + ">" + to, FromEntity: from, ToEntity: to, Active: h.active, Lane: lane, Origin: origin}
		if f != nil && f.input {
			e.Active = h.active && f.legActive
		}
		if f != nil && f.node != nil {
			e.Protocol = f.node.Entity.Protocol
		} else if t := items.byID[to]; t != nil && t.node != nil {
			e.Protocol = t.node.Entity.Protocol
		}
		edges = append(edges, e)
	}
	// flow wires inputs -> chain -> outputs and packagers.
	flow := func(inputs, chain, outputs, packs []string, lane, origin string) {
		tail := inputs
		if len(chain) > 0 {
			for _, in := range inputs {
				add(in, chain[0], lane, origin)
			}
			for i := 0; i+1 < len(chain); i++ {
				add(chain[i], chain[i+1], lane, origin)
			}
			tail = []string{chain[len(chain)-1]}
		}
		for _, t := range tail {
			for _, o := range outputs {
				add(t, o, lane, origin)
			}
			for _, p := range packs {
				add(t, p, lane, origin)
			}
		}
	}
	if h.plan != nil {
		for _, l := range h.hop.Lanes {
			flow(l.Inputs, l.Blocks, h.plan.fed[l.ID], h.plan.packFed[l.ID], l.ID, l.Kind)
		}
		return edges
	}

	var chain, packs []string
	for _, bl := range h.hop.Blocks {
		if bl.Type == BlockPackager {
			packs = append(packs, bl.ID)
		} else {
			chain = append(chain, bl.ID)
		}
	}
	var inputs, outputs []string
	for _, n := range h.hop.Inputs {
		inputs = append(inputs, n.Entity.EntityID)
	}
	for _, n := range h.hop.Outputs {
		outputs = append(outputs, n.Entity.EntityID)
	}
	flow(inputs, chain, outputs, packs, "", "")
	return edges
}

// edgeLabel names the connection by its address: the key that matched when
// it is an address, else the address of the sending endpoint.
func edgeLabel(l Link, from *Member) string {
	if i := strings.IndexByte(l.Key, ':'); i > 0 {
		switch l.Key[:i] {
		case "udp", "srt", "rist", "zixi", "rtmp", "http_ts", "abr_url":
			return l.Key[i+1:]
		}
	}
	return address(from)
}

// linkEdge draws a link between two vDCMs of the path. A link is active when
// the sending hop is active and the receiving input carries the service
// (docs/ARCHITECTURE.md §7.4, "Between devices"). An ambiguous link that the
// correlation did not use is drawn inactive.
func (b *builder) linkEdge(l Link, items *itemSet, hopOf map[string]*hopDraft) (Edge, bool) {
	if l.Status == "rejected" {
		return Edge{}, false
	}
	from, to := items.byID[l.From], items.byID[l.To]
	fm, tm := b.members[l.From], b.members[l.To]
	if from == nil || to == nil || fm == nil || tm == nil {
		return Edge{}, false
	}
	active := hopOf[l.From].active && to.node != nil && to.node.Active
	if l.Status == "ambiguous" && !l.Provisional {
		active = false
	}
	e := Edge{
		ID: "x:" + l.From + ">" + l.To, FromEntity: l.From, ToEntity: l.To,
		Protocol: fm.Protocol, Label: edgeLabel(l, fm), Active: active, LinkID: l.ID,
		Ambiguous: l.Status == "ambiguous",
	}
	if v, ok := b.in.Bitrate[l.From]; ok {
		e.Bitrate = &v
	}
	return e, true
}

// finishEdges sets the health of every edge: the worse of its two ends. A
// broken connection shows on both sides (the sender's output and the
// receiver's input), so this needs no second health model.
func (b *builder) finishEdges(edges []Edge, items *itemSet) {
	for i := range edges {
		h := HealthOK
		if f := items.byID[edges[i].FromEntity]; f != nil {
			h = worse(h, f.health())
		}
		if t := items.byID[edges[i].ToEntity]; t != nil {
			h = worse(h, t.health())
		}
		edges[i].Health = h
	}
}

// unresolved finds the inputs whose upstream is not part of the path:
//
//   - a link feeds the input but its sending end is not a member (the
//     upstream service could not be matched into this service);
//   - the input has ambiguous candidates outside the path.
//
// An input with no link at all is an origin, which is a normal end of a path
// and gets no marker.
func (b *builder) unresolved(hops []*hopDraft, hopOf map[string]*hopDraft) []Unresolved {
	out := []Unresolved{}
	for _, h := range hops {
		for _, n := range h.hop.Inputs {
			src := n.Entity.EntityID
			var unmatched, ambiguous []Candidate
			for _, l := range b.linksTo[src] {
				if l.Status == "rejected" || b.members[l.From] != nil {
					continue
				}
				c := b.candidate(l)
				if l.Status == "ambiguous" {
					ambiguous = append(ambiguous, c)
				} else {
					unmatched = append(unmatched, c)
				}
			}
			u := Unresolved{ID: "u:" + src, Side: "upstream", Stage: h.stage, Entity: src}
			if b.groupsMode() && b.isLegInput(src) {
				unmatched = nil // the sender of a leg is outside the service by design: RLeg.Upstream says so
			}
			switch {
			case len(unmatched) > 0:
				u.Reason, u.Candidates = ReasonUnmatched, unmatched
			case len(ambiguous) > 0:
				u.Reason, u.Candidates = ReasonAmbiguous, ambiguous
			default:
				continue
			}
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (b *builder) candidate(l Link) Candidate {
	c := Candidate{LinkID: l.ID, EntityID: l.From, Confidence: l.Confidence}
	if m := b.outside[l.From]; m != nil {
		ref := b.ref(m)
		c.VDCMID, c.VDCMName, c.Label, c.Endpoint = m.VDCMID, b.vdcmName(m.VDCMID), ref.Label, ref.Endpoint
	}
	return c
}

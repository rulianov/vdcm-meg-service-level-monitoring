package correlation

import (
	"sort"

	"vdcm-monitor/internal/adapter/vdcm"
)

// The loop rule (an internal note that is not part of this repository). A channel ID is a label: every hop of a chain that carries one
// programme carries the same label, so the output of a LATER hop matches the input of an EARLIER one by label alone, and the
// candidate looks like a link that feeds the chain's head from its tail. Two rules already refuse the cases they can see
// (FateLabelReverse: a wire joins the two devices the other way round, FateLabelSymmetric: the label matches both ways); neither sees
// a chain of three or more devices, where the wire runs through devices in between. This rule follows the stream: from the input,
// through the outputs its device sends it to (in-device edges), over every wire that was resolved to the inputs of the next
// devices, and so on. A label-only candidate whose output is on that way would close a loop: the programme would feed itself. It
// is dropped (FateLabelLoop) and the input is resolved again without it. A wire is never dropped by this rule, and neither is a
// link an operator pinned.

// labelLoops returns the check of the loop rule for the links that were resolved (only wire links count): for one input and its
// kept candidates, the outputs (entity ids) whose label-only candidacy closes a loop.
func (in LinkInput) labelLoops(ents []*Entity, resolved []Link) func(inE *Entity, kept []*cand) map[string]bool {
	flow := flowOutputs(ents, in.Edges)
	// wire[o] lists the inputs that the output o feeds by a wire the correlation is sure of.
	wire := map[string][]string{}
	for _, l := range resolved {
		if (l.Status == StatusAuto || l.Status == StatusPinned) && linkHasWire(l) {
			wire[l.From] = append(wire[l.From], l.To)
		}
	}
	for o := range wire {
		sort.Strings(wire[o])
	}
	memo := map[string]map[string]bool{} // input -> outputs that the stream of the input can reach
	reach := func(inID string) map[string]bool {
		if r, ok := memo[inID]; ok {
			return r
		}
		seen := map[string]bool{}
		visited := map[string]bool{inID: true}
		queue := []string{inID}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, o := range flow[cur] {
				if seen[o] {
					continue
				}
				seen[o] = true
				for _, next := range wire[o] {
					if !visited[next] {
						visited[next] = true
						queue = append(queue, next)
					}
				}
			}
		}
		memo[inID] = seen
		return seen
	}
	return func(inE *Entity, kept []*cand) map[string]bool {
		var drop map[string]bool
		for _, c := range kept {
			if c.wire() || in.pinned(c.out.ID, inE.ID) {
				continue
			}
			if reach(inE.ID)[c.out.ID] {
				if drop == nil {
					drop = map[string]bool{}
				}
				drop[c.out.ID] = true
			}
		}
		return drop
	}
}

// linkHasWire reports whether some evidence of the link is a protocol key.
func linkHasWire(l Link) bool {
	for _, e := range l.Explanation.Evidence {
		if protocolKey(e.Rule) {
			return true
		}
	}
	return false
}

// flowOutputs maps every source to the output TS of its own device that the stream of the source leaves through: source, input
// service, (processing service,) output service, and the output TS that holds it; or a loop-through output TS joined to the source
// directly. Only the main routes count (routes, processes, ts_routes): an alternate, a backup or a merge is left out, so what is
// found is certain, never more. Packagers are not followed.
func flowOutputs(ents []*Entity, edges []Edge) map[string][]string {
	if len(edges) == 0 {
		return nil
	}
	byID := make(map[string]*Entity, len(ents))
	for _, e := range ents {
		byID[e.ID] = e
	}
	next := map[string][]string{}
	for _, ed := range edges {
		f, t := byID[ed.From], byID[ed.To]
		if f == nil || t == nil || f.VDCMID != t.VDCMID {
			continue
		}
		switch ed.Kind {
		case vdcm.EdgeContains:
			switch {
			case f.Kind == vdcm.KindSource && t.Kind == vdcm.KindInputService:
				next[f.ID] = append(next[f.ID], t.ID)
			case f.Kind == vdcm.KindProcessingService && t.Kind == vdcm.KindProfile:
				next[f.ID] = append(next[f.ID], t.ID) // the rungs of a transcode leave the processing service
			case f.Kind == vdcm.KindOutputTS && t.Kind == vdcm.KindOutputService:
				next[t.ID] = append(next[t.ID], f.ID) // the output service leaves through the TS that holds it
			}
		case vdcm.EdgeRoutes, vdcm.EdgeProcesses:
			next[f.ID] = append(next[f.ID], t.ID)
		case vdcm.EdgeTSRoutes:
			if f.Kind == vdcm.KindSource && (t.Kind == vdcm.KindOutputLTTS || t.Kind == vdcm.KindOutputTS) {
				next[f.ID] = append(next[f.ID], t.ID)
			}
		}
	}
	out := map[string][]string{}
	for _, e := range ents {
		if e.Kind != vdcm.KindSource {
			continue
		}
		seen := map[string]bool{e.ID: true}
		queue := []string{e.ID}
		var outs []string
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, n := range next[cur] {
				if seen[n] {
					continue
				}
				seen[n] = true
				if k := byID[n].Kind; k == vdcm.KindOutputTS || k == vdcm.KindOutputLTTS {
					outs = append(outs, n)
					continue
				}
				queue = append(queue, n)
			}
		}
		if len(outs) > 0 {
			sort.Strings(outs)
			out[e.ID] = outs
		}
	}
	return out
}

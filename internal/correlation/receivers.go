package correlation

import (
	"sort"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// Receive-only inputs (docs/ARCHITECTURE.md §7.3 step 6a).
//
// A service is built from its outputs outward (internal/service, step 4 above), so a device that gets the
// stream of a service but forwards none of it has no segment and is never pulled in: the link from the
// upstream output is stored, yet the path stops at the upstream device and an alarm on the receiving input
// belongs to no service. attachReceivers closes that gap from stored facts only:
//
//   - a link of status auto or pinned (never rejected, never ambiguous, whatever "provisional" says: the
//     merge of step 4 may follow a provisional ambiguous link, an extra member must not);
//   - from an output endpoint (output TS, loop-through TS, packager) that carries a service of the computed
//     service, into a source of ANOTHER device;
//   - the input services of that source that sit in no segment (they feed no output of their device) and
//     match an output service of the stream that step 4 did not pair with a segment of the source, by the
//     same rule as step 4 (a single service on each side matches; otherwise by service ID, then by name);
//   - a source with no input service at all (the device has not listed the programs) and a stream that
//     carries exactly one service of the computed services is a receiver as a source alone.
//
// The source and the matched input services become members with role service.RoleReceiver. Nothing is
// guessed by name beyond the matching rule above. An entity that is already a member of the service keeps
// its role, so a receiver that gets an output (it then has a segment and step 4 merges it) is no receiver
// from the next run on, and the members written for it are updated by the same reconcile as any other.
func attachReceivers(in ServiceInput, res *ServiceResult, pieceOf []int, segsOf map[string][]int,
	byID map[string]*Entity, children map[string][]string) {
	if len(res.Services) == 0 {
		return
	}
	type recv struct {
		src string
		ins map[string]bool
	}
	tsb := newTSGroups(in.Entities, in.Edges)
	per := map[int]map[string]*recv{} // service index -> source ID -> receiver
	add := func(svc int, src string, ins ...string) {
		if per[svc] == nil {
			per[svc] = map[string]*recv{}
		}
		r := per[svc][src]
		if r == nil {
			r = &recv{src: src, ins: map[string]bool{}}
			per[svc][src] = r
		}
		for _, id := range ins {
			r.ins[id] = true
		}
	}

	links := append([]Link(nil), in.Links...)
	sort.Slice(links, func(i, j int) bool {
		if links[i].To != links[j].To {
			return links[i].To < links[j].To
		}
		return links[i].From < links[j].From
	})
	for _, l := range links {
		if l.Status != StatusAuto && l.Status != StatusPinned {
			continue
		}
		o, i := byID[l.From], byID[l.To]
		if o == nil || i == nil || i.Kind != vdcm.KindSource || o.VDCMID == i.VDCMID {
			continue
		}
		outs := outServicesFor(o, children, segsOf, byID, in.groups())
		if len(outs) == 0 {
			continue
		}
		// What step 4 pairs with a segment of the source is a normal member, not a receiver.
		paired := map[int]bool{}
		for _, p := range pairServices(in, outs, inServices(i, children, segsOf, byID)) {
			paired[p[0]] = true
		}
		for k := range tsb.groupSegments(outs, i, children, segsOf, byID) { // step 4a pairs it with a segment too
			paired[k] = true
		}
		var rest []svcRef
		for k, out := range outs {
			if !paired[k] {
				rest = append(rest, out)
			}
		}
		if len(rest) == 0 {
			continue
		}
		var idle []svcRef // input services of the source in no segment
		inputs := 0
		for _, c := range children[i.ID] {
			ce := byID[c]
			if ce == nil || ce.Kind != vdcm.KindInputService {
				continue
			}
			inputs++
			if len(segsOf[c]) == 0 {
				idle = append(idle, svcRef{seg: -1, sid: ce.intAttr("serviceId"), names: foldNames(ce.Name, ce.attr("serviceSystemName"), ce.attr("serviceUserName")), id: c})
			}
		}
		switch {
		case inputs == 0:
			if len(rest) == 1 {
				add(pieceOf[rest[0].seg], i.ID)
			}
		case len(idle) > 0:
			for _, p := range pairServices(in, rest, idle) {
				add(pieceOf[rest[p[0]].seg], i.ID, idle[p[1]].id)
			}
		}
	}

	for svc, m := range per {
		x := &res.Services[svc]
		srcs := make([]string, 0, len(m))
		for id, r := range m {
			// An entity the service holds already keeps its role; a source that adds nothing is no receiver.
			_, srcHeld := x.Members[id]
			fresh := false
			for c := range r.ins {
				if _, ok := x.Members[c]; !ok {
					fresh = true
				}
			}
			if !srcHeld || fresh {
				srcs = append(srcs, id)
			}
		}
		sort.Strings(srcs)
		if max := in.Limits.receivers(); len(srcs) > max {
			x.ReceiversOmitted = len(srcs) - max
			srcs = srcs[:max]
		}
		for _, id := range srcs {
			if _, ok := x.Members[id]; !ok {
				x.Members[id] = service.RoleReceiver
			}
			for _, c := range sortedKeys(m[id].ins) {
				if _, ok := x.Members[c]; !ok {
					x.Members[c] = service.RoleReceiver
				}
			}
			x.Receivers++
		}
	}
}

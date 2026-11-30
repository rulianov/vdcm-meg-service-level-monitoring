// Owner: WP13 (docs/REDUNDANCY_DELTAS.md section 5, rule 2). The references of a whole transport stream (a loop-through
// MPTS) for the downstream match. WP3b calls ltsRefs from outServicesFor in services.go.
package correlation

import (
	"sort"

	"vdcm-monitor/internal/adapter/vdcm"
)

// ltsRefs lists the services leaving through the output endpoint o.
//
// Legacy (split false, or anything that is not a split loop-through): outServices, the references that have always
// been made. outServices does not call ltsRefs (services.go outServicesFor does), so there is no recursion.
//
// Groups model (split true) and a loop-through TS (KindOutputLTTS) that sits in more than one segment (service.BuildWith
// with SplitLoopThrough made one segment per programme): one svcRef per programme, in the segment of that programme,
// with names = the folded names of the programme (the same three names inServices reads), sid = its serviceId and
// whole=false, so that matchServices matches a downstream input by SID and then by name and a downstream SPTS tap
// joins only its own programme, not the lump. ent is the programme's input service: unique to its segment, unlike the
// loop-through TS that every segment holds, so the leg join's "already a member" test is per programme. A tap that
// matches no programme pairs with nothing (the existing "no service of the stream could be matched" warning). A
// loop-through with one segment (0 or 1 programmes) keeps today's whole behaviour; so does a segment in which no
// programme is found.
func ltsRefs(o *Entity, children map[string][]string, segsOf map[string][]int, byID map[string]*Entity, split bool) []svcRef {
	if split && o.Kind == vdcm.KindOutputLTTS && len(segsOf[o.ID]) > 1 {
		return programmeRefs(o, segsOf, byID)
	}
	return outServices(o, children, segsOf, byID)
}

// programmeRefs makes one reference per programme of a split loop-through. The programme of a segment is the input
// service that sits in it: the loop-through TS and its source are members of every segment, an input service of only
// its own.
func programmeRefs(o *Entity, segsOf map[string][]int, byID map[string]*Entity) []svcRef {
	segs := segsOf[o.ID]
	inSeg := make(map[int]bool, len(segs))
	for _, s := range segs {
		inSeg[s] = true
	}
	progs := map[int][]*Entity{}
	for _, e := range byID {
		if e.Kind != vdcm.KindInputService {
			continue
		}
		for _, s := range segsOf[e.ID] {
			if inSeg[s] {
				progs[s] = append(progs[s], e)
			}
		}
	}
	sorted := append([]int(nil), segs...)
	sort.Ints(sorted)
	var out []svcRef
	for k, s := range sorted {
		if k > 0 && s == sorted[k-1] {
			continue
		}
		ps := progs[s]
		if len(ps) == 0 {
			out = append(out, svcRef{seg: s, names: foldNames(o.Name), whole: true, ent: o.ID})
			continue
		}
		sort.Slice(ps, func(i, j int) bool { return ps[i].ID < ps[j].ID })
		for _, p := range ps {
			out = append(out, svcRef{seg: s, sid: p.intAttr("serviceId"),
				names: foldNames(p.Name, p.attr("serviceSystemName"), p.attr("serviceUserName")), ent: p.ID})
		}
	}
	return out
}

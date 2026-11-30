package correlation

import (
	"sort"

	"vdcm-monitor/internal/adapter/vdcm"
)

// TS-backup groups (docs/ARCHITECTURE.md §7.3 step 4a).
//
// A vDCM can name a backup TS for a main source (ts_backup edge, attributes backupOf and backupIndex): the main
// and its backups are one logical input of the device. The two TSs are often fed by two different senders (a main
// and a backup encoder) that send the same programme, told apart by the sender address (SSM) the inputs name, so
// the links into the two sources are exact. The input services of the two TSs, however, sit in different segments
// of the device (the loop-through service holds one, the service that routes to an output holds the other, a
// service may route from either), and a link only reaches the segment of the one input service it is matched to.
// The upstream device of the backup TS then stays a service of its own, shown as an unmatched upstream.
//
// tsGroups lets step 4 pair an upstream output service with the input services of the WHOLE group, and join every
// segment those input services sit in, so that the main sender and the backup sender become two origin segments of
// one service (stage 1 = main + backup, stage 2 = the device). The identity of the programme is strict: nothing is
// paired by the single-service-on-each-side shortcut, because a backup TS may carry another programme.
type tsGroups struct {
	mainOf  map[string]string   // backup source ID -> main source ID
	backups map[string][]string // main source ID -> backup source IDs, sorted
}

// newTSGroups reads the ts_backup edges between sources of one device.
func newTSGroups(ents []Entity, edges []Edge) *tsGroups {
	byID := make(map[string]*Entity, len(ents))
	for i := range ents {
		byID[ents[i].ID] = &ents[i]
	}
	g := &tsGroups{mainOf: map[string]string{}, backups: map[string][]string{}}
	for _, e := range edges {
		if e.Kind != vdcm.EdgeTSBackup {
			continue
		}
		f, t := byID[e.From], byID[e.To]
		if f == nil || t == nil || f.Kind != vdcm.KindSource || t.Kind != vdcm.KindSource || f.VDCMID != t.VDCMID {
			continue
		}
		g.mainOf[t.ID] = f.ID
		g.backups[f.ID] = append(g.backups[f.ID], t.ID)
	}
	for k := range g.backups {
		sort.Strings(g.backups[k])
	}
	return g
}

// group lists the main source and its backups that the source belongs to; nil when it is in no group.
func (g *tsGroups) group(src string) []string {
	m := src
	if x, ok := g.mainOf[src]; ok {
		m = x
	}
	if len(g.backups[m]) == 0 {
		return nil
	}
	return append([]string{m}, g.backups[m]...)
}

// sameProgramme is the strict identity of a programme across the sources of a group: a name in common (case-folded
// service name, serviceSystemName, serviceUserName), or, when neither side has a name, the same service ID.
func sameProgramme(sid int, names []string, o svcRef) bool {
	for _, n := range names {
		if contains(o.names, n) {
			return true
		}
	}
	return sid > 0 && sid == o.sid && len(names) == 0 && len(o.names) == 0
}

// groupSegments pairs the output services with the input services of every source of the TS-backup group of the
// input source i (i included), strictly by programme identity, and returns for every output service (by index) the
// segments of the matched input services. It is nil for a source that is in no group.
func (g *tsGroups) groupSegments(outs []svcRef, i *Entity, children map[string][]string, segsOf map[string][]int,
	byID map[string]*Entity) map[int][]int {
	grp := g.group(i.ID)
	if grp == nil {
		return nil
	}
	res := map[int][]int{}
	for _, s := range grp {
		for _, c := range children[s] {
			ce := byID[c]
			if ce == nil || ce.Kind != vdcm.KindInputService || len(segsOf[c]) == 0 {
				continue
			}
			sid := ce.intAttr("serviceId")
			names := foldNames(ce.Name, ce.attr("serviceSystemName"), ce.attr("serviceUserName"))
			for o, out := range outs {
				if out.whole || !sameProgramme(sid, names, out) {
					continue
				}
				for _, sg := range segsOf[c] {
					if !containsInt(res[o], sg) {
						res[o] = append(res[o], sg)
					}
				}
			}
		}
	}
	for o := range res {
		sort.Ints(res[o])
	}
	return res
}

func containsInt(l []int, v int) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

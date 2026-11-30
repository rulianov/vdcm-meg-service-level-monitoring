package correlation

import (
	"sort"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// The leg join: step 4a of docs/ARCHITECTURE.md §7.3 generalised for the groups model (docs/REDUNDANCY_DESIGN.md
// section 3, "Membership").
//
// In the groups model a leg of a redundancy group (the standby input service and the source TS of an alternate or a
// backup, a TS backup source) is a member of the segment of the OWNER with the role service.RoleLeg, and no union ever
// crosses alternate, backup or merge (service.Options{CarryOnly}). A leg is therefore a pseudo-segment: not a carry
// member, so a link into it cannot pair with a segment of its device, but the upstream service of the link is still
// either the same programme as the owner (the same encoder family sends the same programme on two paths) or another
// programme on purpose (Jackpot as the alternate of The Gold Plaza).
//
// For every link into a leg source, each upstream output service is matched against the programme of the OWNER, that
// is the names of the owner segment's main input services, processing services and output services and their SIDs:
//
//   - the same programme (sameProgrammeSticky: a name in common, or already a member of the stored service of the
//     owner while the SID is equal): the upstream segment joins the owner's service, parallel to the main upstream;
//     except that a programme only the legs carry (legOnly: the programmes on the backup TS, the backup input
//     services) is the backup's, never the owner's, whatever the output service of the owner is called now: the device
//     renames that output service to the programme on air, and a join on the renamed output would merge the backup's
//     chain into the main on every switch (and keep it there through the stickiness);
//   - another programme: the upstream segment stays a service of its own, nothing is unioned, and the relation "B is
//     the alternate or backup service of A" is derived by service.BackupRelationSQL. attachReceivers still makes the
//     leg endpoints receivers of that other service, which is what the relation reads.
//
// The verdict of each (leg, owner) is returned in ServiceResult.Programmes; the engine records it with
// redstore.SetProgramme. SID equality alone never joins (lab: SID 1 everywhere), and nothing here reads the name of
// a service that the programme does not carry.

// LegProgramme is the verdict of the leg join for one leg input: "same" when an upstream service of the stream
// joined the owner's service, "other" when the upstream services of the stream carry other programmes.
type LegProgramme struct {
	// Legs are the entities that stand for the leg in a stored group: the source and the input services behind it that
	// are legs of the owner (a TS backup leg is a Source, an alternate leg an InputService).
	Legs []string
	// Owners are the carry members of the owner's service in the segment, so that the verdict is matched to the group
	// whose owner entity is one of them (a source can be a leg of two groups with different owners).
	Owners []string
	// Programme is "same" or "other".
	Programme string
}

// legOwner is one segment that holds a leg source (or an input service of it) as a leg.
type legOwner struct {
	seg  int
	legs []string // the leg entities in that segment: the source and its input services, sorted
}

type ownerIdent struct {
	sid   int
	names []string
}

type legJoin struct {
	segs    []*segment
	byID    map[string]*Entity
	owners  map[string][]legOwner   // leg source ID -> the segments it is a leg of
	legSegs map[string][]int        // leg entity ID -> the segments it is a leg of (any kind of entity)
	idents  map[int][]ownerIdent    // owner segment -> identity of its programme, lazily
	backup  map[int]map[string]bool // owner segment -> folded names only its legs carry, lazily
	kids    map[string][]string     // contains edges: source -> input services
	stored  map[string][]int        // entity ID -> stored services that hold it; nil without stored services
	have    []ExistingService
	held    map[int]map[int]bool // owner segment -> stored services that hold one of its carry members, lazily
	formed  map[int]bool         // stored service -> written by the groups model
}

// newLegJoin indexes the legs of the segments. children are the contains edges (source to input service).
func newLegJoin(in ServiceInput, segs []*segment, children map[string][]string, byID map[string]*Entity) *legJoin {
	lj := &legJoin{segs: segs, byID: byID, owners: map[string][]legOwner{}, legSegs: map[string][]int{},
		idents: map[int][]ownerIdent{}, backup: map[int]map[string]bool{}, kids: children,
		have: in.Stored, held: map[int]map[int]bool{}, formed: map[int]bool{}}
	sourceOf := map[string]string{} // input service -> its source
	for src, kids := range children {
		for _, c := range kids {
			if ce := byID[c]; ce != nil && ce.Kind == vdcm.KindInputService {
				sourceOf[c] = src
			}
		}
	}
	for si, s := range segs {
		per := map[string]map[string]bool{} // source -> leg entities in this segment
		for id, role := range s.members {
			if role != service.RoleLeg {
				continue
			}
			lj.legSegs[id] = append(lj.legSegs[id], si)
			e := byID[id]
			if e == nil {
				continue
			}
			src := ""
			switch {
			case e.Kind == vdcm.KindSource:
				src = id
			case sourceOf[id] != "":
				src = sourceOf[id]
			}
			if src == "" {
				continue
			}
			if per[src] == nil {
				per[src] = map[string]bool{}
			}
			per[src][id] = true
		}
		for src, ents := range per {
			lj.owners[src] = append(lj.owners[src], legOwner{seg: si, legs: sortedKeys(ents)})
		}
	}
	for src := range lj.owners {
		o := lj.owners[src]
		sort.Slice(o, func(a, b int) bool { return o[a].seg < o[b].seg })
	}
	for id := range lj.legSegs {
		sort.Ints(lj.legSegs[id])
	}
	if len(in.Stored) > 0 {
		lj.stored = map[string][]int{}
		for j, h := range in.Stored {
			for id := range h.Members {
				lj.stored[id] = append(lj.stored[id], j)
			}
		}
	}
	return lj
}

// ident lists the identity of the programme the segment carries: the main input services, the processing services
// and the output services of the segment (never its legs), each with its SID and folded names.
func (lj *legJoin) ident(seg int) []ownerIdent {
	if v, ok := lj.idents[seg]; ok {
		return v
	}
	var out []ownerIdent
	for id, role := range lj.segs[seg].members {
		e := lj.byID[id]
		if e == nil {
			continue
		}
		switch role {
		case service.RoleInput:
			out = append(out, ownerIdent{sid: e.intAttr("serviceId"), names: foldNames(e.Name, e.attr("serviceSystemName"), e.attr("serviceUserName"))})
		case service.RoleProcessing:
			out = append(out, ownerIdent{names: foldNames(e.Name)})
		case service.RoleOutput, service.RoleDecodeOut:
			out = append(out, ownerIdent{sid: e.intAttr("sid"), names: foldNames(e.Name)})
		}
	}
	lj.idents[seg] = out
	return out
}

// legOnly lists the folded names of the programmes that only the legs of the segment carry: the names of the input
// services that are legs, and of the input services on the source TSs that are legs (a TS backup carries whatever
// programmes its sender puts on it), less the names its main input services carry. It is the correlation's reading of
// service.legOnlyNames, on stored entities. Nil for a segment without legs.
func (lj *legJoin) legOnly(seg int) map[string]bool {
	if v, ok := lj.backup[seg]; ok {
		return v
	}
	namesOf := func(e *Entity) []string {
		return foldNames(e.Name, e.attr("serviceSystemName"), e.attr("serviceUserName"))
	}
	carried := map[string]bool{}
	for id, role := range lj.segs[seg].members {
		if e := lj.byID[id]; e != nil && role == service.RoleInput {
			for _, n := range namesOf(e) {
				carried[n] = true
			}
		}
	}
	var out map[string]bool
	add := func(e *Entity) {
		for _, n := range namesOf(e) {
			if !carried[n] {
				if out == nil {
					out = map[string]bool{}
				}
				out[n] = true
			}
		}
	}
	for id, role := range lj.segs[seg].members {
		e := lj.byID[id]
		if e == nil || role != service.RoleLeg {
			continue
		}
		switch e.Kind {
		case vdcm.KindInputService:
			add(e)
		case vdcm.KindSource:
			for _, c := range lj.kids[id] {
				if ce := lj.byID[c]; ce != nil && ce.Kind == vdcm.KindInputService {
					add(ce)
				}
			}
		}
	}
	lj.backup[seg] = out
	return out
}

// alreadyMember reports whether the upstream entity is a member of a stored service (written by the groups model) that
// holds a carry member of the owner segment: the stickiness that keeps a programme the same when the device renames it on a switch.
func (lj *legJoin) alreadyMember(seg int, ent string) bool {
	if lj.stored == nil || ent == "" {
		return false
	}
	h, ok := lj.held[seg]
	if !ok {
		h = map[int]bool{}
		for id, role := range lj.segs[seg].members {
			if role == service.RoleLeg {
				continue
			}
			for _, j := range lj.stored[id] {
				if lj.groupsFormed(j) {
					h[j] = true
				}
			}
		}
		lj.held[seg] = h
	}
	for j := range h {
		if _, ok := lj.have[j].Members[ent]; ok {
			return true
		}
	}
	return false
}

// groupsFormed says the stored service was written by the groups model: it holds a leg member, which the legacy model
// never writes. Only such a service can make a programme sticky. A legacy service that holds the upstream services of
// the standby programmes too (the union of alternates, docs/REDUNDANCY_DESIGN.md D1) is exactly what the flip must split,
// and with SID 1 on every programme of the lab its membership would otherwise keep the split from ever happening.
func (lj *legJoin) groupsFormed(j int) bool {
	if v, ok := lj.formed[j]; ok {
		return v
	}
	v := false
	for _, role := range lj.have[j].Members {
		if role == service.RoleLeg {
			v = true
			break
		}
	}
	lj.formed[j] = v
	return v
}

// join matches the output services outs of a link into the source i against the
// programme of each owner of i as a leg. It returns, for every output service (by index) the owner segments it joins, and appends the verdicts to res.
// A source that is no leg gives nil.
func (lj *legJoin) join(outs []svcRef, i *Entity, res *ServiceResult) map[int][]int {
	owners := lj.owners[i.ID]
	if len(owners) == 0 {
		return nil
	}
	var joined map[int][]int
	for _, ow := range owners {
		ident := lj.ident(ow.seg)
		same, judged := false, false
		for k, out := range outs {
			if out.whole || out.seg == ow.seg {
				continue
			}
			judged = true
			if programmeIn(out.names, lj.legOnly(ow.seg)) {
				continue // the backup's own programme: another service, however the owner's output is named now
			}
			nameMatch, sidEqual := false, false
			for _, id := range ident {
				if sameProgramme(id.sid, id.names, out) {
					nameMatch = true
				}
				if out.sid > 0 && out.sid == id.sid {
					sidEqual = true
				}
			}
			if sameProgrammeSticky(nameMatch, sidEqual, lj.alreadyMember(ow.seg, out.ent)) {
				if joined == nil {
					joined = map[int][]int{}
				}
				joined[k] = append(joined[k], ow.seg)
				same = true
			}
		}
		if !judged {
			continue
		}
		v := LegProgramme{Legs: ow.legs, Owners: lj.carryMembers(ow.seg), Programme: "other"}
		if same {
			v.Programme = "same"
		}
		res.Programmes = mergeProgramme(res.Programmes, v)
	}
	return joined
}

// carryMembers lists the members of the segment that are not legs, sorted.
func (lj *legJoin) carryMembers(seg int) []string {
	var out []string
	for id, role := range lj.segs[seg].members {
		if role != service.RoleLeg {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// mergeProgramme adds a verdict; the same leg and owner reached by several links (the two devices of an HA pair, two
// senders) is "same" when any of them is.
func mergeProgramme(list []LegProgramme, v LegProgramme) []LegProgramme {
	for k := range list {
		if equalStrings(list[k].Legs, v.Legs) && equalStrings(list[k].Owners, v.Owners) {
			if v.Programme == "same" {
				list[k].Programme = "same"
			}
			return list
		}
	}
	return append(list, v)
}

// programmeIn reports whether one of the folded names is in the set.
func programmeIn(names []string, set map[string]bool) bool {
	for _, n := range names {
		if set[n] {
			return true
		}
	}
	return false
}

package vdcm

import (
	"sort"
	"strings"

	"vdcm-monitor/internal/redgroup"
)

// Redundancy groups (docs/REDUNDANCY_REBUILD.md A.1 with the deltas of docs/REDUNDANCY_DELTAS.md 2.3).
//
// The group builders below are pure functions of the payload DTOs. The inventory builder resolves legs to entities
// through resolveUpstream; Client.Redundancy (the fast loop) passes no resolver, so its legs keep a zero Entity and are
// matched by RawID. The monitor only reads: nothing here writes to a device.

// entityResolver maps a device id to the entity it names. ok is false when the inventory does not know the id.
type entityResolver func(id string) (Ref, bool)

// isVirtualID reports whether an alternateSources[] entry has no input: an empty or all-zero sourceServiceId.
func isVirtualID(id string) bool { return id == "" || id == zeroUUID }

// delayS converts a delay field to whole seconds; nil when the device did not give one (or gave the "not applicable"
// marker).
func delayS(n *num) *int {
	if n == nil || n.isSentinel() {
		return nil
	}
	v := n.int()
	return &v
}

func policyOf(mode, activation string, toBackup, toMain *num) redgroup.Policy {
	return redgroup.Policy{Mode: mode, Activation: activation, DelayMainToBackupS: delayS(toBackup), DelayBackupToMainS: delayS(toMain)}
}

// serviceBackupPolicy is the policy of svc_alternate: processing.serviceBackup. Activation does not exist there.
func serviceBackupPolicy(sb *serviceBackupDTO) redgroup.Policy {
	if sb == nil {
		return redgroup.Policy{}
	}
	return policyOf(sb.Mode.trimmed(), "", sb.DelayMainToBackup, sb.DelayBackupToMain)
}

// outputBackupPolicy is the policy of out_alternate: the serviceBackup of the output service itself (mode and the two
// delays), the same object and fields as processing.serviceBackup but a separate setting on a separate resource; it
// governs the backup services assigned to that output service's main, alternate and merged services (guide p.1002-1004,
// API doc OutputService_serviceBackup). It has no activation. A value read from OutputServices wins over one embedded in
// a routing item (the v3 routing lists of the lab devices have none). Absent means unknown: Policy{}.
func (b *builder) outputBackupPolicy(id string) redgroup.Policy {
	var sb *serviceBackupDTO
	for _, it := range b.s.routings.items {
		if os := it.v.OutputService; os != nil && os.ServiceBackup != nil && os.ID.trimmed() == id {
			sb = os.ServiceBackup
			break
		}
	}
	for _, it := range b.s.outSvcs.items {
		if it.v.ServiceBackup != nil && it.v.ID.trimmed() == id {
			sb = it.v.ServiceBackup
			break
		}
	}
	return serviceBackupPolicy(sb)
}

// hasBackupService says whether any alternate entry has a backup service (of its own or of one of its merged services).
// The failover mode only means something then: a group of alternates alone is program switching and has no mode.
func hasBackupService(alts []alternateSourceDTO) bool {
	for _, a := range alts {
		if len(a.BackupServices) > 0 {
			return true
		}
		for _, m := range a.MergedServices {
			if len(m.BackupServices) > 0 {
				return true
			}
		}
	}
	return false
}

// knownEntity returns r when known says the inventory has it, else the zero Ref.
func knownEntity(known func(Ref) bool, r Ref) Ref {
	if known != nil && known(r) {
		return r
	}
	return Ref{}
}

// tsBackupGroup builds the input_ts group of one Sources/Backup item. Position 0 is the main source; the backups follow
// in the device's order, each with Index = its 1-based backup index (an empty slot keeps its number and is left out) and
// Parent 0. known tells which sources the inventory has (nil: none, the fast loop). A group with one leg is not emitted.
func tsBackupGroup(it sourcesBackupItemDTO, known func(Ref) bool) (Group, bool) {
	mainID, tb := it.SourceID.trimmed(), it.TSBackup
	if mainID == "" || len(tb.BackupTSs) == 0 {
		return Group{}, false
	}
	main := Ref{KindSource, mainID}
	active, said := tb.activeIdx(), tb.ActiveBackupTS != nil
	act := func(idx int) *bool {
		if !said {
			return nil
		}
		return boolPtr(active == idx)
	}
	g := Group{Owner: main, Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect,
		Policy: policyOf(tb.Mode.trimmed(), tb.BackupActivationMode.trimmed(), tb.DelayMainToBackup, tb.DelayBackupToMain)}
	g.Legs = append(g.Legs, GroupLeg{Entity: knownEntity(known, main), RawID: mainID, Role: redgroup.RoleMain,
		Parent: -1, AlternateID: -1, Active: act(0)})
	for i, bk := range tb.BackupTSs {
		bid := bk.ID.trimmed()
		if bid == "" {
			continue
		}
		g.Legs = append(g.Legs, GroupLeg{Entity: knownEntity(known, Ref{KindSource, bid}), RawID: bid, Role: redgroup.RoleBackup,
			Index: i + 1, Parent: 0, AlternateID: -1, Active: act(i + 1)})
	}
	return g, len(g.Legs) >= 2
}

// alternatesGroup builds the svc_alternate or out_alternate group of one BulkAlternates item.
//
// Legs: the main entry first (mainIdx is its index in alts; -1 takes the first entry that has an input), then the other
// entries in array order. Each entry is its leg, then its backupServices[], then its mergedServices[] each followed by
// its own backups. Roles: main, alternate, virtual (no input), backup, merged. Parent: -1 for a root (main, alternate,
// virtual, merged), else the position of the leg it backs up. Index: position in alternateSources[] for an entry, the
// 1-based ordinal among the parent's backups, the position in mergedServices[] for a merged leg. resolve nil means no
// entity is known (fast loop); an id the resolver does not know keeps a zero Entity and its RawID.
func alternatesGroup(owner Ref, level redgroup.Level, alts []alternateSourceDTO, mainIdx int, resolve entityResolver, pol redgroup.Policy) (Group, bool) {
	if mainIdx < 0 || mainIdx >= len(alts) {
		mainIdx = -1
		for i, a := range alts {
			if !isVirtualID(a.SourceServiceID.trimmed()) {
				mainIdx = i
				break
			}
		}
		if mainIdx < 0 {
			return Group{}, false // nothing but virtual alternates: no input to protect
		}
	}
	ent := func(id string) Ref {
		if resolve == nil {
			return Ref{}
		}
		if r, ok := resolve(id); ok {
			return r
		}
		return Ref{}
	}
	g := Group{Owner: owner, Level: level, Selection: redgroup.SelectionSelect, Policy: pol}
	order := make([]int, 0, len(alts))
	order = append(order, mainIdx)
	for i := range alts {
		if i != mainIdx {
			order = append(order, i)
		}
	}
	for _, i := range order {
		alt := alts[i]
		srcID := alt.SourceServiceID.trimmed()
		role := redgroup.RoleAlternate
		switch {
		case isVirtualID(srcID):
			role, srcID = redgroup.RoleVirtual, zeroUUID
		case i == mainIdx:
			role = redgroup.RoleMain
		}
		entry := GroupLeg{RawID: srcID, Role: role, Index: i, Parent: -1, AlternateID: altID(alt),
			Name: alt.AlternateSourceName.trimmed(), Active: activeFromState(alt.ActiveState.trimmed()), State: alt.ActiveState.trimmed()}
		if role != redgroup.RoleVirtual {
			entry.Entity = ent(srcID)
		}
		pos := len(g.Legs)
		g.Legs = append(g.Legs, entry)
		n := 0
		for _, bk := range alt.BackupServices {
			if id := bk.BackupServiceID.trimmed(); id != "" {
				n++
				g.Legs = append(g.Legs, GroupLeg{Entity: ent(id), RawID: id, Role: redgroup.RoleBackup, Index: n, Parent: pos,
					AlternateID: entry.AlternateID, Active: activeFromState(bk.ActiveState.trimmed()), State: bk.ActiveState.trimmed()})
			}
		}
		for k, m := range alt.MergedServices {
			mid := m.MergedServiceID.trimmed()
			if mid == "" {
				continue
			}
			mpos := len(g.Legs)
			g.Legs = append(g.Legs, GroupLeg{Entity: ent(mid), RawID: mid, Role: redgroup.RoleMerged, Index: k, Parent: -1,
				AlternateID: entry.AlternateID})
			n = 0
			for _, mb := range m.BackupServices {
				if id := mb.MergedBackupServiceID.trimmed(); id != "" {
					n++
					g.Legs = append(g.Legs, GroupLeg{Entity: ent(id), RawID: id, Role: redgroup.RoleBackup, Index: n, Parent: mpos,
						AlternateID: entry.AlternateID, Active: activeFromState(mb.ActiveState.trimmed()), State: mb.ActiveState.trimmed()})
				}
			}
		}
	}
	return g, len(g.Legs) >= 2
}

// sortGroups orders groups by (Level, Owner.String()) and drops a second group with the same level and owner.
func sortGroups(gs []Group) []Group {
	sort.SliceStable(gs, func(i, j int) bool {
		if gs[i].Level != gs[j].Level {
			return gs[i].Level < gs[j].Level
		}
		return gs[i].Owner.String() < gs[j].Owner.String()
	})
	out := make([]Group, 0, len(gs))
	for _, g := range gs {
		if n := len(out); n > 0 && g.Level == out[n-1].Level && g.Owner == out[n-1].Owner {
			continue
		}
		out = append(out, g)
	}
	return out
}

// hitlessEnabled says whether a source's hitless merge is on. SRT and RIST carry the string "Enabled"/"Disabled";
// XGRESS carries the mode of hitlessMerge (Disabled, SameIP_UDP, SameIP_UDP_2_4, OtherIP_UDP, ...), on for any mode
// but Disabled.
func hitlessEnabled(inputType, v string) bool {
	if strings.EqualFold(strings.TrimSpace(inputType), "XGRESS") {
		return v != "" && !strings.EqualFold(v, "Disabled")
	}
	return strings.EqualFold(v, "Enabled")
}

// mergeGroup is the two-leg merge group of an owner (input_merge on a Source, out_merge on an OutputTS): the main
// socket and the "backup_socket". Both legs point at the owner entity.
func mergeGroup(owner Ref, level redgroup.Level) Group {
	return Group{Owner: owner, Level: level, Selection: redgroup.SelectionMerge, Legs: []GroupLeg{
		{Entity: owner, RawID: owner.NativeID, Role: redgroup.RoleMain, Parent: -1, AlternateID: -1},
		{Entity: owner, RawID: owner.NativeID, Sub: "backup_socket", Role: redgroup.RoleBackup, Index: 1, Parent: 0, AlternateID: -1},
	}}
}

// urlGroup is the input_url group of an ABR2TS source: one leg per distinct URL that is set (urlLegsOf), in the order
// url:main, url:backup, url:secondary_main, url:secondary_backup. The first is the main, the others its backups
// (Parent 0). Name is the URL as it may be shown (displayURL), the only place a URL is carried. The device states no active
// URL, so no leg has an Active, and the monitor never evaluates the group (redgroup.Level.Evaluated): the legs only say
// which URLs are configured. At most four legs; none when fewer than two URLs are distinct.
func urlGroup(owner Ref, urls []urlLeg) (Group, bool) {
	if len(urls) < 2 {
		return Group{}, false
	}
	g := Group{Owner: owner, Level: redgroup.LevelInputURL, Selection: redgroup.SelectionSelect}
	for i, u := range urls {
		l := GroupLeg{Entity: owner, RawID: owner.NativeID, Sub: u.sub, Name: u.name, Role: redgroup.RoleMain, Parent: -1, AlternateID: -1}
		if i > 0 {
			l.Role, l.Index, l.Parent = redgroup.RoleBackup, i, 0
		}
		g.Legs = append(g.Legs, l)
	}
	return g, true
}

// ---- the inventory builder ---------------------------------------------------------

// buildGroups derives every redundancy group of the snapshot. It runs after all entities and edges exist.
func (b *builder) buildGroups() []Group {
	var gs []Group
	known := b.has
	for _, it := range b.s.backup.items {
		if g, ok := tsBackupGroup(it.v, known); ok {
			gs = append(gs, g)
		}
	}
	resolve := func(id string) (Ref, bool) { return b.resolveUpstream(id) }
	for _, it := range b.s.procAlts.items {
		a := it.v
		id := a.ProcessingServiceID.trimmed()
		if id == "" {
			continue
		}
		owner, ok := b.procAlias[id]
		if !ok {
			owner = Ref{KindProcessingService, id}
		}
		main := b.mainInput[owner.NativeID]
		mainIdx := -1
		for i, alt := range a.AlternateSources {
			src := alt.SourceServiceID.trimmed()
			if main == "" || isVirtualID(src) {
				continue
			}
			if r, ok := b.resolveUpstream(src); src == main || (ok && r.NativeID == main) {
				mainIdx = i
				break
			}
		}
		if g, ok := alternatesGroup(owner, redgroup.LevelSvcAlternate, a.AlternateSources, mainIdx, resolve, b.svcPolicy[owner.NativeID]); ok {
			gs = append(gs, g)
		}
	}
	for _, it := range b.s.outAlts.items {
		a := it.v
		id := a.OutputServiceID.trimmed()
		if id == "" {
			continue
		}
		owner := Ref{KindOutputService, id}
		routed := b.upstreamOf[id].ref
		mainIdx := -1
		if routed.NativeID != "" {
			for i, alt := range a.AlternateSources {
				if r, ok := b.resolveUpstream(alt.SourceServiceID.trimmed()); ok && r == routed {
					mainIdx = i
					break
				}
			}
		}
		// The policy is the output service's own serviceBackup (OutputServices), and only for a group that has a backup
		// service; alternates alone are program switching, with no failover mode (Policy{}, "mode unknown").
		pol := redgroup.Policy{}
		if hasBackupService(a.AlternateSources) {
			pol = b.outputBackupPolicy(id)
		}
		if g, ok := alternatesGroup(owner, redgroup.LevelOutAlternate, a.AlternateSources, mainIdx, resolve, pol); ok {
			gs = append(gs, g)
			// The entity carries the mode too, as processing services do, for redgroup.FromEdges (no stored groups yet).
			if i, ok := b.entIdx[owner]; ok && pol.Mode != "" {
				attrSet(b.ents[i].Attrs, "serviceBackupMode", pol.Mode)
			}
		}
	}
	for _, e := range b.ents {
		switch e.Kind {
		case KindSource:
			typ, _ := e.Attrs["inputType"].(string)
			if s, _ := e.Attrs["hitlessMerge"].(string); hitlessEnabled(typ, s) {
				gs = append(gs, mergeGroup(e.Ref(), redgroup.LevelInputMerge))
			}
			if g, ok := urlGroup(e.Ref(), b.facts[e.NativeID].urlLegs); ok {
				gs = append(gs, g)
			}
		case KindOutputTS:
			if s, _ := e.Attrs["dualStreaming"].(string); strings.EqualFold(s, "Enabled") {
				gs = append(gs, mergeGroup(e.Ref(), redgroup.LevelOutMerge))
			}
		}
	}
	return sortGroups(gs)
}

// groupsComplete reports whether the groups of this snapshot are the whole truth: the lists they come from were read in
// full (Sources, Sources/Backup, both BulkAlternates, OutputServiceRoutings, InputServices), and so were the lists that
// supply a merge owner, a leg's identity or an output service's backup mode (OutputServices, OutputTSs,
// DescramblingRoutings, the processing lists). For these last ones a list that this account or release does not offer
// (403, 404, 410) still counts as read: it holds nothing (the mode is then unknown).
// When false the store must not delete any group.
func (b *builder) groupsComplete() bool {
	s := b.s
	if !s.sources.ok() || !s.backup.ok() || !s.procAlts.ok() || !s.outAlts.ok() || !s.routings.ok() || !s.inputs.ok() {
		return false
	}
	readOrOff := func(ok bool, fail *EndpointFailure, skipped int) bool {
		return ok || (skipped == 0 && fail != nil && capabilityOff(fail.Err))
	}
	return readOrOff(s.outputTSs.ok(), s.outputTSs.fail, s.outputTSs.skipped) &&
		readOrOff(s.descrambling.ok(), s.descrambling.fail, s.descrambling.skipped) &&
		readOrOff(s.outSvcs.ok(), s.outSvcs.fail, s.outSvcs.skipped) &&
		readOrOff(s.abr.ok(), s.abr.fail, s.abr.skipped) &&
		readOrOff(s.abrEncode.ok(), s.abrEncode.fail, s.abrEncode.skipped) &&
		readOrOff(s.linearTrans.ok(), s.linearTrans.fail, s.linearTrans.skipped) &&
		readOrOff(s.linearEncode.ok(), s.linearEncode.fail, s.linearEncode.skipped) &&
		readOrOff(s.decode.ok(), s.decode.fail, s.decode.skipped)
}

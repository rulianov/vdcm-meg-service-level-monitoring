package correlation

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"vdcm-monitor/internal/hostid"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// Input classes (Classify, docs/ARCHITECTURE.md §7.3a). Every source entity has exactly one.
const (
	ClassResolved   = "resolved"            // one link (or legs) of auto or pinned status, confidence >= 0.80
	ClassWeak       = "resolved_weak"       // linked, but only by a weak key or with confidence below 0.80
	ClassAmbiguous  = "ambiguous"           // several unrelated senders; waits in the review queue
	ClassUnresolved = "unresolved_upstream" // linked, but the sender's service is not part of the service that holds the input
	ClassReceive    = "receive_only"        // linked; the device forwards none of the stream
	ClassLoopback   = "loopback"            // names its own device as the sender
	ClassOrigin     = "origin"              // no sender among the monitored devices (a file, an external source, ASI)
)

// Classes lists the classes in display order.
var Classes = []string{ClassResolved, ClassWeak, ClassReceive, ClassAmbiguous, ClassUnresolved, ClassLoopback, ClassOrigin}

// Classify says, for every source (input) entity, what became of its upstream.
func Classify(snap Snapshot, out Output) map[string]string {
	byID := make(map[string]*Entity, len(snap.Entities))
	for i := range snap.Entities {
		byID[snap.Entities[i].ID] = &snap.Entities[i]
	}
	addrs := map[string][]string{}
	for _, d := range snap.Devices {
		addrs[d.ID] = d.Addrs
	}
	linksTo := map[string][]Link{}
	for _, l := range out.Links {
		linksTo[l.To] = append(linksTo[l.To], l)
	}
	roles := map[string][]string{} // entity -> roles in the services that hold it
	holds := map[string][]map[string]string{}
	for _, x := range out.Services.Services {
		for id, r := range x.Members {
			roles[id] = append(roles[id], r)
			holds[id] = append(holds[id], x.Members)
		}
	}
	res := map[string]string{}
	for _, e := range snap.Entities {
		if e.Kind != vdcm.KindSource {
			continue
		}
		ls := linksTo[e.ID]
		if len(ls) == 0 {
			res[e.ID] = ClassOrigin
			var named []string
			for _, k := range e.Keys {
				if k.Type == string(vdcm.KeyUDP) {
					named = append(named, splitSenders(k.Attrs["sender"])...)
				}
			}
			if named = canonAddrs(named); allOwn(named, addrs[e.VDCMID]) {
				res[e.ID] = ClassLoopback
			}
			continue
		}
		cls := ClassResolved
		ambiguous, weak := false, false
		for _, l := range ls {
			if l.Status == StatusAmbiguous {
				ambiguous = true
			}
			if l.Confidence < 0.80 || contains(l.Explanation.Notes, "weak_key") || contains(l.Explanation.Notes, "label_only") {
				weak = true
			}
		}
		receiver, member, unresolved := false, false, false
		carried, legMiss := false, false // a carry member holds it; a leg holds it without the sender
		for i, r := range roles[e.ID] {
			if r == service.RoleReceiver {
				receiver = true
				continue
			}
			member = true
			miss := false
			for _, l := range ls {
				if l.Status == StatusAmbiguous && !l.Explanation.Provisional {
					continue
				}
				if _, ok := holds[e.ID][i][l.From]; !ok {
					miss = true
				}
			}
			if r == service.RoleLeg {
				// Groups model: a leg is the standby input of the owner's service. Its sender is in that service when
				// it is the same programme; another programme is its own service (the backup service), which is the
				// "backup that carries another programme" of the legacy model. A leg does not make an input that a
				// service carries itself unresolved.
				legMiss = legMiss || miss
				continue
			}
			carried = true
			unresolved = unresolved || miss
		}
		if !carried && legMiss {
			unresolved = true
		}
		switch {
		case ambiguous:
			cls = ClassAmbiguous
		case receiver && !member:
			cls = ClassReceive
		case unresolved:
			cls = ClassUnresolved
		case weak:
			cls = ClassWeak
		}
		res[e.ID] = cls
	}
	return res
}

// ClassCounts counts the classes.
func ClassCounts(classes map[string]string) map[string]int {
	c := map[string]int{}
	for _, v := range classes {
		c[v]++
	}
	return c
}

// EntityInfo names an entity for display.
type EntityInfo struct {
	ID       string `json:"entityId"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Address  string `json:"address,omitempty"`
}

// LinkStep says what step 4 of the services did with one link into the input.
// UnpairedStep is a pair of services of a linked stream that the old rule would have paired and the safe pairing refused (P1).
type UnpairedStep struct {
	Output string `json:"output"`
	Input  string `json:"input"`
	// Fate: generic_name, shared_name or duplicate_sid; Value is the name or the service id.
	Fate  string `json:"fate"`
	Value string `json:"value"`
}

type LinkStep struct {
	From       EntityInfo `json:"from"`
	Status     string     `json:"status"`
	Confidence float64    `json:"confidence"`
	Resolution string     `json:"resolution"`
	// Method: "direct" (the services of the two streams were paired, §7.3 step 4), "backup_group" (the programme
	// was paired with the input services of the whole TS-backup group, step 4a), "" when nothing was paired.
	Method string `json:"method"`
	// Result: "joined" (the sender's service is part of the service that holds the input), "receiver" (receive-only
	// branch), "not_joined".
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	// OutputServices and InputServices are the names compared.
	OutputServices []string `json:"outputServices"`
	InputServices  []string `json:"inputServices"`
	// Unpaired lists the services of this stream that the safe pairing refused to pair (P1).
	Unpaired []UnpairedStep `json:"unpaired,omitempty"`
	// Kept are pairs that the safe pairing would not make today (Fate says why: generic_name, shared_name, duplicate_sid, or stored_pair) and that
	// stay because a stored service already holds both services: the new rule only prevents new pairings.
	Kept []UnpairedStep `json:"kept,omitempty"`
}

// TSBackupInfo says the input is a member of a TS-backup group of its device.
type TSBackupInfo struct {
	Role    string   `json:"role"` // "main" or "backup"
	Main    string   `json:"main"`
	Backups []string `json:"backups"`
}

// Explained is the answer of GET /correlation/explain?entityId=: why the input was matched to its upstream, or left
// without one.
type Explained struct {
	Input    EntityInfo    `json:"input"`
	Class    string        `json:"class"`
	Trace    *InputTrace   `json:"trace"`
	Links    []LinkStep    `json:"links"`
	TSBackup *TSBackupInfo `json:"tsBackup,omitempty"`
	// Twins says what the name twin (nametwin.go) did with the services that hold this input, when the input's device
	// is in an HA pair; omitted otherwise.
	Twins []TwinStep `json:"twins,omitempty"`
	// Overrides are the operator's programme overrides (different_programme, one_programme) over entities of the services that hold this
	// input, with what became of each; omitted when none.
	Overrides []OverrideNote `json:"overrides,omitempty"`
	// Hosts says what the host identity makes of each host name or address in the keys of the input and of its candidate outputs:
	// its canonical form, the devices it belongs to and how (registered host, alias, DNS), the addresses it stands for and the
	// state of its DNS entry ("name -> address -> device", docs/DESIGN_PATH_PAIR_ROBUST.md section 6).
	Hosts []hostid.Explain `json:"hosts,omitempty"`
	// Candidates names the candidate outputs, by entity ID.
	Candidates map[string]EntityInfo `json:"candidates"`
	Summary    []string              `json:"summary"`
}

// Explain runs the correlation on the snapshot and explains the decision about one input. ok is false when the
// entity is not a source.
func Explain(snap Snapshot, inputID string) (Explained, bool) {
	var in *Entity
	for i := range snap.Entities {
		if snap.Entities[i].ID == inputID && snap.Entities[i].Kind == vdcm.KindSource {
			in = &snap.Entities[i]
		}
	}
	if in == nil {
		return Explained{}, false
	}
	out, tr := RunTraced(snap, inputID)
	names := map[string]string{}
	for _, d := range snap.Devices {
		names[d.ID] = d.Name
	}
	byID := make(map[string]*Entity, len(snap.Entities))
	for i := range snap.Entities {
		byID[snap.Entities[i].ID] = &snap.Entities[i]
	}
	info := func(id string) EntityInfo {
		e := byID[id]
		if e == nil {
			return EntityInfo{ID: id}
		}
		return EntityInfo{ID: id, VDCMID: e.VDCMID, VDCMName: names[e.VDCMID], Kind: string(e.Kind), Name: e.Name, Address: e.attr("metricTS")}
	}
	ex := Explained{Input: info(inputID), Class: Classify(snap, out)[inputID], Trace: tr, Links: []LinkStep{}, Candidates: map[string]EntityInfo{}}
	if ex.Trace == nil {
		ex.Trace = &InputTrace{Keys: []TraceKey{}, Candidates: []TraceCandidate{}, Resolution: "none"}
	}
	for _, c := range ex.Trace.Candidates {
		ex.Candidates[c.Output] = info(c.Output)
	}
	ex.Hosts = explainHosts(snap, in, ex.Trace)

	sin := ServiceInput{Devices: snap.Devices, Entities: snap.Entities, Edges: snap.Edges, Links: out.Links, Eff: out.Eff, Overrides: snap.Overrides, Limits: snap.Limits, Model: snap.Model, NoNameTwin: snap.NoNameTwin, NoProgrammeSplit: snap.NoProgrammeSplit, NoFallbackNames: snap.NoFallbackNames, NoSafePairing: snap.NoSafePairing}
	segs, segsOf, sbyID, _ := buildSegmentsV(sin)
	sin.Stored, sin.sticky = snap.Services, stickyPairing(snap.Services)
	children := map[string][]string{}
	for _, e := range snap.Edges {
		if e.Kind == vdcm.EdgeContains {
			children[e.From] = append(children[e.From], e.To)
		}
	}
	for k := range children {
		sort.Strings(children[k])
	}
	tsb := newTSGroups(snap.Entities, snap.Edges)
	if g := tsb.group(inputID); g != nil {
		ti := &TSBackupInfo{Role: "main", Main: g[0], Backups: g[1:]}
		if g[0] != inputID {
			ti.Role = "backup"
		}
		ex.TSBackup = ti
	}
	serviceOf := func(id string) map[string]string { // members of the services holding id, merged
		m := map[string]string{}
		for _, x := range out.Services.Services {
			if _, ok := x.Members[id]; ok {
				for k, v := range x.Members {
					m[k] = v
				}
			}
		}
		return m
	}
	for _, l := range out.Links {
		if l.To != inputID {
			continue
		}
		o := sbyID[l.From]
		step := LinkStep{From: info(l.From), Status: l.Status, Confidence: l.Confidence, Resolution: l.Explanation.Resolution,
			OutputServices: []string{}, InputServices: []string{}}
		outs := outServicesFor(o, children, segsOf, sbyID, sin.groups())
		ins := inServices(in, children, segsOf, sbyID)
		for _, r := range outs {
			step.OutputServices = append(step.OutputServices, nameOfRef(r))
		}
		for _, c := range children[in.ID] {
			if ce := sbyID[c]; ce != nil && ce.Kind == vdcm.KindInputService {
				step.InputServices = append(step.InputServices, ce.Name)
			}
		}
		viaGroup := tsb.groupSegments(outs, in, children, segsOf, sbyID)
		direct, refused, kept := pairServicesDetail(sin, outs, ins)
		for _, rf := range refused {
			step.Unpaired = append(step.Unpaired, UnpairedStep{Output: nameOfRef(outs[rf.Out]), Input: nameOfRef(ins[rf.In]), Fate: rf.Fate, Value: RedactText(rf.Value)})
		}
		for _, k := range kept {
			step.Kept = append(step.Kept, UnpairedStep{Output: nameOfRef(outs[k.Out]), Input: nameOfRef(ins[k.In]), Fate: k.Fate, Value: RedactText(k.Value)})
		}
		directSeg := map[int]bool{}
		for _, p := range direct {
			directSeg[ins[p[1]].seg] = true
			for _, sg := range ins[p[1]].also {
				directSeg[sg] = true
			}
		}
		extra := false // the group reaches a segment the direct pairing does not
		for _, sgs := range viaGroup {
			for _, sg := range sgs {
				if !directSeg[sg] {
					extra = true
				}
			}
		}
		switch {
		case extra:
			step.Method = "backup_group"
		case len(direct) > 0 || len(viaGroup) > 0:
			step.Method = "direct"
		}
		held := serviceOf(inputID)
		_, fromIn := held[l.From]
		if sin.groups() {
			// Groups model: the input is held by several services (its own, a receiver of the sender's, a leg of an
			// owner). What matters is the service that holds the sender: the input's role there says what happened.
			held, fromIn = map[string]string{}, false
			for _, x := range out.Services.Services {
				if _, ok := x.Members[l.From]; ok {
					if r, ok := x.Members[inputID]; ok {
						held[l.From], held[inputID], fromIn = "", r, true
					}
				}
			}
		}
		switch {
		case l.Status == StatusAmbiguous && !l.Explanation.Provisional:
			step.Result, step.Reason = "not_joined", "ambiguous candidate that the correlation does not follow until an operator decides"
		case fromIn && held[inputID] == service.RoleReceiver:
			step.Result = "receiver"
		case fromIn:
			step.Result = "joined"
		default:
			step.Result, step.Reason = "not_joined", notJoinedReason(outs, ins, children, in, sbyID, tsb)
			if owners := legOwnersOf(out, inputID); len(owners) > 0 {
				step.Reason = "this input is a standby leg of " + strings.Join(owners, ", ") + ": the sender carries " + senderNames(outs) +
					", another programme, which stays a service of its own (the backup or alternate service, a derived relation)"
			}
		}
		ex.Links = append(ex.Links, step)
	}
	if !snap.NoNameTwin {
		ex.Twins = twinSteps(sin, segs, segsOf, sbyID, children[in.ID], names)
	}
	ex.Overrides = overrideNotes(snap, out, inputID, children[in.ID], byID)
	// Redact first, then write the sentences from what is left: a sentence is never made of a raw key.
	redactExplained(&ex)
	ex.Summary = explainSummary(ex)
	for i := range ex.Summary {
		ex.Summary[i] = RedactText(ex.Summary[i])
	}
	return ex, true
}

// legOwnersOf names the services that hold the input as a leg (groups model).
func legOwnersOf(out Output, id string) []string {
	var n []string
	for _, x := range out.Services.Services {
		if x.Members[id] == service.RoleLeg && !slices.Contains(n, x.Name) {
			n = append(n, x.Name)
		}
	}
	sort.Strings(n)
	return n
}

func senderNames(outs []svcRef) string {
	var n []string
	for _, o := range outs {
		if nm := nameOfRef(o); !slices.Contains(n, nm) {
			n = append(n, nm)
		}
	}
	return strings.Join(n, ", ")
}

func nameOfRef(r svcRef) string {
	if len(r.names) > 0 {
		return r.names[0]
	}
	if r.sid > 0 {
		return fmt.Sprintf("sid %d", r.sid)
	}
	return "(whole stream)"
}

func notJoinedReason(outs, ins []svcRef, children map[string][]string, in *Entity, byID map[string]*Entity, tsb *tsGroups) string {
	switch {
	case len(outs) == 0:
		return "the sending output carries no service that sits in a segment of its device"
	case tsb.group(in.ID) != nil:
		grp := tsb.group(in.ID)
		inputServices := func(src string) []string {
			var n []string
			for _, c := range children[src] {
				if ce := byID[c]; ce != nil && ce.Kind == vdcm.KindInputService {
					n = append(n, ce.Name)
				}
			}
			return n
		}
		var n []string
		for _, s := range grp {
			n = append(n, inputServices(s)...)
		}
		// The sender carries a programme of its own: say so, and when the input is a backup, whose backup it is
		// (that is a service relation, not a join: docs/PROPOSAL_BACKUP_SERVICE.md).
		var sender []string
		for _, o := range outs {
			if nm := nameOfRef(o); !slices.Contains(sender, nm) {
				sender = append(sender, nm)
			}
		}
		lead := "this is a different programme: the sender carries " + strings.Join(sender, ", ")
		if main := inputServices(grp[0]); grp[0] != in.ID && len(main) > 0 {
			lead += ", which is the backup service of " + strings.Join(main, ", ")
		}
		return lead + "; the input is in a TS-backup group whose input services (" + strings.Join(n, ", ") + ") are not the programme the sender carries"
	case len(ins) == 0:
		return "no input service of this source feeds an output of its device (it is receive-only or unrouted)"
	}
	return "no service of the stream matched by service ID or name"
}

func explainSummary(ex Explained) []string {
	var s []string
	t := ex.Trace
	switch t.Resolution {
	case "none":
		if len(t.Candidates) == 0 {
			s = append(s, "No output of another monitored device carries a key of this input: an origin (file, external source, ASI/SDI) or an address the monitor does not know.")
		}
	case "origin":
		s = append(s, "This input is a TS file or a tuner: it is the origin of its path. No output of another device can feed it, whatever channel ID they share.")
	case "loopback":
		s = append(s, "The input names its own device as the sender, so no other device feeds it.")
	case "ambiguous":
		s = append(s, "Several unrelated devices could feed this input and nothing tells them apart; pin one in the review queue or declare an HA group.")
	case "dropped":
		s = append(s, "Candidates existed but none survived the filters (see the fate of each).")
	default:
		s = append(s, "Resolved ("+t.Resolution+").")
	}
	for _, k := range t.Keys {
		switch k.Skipped {
		case "non_identifying":
			s = append(s, fmt.Sprintf("Key %s is held by %d entities and is not used for matching.", k.Value, k.Holders))
		case "no_cross_device_form":
			s = append(s, fmt.Sprintf("Key %s names a loopback or unspecified host, or port 0: it identifies nothing outside its device.", k.Value))
		}
		for _, f := range k.Forms {
			s = append(s, fmt.Sprintf("Key %s is also matched as an address of %s.", k.Value, f))
		}
	}
	for _, c := range t.Candidates {
		switch c.Fate {
		case FateSameGroupLabel:
			s = append(s, "An output of the other device of this HA group carries the same channel ID. A label between the two devices of one HA group is twin evidence, not a connection, so it is no link.")
		case FateLabelSymmetric:
			s = append(s, "A device that matches this input only by channel ID is matched back by the same label: the label names no direction, so it is no link.")
		case FateSameGroupCycle:
			s = append(s, "The two devices of this HA group are wired to each other both ways: a loop, no relay, so no link.")
		case FateLabelReverse:
			s = append(s, "An output of a device that this input is wired to matches it by channel ID only, the other way round: the channel ID rides on the chain, it is no link.")
		case FateLabelLoop:
			s = append(s, "An output that this input's own stream already reaches (through the wires of the chain it starts) matches it by channel ID only: the channel ID rides on the chain, and a link would make the programme feed itself, so it is no link.")
		case FateSameGroupTwinKey:
			s = append(s, "The other device of this HA group sends the very key it would receive: twin outputs, not a relay, so no link.")
		}
	}
	if ex.TSBackup != nil {
		if ex.TSBackup.Role == "backup" {
			s = append(s, "This input is the TS backup of another input of the same device: its sender is the backup source of the service.")
		} else {
			s = append(s, "This input has a TS backup: the sender of the backup input is the backup source of the service.")
		}
	}
	for _, o := range ex.Overrides {
		s = append(s, o.Sentence)
	}
	for _, tw := range ex.Twins {
		switch tw.Result {
		case "twin":
			s = append(s, fmt.Sprintf("twin by name and input within HA pair %s (%s): name %q and input %s on %s and on %s.",
				tw.Group, tw.Mode, tw.Keys.Name, twinInputsText(tw.Keys.Inputs), tw.Keys.Device, tw.Partner.Device))
		case "ambiguous":
			s = append(s, fmt.Sprintf("ambiguous: the HA pair %s has several services named %q on a device, so the name twin joins none of them (%s).", tw.Group, tw.Keys.Name, tw.Reason))
		case "no_match", "dropped":
			s = append(s, fmt.Sprintf("not a twin by name and input within HA pair %s: %s.", tw.Group, tw.Reason))
		}
	}
	for _, l := range ex.Links {
		for _, u := range l.Unpaired {
			switch u.Fate {
			case FateGenericName:
				s = append(s, fmt.Sprintf("%q (stream of %s) and %q were not paired: the only thing that matches is the name %q, which says nothing (a word and a number). Give the programmes names, or pin the link.", u.Output, l.From.VDCMName, u.Input, u.Value))
			case FateSharedName:
				s = append(s, fmt.Sprintf("%q (stream of %s) and %q were not paired: the name %q belongs to several services of the stream, so it does not say which is which. Give the programmes different names, or pin the link.", u.Output, l.From.VDCMName, u.Input, u.Value))
			case FateDuplicateSID:
				s = append(s, fmt.Sprintf("%q (stream of %s) and %q were not paired: the service id %s belongs to several services of the stream. Make the service ids unique, name the programmes, or pin the link.", u.Output, l.From.VDCMName, u.Input, u.Value))
			}
		}
		for _, k := range l.Kept {
			s = append(s, fmt.Sprintf("%q (stream of %s) and %q stay paired: a stored service already holds both, and a pairing that rests only on a generic, shared or repeated name or service id is no longer made for NEW services (%s).", k.Output, l.From.VDCMName, k.Input, keptReason(k)))
		}
		if l.Result == "not_joined" && l.Reason != "" {
			s = append(s, fmt.Sprintf("%s is linked, but its service is not part of this one: %s.", l.From.VDCMName, l.Reason))
		}
	}
	return s
}

func keptReason(k UnpairedStep) string {
	switch k.Fate {
	case FateGenericName:
		return "the matching name " + fmt.Sprintf("%q", k.Value) + " is generic"
	case FateSharedName:
		return "the matching name " + fmt.Sprintf("%q", k.Value) + " is shared by several services"
	case FateDuplicateSID:
		return "the matching service id " + k.Value + " is shared by several services"
	}
	return "only the stored pairing says they belong together"
}

// twinSteps lists the name twin verdicts of the segments that hold the input services of the input (children).
func twinSteps(sin ServiceInput, segs []*segment, segsOf map[string][]int, byID map[string]*Entity, children []string, devNames map[string]string) []TwinStep {
	var holders []int
	for _, c := range children {
		if ce := byID[c]; ce != nil && ce.Kind == vdcm.KindInputService {
			for _, s := range segsOf[c] {
				if !slices.Contains(holders, s) {
					holders = append(holders, s)
				}
			}
		}
	}
	if len(holders) == 0 {
		return nil
	}
	sort.Ints(holders)
	oe, _ := overrideEdges(sin.Overrides, segsOf, byID, nil)
	tw := nameTwins(sin, segs, byID, append(twinEdges(sin, segs, segsOf, byID), oe...))
	var out []TwinStep
	for _, s := range holders {
		if st, ok := tw.step(s, segs, func(id string) string {
			if n := devNames[id]; n != "" {
				return n
			}
			return id
		}); ok {
			out = append(out, st)
		}
	}
	return out
}

func twinInputsText(in []TwinInput) string {
	var p []string
	for _, i := range in {
		t := fmt.Sprintf("%s %s %s", i.Name, i.Protocol, i.Address)
		if i.ServiceID > 0 {
			t += fmt.Sprintf(" (service id %d)", i.ServiceID)
		}
		p = append(p, t)
	}
	return strings.Join(p, ", ")
}

// explainHosts explains the hosts of the keys of the input and of the candidate outputs.
func explainHosts(snap Snapshot, in *Entity, tr *InputTrace) []hostid.Explain {
	if tr == nil {
		return nil
	}
	tbl := hostid.Build(HostDevices(snap.Devices), snap.Hosts)
	want := map[string]bool{in.ID: true}
	for _, c := range tr.Candidates {
		want[c.Output] = true
	}
	seen := map[string]bool{}
	var out []hostid.Explain
	add := func(e Entity) {
		for _, k := range e.Keys {
			p, ok := hostid.SplitKey(k.Type, k.Value, k.Attrs)
			if !ok || seen[p.Host] {
				continue
			}
			if h, ok := hostid.Canon(p.Host); ok && h.IsIP() && !h.Local() && len(tbl.OwnerOf(h.Text).Devices) == 0 {
				continue // an address nobody owns (a multicast group, an external server) says nothing
			}
			seen[p.Host] = true
			out = append(out, tbl.Explain(p.Host))
		}
	}
	for _, e := range snap.Entities {
		if want[e.ID] {
			add(e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}

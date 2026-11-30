package correlation

import (
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/hostid"
)

// Scoring constants (docs/ARCHITECTURE.md §7.3 step 2).
const (
	senderBonus       = 0.05
	agreeBonus        = 0.03
	conflictPenalty   = 0.30
	mismatchPenalty   = 0.15 // the input names a sender that no candidate owns
	minConfidence     = 0.60
	maxConfidence     = 0.99
	haSuggestionRatio = 0.80
)

// Pair identifies a link by its two entities.
type Pair struct{ From, To string }

// Decision is an operator's decision about a link; it survives re-runs.
type Decision struct {
	Status string // StatusPinned or StatusRejected
	By     string
}

// Evidence is one key match behind a link.
type Evidence struct {
	Rule       string  `json:"rule"`
	Key        string  `json:"key"`
	Confidence float64 `json:"confidence"`
	// Via is how a host name of either key was resolved to the address that matched (internal/hostid); empty for equal keys.
	Via string `json:"via,omitempty"`
}

// Adjustment is one step of the score.
type Adjustment struct {
	Reason string  `json:"reason"`
	Delta  float64 `json:"delta"`
}

// SenderInfo explains how the sender address of the input was used.
type SenderInfo struct {
	// Named are the sender addresses the input names.
	Named []string `json:"named"`
	// State: "output" (the output's own sender address is one of them),
	// "device" (the address belongs to the sending vDCM), "mismatch" (named,
	// but not this candidate's), "" (not evaluated).
	State string `json:"state"`
	// Address is the named address that matched.
	Address string `json:"address,omitempty"`
}

// Explanation is stored in link.explanation and shown in the review queue.
type Explanation struct {
	Evidence    []Evidence   `json:"evidence"`
	Adjustments []Adjustment `json:"adjustments,omitempty"`
	Sender      *SenderInfo  `json:"sender,omitempty"`
	// Resolution: "single" (one sending device), "legs" (several devices of
	// one HA group feed the input), "ambiguous", "pinned".
	Resolution string `json:"resolution"`
	// Candidates is the number of sending devices left for the input after
	// the sender address has been applied.
	Candidates  int  `json:"candidates"`
	Provisional bool `json:"provisional,omitempty"`
	// Notes: label_only, group_only, sender_mismatch, channel_conflict, weak_key.
	Notes []string `json:"notes,omitempty"`
}

// Link is an output of one vDCM feeding an input of another.
type Link struct {
	From, To    string // entity IDs: output side, input side
	Rule        string // key type of the strongest evidence
	Confidence  float64
	Status      string
	Explanation Explanation
}

// NonIdentifying is a key value found on more entities than its rule allows.
type NonIdentifying struct {
	Type     string   `json:"type"`
	Value    string   `json:"value"`
	Count    int      `json:"count"`
	Max      int      `json:"max"`
	Entities []string `json:"entities"`
}

// LinkInput is what ComputeLinks reads.
type LinkInput struct {
	Entities  []Entity
	Devices   []Device
	Rules     *RuleSet
	Decisions map[Pair]Decision
	// SIDs lists the service IDs under a source or output TS, by entity ID.
	SIDs map[string][]int
	// TraceInput names one input entity whose decision is recorded in LinkResult.Trace (trace.go).
	TraceInput string
	// Edges are the in-device relations (contains, routes, processes, ts_routes): they say which output TS a source feeds on its
	// device, which the loop rule (loops.go) follows. Optional: without them no loop is found.
	Edges []Edge
	// Hosts answers which device an address or a name belongs to. nil: built from Devices alone (no DNS answers).
	Hosts *hostid.Table
	// NoHostForms switches the host identity off: keys match as stored, text against text, as before docs/DESIGN_PATH_PAIR_ROBUST.md.
	NoHostForms bool

	deviceAddrs map[string][]string
	groupOf     map[string]string // device id -> HA group id
	entityDev   map[string]string // entity id -> device id
	tr          *tracer
	traceRes    *LinkResult
}

// LinkResult is what ComputeLinks produces.
type LinkResult struct {
	Links          []Link
	NonIdentifying []NonIdentifying
	// Eff are the effective keys of every entity that has any.
	Eff map[string][]EKey
	// Trace is the decision for LinkInput.TraceInput; nil when none was asked for or the entity is no input.
	Trace *InputTrace
}

type evidence struct {
	ek, ok EKey // input side, output side
	// via says how a host name was turned into the address that matched ("registered vdcm-x.example", "dns name"); empty when
	// the stored keys were equal.
	via string
}

type cand struct {
	out    *Entity
	dev    *Device
	ev     []evidence
	sender SenderInfo
}

// complementary reports whether an output key and an input key can belong to
// one connection: SRT and RIST need one listener and one caller (a
// rendezvous pairs with anything), a stream ID is compared when both sides
// have one.
func complementary(out, in Key) bool {
	if out.Type == string(vdcm.KeySRT) || out.Type == string(vdcm.KeyRIST) {
		om, im := out.Attrs["mode"], in.Attrs["mode"]
		if om != "" && im != "" && om == im {
			return false
		}
	}
	if a, b := out.Attrs["streamId"], in.Attrs["streamId"]; a != "" && b != "" && a != b {
		return false
	}
	return true
}

// ComputeLinks matches output endpoints to input endpoints on other vDCMs
// (docs/ARCHITECTURE.md §7.3 steps 1-3).
func ComputeLinks(in LinkInput) LinkResult {
	rules := in.Rules
	if rules == nil {
		rules = NewRuleSet(nil)
	}
	devs := make(map[string]*Device, len(in.Devices))
	in.deviceAddrs = make(map[string][]string, len(in.Devices))
	for i := range in.Devices {
		devs[in.Devices[i].ID] = &in.Devices[i]
		in.deviceAddrs[in.Devices[i].ID] = in.Devices[i].Addrs
	}
	ents := make([]*Entity, 0, len(in.Entities))
	for i := range in.Entities {
		ents = append(ents, &in.Entities[i])
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].ID < ents[j].ID })

	res := LinkResult{Eff: map[string][]EKey{}}
	if in.Hosts == nil {
		in.Hosts = hostid.Build(HostDevices(in.Devices), nil)
	}
	in.entityDev = make(map[string]string, len(ents))
	for _, e := range ents {
		in.entityDev[e.ID] = e.VDCMID
	}
	in.groupOf = make(map[string]string, len(in.Devices))
	for _, d := range in.Devices {
		in.groupOf[d.ID] = d.HAGroup
	}
	// Effective keys, their match forms (hosts.go), and how many entities carry each form.
	holders := map[string]map[string]bool{}  // type\0value -> entity IDs
	forms := map[*Entity]map[string][]form{} // entity -> effective key id -> forms
	for _, e := range ents {
		if _, ok := devs[e.VDCMID]; !ok {
			continue
		}
		eff := rules.Effective(*e)
		if len(eff) == 0 {
			continue
		}
		res.Eff[e.ID] = eff
		if !isOutEndpoint(e.Kind) && !isInEndpoint(e.Kind) {
			continue // services inside a stream share keys with it by design
		}
		for _, k := range eff {
			if k.Use == UseTwin {
				continue
			}
			fs := in.formsOf(k, e.VDCMID)
			if forms[e] == nil {
				forms[e] = map[string][]form{}
			}
			forms[e][ekID(k)] = fs
			for _, f := range fs {
				if holders[f.id] == nil {
					holders[f.id] = map[string]bool{}
				}
				holders[f.id][e.ID] = true
			}
		}
	}
	// Non-identifying keys are not used for matching.
	skip := map[string]bool{}
	for id, set := range holders {
		t, v, _ := strings.Cut(id, "\x00")
		if max := rules.maxEndpoints(t); len(set) > max {
			skip[id] = true
			res.NonIdentifying = append(res.NonIdentifying, NonIdentifying{Type: t, Value: v, Count: len(set), Max: max, Entities: sortedKeys(set)})
		}
	}
	sort.Slice(res.NonIdentifying, func(i, j int) bool {
		a, b := res.NonIdentifying[i], res.NonIdentifying[j]
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		return a.Value < b.Value
	})

	// Index of output keys, by match form.
	type outKey struct {
		e      *Entity
		k      EKey
		via    string
		owners []string
	}
	outIdx := map[string][]outKey{}
	for _, e := range ents {
		if !isOutEndpoint(e.Kind) {
			continue
		}
		for _, k := range res.Eff[e.ID] {
			if k.Direction != DirOut || k.Use == UseTwin {
				continue
			}
			for _, f := range forms[e][ekID(k)] {
				if !skip[f.id] {
					outIdx[f.id] = append(outIdx[f.id], outKey{e, k, f.via, f.owners})
				}
			}
		}
	}

	// Phase 1: the candidates of every input.
	type inCands struct {
		inE   *Entity
		order []string
		byOut map[string]*cand
		tr    *tracer
		// kept are the candidates that survived the evidence rules, links what resolveInput made of them (the loop rule below
		// resolves an input a second time).
		kept  []*cand
		links []Link
	}
	var pending []*inCands
	// labelPairs records which ordered pairs of devices match by a label alone (before any rule drops them): a label that
	// matches both ways between two devices cannot say which one feeds the other.
	labelPairs := map[[2]string]bool{}
	// wirePairs records the ordered pairs of devices that a wire matches: a label that points the other way next to a wire is the
	// label that rides on the chain, not a link (an internal note that is not part of this repository S6).
	wirePairs := map[[2]string]bool{}
	for _, inE := range ents {
		if !isInEndpoint(inE.Kind) {
			continue
		}
		// Candidates by sending entity.
		ic := &inCands{inE: inE, byOut: map[string]*cand{}}
		var tr *tracer
		if in.TraceInput != "" && in.TraceInput == inE.ID {
			tr = newTracer()
			res.Trace = tr.t
			for _, ik := range res.Eff[inE.ID] {
				if ik.Direction != DirIn || ik.Use == UseTwin {
					continue
				}
				tk := TraceKey{Type: ik.Type, Value: ik.Value, Confidence: ik.Confidence}
				fs := forms[inE][ekID(ik)]
				if len(fs) == 0 {
					tk.Skipped = "no_cross_device_form"
				} else if allSkipped(fs, skip) {
					tk.Skipped, tk.Holders = "non_identifying", len(holders[fs[0].id])
				}
				for _, f := range fs {
					if f.via != "" {
						tk.Forms = append(tk.Forms, f.via)
					}
				}
				tr.t.Keys = append(tr.t.Keys, tk)
			}
		}
		ic.tr = tr
		in.tr = tr
		for _, ik := range res.Eff[inE.ID] {
			if ik.Direction != DirIn || ik.Use == UseTwin {
				continue
			}
			for _, f := range forms[inE][ekID(ik)] {
				if skip[f.id] {
					continue
				}
				for _, o := range outIdx[f.id] {
					tr.matched(o.e, ik.Value)
					if !ownedBy(o.owners, inE.VDCMID) || !ownedBy(f.owners, o.e.VDCMID) {
						tr.fate(o.e, "not_owner") // the name belongs to another device that has the same address
						continue
					}
					if o.e.VDCMID == inE.VDCMID {
						tr.fate(o.e, "same_device")
						continue
					}
					if !complementary(o.k.Key, ik.Key) {
						tr.fate(o.e, "not_complementary")
						continue
					}
					if d, ok := in.Decisions[Pair{o.e.ID, inE.ID}]; ok && d.Status == StatusRejected {
						tr.fate(o.e, "rejected")
						continue
					}
					c := ic.byOut[o.e.ID]
					if c == nil {
						c = &cand{out: o.e, dev: devs[o.e.VDCMID]}
						ic.byOut[o.e.ID] = c
						ic.order = append(ic.order, o.e.ID)
					}
					c.ev = append(c.ev, evidence{ek: ik, ok: o.k, via: joinVia(f.via, o.via)})
				}
			}
		}
		for _, id := range ic.order {
			c := ic.byOut[id]
			if originOnlyInput(inE) {
				continue // not a receiver: what matches it says nothing about who feeds whom
			}
			if c.wire() {
				wirePairs[[2]string{c.out.VDCMID, inE.VDCMID}] = true
			} else {
				labelPairs[[2]string{c.out.VDCMID, inE.VDCMID}] = true
			}
		}
		pending = append(pending, ic)
	}

	// Phase 2: apply the evidence rules (docs/DESIGN_PATH_PAIR_ROBUST.md section 5), then resolve.
	var links []Link
	for _, ic := range pending {
		inE := ic.inE
		in.tr = ic.tr
		if len(ic.order) == 0 {
			ic.tr.finish(nil, "none")
			continue
		}
		sort.Strings(ic.order)
		if originOnlyInput(inE) {
			// A TS file (or a tuner) has no upstream among the monitored devices: the channel ID that its programme shares with
			// the chain it starts is the label of the chain, not a wire into the file (an internal note that is not part of this repository).
			for _, id := range ic.order {
				in.tr.fate(ic.byOut[id].out, FateOriginInput)
			}
			ic.tr.finish(nil, "origin")
			continue
		}
		cands := make([]*cand, 0, len(ic.order))
		for _, id := range ic.order {
			c := ic.byOut[id]
			if fate := in.labelFate(inE, c, labelPairs, wirePairs); fate != "" {
				in.tr.fate(c.out, fate)
				continue
			}
			cands = append(cands, c)
		}
		if len(cands) == 0 {
			ic.tr.finish(nil, "dropped")
			continue
		}
		got, resolution := resolveInput(in, inE, res.Eff, cands)
		ic.tr.finish(got, resolution)
		ic.kept, ic.links = cands, got
	}
	// Phase 3: a label never closes a loop (FateLabelLoop). The inputs it takes a link from are resolved again without it.
	var resolved []Link
	for _, ic := range pending {
		resolved = append(resolved, ic.links...)
	}
	loops := in.labelLoops(ents, resolved)
	for _, ic := range pending {
		if drop := loops(ic.inE, ic.kept); len(drop) > 0 {
			in.tr = ic.tr
			var keep []*cand
			for _, c := range ic.kept {
				if drop[c.out.ID] {
					ic.tr.fate(c.out, FateLabelLoop)
				} else {
					keep = append(keep, c)
				}
			}
			ic.links = nil
			if len(keep) == 0 {
				ic.tr.finish(nil, "dropped")
			} else {
				got, resolution := resolveInput(in, ic.inE, res.Eff, keep)
				ic.tr.finish(got, resolution)
				ic.links = got
			}
		}
		links = append(links, ic.links...)
	}
	in.traceRes = &res
	links = in.dropGroupWires(links, ents, res.Eff, forms)
	links = in.markSharedAddresses(links, res.Eff)
	sort.Slice(links, func(i, j int) bool {
		if links[i].To != links[j].To {
			return links[i].To < links[j].To
		}
		return links[i].From < links[j].From
	})
	res.Links = links
	return res
}

func isChannel(k EKey) bool { return k.Type == string(vdcm.KeyChannelID) }

// isOutEndpoint and isInEndpoint say which entities connect a vDCM to the
// network: an output TS (also loop-through) or packager on the sending side, a
// source on the receiving side. Services inside them carry channel and
// service-identity keys but are not wired to anything.
func isOutEndpoint(k vdcm.Kind) bool {
	return k == vdcm.KindOutputTS || k == vdcm.KindOutputLTTS || k == vdcm.KindPackager
}

func isInEndpoint(k vdcm.Kind) bool { return k == vdcm.KindSource }

// resolveInput applies the sender address, scores the candidates of one input
// and decides their status (docs/ARCHITECTURE.md §7.3 steps 2 and 3).
func resolveInput(in LinkInput, inE *Entity, eff map[string][]EKey, cands []*cand) ([]Link, string) {
	// A channel ID is a label; a protocol key is the wiring. When some
	// candidate is backed by a protocol key, label-only candidates are the
	// non-adjacent hops of a chain that carries one channel ID end to end.
	protocolBacked := false
	for _, c := range cands {
		for _, e := range c.ev {
			if !isChannel(e.ek) {
				protocolBacked = true
			}
		}
	}
	var kept []*cand
	for _, c := range cands {
		labelOnly := true
		for _, e := range c.ev {
			if !isChannel(e.ek) {
				labelOnly = false
			}
		}
		if labelOnly && protocolBacked {
			in.tr.fate(c.out, "label_only")
			continue
		}
		kept = append(kept, c)
	}
	cands = kept

	// Sender address: the input names who sends (udp keys).
	var named []string
	for _, c := range cands {
		for _, e := range c.ev {
			if e.ek.Type == string(vdcm.KeyUDP) {
				named = append(named, splitSenders(e.ek.Attrs["sender"])...)
			}
		}
	}
	named = canonAddrs(named)
	anyMatch := false
	if len(named) > 0 && allOwn(named, in.deviceAddrs[inE.VDCMID]) {
		// The input names its own device as the sender: it takes back what the
		// same device sends (a loopback), so no other device feeds it.
		if in.tr != nil {
			in.tr.t.Named = named
		}
		for _, c := range cands {
			in.tr.fate(c.out, "loopback")
		}
		return nil, "loopback"
	}
	if in.tr != nil {
		in.tr.t.Named = named
	}
	if len(named) > 0 {
		for _, c := range cands {
			c.sender = SenderInfo{Named: named}
			udp := false
			for _, e := range c.ev {
				if e.ek.Type != string(vdcm.KeyUDP) {
					continue
				}
				udp = true
				outSender := canonAddr(e.ok.Attrs["sender"])
				if outSender == "" {
					outSender = canonAddr(c.out.attr("sender"))
				}
				if outSender != "" && contains(named, outSender) {
					c.sender.State, c.sender.Address = "output", outSender
					break
				}
				for _, a := range c.dev.Addrs {
					if contains(named, a) {
						c.sender.State, c.sender.Address = "device", a
						break
					}
				}
				if c.sender.State != "" {
					break
				}
			}
			switch {
			case !udp:
				c.sender = SenderInfo{} // not a udp match: the sender does not apply
			case c.sender.State == "":
				c.sender.State = "mismatch"
			default:
				anyMatch = true
			}
		}
		if anyMatch { // candidates that name a different sender are discarded
			var keep []*cand
			for _, c := range cands {
				if c.sender.State != "mismatch" {
					keep = append(keep, c)
				} else {
					in.tr.fate(c.out, "sender_other")
				}
			}
			cands = keep
		}
	}

	type scored struct {
		c     *cand
		link  Link
		group string
	}
	var sc []scored
	for _, c := range cands {
		l := scoreCandidate(in, inE, eff, c)
		if l.Confidence < minConfidence {
			in.tr.fate(c.out, "below_min_confidence")
			continue
		}
		sc = append(sc, scored{c, l, c.dev.group()})
	}
	if len(sc) == 0 {
		return nil, "dropped"
	}

	// A pinned candidate decides: devices of its HA group stay as legs, the
	// others are dropped.
	pinnedGroups := map[string]bool{}
	for _, s := range sc {
		if d, ok := in.Decisions[Pair{s.link.From, s.link.To}]; ok && d.Status == StatusPinned {
			pinnedGroups[s.group] = true
		}
	}
	if len(pinnedGroups) > 0 {
		var keep []scored
		for _, s := range sc {
			if pinnedGroups[s.group] {
				keep = append(keep, s)
			} else {
				in.tr.fateOf(s.link.From, "other_group")
			}
		}
		sc = keep
	}

	groups := map[string]bool{}
	devices := map[string]bool{}
	for _, s := range sc {
		groups[s.group] = true
		devices[s.c.dev.ID] = true
	}
	var out []Link
	resolution := "ambiguous"
	switch {
	case len(groups) == 1:
		res := "single"
		if len(devices) > 1 {
			res = "legs"
		}
		resolution = res
		for _, s := range sc {
			l := s.link
			l.Status = StatusAuto
			l.Explanation.Resolution, l.Explanation.Candidates = res, len(devices)
			if d, ok := in.Decisions[Pair{l.From, l.To}]; ok && d.Status == StatusPinned {
				l.Status, l.Explanation.Resolution = StatusPinned, "pinned"
				resolution = "pinned"
			}
			out = append(out, l)
		}
	default:
		best := 0
		for i, s := range sc {
			b := sc[best]
			if s.link.Confidence > b.link.Confidence ||
				(s.link.Confidence == b.link.Confidence && s.link.From < b.link.From) {
				best = i
			}
		}
		for i, s := range sc {
			l := s.link
			l.Status = StatusAmbiguous
			l.Explanation.Resolution, l.Explanation.Candidates = "ambiguous", len(groups)
			l.Explanation.Provisional = i == best
			l.Explanation.Notes = appendNote(l.Explanation.Notes, "group_only")
			out = append(out, l)
		}
	}
	return out, resolution
}

// allOwn reports whether every address is one of the device's own.
func allOwn(addrs, own []string) bool {
	for _, a := range addrs {
		if !contains(own, a) {
			return false
		}
	}
	return len(addrs) > 0
}

func appendNote(notes []string, n string) []string {
	if contains(notes, n) {
		return notes
	}
	notes = append(notes, n)
	sort.Strings(notes)
	return notes
}

// scoreCandidate computes the confidence of one candidate.
func scoreCandidate(in LinkInput, inE *Entity, eff map[string][]EKey, c *cand) Link {
	// One evidence per key type: the strongest.
	best := map[string]Evidence{}
	prio := map[string]int{}
	for _, e := range c.ev {
		conf := e.ek.Confidence
		if e.ok.Confidence < conf {
			conf = e.ok.Confidence // a weak key on either side makes the match weak
		}
		cur, ok := best[e.ek.Type]
		if !ok || conf > cur.Confidence || (conf == cur.Confidence && e.ek.Value < cur.Key) {
			best[e.ek.Type] = Evidence{Rule: e.ek.Type, Key: e.ek.Value, Confidence: conf, Via: e.via}
			prio[e.ek.Type] = e.ek.Priority
		}
	}
	types := make([]string, 0, len(best))
	for t := range best {
		types = append(types, t)
	}
	sort.Slice(types, func(i, j int) bool {
		if prio[types[i]] != prio[types[j]] {
			return prio[types[i]] < prio[types[j]]
		}
		return types[i] < types[j]
	})
	l := Link{From: c.out.ID, To: inE.ID}
	var adj []Adjustment
	for _, t := range types {
		l.Explanation.Evidence = append(l.Explanation.Evidence, best[t])
	}
	strongest := l.Explanation.Evidence[0]
	for _, ev := range l.Explanation.Evidence {
		if ev.Confidence > strongest.Confidence {
			strongest = ev
		}
	}
	l.Rule = strongest.Rule
	score := strongest.Confidence
	adj = append(adj, Adjustment{"base " + strongest.Rule, score})
	if strongest.Confidence < 0.80 {
		l.Explanation.Notes = appendNote(l.Explanation.Notes, "weak_key")
	}
	if len(types) == 1 && types[0] == string(vdcm.KeyChannelID) {
		l.Explanation.Notes = appendNote(l.Explanation.Notes, "label_only")
	}
	if n := len(types) - 1; n > 0 { // a lower-priority key that agrees raises confidence
		score += float64(n) * agreeBonus
		adj = append(adj, Adjustment{"agreeing keys", float64(n) * agreeBonus})
	}
	if c.sender.State != "" {
		l.Explanation.Sender = &SenderInfo{Named: c.sender.Named, State: c.sender.State, Address: c.sender.Address}
		switch c.sender.State {
		case "output", "device":
			score += senderBonus
			adj = append(adj, Adjustment{"sender address matches (" + c.sender.State + ")", senderBonus})
		case "mismatch":
			score -= mismatchPenalty
			adj = append(adj, Adjustment{"named sender owned by no candidate", -mismatchPenalty})
			l.Explanation.Notes = appendNote(l.Explanation.Notes, "sender_mismatch")
		}
	}
	// ts_ident and service IDs only confirm.
	if sameTSIdent(inE, c.out) {
		score += agreeBonus
		adj = append(adj, Adjustment{"ts_ident agrees", agreeBonus})
	}
	if sameSIDs(in.SIDs[inE.ID], in.SIDs[c.out.ID]) {
		score += agreeBonus
		adj = append(adj, Adjustment{"service IDs agree", agreeBonus})
	}
	// A higher-priority key present on both sides that disagrees.
	if chan1, chan2 := channelSet(eff[inE.ID], DirIn), channelSet(eff[c.out.ID], DirOut); len(chan1) > 0 && len(chan2) > 0 &&
		!intersects(chan1, chan2) && strongest.Rule != string(vdcm.KeyChannelID) {
		score -= conflictPenalty
		adj = append(adj, Adjustment{"channel IDs differ", -conflictPenalty})
		l.Explanation.Notes = appendNote(l.Explanation.Notes, "channel_conflict")
	}
	if score > maxConfidence {
		score = maxConfidence
	}
	l.Confidence = round2(score)
	l.Explanation.Adjustments = adj
	return l
}

func sameTSIdent(a, b *Entity) bool {
	av := map[string]bool{}
	for _, k := range a.Keys {
		if k.Type == string(vdcm.KeyTSIdent) {
			av[k.Value] = true
		}
	}
	for _, k := range b.Keys {
		if k.Type == string(vdcm.KeyTSIdent) && av[k.Value] {
			return true
		}
	}
	return false
}

func sameSIDs(a, b []int) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	x := append([]int(nil), a...)
	y := append([]int(nil), b...)
	sort.Ints(x)
	sort.Ints(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// channelSet lists the channel IDs of one side, without the "#sid" scope.
func channelSet(keys []EKey, dir string) map[string]bool {
	out := map[string]bool{}
	for _, k := range keys {
		if isChannel(k) && k.Direction == dir {
			v, _, _ := strings.Cut(k.Value, "#")
			out[v] = true
		}
	}
	return out
}

func intersects(a, b map[string]bool) bool {
	for k := range a {
		if b[k] {
			return true
		}
	}
	return false
}

// SIDsOf lists, for every source and output TS, the service IDs of the
// services inside it, from the contains edges.
func SIDsOf(ents []Entity, edges []Edge) map[string][]int {
	byID := make(map[string]*Entity, len(ents))
	for i := range ents {
		byID[ents[i].ID] = &ents[i]
	}
	out := map[string][]int{}
	for _, e := range edges {
		if e.Kind != vdcm.EdgeContains {
			continue
		}
		p, c := byID[e.From], byID[e.To]
		if p == nil || c == nil {
			continue
		}
		switch {
		case p.Kind == vdcm.KindSource && c.Kind == vdcm.KindInputService:
			if s := c.intAttr("serviceId"); s > 0 {
				out[p.ID] = append(out[p.ID], s)
			}
		case p.Kind == vdcm.KindOutputTS && c.Kind == vdcm.KindOutputService:
			if s := c.intAttr("sid"); s > 0 {
				out[p.ID] = append(out[p.ID], s)
			}
		}
	}
	return out
}

// OutputKeys returns, for every device, the set of its output keys (type and
// value) that take part in chaining. HA suggestions compare these sets. A
// listener key holds the device's own address and can never be shared by a
// twin, so it is left out.
func OutputKeys(ents []Entity, rules *RuleSet) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, e := range ents {
		for _, k := range rules.Effective(e) {
			if k.Direction != DirOut || k.Use == UseTwin || isChannel(k) || k.Attrs["mode"] == "listener" || !isOutEndpoint(e.Kind) {
				continue
			}
			if out[e.VDCMID] == nil {
				out[e.VDCMID] = map[string]bool{}
			}
			out[e.VDCMID][k.Type+"|"+k.Value] = true
		}
	}
	return out
}

func itoa(i int) string { return strconv.Itoa(i) }

// originOnlyInput reports whether the input can only be fed from outside the monitored devices: a TS file or a tuner
// (vdcm.OriginOnlySource). Such an input never gets a link.
func originOnlyInput(e *Entity) bool {
	return e.Kind == vdcm.KindSource && vdcm.OriginOnlySource(e.Protocol, e.attr("inputType"))
}

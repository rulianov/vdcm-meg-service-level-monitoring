package correlation

import (
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// The name twin (docs/ARCHITECTURE.md §7.3 step 5, owner's decision: "join services by name and same input, only if it
// is a pair, active/active or active/inactive (standby)").
//
// Two services of the two devices of one HA group are twins when BOTH hold:
//
//  1. the same name: the folded (trimmed, case-insensitive) names of the delivery and processing services of the two
//     segments are the same set (output services, decode outputs and processing services);
//  2. the same input: every carrying input service of the one has a counterpart on the other with the same input
//     service name, the same input protocol, the same configured input address key and, when both have one, the same
//     service ID. The address key is what the input is configured for, not what it is called: a multicast group and
//     port (UDP), the local port of a listener (SRT, RIST: both devices listen on :10000), the remote host and port
//     of a caller; for the other protocols the stored stream keys (Zixi, RTMP, HTTP, ABR URL).
//
// The group must be of type pair (Device.HAType; either mode, never a pool, never a device outside a group) and have
// exactly two devices. The rule is conservative:
//
//   - it joins only when the name is unique on each of the two devices: two services of the same name on one device
//     (whatever their inputs) are "ambiguous", nothing is joined and Explain says so;
//   - it never joins two services of the same device;
//   - the other twin keys win: a pair that sync_id, channel_id or the input key and service ID already join stays as it
//     is, a service that one of them has joined to another service is not joined again by name, and a sync_id or
//     channel_id that the two services hold and that do not agree drops the name twin (the keys are an explicit verdict,
//     the name is a guess).
//
// A joined pair is a twin edge like the others: one service with a pair stage, the oldest stored service keeping its id
// (Reconcile), the tags carried over (service.CarryTags), a split when the group goes away or the names diverge.

// weightNameTwin is below the weight of the other twin keys: in an oversized component the name twin is the first
// to break.
const weightNameTwin = 0.85

// twinInput is one carrying input service of a segment, as the name twin compares it.
type twinInput struct {
	Name     string // input service name, folded
	Protocol string // input protocol, upper case
	Address  string // configured address key, e.g. "listener :10000", "233.1.1.1:5000", "caller 10.1.1.1:9000"
	SID      int    // service ID, 0 when the input service has none
}

func (a twinInput) compatible(b twinInput) bool {
	return a.Name == b.Name && a.Protocol == b.Protocol && a.Address == b.Address && (a.SID == 0 || b.SID == 0 || a.SID == b.SID)
}

// nameFacts is what the name twin knows about one segment.
type nameFacts struct {
	names  string // the folded names of the delivery and processing services, sorted, joined by " | "; "" = none
	inputs []twinInput
	why    string // why the inputs cannot be compared; "" when they can
	// sync and chans are the sync_id and channel_id keys of the members, as twinEdges reads them.
	sync, chans map[string]bool
}

// pairInfo is a group the name twin works in.
type pairInfo struct {
	id, name, mode string
	devs           [2]string // sorted device IDs
}

// twinVerdict is what the name twin decided for one segment of a pair device.
type twinVerdict struct {
	// Result: "twin" (joined, or already joined by another key), "ambiguous", "no_match" (the name is unique on both
	// devices but the inputs differ), "dropped" (a stronger key says otherwise), "none" (no service of this name on the
	// other device).
	Result  string
	Partner int // the segment of the other device for "twin", "no_match" and "dropped"; -1 otherwise
	Reason  string
	Notes   []string
	Pair    *pairInfo
}

// nameTwinResult is the outcome of nameTwins.
type nameTwinResult struct {
	Edges   []sedge
	verdict map[int]twinVerdict
	facts   []nameFacts
}

// nameTwins finds the name twins among the segments of the pair groups. existing are the twin edges the other keys
// found (twinEdges), which win.
func nameTwins(in ServiceInput, segs []*segment, byID map[string]*Entity, existing []sedge) nameTwinResult {
	res := nameTwinResult{verdict: map[int]twinVerdict{}}
	devsOf := map[string][]string{}
	pairs := map[string]*pairInfo{}
	for _, d := range in.Devices {
		if d.HAGroup == "" || d.HAType != HAPair {
			continue
		}
		devsOf[d.HAGroup] = append(devsOf[d.HAGroup], d.ID)
		if pairs[d.HAGroup] == nil {
			pairs[d.HAGroup] = &pairInfo{id: d.HAGroup, name: d.HAName, mode: d.HAMode}
		}
		if p := pairs[d.HAGroup]; p.name == "" {
			p.name = d.HAName
		}
	}
	var gids []string
	for g, ds := range devsOf {
		if len(ds) == 2 {
			sort.Strings(ds)
			copy(pairs[g].devs[:], ds)
			if pairs[g].name == "" {
				pairs[g].name = g
			}
			if pairs[g].mode == "" {
				pairs[g].mode = HAModeActiveStandby
			}
			gids = append(gids, g)
		}
	}
	if len(gids) == 0 {
		return res
	}
	sort.Strings(gids)
	onPair := map[string]bool{}
	for _, g := range gids {
		for _, d := range pairs[g].devs {
			onPair[d] = true
		}
	}
	srcIdx := map[string]*Entity{}
	for i := range in.Entities {
		if e := &in.Entities[i]; e.Kind == vdcm.KindSource && onPair[e.VDCMID] {
			srcIdx[e.VDCMID+"\x00"+e.NativeID] = e
		}
	}
	res.facts = make([]nameFacts, len(segs))
	segsOn := map[string][]int{}
	for i, s := range segs {
		if !onPair[s.vdcmID] {
			continue
		}
		res.facts[i] = factsOf(in, s, byID, srcIdx)
		segsOn[s.vdcmID] = append(segsOn[s.vdcmID], i)
	}
	// A join that a stored service already holds is sticky: a transient reason the criterion fails (an ambiguous name while a
	// clone service exists, an input that cannot be read for a cycle) keeps it, so that one flap does not cost a created and a
	// retired row; a real divergence (another name, another input) still splits it (an internal note that is not part of this repository S3).
	heldBy := map[string]map[int]bool{} // entity -> stored services (by index) that hold it
	for j, st := range in.Stored {
		for id := range st.Members {
			if heldBy[id] == nil {
				heldBy[id] = map[int]bool{}
			}
			heldBy[id][j] = true
		}
	}
	storedPair := func(a, b int) bool {
		for id := range segs[a].members {
			for j := range heldBy[id] {
				for id2 := range segs[b].members {
					if heldBy[id2][j] {
						return true
					}
				}
			}
		}
		return false
	}
	partners := map[int]map[int]bool{} // segments an existing twin edge joins
	for _, e := range existing {
		if e.kind != "twin" && e.kind != "override" {
			continue
		}
		for _, p := range [][2]int{{e.a, e.b}, {e.b, e.a}} {
			if partners[p[0]] == nil {
				partners[p[0]] = map[int]bool{}
			}
			partners[p[0]][p[1]] = true
		}
	}

	for _, g := range gids {
		p := pairs[g]
		byName := func(dev string) map[string][]int {
			m := map[string][]int{}
			for _, i := range segsOn[dev] {
				if n := res.facts[i].names; n != "" {
					m[n] = append(m[n], i)
				}
			}
			return m
		}
		na, nb := byName(p.devs[0]), byName(p.devs[1])
		names := map[string]bool{}
		for n := range na {
			names[n] = true
		}
		for n := range nb {
			names[n] = true
		}
		for _, n := range sortedKeys(names) {
			as, bs := na[n], nb[n]
			set := func(v twinVerdict, list ...[]int) {
				v.Pair = p
				for _, l := range list {
					for _, i := range l {
						res.verdict[i] = v
					}
				}
			}
			switch {
			case len(as) == 0 || len(bs) == 0:
				set(twinVerdict{Result: "none", Partner: -1, Reason: "no service of this name on the other device of the pair"}, as, bs)
			case (len(as) > 1 || len(bs) > 1) && stickyPair(as, bs, storedPair, res.facts) >= 0:
				k := stickyPair(as, bs, storedPair, res.facts)
				a, b := as[k/len(bs)], bs[k%len(bs)]
				v := twinVerdict{Result: "twin", Reason: "kept: a stored service already holds both, and the name is ambiguous this run", Notes: []string{"ambiguous"}}
				va, vb := v, v
				va.Partner, vb.Partner = b, a
				va.Pair, vb.Pair = p, p
				if !partners[a][b] {
					res.Edges = append(res.Edges, sedge{a: a, b: b, weight: weightNameTwin, kind: "twin"})
				}
				res.verdict[a], res.verdict[b] = va, vb
				for _, i := range as {
					if i != a {
						res.verdict[i] = twinVerdict{Result: "ambiguous", Partner: -1, Notes: []string{"ambiguous"}, Pair: p, Reason: "another service of this name is the one the stored join holds"}
					}
				}
				for _, i := range bs {
					if i != b {
						res.verdict[i] = twinVerdict{Result: "ambiguous", Partner: -1, Notes: []string{"ambiguous"}, Pair: p, Reason: "another service of this name is the one the stored join holds"}
					}
				}
			case len(as) > 1 || len(bs) > 1:
				set(twinVerdict{Result: "ambiguous", Partner: -1, Notes: []string{"ambiguous"},
					Reason: itoa(len(as)) + " service(s) of this name on one device and " + itoa(len(bs)) + " on the other: the name does not say which is the twin"}, as, bs)
			default:
				a, b := as[0], bs[0]
				v := decideTwin(res.facts, partners, a, b)
				if v.Result == "no_match" && (res.facts[a].why != "" || res.facts[b].why != "") && storedPair(a, b) {
					v = twinVerdict{Result: "twin", Reason: "kept: a stored service already holds both, and the input cannot be read this run (" + v.Reason + ")"}
				}
				va, vb := v, v
				va.Partner, vb.Partner = b, a
				va.Pair, vb.Pair = p, p
				if v.Result == "twin" && !partners[a][b] {
					res.Edges = append(res.Edges, sedge{a: a, b: b, weight: weightNameTwin, kind: "twin"})
				}
				res.verdict[a], res.verdict[b] = va, vb
			}
		}
	}
	sort.SliceStable(res.Edges, func(i, j int) bool {
		if res.Edges[i].a != res.Edges[j].a {
			return res.Edges[i].a < res.Edges[j].a
		}
		return res.Edges[i].b < res.Edges[j].b
	})
	return res
}

// stickyPair returns the index (i*len(bs)+j) of the only pair of as x bs that a stored service already holds and whose inputs
// still agree or cannot be read; -1 when there is none or more than one.
func stickyPair(as, bs []int, held func(a, b int) bool, fs []nameFacts) int {
	found := -1
	for i, a := range as {
		for j, b := range bs {
			if !held(a, b) {
				continue
			}
			if fs[a].why == "" && fs[b].why == "" && !inputsMatch(fs[a].inputs, fs[b].inputs) {
				continue // the inputs really differ: not the same service any more
			}
			if found >= 0 {
				return -1
			}
			found = i*len(bs) + j
		}
	}
	return found
}

// decideTwin decides a pair of segments that are the only ones of their name on their devices.
func decideTwin(fs []nameFacts, partners map[int]map[int]bool, a, b int) twinVerdict {
	fa, fb := fs[a], fs[b]
	switch {
	case partners[a][b]:
		return twinVerdict{Result: "twin", Reason: "also joined by sync_id, channel_id, the input key and service ID, or an operator override"}
	case fa.why != "" || fb.why != "":
		why := fa.why
		if why == "" {
			why = fb.why
		}
		return twinVerdict{Result: "no_match", Reason: "the inputs cannot be compared: " + why}
	case !inputsMatch(fa.inputs, fb.inputs):
		return twinVerdict{Result: "no_match", Reason: "same name, but the input differs (input service name, protocol, address or service ID)"}
	}
	for _, x := range [][2]int{{a, b}, {b, a}} {
		for o := range partners[x[0]] {
			if o != x[1] {
				return twinVerdict{Result: "dropped", Reason: "another twin key or an operator override already joins one of the two services to a different service; they win"}
			}
		}
	}
	if len(fa.sync) > 0 && len(fb.sync) > 0 && !shares(fa.sync, fb.sync, nil) {
		return twinVerdict{Result: "dropped", Reason: "the two services carry different sync_id values; the keys win"}
	}
	if len(fa.chans) > 0 && len(fb.chans) > 0 && !shares(fa.chans, fb.chans, nil) {
		return twinVerdict{Result: "dropped", Reason: "the two services carry different channel_id values; the keys win"}
	}
	return twinVerdict{Result: "twin"}
}

// inputsMatch reports whether every input of a has its own counterpart in b and the other way round.
func inputsMatch(a, b []twinInput) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	used := make([]bool, len(b))
	for _, x := range a {
		found := false
		for j, y := range b {
			if !used[j] && x.compatible(y) {
				used[j], found = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// factsOf reads the names, the inputs and the sync and channel keys of a segment.
func factsOf(in ServiceInput, s *segment, byID map[string]*Entity, srcIdx map[string]*Entity) nameFacts {
	f := nameFacts{sync: map[string]bool{}, chans: map[string]bool{}}
	names := map[string]bool{}
	ids := make([]string, 0, len(s.members))
	for id := range s.members {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		e := byID[id]
		if e == nil {
			continue
		}
		for _, k := range in.Eff[id] {
			switch k.Type {
			case string(vdcm.KeySyncID):
				f.sync[k.Value] = true
			case string(vdcm.KeyChannelID):
				v, _, _ := strings.Cut(k.Value, "#")
				f.chans[v] = true
			}
		}
		role := s.members[id]
		if role == service.RoleLeg || role == service.RoleReceiver {
			continue // a standby leg or a receive-only input is not what the service carries
		}
		switch e.Kind {
		case vdcm.KindOutputService, vdcm.KindDecodeOutput, vdcm.KindProcessingService:
			if n := service.FoldName(e.Name); n != "" {
				names[n] = true
			}
		case vdcm.KindInputService:
			ti := twinInput{Name: service.FoldName(e.Name), SID: e.intAttr("serviceId")}
			src := srcIdx[s.vdcmID+"\x00"+e.attr("sourceId")]
			switch {
			case src == nil:
				f.why = "input service " + e.Name + " has no known source"
			case ti.Name == "":
				f.why = "an input service has no name"
			default:
				ti.Protocol, ti.Address = inputProtocol(src), inputAddress(src, in.Eff[src.ID])
				if ti.Address == "" {
					f.why = "the input address of " + src.Name + " is not configured"
				}
			}
			f.inputs = append(f.inputs, ti)
		}
	}
	f.names = strings.Join(sortedKeys(names), " | ")
	if len(f.inputs) == 0 && f.why == "" {
		f.why = "the service has no input service"
	}
	sort.Slice(f.inputs, func(i, j int) bool {
		a, b := f.inputs[i], f.inputs[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Address != b.Address {
			return a.Address < b.Address
		}
		return a.SID < b.SID
	})
	return f
}

// inputProtocol is the protocol of a source, upper case.
func inputProtocol(src *Entity) string {
	p := strings.ToUpper(strings.TrimSpace(src.Protocol))
	if p == "" {
		p = strings.ToUpper(strings.TrimSpace(src.attr("protocol")))
	}
	return p
}

// inputAddress is the configured address key of a source ("" when it has none to compare): the group and port of a
// UDP input (":port" when unicast), the local reception port of an SRT or RIST listener, the remote host and port of a
// caller, and for every other protocol the stored stream keys.
func inputAddress(src *Entity, eff []EKey) string {
	switch p := inputProtocol(src); p {
	case "SRT", "RIST":
		if m := strings.ToLower(strings.TrimSpace(src.attr("mode"))); m == "" || m == "listener" {
			if port := src.intAttr("receptionPort"); port > 0 {
				return "listener :" + itoa(port) + streamIDOf(src)
			}
			return ""
		}
		host, port := canonAddr(src.attr("sourceIp")), src.intAttr("sourceUdp")
		if host == "" || port <= 0 {
			return ""
		}
		return "caller " + host + ":" + itoa(port) + streamIDOf(src)
	case "UDP":
		port := src.intAttr("targetUdp")
		if port <= 0 {
			return ""
		}
		addr := "unicast :" + itoa(port)
		if ip := strings.TrimSpace(src.attr("targetIp")); ip != "" && ip != "0.0.0.0" {
			addr = canonAddr(ip) + ":" + itoa(port)
		}
		return addr + senderOf(src)
	}
	set := map[string]bool{}
	for _, k := range eff {
		if k.Direction != DirIn {
			continue
		}
		switch k.Type {
		case string(vdcm.KeyZixi), string(vdcm.KeyRTMP), string(vdcm.KeyHTTPTS), string(vdcm.KeyABRURL):
			set[k.Value] = true
		}
	}
	return strings.Join(sortedKeys(set), ",")
}

// streamIDOf is " stream <id>" for an SRT or RIST input that names a stream ID, "" otherwise: one server can serve several
// channels on one port, told apart by the stream ID alone (an internal note that is not part of this repository S1).
func streamIDOf(src *Entity) string {
	if id := strings.TrimSpace(src.attr("streamId")); id != "" {
		return " stream " + id
	}
	return ""
}

// senderOf is " from <addresses>" for a UDP input that names its sender (an SSM source filter), "" otherwise: the same group and
// port from another sender is another stream.
func senderOf(src *Entity) string {
	var l []string
	for _, k := range []string{"sender", "sourceIp"} {
		l = append(l, splitSenders(src.attr(k))...)
	}
	if l = canonAddrs(l); len(l) > 0 {
		return " from " + strings.Join(l, ",")
	}
	return ""
}

// ---- Explain ----------------------------------------------------------------------------------------------------

// TwinKeys is what the name twin compared on one side.
type TwinKeys struct {
	Device string      `json:"device"`
	Name   string      `json:"name"` // the folded service name(s)
	Inputs []TwinInput `json:"inputs"`
}

// TwinInput is one input of a service as the name twin compares it.
type TwinInput struct {
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
	Address   string `json:"address"`
	ServiceID int    `json:"serviceId,omitempty"`
}

// TwinStep says what the name twin did with the service that holds an input (GET /correlation/explain, "twins").
type TwinStep struct {
	// Method is always "name_and_input".
	Method string `json:"method"`
	// Result: "twin" (joined), "ambiguous", "no_match", "dropped" or "none".
	Result string `json:"result"`
	// Group is the HA pair, with its mode.
	Group string `json:"group"`
	Mode  string `json:"mode"`
	// Keys are the keys compared on the input's device; Partner those of the other device (nil when no single
	// service was compared).
	Keys    TwinKeys  `json:"keys"`
	Partner *TwinKeys `json:"partner,omitempty"`
	// Notes holds "ambiguous" when the name does not say which service is the twin.
	Notes  []string `json:"notes,omitempty"`
	Reason string   `json:"reason,omitempty"`
}

func (f nameFacts) keys(dev string) TwinKeys {
	k := TwinKeys{Device: dev, Name: f.names, Inputs: []TwinInput{}}
	for _, i := range f.inputs {
		k.Inputs = append(k.Inputs, TwinInput{Name: i.Name, Protocol: i.Protocol, Address: RedactAddress(i.Address), ServiceID: i.SID}) // the compared address holds the stream ID: never rendered raw
	}
	return k
}

// step renders the verdict of segment i; ok is false when the name twin did not look at it.
func (r nameTwinResult) step(i int, segs []*segment, devName func(string) string) (TwinStep, bool) {
	v, ok := r.verdict[i]
	if !ok || v.Pair == nil {
		return TwinStep{}, false
	}
	st := TwinStep{Method: "name_and_input", Result: v.Result, Group: v.Pair.name, Mode: v.Pair.mode, Notes: v.Notes, Reason: v.Reason,
		Keys: r.facts[i].keys(devName(segs[i].vdcmID))}
	if v.Partner >= 0 && v.Partner < len(segs) {
		k := r.facts[v.Partner].keys(devName(segs[v.Partner].vdcmID))
		st.Partner = &k
	}
	return st, true
}

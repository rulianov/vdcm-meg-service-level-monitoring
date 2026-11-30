package correlation

import (
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/hostid"
)

// Host identity in the correlation (docs/DESIGN_PATH_PAIR_ROBUST.md sections 5 and 6): the match forms of a key, and the rules
// that decide what a label and what a wire between two devices of one HA group mean.

// HostDevices turns the devices of a snapshot into what the host table reads.
func HostDevices(devs []Device) []hostid.Device {
	out := make([]hostid.Device, 0, len(devs))
	for _, d := range devs {
		out = append(out, hostid.Device{ID: d.ID, Host: d.Host, Names: d.Aliases, Addrs: d.Addrs})
	}
	return out
}

// DeviceHosts derives what the host table needs of a device from its stored facts: the canonical registered host, the names it
// answers to (the display name and the device name, when they are full host names: a valid name with a dot; a plain label such as
// "Source" is a title, not a host), and its addresses (those of its interfaces and the registered host when that is an IP).
func DeviceHosts(mgmtHost, name, deviceName string, ifaceAddrs []string) (host string, aliases, addrs []string) {
	addrs = append([]string(nil), ifaceAddrs...)
	if h, ok := hostid.Canon(mgmtHost); ok {
		host = h.Text
		if h.IsIP() {
			addrs = append(addrs, h.Text)
		}
	} else {
		host = strings.ToLower(strings.TrimSpace(mgmtHost))
	}
	seen := map[string]bool{host: true}
	for _, n := range []string{name, deviceName} {
		if h, ok := hostid.Canon(n); ok && !h.IsIP() && !h.Local() && strings.Contains(h.Text, ".") && !seen[h.Text] {
			seen[h.Text] = true
			aliases = append(aliases, h.Text)
		}
	}
	sort.Strings(aliases)
	return host, aliases, canonAddrs(addrs)
}

// formsOf is keyForms unless the host identity is switched off, then the stored key alone.
func (in LinkInput) formsOf(k EKey, self string) []form {
	if in.NoHostForms {
		return []form{{id: formID(k.Type, k.Value)}}
	}
	return keyForms(in.Hosts, k, self)
}

// form is one way an effective key can meet a key of another entity: the id (type, NUL, value) it is indexed under and how it was
// derived ("" for the stored key itself).
//
// owners, when set, are the devices the host name belongs to: the form stands for an address of one of them, so a key of a device that
// merely has the same address (a private range used at two sites) is not a match.
type form struct {
	id, via string
	owners  []string
}

func ekID(k EKey) string { return k.Type + "\x00" + k.Value + "\x00" + k.Direction }

func formID(typ, value string) string { return typ + "\x00" + value }

// keyForms lists the forms a key is matched under, the stored one first:
//
//   - a key without a host (a channel, a stream key, an ident), or a host that is an IP literal: the key itself;
//   - a name that is a registered host or an alias of devices, or that DNS resolved: the key itself and one key per address
//     the name stands for (the caller of an SRT output that names the FQDN of a gateway meets the listener keys of its addresses);
//   - a loopback or unspecified host (localhost, 127.0.0.1): never a cross-device key; on an output it is the device itself
//     serving, so it stands for the device's own addresses (a downstream pull by address links), on an input it stands for nothing;
//   - port 0: nothing (no endpoint listens or calls on port 0).
//
// A name nobody knows and DNS does not answer keeps its own text only: it matches an equal text, never a guess.
func keyForms(t *hostid.Table, k EKey, self string) []form {
	own := form{id: formID(k.Type, k.Value)}
	p, ok := hostid.SplitKey(k.Type, k.Value, k.Attrs)
	if !ok {
		return []form{own}
	}
	if p.HasPort && p.PortNum == 0 {
		switch k.Type {
		case string(vdcm.KeyUDP), string(vdcm.KeySRT), string(vdcm.KeyRIST), string(vdcm.KeyZixi):
			return nil
		}
	}
	h, ok := hostid.Canon(p.Host)
	if !ok {
		return []form{own}
	}
	if h.Local() {
		if k.Direction != DirOut {
			return nil
		}
		return expand(t, k, p, h.Text, self, nil)
	}
	if h.IsIP() {
		if h.Text != p.Host { // the canonical text of the address is what keys are compared by
			own = form{id: formID(k.Type, p.Value(h.Text))}
		}
		return []form{own}
	}
	if h.Text != p.Host {
		own = form{id: formID(k.Type, p.Value(h.Text))}
	}
	return expand(t, k, p, h.Text, self, &own)
}

func expand(t *hostid.Table, k EKey, p hostid.KeyParts, host, self string, own *form) []form {
	var out []form
	if own != nil {
		out = append(out, *own)
	}
	seen := map[string]bool{}
	if own != nil {
		seen[own.id] = true
	}
	var owners []string
	if o := t.OwnerOf(host); o.Via != hostid.ViaDNS && o.Via != hostid.ViaIP {
		owners = o.Devices
	}
	for _, f := range t.Forms(host, self) {
		id := formID(k.Type, p.Value(f.Addr))
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, form{id: id, via: f.Via, owners: owners})
	}
	return out
}

func allSkipped(fs []form, skip map[string]bool) bool {
	for _, f := range fs {
		if !skip[f.id] {
			return false
		}
	}
	return len(fs) > 0
}

func joinVia(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "" || a == b:
		return a
	}
	return a + "; " + b
}

// ---- wire and label ----------------------------------------------------------------------------------------------------------

// ProtocolKey is protocolKey for the packages that read a stored link (internal/path).
func ProtocolKey(t string) bool { return protocolKey(t) }

// protocolKey reports whether a key type is a wire: an address, a group, a URL, a stream; as opposed to a label (channel_id and the
// keys a rule extracts from names) or a confirmation (ts_ident, svc_ident).
func protocolKey(t string) bool {
	switch vdcm.KeyType(t) {
	case vdcm.KeyUDP, vdcm.KeySRT, vdcm.KeyRIST, vdcm.KeyZixi, vdcm.KeyRTMP, vdcm.KeyHTTPTS, vdcm.KeyABRURL:
		return true
	}
	return false
}

// wire reports whether some evidence of the candidate is a protocol key.
func (c *cand) wire() bool {
	for _, e := range c.ev {
		if protocolKey(e.ek.Type) {
			return true
		}
	}
	return false
}

// strongWire is wire with a key that says where: a stream key by name, or a Zixi name without a broadcaster, is a label that
// happens to be a protocol key.
func (c *cand) strongWire() bool {
	for _, e := range c.ev {
		if protocolKey(e.ek.Type) && !weak(e.ek.Key) && !weak(e.ok.Key) {
			return true
		}
	}
	return false
}

func (in LinkInput) pinned(from, to string) bool {
	d, ok := in.Decisions[Pair{from, to}]
	return ok && d.Status == StatusPinned
}

func (in LinkInput) sameGroup(a, b string) bool {
	return in.groupOf[a] != "" && in.groupOf[a] == in.groupOf[b]
}

// Fates of a candidate that the evidence rules drop (Explain, docs/DESIGN_PATH_PAIR_ROBUST.md section 5).
const (
	FateSameGroupLabel   = "same_group_label"    // a label between the two devices of one HA group is twin evidence, not a chain
	FateLabelSymmetric   = "label_symmetric"     // the label matches both ways between the two devices: it names no direction
	FateSameGroupCycle   = "same_group_cycle"    // wires both ways between the two devices of one HA group
	FateSameGroupTwinKey = "same_group_twin_key" // the receiving twin sends the very key it would receive
	FateLabelReverse     = "label_reverse"       // only a label matches, while a wire matches the other way between the same two devices
	FateOriginInput      = "origin_input"        // the input is a TS file or a tuner: nothing can feed it from another device
	FateLabelLoop        = "label_loop"          // only a label matches, and the stream of the input already reaches the sender through wires
)

// labelFate decides whether a candidate that no protocol key backs is dropped. A pinned link is an operator's statement and stays.
func (in LinkInput) labelFate(inE *Entity, c *cand, labelPairs, wirePairs map[[2]string]bool) string {
	if c.wire() || in.pinned(c.out.ID, inE.ID) {
		return ""
	}
	if in.sameGroup(c.out.VDCMID, inE.VDCMID) {
		return FateSameGroupLabel
	}
	if wirePairs[[2]string{inE.VDCMID, c.out.VDCMID}] {
		return FateLabelReverse
	}
	if labelPairs[[2]string{inE.VDCMID, c.out.VDCMID}] {
		return FateLabelSymmetric
	}
	return ""
}

// dropGroupWires applies the rules for wires between the two devices of one HA group to the links that survived. A wire from one
// twin to the other is a relay and is kept (the picture then shows the chain honestly), unless
//
//   - the two devices are wired both ways (a loop of twins is not a relay), or
//   - the weak key of a stream name is all there is, or
//   - the receiving device sends the same key it would receive (twin outputs of one group and port that the twin also listens to).
//
// Pinned links stay. The caller's trace is told the fate of what is dropped.
func (in *LinkInput) dropGroupWires(links []Link, ents []*Entity, eff map[string][]EKey, forms map[*Entity]map[string][]form) []Link {
	byID := make(map[string]*Entity, len(ents))
	for _, e := range ents {
		byID[e.ID] = e
	}
	// Output keys of every device, by form id.
	outs := map[string]map[string]bool{} // device -> form id -> true
	for _, e := range ents {
		if !isOutEndpoint(e.Kind) {
			continue
		}
		for _, k := range eff[e.ID] {
			if k.Direction != DirOut || k.Use == UseTwin || !protocolKey(k.Type) {
				continue
			}
			for _, f := range forms[e][ekID(k)] {
				if outs[e.VDCMID] == nil {
					outs[e.VDCMID] = map[string]bool{}
				}
				outs[e.VDCMID][f.id] = true
			}
		}
	}
	type dev2 [2]string
	wired := map[dev2]bool{}
	for _, l := range links {
		o, i := byID[l.From], byID[l.To]
		if o != nil && i != nil && in.sameGroup(o.VDCMID, i.VDCMID) {
			wired[dev2{o.VDCMID, i.VDCMID}] = true
		}
	}
	var kept []Link
	for _, l := range links {
		o, i := byID[l.From], byID[l.To]
		if o == nil || i == nil || !in.sameGroup(o.VDCMID, i.VDCMID) || l.Status == StatusPinned {
			kept = append(kept, l)
			continue
		}
		fate := ""
		switch {
		case wired[dev2{i.VDCMID, o.VDCMID}]:
			fate = FateSameGroupCycle
		case in.sendsSameKey(l, i, eff, forms, outs):
			fate = FateSameGroupTwinKey
		}
		if fate != "" {
			in.traceDropped(l, fate)
			continue
		}
		l.Explanation.Notes = appendNote(l.Explanation.Notes, "group_internal")
		kept = append(kept, l)
	}
	return kept
}

// sendsSameKey reports whether the receiving device has an output with one of the keys the link was made of.
func (in LinkInput) sendsSameKey(l Link, recv *Entity, eff map[string][]EKey, forms map[*Entity]map[string][]form, outs map[string]map[string]bool) bool {
	mine := outs[recv.VDCMID]
	if len(mine) == 0 {
		return false
	}
	for _, ev := range l.Explanation.Evidence {
		if !protocolKey(ev.Rule) {
			continue
		}
		// Compare match forms, not the text of the evidence: a loop written with a name is a loop.
		for _, f := range in.formsOf(EKey{Key: Key{Type: ev.Rule, Value: ev.Key, Direction: DirIn}}, recv.VDCMID) {
			if mine[f.id] {
				return true
			}
		}
	}
	return false
}

func (in LinkInput) traceDropped(l Link, fate string) {
	if in.traceRes == nil || in.traceRes.Trace == nil || in.TraceInput != l.To {
		return
	}
	for i := range in.traceRes.Trace.Candidates {
		if c := &in.traceRes.Trace.Candidates[i]; c.Output == l.From {
			c.Fate, c.Confidence, c.Status = fate, 0, ""
		}
	}
}

// HostNames lists the host names (never IP literals) the snapshot talks about: the registered hosts and aliases of the devices, and
// the hosts of every key that has one. The engine hands them to the resolver, which looks them up in the background.
func HostNames(snap Snapshot) []string {
	var hosts []string
	for _, d := range snap.Devices {
		hosts = append(hosts, d.Host)
		hosts = append(hosts, d.Aliases...)
	}
	for _, e := range snap.Entities {
		for _, k := range e.Keys {
			if p, ok := hostid.SplitKey(k.Type, k.Value, k.Attrs); ok {
				hosts = append(hosts, p.Host)
			}
		}
	}
	return hostid.NamesIn(hosts)
}

// ownedBy reports whether a form restricted to owners may meet the device: no restriction, or the device is one of them.
func ownedBy(owners []string, dev string) bool {
	if len(owners) == 0 {
		return true
	}
	for _, o := range owners {
		if o == dev {
			return true
		}
	}
	return false
}

// markSharedAddresses makes ambiguous the links of one output to the same unicast address and port on devices of different HA groups
// (a private range used at two sites, both with a listener there): a caller can reach only one of them and nothing in the keys says
// which, so the review queue decides, as for any other ambiguity. An address that a second device owns without a listener on that port
// is no candidate and changes nothing (the engine made one link before, and still does). Two devices of one group with the same
// address are legs, as always. A link that a name matched (the evidence has a via) is exact and stays.
func (in LinkInput) markSharedAddresses(links []Link, eff map[string][]EKey) []Link {
	type slot struct{ from, key string }
	groupsOf := map[slot]map[string]bool{}
	which := make([]slot, len(links))
	ok := make([]bool, len(links))
	for i, l := range links {
		if l.Status != StatusAuto {
			continue
		}
		for _, ev := range l.Explanation.Evidence {
			if !protocolKey(ev.Rule) || ev.Via != "" {
				continue
			}
			if !listensAt(eff[l.To], ev) {
				continue // several callers of one listener are no ambiguity: the address is the sender's, not the receiver's
			}
			p, parsed := hostid.SplitKey(ev.Rule, ev.Key, nil)
			if !parsed {
				continue
			}
			h, parsed := hostid.Canon(p.Host)
			if !parsed || !h.IsIP() || h.Multicast {
				continue
			}
			sl := slot{l.From, ev.Rule + "\x00" + ev.Key}
			if groupsOf[sl] == nil {
				groupsOf[sl] = map[string]bool{}
			}
			groupsOf[sl][in.groupKeyOfEntity(l.To)] = true
			which[i], ok[i] = sl, true
			break
		}
	}
	for i := range links {
		if ok[i] && len(groupsOf[which[i]]) > 1 {
			links[i].Status = StatusAmbiguous
			links[i].Explanation.Resolution, links[i].Explanation.Candidates = "ambiguous", len(groupsOf[which[i]])
			links[i].Explanation.Notes = appendNote(links[i].Explanation.Notes, "address_shared")
		}
	}
	return links
}

// listensAt reports whether the evidence key is a key on which the input listens: an SRT or RIST listener, or a unicast UDP input. A
// sender that dials such an address reaches one device; the address is the receiver's.
func listensAt(keys []EKey, ev Evidence) bool {
	for _, k := range keys {
		if k.Direction != DirIn || k.Type != ev.Rule || k.Value != ev.Key {
			continue
		}
		if k.Attrs["mode"] == "listener" || (k.Type == "udp" && k.Attrs["unicast"] == "true") {
			return true
		}
	}
	return false
}

// groupKeyOfEntity is the sender-group key of the device that holds the entity: its HA group, or the device.
func (in LinkInput) groupKeyOfEntity(entityID string) string {
	dev := in.entityDev[entityID]
	if g := in.groupOf[dev]; g != "" {
		return "ha:" + g
	}
	return "vdcm:" + dev
}

// waitsForDNS reports whether a stored link rests on a DNS answer for a name that is still pending (asked for, not answered yet) and that
// some key still carries.
func waitsForDNS(ex Explanation, table map[string]hostid.Resolution, names map[string]bool) bool {
	for _, ev := range ex.Evidence {
		for _, part := range strings.Split(ev.Via, "; ") {
			name, ok := strings.CutPrefix(part, hostid.ViaDNS+" ")
			if !ok || !names[name] {
				continue
			}
			if r, found := table[name]; found && r.State == hostid.StatePending {
				return true
			}
		}
	}
	return false
}

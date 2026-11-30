package hostid

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

// Device is what the table knows about a device.
type Device struct {
	ID string
	// Host is the registered management host (vdcm.mgmt_host): an IP literal or a name.
	Host string
	// Names are further names the device answers to: its device name and node host name when they are valid host names, and
	// aliases an operator registered. Each must be a full name; the first label of Host is derived here (kind "short").
	Names []string
	// Addrs are the unicast addresses of its interfaces (any text; canonicalised here). Link-local and unspecified addresses
	// are kept for the device but never own a name.
	Addrs []string
}

// States of a resolution.
const (
	StateOK       = "ok"       // a current answer
	StateStale    = "stale"    // the last good answer, kept while lookups fail
	StateNegative = "negative" // the name does not resolve
	StatePending  = "pending"  // not looked up yet
)

// Resolution is one name of the resolution table: the addresses DNS gave.
type Resolution struct {
	Addrs []string `json:"addrs,omitempty"`
	State string   `json:"state"`
}

// Usable reports whether the addresses of the entry may be used for matching: a current answer or the last good one.
func (r Resolution) Usable() bool {
	return (r.State == StateOK || r.State == StateStale || r.State == "") && len(r.Addrs) > 0
}

// Via kinds, as Explain prints them.
const (
	ViaIP         = "ip"         // an IP literal
	ViaRegistered = "registered" // the registered host of the device
	ViaAlias      = "alias"      // a device or node name
	ViaShort      = "short"      // the first label of a registered FQDN, unique
	ViaDNS        = "dns"        // a resolved name
	ViaSelf       = "self"       // a loopback or unspecified host on an output: the device's own addresses
)

// Table answers which device an address or a name belongs to.
type Table struct {
	devs     map[string]Device
	addrs    map[string][]string // device id -> canonical addresses, sorted
	ipOwners map[string][]string // canonical address -> device ids, sorted (link-local and unspecified excluded)
	names    map[string][]nameOwner
	short    map[string][]string // first label -> device ids
	dns      map[string]Resolution
}

type nameOwner struct{ id, via string }

// Build builds the table. dns maps canonical names to their resolution (nil: none).
func Build(devs []Device, dns map[string]Resolution) *Table {
	t := &Table{devs: map[string]Device{}, addrs: map[string][]string{}, ipOwners: map[string][]string{},
		names: map[string][]nameOwner{}, short: map[string][]string{}, dns: map[string]Resolution{}}
	for k, v := range dns {
		t.dns[Text(k)] = v
	}
	sorted := append([]Device(nil), devs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	for _, d := range sorted {
		t.devs[d.ID] = d
		seen := map[string]bool{}
		for _, a := range d.Addrs {
			h, ok := Canon(a)
			if !ok || !h.IsIP() || h.Unspecified || h.Multicast || seen[h.Text] {
				continue
			}
			seen[h.Text] = true
			t.addrs[d.ID] = append(t.addrs[d.ID], h.Text)
			if !h.LinkLocal && !h.Loopback {
				t.ipOwners[h.Text] = appendUniqueSorted(t.ipOwners[h.Text], d.ID)
			}
		}
		sort.Strings(t.addrs[d.ID])
		if h, ok := Canon(d.Host); ok {
			if h.IsIP() {
				// A registered IP is an address of the device even when discovery has not listed it yet.
				if !h.Local() && !h.Multicast && !seen[h.Text] {
					t.addrs[d.ID] = appendUniqueSorted(t.addrs[d.ID], h.Text)
					if !h.LinkLocal {
						t.ipOwners[h.Text] = appendUniqueSorted(t.ipOwners[h.Text], d.ID)
					}
				}
			} else if !h.Local() {
				t.addName(h.Text, d.ID, ViaRegistered)
				if i := strings.IndexByte(h.Text, '.'); i > 0 {
					t.short[h.Text[:i]] = appendUniqueSorted(t.short[h.Text[:i]], d.ID)
				}
			}
		}
		for _, n := range d.Names {
			if h, ok := Canon(n); ok && !h.IsIP() && !h.Local() {
				t.addName(h.Text, d.ID, ViaAlias)
			}
		}
	}
	// What DNS says about a device's own names is an address of the device too (the public address of a cloud gateway that no
	// interface lists); an address two devices resolve to (a virtual address) belongs to both and so to neither alone.
	for _, d := range sorted {
		names := append([]string{d.Host}, d.Names...)
		for _, n := range names {
			h, ok := Canon(n)
			if !ok || h.IsIP() || h.Local() {
				continue
			}
			r, ok := t.dns[h.Text]
			if !ok || !r.Usable() {
				continue
			}
			for _, a := range r.Addrs {
				ah, ok := Canon(a)
				if !ok || !ah.IsIP() || ah.Unspecified || ah.Local() || ah.Multicast {
					continue
				}
				t.addrs[d.ID] = appendUniqueSorted(t.addrs[d.ID], ah.Text)
				if !ah.LinkLocal {
					t.ipOwners[ah.Text] = appendUniqueSorted(t.ipOwners[ah.Text], d.ID)
				}
			}
		}
	}
	return t
}

func (t *Table) addName(name, id, via string) {
	for _, o := range t.names[name] {
		if o.id == id {
			return
		}
	}
	t.names[name] = append(t.names[name], nameOwner{id, via})
	sort.Slice(t.names[name], func(i, j int) bool { return t.names[name][i].id < t.names[name][j].id })
}

func appendUniqueSorted(list []string, s string) []string {
	for _, v := range list {
		if v == s {
			return list
		}
	}
	list = append(list, s)
	sort.Strings(list)
	return list
}

// Addrs returns the canonical addresses of a device.
func (t *Table) Addrs(id string) []string { return append([]string(nil), t.addrs[id]...) }

// Owner is the answer to "whose is this host".
type Owner struct {
	// Devices are the devices the host belongs to, sorted. One is a proper answer; several mean the host is ambiguous (the same
	// private address in two sites, the same name registered twice); none, unknown.
	Devices []string
	// Via says how: one of the Via constants.
	Via string
}

// Unique returns the one device the host belongs to, "" when it belongs to none or to several.
func (o Owner) Unique() string {
	if len(o.Devices) == 1 {
		return o.Devices[0]
	}
	return ""
}

// OwnerOf says which device a host belongs to: an address by the interface addresses and registered IPs of the devices (link-local
// addresses and loopback never identify a device), a name by registered hosts and aliases, then the short name, then DNS (every
// resolved address owned by the same device).
func (t *Table) OwnerOf(host string) Owner {
	h, ok := Canon(host)
	if !ok || h.Local() {
		return Owner{}
	}
	if h.IsIP() {
		return Owner{Devices: append([]string(nil), t.ipOwners[h.Text]...), Via: ViaIP}
	}
	if os := t.names[h.Text]; len(os) > 0 {
		o := Owner{Via: os[0].via}
		for _, x := range os {
			o.Devices = append(o.Devices, x.id)
			if x.via == ViaRegistered {
				o.Via = ViaRegistered
			}
		}
		return o
	}
	if !strings.Contains(h.Text, ".") {
		if ids := t.short[h.Text]; len(ids) > 0 {
			return Owner{Devices: append([]string(nil), ids...), Via: ViaShort}
		}
	}
	if r, ok := t.dns[h.Text]; ok && r.Usable() {
		var ids []string
		for _, a := range r.Addrs {
			ah, ok := Canon(a)
			if !ok {
				continue
			}
			for _, id := range t.ipOwners[ah.Text] {
				ids = appendUniqueSorted(ids, id)
			}
		}
		return Owner{Devices: ids, Via: ViaDNS}
	}
	return Owner{}
}

// Form is one address a name stands for.
type Form struct {
	Addr string
	// Via is "<kind> <name>" as Explain prints it: "registered vdcm-x.example", "dns name".
	Via string
}

// Forms returns the addresses a host stands for, in the match forms of a key. An IP literal stands for itself (no Form). A name that
// belongs to devices stands for every address of those devices; a name that DNS resolved, for the resolved addresses; a name nobody
// knows and DNS does not answer, for nothing. self is the device that carries the key (for a loopback host).
func (t *Table) Forms(host, self string) []Form {
	h, ok := Canon(host)
	if !ok {
		return nil
	}
	if h.Local() {
		var out []Form
		for _, a := range t.addrs[self] {
			if !linkLocal(a) {
				out = append(out, Form{a, ViaSelf + " " + h.Text})
			}
		}
		return out
	}
	if h.IsIP() {
		return nil
	}
	o := t.OwnerOf(h.Text)
	var out []Form
	if len(o.Devices) > 0 && o.Via != ViaDNS {
		for _, id := range o.Devices {
			for _, a := range t.addrs[id] {
				if !linkLocal(a) {
					out = append(out, Form{a, o.Via + " " + h.Text})
				}
			}
		}
		return dedupeForms(out)
	}
	if r, ok := t.dns[h.Text]; ok && r.Usable() {
		for _, a := range r.Addrs {
			if ah, ok := Canon(a); ok && ah.IsIP() && !ah.Unspecified && !ah.Local() {
				out = append(out, Form{ah.Text, ViaDNS + " " + h.Text})
			}
		}
	}
	return dedupeForms(out)
}

func linkLocal(a string) bool {
	h, ok := Canon(a)
	return ok && h.LinkLocal
}

func dedupeForms(in []Form) []Form {
	sort.Slice(in, func(i, j int) bool {
		if in[i].Addr != in[j].Addr {
			return in[i].Addr < in[j].Addr
		}
		return in[i].Via < in[j].Via
	})
	var out []Form
	for i, f := range in {
		if i > 0 && f.Addr == in[i-1].Addr {
			continue
		}
		out = append(out, f)
	}
	return out
}

// Explain describes what the table makes of a host, for the Explain endpoint.
type Explain struct {
	Host    string   `json:"host"`
	Kind    string   `json:"kind"` // "ip", "name", "invalid"
	Via     string   `json:"via,omitempty"`
	Devices []string `json:"devices,omitempty"`
	Addrs   []string `json:"addrs,omitempty"`
	State   string   `json:"state,omitempty"` // of the DNS entry, when one decided
	Notes   []string `json:"notes,omitempty"`
}

// Explain answers "what is this host": its canonical form, the devices it belongs to and how, the addresses it stands for.
func (t *Table) Explain(host string) Explain {
	h, ok := Canon(host)
	if !ok {
		return Explain{Host: host, Kind: "invalid"}
	}
	e := Explain{Host: h.Text, Kind: "name"}
	if h.IsIP() {
		e.Kind = "ip"
	}
	switch {
	case h.Loopback:
		e.Notes = append(e.Notes, "loopback: identifies nothing outside its own device")
	case h.Unspecified:
		e.Notes = append(e.Notes, "unspecified: no host")
	}
	if h.LinkLocal {
		e.Notes = append(e.Notes, "link-local: never identifies a device")
	}
	o := t.OwnerOf(h.Text)
	e.Via, e.Devices = o.Via, o.Devices
	if len(o.Devices) > 1 {
		e.Notes = append(e.Notes, "ambiguous: more than one device claims it")
	}
	if !h.IsIP() {
		for _, f := range t.Forms(h.Text, "") {
			e.Addrs = append(e.Addrs, f.Addr)
		}
		if r, ok := t.dns[h.Text]; ok {
			e.State = r.State
			if r.State == StateNegative {
				e.Notes = append(e.Notes, "does not resolve: no match, no guess")
			}
		}
	}
	return e
}

// Relevance says which entries of a resolution table can change what the correlation computes: the names that devices are registered
// or aliased under, and the addresses that devices own. Everything else (a CDN name whose answers rotate, a name that resolves to
// an address nobody owns) cannot match a device, so it must not make the engine run again.
type Relevance struct {
	Names map[string]bool
	Addrs map[string]bool
}

// RelevanceOf builds the relevance of a set of devices under a table: the registered hosts and aliases, the interface addresses, and
// the addresses that those names resolve to.
func RelevanceOf(devs []Device, dns map[string]Resolution) *Relevance {
	r := &Relevance{Names: map[string]bool{}, Addrs: map[string]bool{}}
	canon := map[string]Resolution{}
	for k, v := range dns {
		canon[Text(k)] = v
	}
	add := func(a string) {
		if h, ok := Canon(a); ok && h.IsIP() {
			r.Addrs[h.Text] = true
		}
	}
	for _, d := range devs {
		for _, a := range d.Addrs {
			add(a)
		}
		for _, n := range append([]string{d.Host}, d.Names...) {
			h, ok := Canon(n)
			if !ok {
				continue
			}
			if h.IsIP() {
				add(h.Text)
				continue
			}
			r.Names[h.Text] = true
			if res, ok := canon[h.Text]; ok && res.Usable() {
				for _, a := range res.Addrs {
					add(a)
				}
			}
		}
	}
	return r
}

// Digest fingerprints the part of a resolution table that matters, for the engine's fingerprint: for every name with a usable answer,
// its addresses (all of them for a name a device is registered under, only the addresses a device owns for any other name), sorted. The
// state of an entry (ok, stale) is not part of it, so a lookup that fails and then succeeds again changes nothing; neither does a
// name that no device can be reached by. Equal tables give equal digests, whatever the map order. rel nil: every usable answer.
func Digest(dns map[string]Resolution, rel *Relevance) string {
	names := make([]string, 0, len(dns))
	for n := range dns {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha256.New()
	have := false
	for _, n := range names {
		r := dns[n]
		if !r.Usable() {
			continue
		}
		cn := Text(n)
		var addrs []string
		for _, a := range r.Addrs {
			ca := Text(a)
			if rel == nil || rel.Names[cn] || rel.Addrs[ca] {
				addrs = append(addrs, ca)
			}
		}
		if len(addrs) == 0 {
			continue
		}
		sort.Strings(addrs)
		have = true
		h.Write([]byte(cn + "\x00" + strings.Join(addrs, ",") + "\n"))
	}
	if !have {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// Package correlation finds which output of one vDCM feeds which input of
// another (links), groups the single-device services into services that span
// several vDCMs, and manages HA groups (docs/ARCHITECTURE.md §7, tasks M4-01
// to M4-04).
//
// The computation is pure: Run turns a Snapshot of the stored inventory into
// links and services, and Engine (engine.go) is the only part that touches
// PostgreSQL. Everything in this file is shared vocabulary.
package correlation

import (
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/hostid"
)

// Link statuses (table link).
const (
	StatusAuto      = "auto"
	StatusPinned    = "pinned"
	StatusRejected  = "rejected"
	StatusAmbiguous = "ambiguous"
)

// Key directions, as stored in correlation_key.
const (
	DirIn  = "in"
	DirOut = "out"
)

// Key is one stored correlation key of an entity.
type Key struct {
	Type      string
	Value     string
	Direction string
	Attrs     map[string]string
}

// Derived reports whether the key was written by a correlation rule rather
// than by the adapter. Derived rows carry the rule's ID in attribute "rule".
func (k Key) Derived() bool { return k.Attrs["rule"] != "" }

// Entity is a stored entity with its keys.
type Entity struct {
	ID       string
	VDCMID   string
	Kind     vdcm.Kind
	NativeID string
	SwRef    string
	Name     string
	Protocol string
	Attrs    map[string]any
	// Keys are the stored keys of the adapter. Derived are the rows an
	// earlier run wrote for correlation rules.
	Keys    []Key
	Derived []Key
}

// Ref returns the identity of the entity within its vDCM.
func (e Entity) Ref() vdcm.Ref { return vdcm.Ref{Kind: e.Kind, NativeID: e.NativeID} }

// attr returns a string attribute.
func (e Entity) attr(name string) string {
	s, _ := e.Attrs[name].(string)
	return s
}

// intAttr returns a numeric attribute (JSON numbers decode as float64).
func (e Entity) intAttr(name string) int {
	switch v := e.Attrs[name].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return 0
}

// Device is a registered vDCM as far as correlation is concerned.
type Device struct {
	ID   string
	Name string
	// HAGroup is the ID of the HA group the device belongs to, "" when none.
	HAGroup string
	// HAType, HAMode and HAName describe that group (table ha_group: type "pair" or "pool", mode "active_standby" or
	// "active_active", name). Empty when the device is in no group, or when the snapshot does not say (the corpus
	// files written before the name twin existed): the name twin (nametwin.go) needs HAType == HAPair.
	HAType string `json:",omitempty"`
	HAMode string `json:",omitempty"`
	HAName string `json:",omitempty"`
	// Host is the registered management host of the device (vdcm.mgmt_host): an IP literal or a host name. It is one of
	// the names the device answers to (docs/DESIGN_PATH_PAIR_ROBUST.md section 6).
	Host string `json:",omitempty"`
	// Aliases are further full host names of the device (its device name and node name when they are valid names with a dot).
	Aliases []string `json:",omitempty"`
	// Addrs are the addresses the device answers on and sends from: every
	// address of its interfaces, aliases and VLAN interfaces (table
	// vdcm_interface), canonical form.
	Addrs []string
}

// group is the unit that counts as one sender: an HA group, or the device.
func (d Device) group() string {
	if d.HAGroup != "" {
		return "ha:" + d.HAGroup
	}
	return "vdcm:" + d.ID
}

// Edge is a relation between two entities of one device, by entity ID.
type Edge struct {
	From, To string
	Kind     vdcm.EdgeKind
}

// canonAddr writes an address or a host name in canonical form (internal/hostid, the one place that decides what a host is): an
// IP literal as netip prints it (IPv4-mapped IPv6 unmapped, zero padded octets read as decimal), a name lower-cased without its
// trailing dot, anything else lower-cased. A "/prefix" length is dropped.
func canonAddr(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '/'); i >= 0 { // "192.168.1.10/24"
		s = s[:i]
	}
	if h, ok := hostid.Canon(s); ok {
		return h.Text
	}
	return strings.ToLower(s)
}

// CanonAddrs is canonAddrs for the tools that build a Snapshot outside this package.
func CanonAddrs(in []string) []string { return canonAddrs(in) }

// canonAddrs canonicalises, de-duplicates and sorts addresses.
func canonAddrs(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range in {
		c := canonAddr(a)
		if c == "" || c == "0.0.0.0" || c == "::" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// splitSenders reads the comma separated "sender" attribute of a udp key.
func splitSenders(s string) []string {
	if s == "" {
		return nil
	}
	return canonAddrs(strings.Split(s, ","))
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func round2(f float64) float64 {
	if f < 0 {
		f = 0
	}
	return float64(int(f*100+0.5)) / 100
}

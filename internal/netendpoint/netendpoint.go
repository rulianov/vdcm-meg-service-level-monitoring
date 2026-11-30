// Package netendpoint is the one definition of the real network endpoint of a stream: the UDP port an SRT or RIST
// listener waits on, or the host and port a caller sends to or pulls from (docs/DESIGN_STREAM_ENDPOINTS.md). The
// adapter builds it from the REST settings of a source or an output and stores it in entity.attrs ("netEndpoint" and
// the flat "netAddress"); View turns the stored attribute into the text and the sentence that every screen, export and
// notification shows, so that the grammar exists once.
//
// It never reads a secret. Nothing in this package knows a stream ID, a passphrase, an authentication user, a stream
// key or the user information or query of a URL, and a host passes SafeHost before it is stored or shown.
package netendpoint

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
	"vdcm-monitor/internal/hostid"
)

// Attribute names in entity.attrs.
const (
	AttrEndpoint = "netEndpoint"
	AttrAddress  = "netAddress"
)

// Modes of a leg.
const (
	ModeListener   = "listener"
	ModeCaller     = "caller"
	ModeRendezvous = "rendezvous"
)

// Dir is the side of a stream an entity is on, from the platform's point of view.
type Dir string

const (
	In  Dir = "in"  // a source: the device receives
	Out Dir = "out" // an output: the device sends
)

// DirOfKind maps an entity kind to its direction; ok is false for a kind that has no endpoint.
func DirOfKind(kind string) (Dir, bool) {
	switch kind {
	case "source":
		return In, true
	case "output_ts", "output_ltts":
		return Out, true
	}
	return "", false
}

// protocolName is the protocol as a sentence writes it. The transports of the first release only.
func protocolName(protocol string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(protocol)) {
	case "SRT":
		return "SRT", true
	case "RIST":
		return "RIST", true
	case "ZIXI":
		return "Zixi", true
	}
	return "", false
}

// Leg is one leg of an endpoint as it is stored: scalars only. Port is the listen port (listener), the destination or
// source port (caller) or the shared port (rendezvous). Host is the remote end (caller, rendezvous), without brackets.
// Bind and Iface say where a listener listens when it is not on every address; LocalPort is a fixed local port of a
// caller.
type Leg struct {
	Mode      string `json:"mode"`
	Port      int    `json:"port"`
	Host      string `json:"host,omitempty"`
	Bind      string `json:"bind,omitempty"`
	Iface     string `json:"iface,omitempty"`
	LocalPort int    `json:"localPort,omitempty"`
}

// Stored is the value of attrs.netEndpoint: the main leg, the RIST profile and the backup leg of dual streaming or
// hitless merge.
type Stored struct {
	Leg
	Profile string `json:"profile,omitempty"`
	Backup  *Leg   `json:"backup,omitempty"`
}

// Facts are what the adapter read for one leg of a source or an output.
type Facts struct {
	Protocol   string // SRT, RIST or ZIXI, any case
	Dir        Dir
	Mode       string // as the device wrote it; "" for Zixi
	Host       string // sourceIP, destinationIP or the Zixi broadcaster, as written
	RemotePort int    // sourceUdp, destinationUdp
	LocalPort  int    // receptionPort
	Overrule   string // sourceIpOverrule: an address or "Interface"
	Iface      string // the interface a listener is on; "" and "Any" mean every data address
	VLAN       int
	// Primary returns the primary address of an interface of the device; nil when the interface table is not known.
	Primary func(name string, vlan int) string
}

// Build makes the leg of the facts. ok is false when the facts do not give a text that is right: an unknown mode, a
// listener without a port, a caller without a safe host or port. A missing piece never gives a wrong text.
func Build(f Facts) (Leg, bool) {
	proto, ok := protocolName(f.Protocol)
	if !ok || (f.Dir != In && f.Dir != Out) {
		return Leg{}, false
	}
	l := Leg{Mode: f.Mode, Host: f.Host, Port: f.RemotePort}
	switch strings.ToLower(strings.TrimSpace(f.Mode)) {
	case ModeListener:
		l.Port = f.LocalPort
		l.Bind, l.Iface = listenerBind(f)
	case ModeCaller:
		l.LocalPort = f.LocalPort
	case ModeRendezvous:
		if l.Port <= 0 {
			l.Port = f.LocalPort // "same as sourceUdp for rendezvous mode"
		}
	}
	return check(proto, l)
}

// check validates a leg, whatever it came from (the device or a stored attribute), and drops the fields its mode does
// not use. Zixi has no mode: the device pushes to, or pulls from, a broadcaster, which is a caller; a stream without a
// port is then "→ host". Rendezvous is an SRT mode only.
func check(proto string, l Leg) (Leg, bool) {
	l.Mode = strings.ToLower(strings.TrimSpace(l.Mode))
	if proto == "Zixi" {
		l.Mode = ModeCaller
	}
	switch l.Mode {
	case ModeListener:
		if !validPort(l.Port) {
			return Leg{}, false
		}
		return Leg{Mode: l.Mode, Port: l.Port, Bind: cleanIP(l.Bind), Iface: safeName(l.Iface)}, true
	case ModeCaller:
		host := safeRemote(l.Host)
		if host == "" || !(validPort(l.Port) || (proto == "Zixi" && l.Port == 0)) {
			return Leg{}, false
		}
		out := Leg{Mode: l.Mode, Port: l.Port, Host: host}
		if validPort(l.LocalPort) && proto != "Zixi" {
			out.LocalPort = l.LocalPort
		}
		return out, true
	case ModeRendezvous:
		host := safeRemote(l.Host)
		if proto != "SRT" || host == "" || !validPort(l.Port) {
			return Leg{}, false
		}
		return Leg{Mode: l.Mode, Port: l.Port, Host: host}, true
	}
	return Leg{}, false
}

// cleanIP writes an IP literal canonically; "" for anything else.
func cleanIP(s string) string {
	ip, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(s), "[]"))
	if err != nil || ip.Zone() != "" || ip.IsUnspecified() {
		return ""
	}
	return ip.String()
}

// listenerBind is the bind rule of the correlation keys: sourceIpOverrule when it is an address; else the interface the
// listener is on (its primary address when the table is known, else only its name); "Any" or nothing is every data
// address and shows no bind.
func listenerBind(f Facts) (bind, iface string) {
	iface = strings.TrimSpace(f.Iface)
	if iface == "" || strings.EqualFold(iface, "any") {
		iface = ""
	}
	if o := strings.TrimSpace(f.Overrule); o != "" && !strings.EqualFold(o, "interface") {
		if ip := cleanIP(o); ip != "" {
			return ip, iface
		}
	}
	if iface != "" && f.Primary != nil {
		if ip := cleanIP(f.Primary(iface, f.VLAN)); ip != "" && !isLinkLocal(ip) {
			return ip, iface
		}
	}
	return "", iface
}

func isLinkLocal(ip string) bool {
	a, err := netip.ParseAddr(ip)
	return err == nil && a.IsLinkLocalUnicast()
}

// safeRemote is SafeHost for a remote end that must also be a real address: 0.0.0.0 and :: mean "none".
func safeRemote(h string) string {
	h = SafeHost(h)
	if ip, err := netip.ParseAddr(h); err == nil && ip.IsUnspecified() {
		return ""
	}
	return h
}

// safeName keeps an interface name that is plain (the names the device writes: Data1, Mgmt1, bond0); anything else is dropped.
func safeName(s string) string {
	if s == "" || len(s) > 32 {
		return ""
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return ""
		}
	}
	return s
}

func validPort(p int) bool { return p > 0 && p <= 65535 }

// SafeHost returns the host in the form the platform shows, or "" when the string is not a host. An IP literal (IPv6
// with or without brackets) is written canonically, without brackets and without a zone; a name of ASCII letters,
// digits, '.', '-' and '_' (up to 253 bytes) is lower-cased. A host that carries anything else, user information
// ('@'), a path or query ('/', '?', '#'), a port or a second address (':' outside an IPv6 literal), white space or
// control characters, is not a host: a caller's address is typed by an operator and a pasted URL with a token must
// never reach a screen.
func SafeHost(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 253 || strings.ContainsRune(s, '%') { // a zone is not part of a platform host
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 { // what is shown is what the device wrote, in ASCII; an IDN is compared in punycode by the correlation
			return ""
		}
	}
	h, ok := hostid.Canon(s) // the one place that decides what a host is (docs/DESIGN_PATH_PAIR_ROBUST.md section 6)
	if !ok {
		return ""
	}
	return h.Text
}

// hostPort writes host:port, with brackets around an IPv6 literal.
func hostPort(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// address is the flat address of a leg: "[bind]:port" or ":port" of a listener, "host:port" of a caller or rendezvous
// ("host" alone for a Zixi stream without a port). No arrow.
func (l Leg) address() string {
	switch l.Mode {
	case ModeListener:
		if l.Bind != "" {
			return hostPort(l.Bind, l.Port)
		}
		return ":" + strconv.Itoa(l.Port)
	case ModeCaller, ModeRendezvous:
		if l.Port == 0 {
			return bracket(l.Host)
		}
		return hostPort(l.Host, l.Port)
	}
	return ""
}

func bracket(h string) string {
	if strings.Contains(h, ":") {
		return "[" + h + "]"
	}
	return h
}

// text is the short form of a leg: the address with the arrow of its direction.
func (l Leg) text(dir Dir) string {
	a := l.address()
	switch l.Mode {
	case ModeCaller:
		if dir == In {
			return "← " + a
		}
		return "→ " + a
	case ModeRendezvous:
		return "↔ " + a
	}
	return a
}

// Address is the flat address of the stored endpoint, the part of text that search and filters match: the address of
// the main leg, then " + " and the address of the backup leg.
func (s Stored) Address() string {
	a := s.Leg.address()
	if s.Backup != nil {
		a += " + " + s.Backup.address()
	}
	return a
}

// Attr is the stored attribute value: a map of scalars (and the map of the backup leg), the shape of the JSON column.
func (s Stored) Attr() map[string]any {
	m := s.Leg.attr()
	if s.Profile != "" {
		m["profile"] = s.Profile
	}
	if s.Backup != nil {
		m["backup"] = s.Backup.attr()
	}
	return m
}

func (l Leg) attr() map[string]any {
	m := map[string]any{"mode": l.Mode, "port": l.Port}
	if l.Host != "" {
		m["host"] = l.Host
	}
	if l.Bind != "" {
		m["bind"] = l.Bind
	}
	if l.Iface != "" {
		m["iface"] = l.Iface
	}
	if l.LocalPort > 0 {
		m["localPort"] = l.LocalPort
	}
	return m
}

// Set writes attrs.netEndpoint and attrs.netAddress.
func Set(attrs map[string]any, s Stored) {
	attrs[AttrEndpoint] = s.Attr()
	attrs[AttrAddress] = s.Address()
}

// Profile normalises the RIST profile as the device writes it ("Simple", "Main"); anything else is dropped.
func Profile(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "simple":
		return "Simple"
	case "main":
		return "Main"
	}
	return ""
}

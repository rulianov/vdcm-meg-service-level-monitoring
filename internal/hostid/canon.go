// Package hostid is the one place that decides what a host is and which device it belongs to
// (docs/DESIGN_PATH_PAIR_ROBUST.md section 6). A host is an IP literal or a DNS name; an address or a name belongs to a
// device through the facts the platform holds about the device (interface addresses, registered host, aliases) and a
// table of DNS answers that an asynchronous resolver keeps. Everything in this file and in table.go is a pure function of
// its arguments: no clock, no network, no global state, so the correlation engine that uses it stays a pure function of its
// snapshot. The resolver (resolver.go) is the only part that does I/O, and the engine never waits for it.
package hostid

import (
	"net/netip"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

// Host is a parsed host.
type Host struct {
	// Text is the canonical form: an IP literal in the form netip prints (IPv4-mapped IPv6 unmapped, no brackets, no zone),
	// a name lower-cased in its ASCII (punycode) form without a trailing dot.
	Text string
	// IP is set for an IP literal.
	IP netip.Addr
	// Flags of an IP literal (and of the names localhost and localhost.localdomain).
	Loopback, Unspecified, LinkLocal, Multicast bool
}

// IsIP reports whether the host is an IP literal.
func (h Host) IsIP() bool { return h.IP.IsValid() }

// Local reports whether the host identifies nothing outside the device that names it: loopback or unspecified.
func (h Host) Local() bool { return h.Loopback || h.Unspecified }

// Canon parses one host (no port, no path). ok is false for anything that is not a host: empty text, white space,
// user information, a path, a query, a fragment, a second address, a label that is empty or longer than 63 bytes, a name
// longer than 253 bytes, or characters a host cannot carry.
func Canon(s string) (Host, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 253+2 {
		return Host{}, false
	}
	t := s
	if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
		t = t[1 : len(t)-1]
	}
	if strings.ContainsAny(t, " \t\r\n/?#@\\") {
		return Host{}, false
	}
	if ip, ok := parseIP(t); ok {
		return ipHost(ip), true
	}
	if strings.Contains(t, ":") { // a colon outside an IPv6 literal: a port or a second address
		return Host{}, false
	}
	name := strings.TrimSuffix(t, ".")
	if name == "" || len(name) > 253 {
		return Host{}, false
	}
	if asciiOnly(name) {
		name = strings.ToLower(name)
	} else {
		a, err := idna.Lookup.ToASCII(name)
		if err != nil || a == "" {
			return Host{}, false
		}
		name = strings.ToLower(a)
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return Host{}, false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return Host{}, false
			}
		}
	}
	if last := name[strings.LastIndexByte(name, '.')+1:]; allDigits(last) && strings.Contains(name, ".") {
		return Host{}, false // "300.1.1.1": a number that is not an address is not a name (RFC 3696 section 2)
	}
	h := Host{Text: name}
	if name == "localhost" || strings.HasSuffix(name, ".localhost") || name == "localhost.localdomain" {
		h.Loopback = true
	}
	return h, true
}

// Text is the canonical text of a host, or the lower-cased trimmed input when it is not a host (a key that holds
// something else keeps comparing equal to itself).
func Text(s string) string {
	if h, ok := Canon(s); ok {
		return h.Text
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// Key is how the platform compares two hosts for equality of text (registry duplicates, retargets): canonical text.
func Key(s string) string { return Text(s) }

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func asciiOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func ipHost(ip netip.Addr) Host {
	ip = ip.WithZone("").Unmap()
	return Host{Text: ip.String(), IP: ip, Loopback: ip.IsLoopback(), Unspecified: ip.IsUnspecified(),
		LinkLocal: ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast(), Multicast: ip.IsMulticast()}
}

// parseIP reads an IP literal. A dotted IPv4 with leading zeros ("233.31.1.011") is read as decimal (netip refuses it, and
// a device that prints zero padded octets means decimal); an IPv6 zone is dropped.
func parseIP(t string) (netip.Addr, bool) {
	if ip, err := netip.ParseAddr(t); err == nil {
		return ip, true
	}
	if i := strings.IndexByte(t, '%'); i > 0 {
		if ip, err := netip.ParseAddr(t[:i]); err == nil && ip.Is6() {
			return ip, true
		}
	}
	parts := strings.Split(t, ".")
	if len(parts) != 4 {
		return netip.Addr{}, false
	}
	var b [4]byte
	for i, p := range parts {
		if p == "" || len(p) > 3 {
			return netip.Addr{}, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 || strings.ContainsAny(p, "+-") {
			return netip.Addr{}, false
		}
		b[i] = byte(n)
	}
	return netip.AddrFrom4(b), true
}

// SplitHostPort splits "host:port", "[v6]:port" or a bare host. port is 0 when there is none or it is not a number in 0..65535.
func SplitHostPort(s string) (host string, port int, hasPort bool) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") {
		if i := strings.Index(s, "]"); i > 0 {
			host = s[1:i]
			rest := s[i+1:]
			if strings.HasPrefix(rest, ":") {
				if p, err := strconv.Atoi(rest[1:]); err == nil && p >= 0 && p <= 65535 {
					return host, p, true
				}
				return host, 0, true
			}
			return host, 0, false
		}
		return s, 0, false
	}
	if strings.Count(s, ":") == 1 {
		i := strings.IndexByte(s, ':')
		if p, err := strconv.Atoi(s[i+1:]); err == nil && p >= 0 && p <= 65535 {
			return s[:i], p, true
		}
		return s[:i], 0, true
	}
	return s, 0, false // a bare name, or an IPv6 literal without brackets
}

// JoinHostPort writes host:port, with brackets around an IPv6 literal.
func JoinHostPort(host string, port int) string {
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return host + ":" + strconv.Itoa(port)
}

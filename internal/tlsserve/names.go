package tlsserve

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"sort"
	"strings"
)

// Names is the set of host names and addresses a server certificate must
// cover: what a browser may type into the address bar. Both lists are sorted
// and free of duplicates, so two equal sets compare equal as strings (Key).
type Names struct {
	DNS []string
	IPs []netip.Addr
}

// Key is a canonical one-line form, used to compare a certificate's names with
// the wanted ones.
func (n Names) Key() string { return strings.Join(n.List(), ",") }

// List returns every name as text, DNS names first, then addresses.
func (n Names) List() []string {
	out := append([]string(nil), n.DNS...)
	for _, ip := range n.IPs {
		out = append(out, ip.String())
	}
	return out
}

// maxDetected bounds how many interface addresses automatic detection adds, so
// that a host with many virtual interfaces does not produce a huge certificate.
const maxDetected = 16

// builder collects names and keeps them unique.
type builder struct {
	dns map[string]bool
	ips map[netip.Addr]bool
}

func newBuilder() *builder {
	return &builder{dns: map[string]bool{}, ips: map[netip.Addr]bool{}}
}

func (b *builder) add(host string) error {
	ip, dns, err := normalizeHost(host)
	if err != nil {
		return err
	}
	if dns != "" {
		b.dns[dns] = true
	} else {
		b.ips[ip] = true
	}
	return nil
}

func (b *builder) names() Names {
	var n Names
	for d := range b.dns {
		n.DNS = append(n.DNS, d)
	}
	sort.Strings(n.DNS)
	for ip := range b.ips {
		n.IPs = append(n.IPs, ip)
	}
	sort.Slice(n.IPs, func(i, j int) bool { return n.IPs[i].Compare(n.IPs[j]) < 0 })
	return n
}

// normalizeHost classifies one entry as an IP address or a DNS name.
func normalizeHost(s string) (netip.Addr, string, error) {
	h := strings.TrimSpace(s)
	if h == "" {
		return netip.Addr{}, "", fmt.Errorf("empty host name")
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") { // [::1]
		h = h[1 : len(h)-1]
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		if ip.Zone() != "" {
			return netip.Addr{}, "", fmt.Errorf("%q: an address with a zone (%%eth0) cannot be in a certificate", s)
		}
		ip = ip.Unmap()
		if ip.IsUnspecified() || ip.IsMulticast() {
			return netip.Addr{}, "", fmt.Errorf("%q: not an address a browser connects to", s)
		}
		return ip, "", nil
	}
	if strings.Contains(h, ":") || strings.Contains(h, "/") {
		return netip.Addr{}, "", fmt.Errorf("%q: give a host name or an IP address only, without a port, scheme or path", s)
	}
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if err := validDNS(h); err != nil {
		return netip.Addr{}, "", fmt.Errorf("%q: %w", s, err)
	}
	return netip.Addr{}, h, nil
}

// validDNS accepts ASCII host names (use punycode for international names),
// with an optional leading "*." wildcard label.
func validDNS(h string) error {
	if len(h) > 253 {
		return fmt.Errorf("a host name is at most 253 characters")
	}
	name := strings.TrimPrefix(h, "*.")
	if name == "" || name != strings.TrimSpace(name) {
		return fmt.Errorf("not a valid host name")
	}
	allDigits := true
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			return fmt.Errorf("not a valid host name (empty or over-long label)")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("a label cannot start or end with '-'")
		}
		for _, c := range label {
			switch {
			case c >= 'a' && c <= 'z', c == '-', c == '_':
				allDigits = false
			case c >= '0' && c <= '9':
			default:
				return fmt.Errorf("only ASCII letters, digits and '-' are allowed (international names: use punycode)")
			}
		}
	}
	if allDigits {
		return fmt.Errorf("looks like a malformed IP address")
	}
	return nil
}

// ParseHosts validates an operator-supplied list of IP addresses and host
// names (VDCM_MON_TLS_HOSTS).
func ParseHosts(list []string) (Names, error) {
	b := newBuilder()
	for _, h := range list {
		if strings.TrimSpace(h) == "" {
			continue
		}
		if err := b.add(h); err != nil {
			return Names{}, err
		}
	}
	return b.names(), nil
}

// SplitList splits a comma, semicolon or white-space separated list.
func SplitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' })
}

// Detector finds the names of the machine the process runs on. The functions
// are replaceable for tests.
type Detector struct {
	Interfaces func() ([]net.Addr, error)
	Hostname   func() (string, error)
}

// SystemDetector looks at the real interfaces and host name.
var SystemDetector = Detector{Interfaces: net.InterfaceAddrs, Hostname: os.Hostname}

// detect returns the host name and the IPv4 addresses of the non-loopback
// interfaces. IPv6 is left out on purpose: hosts rotate "temporary" privacy
// addresses daily, which would renew the certificate every day; list an IPv6
// address in VDCM_MON_TLS_HOSTS when browsers reach the host through one.
func (d Detector) detect() Names {
	b := newBuilder()
	if d.Hostname != nil {
		if h, err := d.Hostname(); err == nil {
			h = strings.ToLower(strings.TrimSpace(h))
			if validDNS(h) == nil && h != "" {
				b.dns[h] = true
			}
		}
	}
	if d.Interfaces != nil {
		addrs, _ := d.Interfaces()
		var found []netip.Addr
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if !ip.Is4() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
				continue
			}
			found = append(found, ip)
		}
		sort.Slice(found, func(i, j int) bool { return found[i].Compare(found[j]) < 0 })
		if len(found) > maxDetected {
			found = found[:maxDetected]
		}
		for _, ip := range found {
			b.ips[ip] = true
		}
	}
	return b.names()
}

// InContainer reports whether the process runs in a container, where the
// interface addresses and the host name are the container's own (a bridge
// address and a random id) and say nothing about how browsers reach the host.
func InContainer() bool {
	for _, p := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return os.Getenv("KUBERNETES_SERVICE_HOST") != ""
}

// WantedNames is every name the certificate must cover: always localhost,
// 127.0.0.1 and ::1, the explicit list, and (detect) the machine's own host
// name and IPv4 addresses.
func WantedNames(explicit []string, detect bool, d Detector) (Names, error) {
	b := newBuilder()
	for _, h := range []string{"localhost", "127.0.0.1", "::1"} {
		if err := b.add(h); err != nil {
			return Names{}, err
		}
	}
	for _, h := range explicit {
		if strings.TrimSpace(h) == "" {
			continue
		}
		if err := b.add(h); err != nil {
			return Names{}, err
		}
	}
	if detect {
		auto := d.detect()
		for _, h := range auto.DNS {
			b.dns[h] = true
		}
		for _, ip := range auto.IPs {
			b.ips[ip] = true
		}
	}
	n := b.names()
	if len(n.DNS)+len(n.IPs) > 64 {
		return Names{}, fmt.Errorf("%d names: a certificate for more than 64 names is not supported", len(n.DNS)+len(n.IPs))
	}
	return n, nil
}

// addrOf converts a certificate IP to the normal form (IPv4 as 4 bytes).
func addrOf(ip net.IP) (netip.Addr, bool) {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

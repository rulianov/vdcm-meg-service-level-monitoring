package registry

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strings"

	"vdcm-monitor/internal/api/httpx"
)

var hostLabelRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// ValidHost accepts an IPv4/IPv6 address or a host name, never a URL or a path.
func ValidHost(h string) bool {
	if h == "" || len(h) > 253 || strings.ContainsAny(h, "/\\@?#% \t") || strings.Contains(h, "://") {
		return false
	}
	if net.ParseIP(h) != nil {
		return true
	}
	for _, l := range strings.Split(strings.TrimSuffix(h, "."), ".") {
		if !hostLabelRE.MatchString(l) {
			return false
		}
	}
	return true
}

// metadataIPs are cloud metadata services outside the link-local range
// (169.254.169.254 is covered by the link-local check).
var metadataIPs = []net.IP{
	net.ParseIP("100.100.100.200"), // Alibaba Cloud
	net.ParseIP("192.0.0.192"),     // Oracle Cloud
	net.ParseIP("fd00:ec2::254"),   // AWS IPv6
}

// blockedIP reports addresses the monitor must never be pointed at, so that a
// registered "vDCM" cannot be used to probe the monitor host itself or cloud
// metadata services (docs/TEST_PLAN.md SEC-06). Private ranges stay open: the
// vDCMs of a plant are on them. IPv4-mapped IPv6 addresses are judged as IPv4.
func blockedIP(ip net.IP, allowLoopback bool) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
		if v4[0] == 0 { // "this network" 0.0.0.0/8: reaches the local host on some systems
			return true
		}
	}
	switch {
	case ip.IsUnspecified(), ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(), ip.IsMulticast():
		return true
	case ip.IsLoopback():
		return !allowLoopback
	}
	for _, m := range metadataIPs {
		if ip.Equal(m) {
			return true
		}
	}
	return false
}

// CheckTarget resolves the host and rejects blocked addresses.
func CheckTarget(ctx context.Context, host string, allowLoopback bool) error {
	if ip := net.ParseIP(host); ip != nil {
		if blockedIP(ip, allowLoopback) {
			return fmt.Errorf("address %s is not allowed as a device", host)
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("cannot resolve %q: %w", host, err)
	}
	if len(addrs) == 0 {
		return fmt.Errorf("%q has no address", host)
	}
	for _, a := range addrs {
		if blockedIP(a.IP, allowLoopback) {
			return fmt.Errorf("%q resolves to %s, which is not allowed as a device", host, a.IP)
		}
	}
	return nil
}

func portOK(p int) bool { return p >= 1 && p <= 65535 }

// validateFields checks the fields shared by create and test requests.
func validateFields(name, host string, rest, svc, hostPort int, mode, fp, haRole string) []httpx.FieldError {
	var errs []httpx.FieldError
	add := func(field, msg string) {
		errs = append(errs, httpx.FieldError{Field: field, Code: "invalid", Message: msg})
	}
	if len(name) > 100 {
		add("name", "at most 100 characters")
	}
	if !ValidHost(host) {
		add("mgmtHost", "must be an IP address or host name, without scheme or path")
	}
	for f, p := range map[string]int{"restPort": rest, "metricsServicePort": svc, "metricsHostPort": hostPort} {
		if !portOK(p) {
			add(f, "must be between 1 and 65535")
		}
	}
	switch mode {
	case TLSVerify, TLSInsecure:
	case TLSPinned:
		if fp != "" && !validFingerprint(fp) {
			add("tls.fingerprint", "must be the 64 hex digits of a SHA-256 certificate fingerprint")
		}
	default:
		add("tls.mode", "must be verify, pinned or insecure")
	}
	// An empty role is allowed on a create request that names an HA group: the slot is chosen (prepareCreate).
	if haRole != "" && !haRoles[haRole] {
		add("ha.role", "must be standalone, main, backup, member or spare")
	}
	return errs
}

func validFingerprint(s string) bool {
	s = strings.ReplaceAll(strings.ToLower(s), ":", "")
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// NormalizeFingerprint returns lower-case hex without separators.
func NormalizeFingerprint(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), ":", "")
}

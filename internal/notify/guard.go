package notify

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Guard keeps notification channels from being turned into a way to reach
// things the monitor host can reach but a user should not (server-side request
// forgery, docs/ARCHITECTURE.md §11). The check runs when the connection is
// made, on the address that was actually resolved, so a DNS answer that changes
// between the check and the connection (rebinding) does not get around it.
//
// By default it blocks loopback, link-local (which includes the cloud metadata
// address 169.254.169.254), unspecified and multicast addresses and the other
// well-known metadata addresses. Private ranges stay reachable, because the
// mail relay and chat gateways of a lab or a broadcast plant normally sit on
// them; BlockPrivate closes those too. AllowLoopback opens 127.0.0.0/8 for
// development and tests, the same switch as for vDCM targets.
type Guard struct {
	AllowLoopback bool
	BlockPrivate  bool
	// AllowHosts, if not empty, restricts channels to these host names ("host" or
	// "*.suffix") and IP literals.
	AllowHosts []string
}

var (
	metadataIPs = []net.IP{
		net.ParseIP("100.100.100.200"), // Alibaba Cloud
		net.ParseIP("fd00:ec2::254"),   // AWS IPv6
		net.ParseIP("192.0.0.192"),     // Oracle Cloud
	}
	privateNets = mustCIDRs("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7")
	zeroNet     = mustCIDRs("0.0.0.0/8")[0]
)

func mustCIDRs(list ...string) []*net.IPNet {
	var out []*net.IPNet
	for _, c := range list {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}

// CheckIP returns an error for an address the guard does not let channels reach.
func (g Guard) CheckIP(ip net.IP) error {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	switch {
	case ip.IsUnspecified(), zeroNet.Contains(ip), ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(), ip.IsMulticast():
		return fmt.Errorf("address %s is not allowed for notifications", ip)
	case ip.IsLoopback():
		if !g.AllowLoopback {
			return fmt.Errorf("address %s is not allowed for notifications (loopback)", ip)
		}
		return nil
	}
	for _, m := range metadataIPs {
		if ip.Equal(m) {
			return fmt.Errorf("address %s is not allowed for notifications (metadata service)", ip)
		}
	}
	if g.BlockPrivate {
		for _, n := range privateNets {
			if n.Contains(ip) {
				return fmt.Errorf("address %s is not allowed for notifications (private range)", ip)
			}
		}
	}
	return nil
}

// CheckHost applies the allow-list and, for an IP literal, CheckIP. It does not
// resolve names: the connection-time check does.
func (g Guard) CheckHost(host string) error {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return errors.New("no host")
	}
	if len(g.AllowHosts) > 0 && !g.hostAllowed(host) {
		return fmt.Errorf("host %q is not in the allowed host list", host)
	}
	if ip := net.ParseIP(host); ip != nil {
		return g.CheckIP(ip)
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		if !g.AllowLoopback {
			return fmt.Errorf("host %q is not allowed for notifications (loopback)", host)
		}
	}
	return nil
}

func (g Guard) hostAllowed(host string) bool {
	for _, a := range g.AllowHosts {
		a = strings.ToLower(strings.TrimSpace(a))
		switch {
		case a == host:
			return true
		case strings.HasPrefix(a, "*.") && strings.HasSuffix(host, a[1:]):
			return true
		}
	}
	return false
}

// CheckURL validates a webhook URL: http or https, a host the guard allows, no
// credentials in the URL.
func (g Guard) CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("the URL must start with http:// or https://")
	}
	if u.User != nil {
		return errors.New("the URL must not contain a user name or password")
	}
	return g.CheckHost(u.Hostname())
}

// Dialer returns a dialer that refuses blocked addresses when it connects.
func (g Guard) Dialer() *net.Dialer {
	return &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil {
				return fmt.Errorf("unexpected address %q", address)
			}
			return g.CheckIP(ip)
		},
	}
}

// DialContext is a net.Dialer.DialContext for transports, with the host
// allow-list applied before any name is resolved.
func (g Guard) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if err := g.CheckHost(host); err != nil {
		return nil, err
	}
	return g.Dialer().DialContext(ctx, network, address)
}

// HTTPClient returns a client for webhook-style channels: guarded dialing, no
// proxy (a proxy would connect on the guard's behalf), no redirects, and a
// timeout.
func (g Guard) HTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           g.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: timeout,
			MaxIdleConns:          20,
			IdleConnTimeout:       60 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

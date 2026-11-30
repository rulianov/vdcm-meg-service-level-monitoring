package registry

import (
	"context"
	"net"
	"testing"
)

func TestBlockedAddresses(t *testing.T) {
	for _, tc := range []struct {
		ip       string
		loopback bool
		blocked  bool
	}{
		{"192.0.2.103", false, false},          // the lab's vDCMs
		{"192.168.1.20", false, false},         // private ranges are where vDCMs live
		{"172.16.5.5", false, false},           //
		{"100.64.1.1", false, false},           // carrier-grade NAT space is used on some plant networks
		{"fd12:3456::1", false, false},         // unique local IPv6
		{"8.8.8.8", false, false},              //
		{"169.254.169.254", false, true},       // cloud metadata
		{"169.254.169.254", true, true},        // ... even when loopback is allowed
		{"::ffff:169.254.169.254", true, true}, // IPv4-mapped form of the same address
		{"::ffff:127.0.0.1", false, true},      // IPv4-mapped loopback
		{"::ffff:127.0.0.1", true, false},
		{"127.1.2.3", false, true},
		{"127.1.2.3", true, false},
		{"::1", false, true},
		{"0.0.0.0", true, true},
		{"0.1.2.3", true, true}, // 0.0.0.0/8
		{"::", true, true},
		{"100.100.100.200", true, true}, // Alibaba metadata
		{"192.0.0.192", true, true},     // Oracle metadata
		{"fd00:ec2::254", true, true},   // AWS IPv6 metadata
		{"fe80::1", true, true},
		{"224.0.0.251", true, true},
		{"ff02::1", true, true},
	} {
		ip := net.ParseIP(tc.ip)
		if ip == nil {
			t.Fatalf("bad test address %s", tc.ip)
		}
		if got := blockedIP(ip, tc.loopback); got != tc.blocked {
			t.Errorf("blockedIP(%s, allowLoopback=%v) = %v, want %v", tc.ip, tc.loopback, got, tc.blocked)
		}
	}
}

func TestCheckTargetRefusesLiteralsWithoutResolving(t *testing.T) {
	ctx := context.Background()
	if err := CheckTarget(ctx, "169.254.169.254", true); err == nil {
		t.Error("metadata address accepted")
	}
	if err := CheckTarget(ctx, "192.0.2.103", false); err != nil {
		t.Errorf("a lab address must be accepted: %v", err)
	}
}

func TestHostSyntaxNeverAllowsURLsOrPaths(t *testing.T) {
	for _, h := range []string{"http://10.0.0.1", "10.0.0.1/admin", "user@10.0.0.1", "10.0.0.1?x=1", "10.0.0.1#f", "a b", "10.0.0.1:443", "", "%31%30.0.0.1", "[::1]"} {
		if ValidHost(h) {
			t.Errorf("ValidHost(%q) = true", h)
		}
	}
	for _, h := range []string{"10.0.0.1", "mux-rack-1.lab.example", "fe80::1", "vdcm01"} {
		if !ValidHost(h) {
			t.Errorf("ValidHost(%q) = false", h)
		}
	}
}

package tlsserve

import (
	"errors"
	"net"
	"strings"
	"testing"
)

func ipnet(s string) net.Addr {
	ip, n, _ := net.ParseCIDR(s)
	n.IP = ip
	return n
}

func TestParseHosts(t *testing.T) {
	n, err := ParseHosts([]string{"10.20.0.149", " Monitor.Example.Net. ", "[fd00::5]", "::ffff:192.168.1.7", "10.20.0.149", "*.example.net", ""})
	if err != nil {
		t.Fatal(err)
	}
	if got := n.Key(); got != "*.example.net,monitor.example.net,10.20.0.149,192.168.1.7,fd00::5" {
		t.Fatalf("%s", got)
	}
	for _, bad := range []string{"10.0.0.1:8080", "https://x.lab", "x.lab/path", "fe80::1%eth0", "0.0.0.0", "224.0.0.1", "münchen.lab", "-bad.lab", "a..b", "300.300.300.300", "has space", strings.Repeat("a", 64) + ".lab"} {
		if _, err := ParseHosts([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestWantedNamesAlwaysIncludeTheLoopback(t *testing.T) {
	n, err := WantedNames(nil, false, Detector{})
	if err != nil || n.Key() != "localhost,127.0.0.1,::1" {
		t.Fatalf("%v %v", n.Key(), err)
	}
}

func TestDetectUsesRealInterfacesButOnlyStableIPv4(t *testing.T) {
	d := Detector{
		Interfaces: func() ([]net.Addr, error) {
			return []net.Addr{ipnet("127.0.0.1/8"), ipnet("10.20.0.149/24"), ipnet("172.17.0.1/16"), ipnet("169.254.3.4/16"),
				ipnet("fe80::1/64"), ipnet("2001:db8::7/64"), ipnet("::1/128"), ipnet("192.168.1.5/24"), &net.IPAddr{IP: net.ParseIP("10.9.9.9")}}, nil
		},
		Hostname: func() (string, error) { return "Monitor01", nil },
	}
	n, err := WantedNames([]string{"monitor.example.net"}, true, d)
	if err != nil {
		t.Fatal(err)
	}
	want := "localhost,monitor.example.net,monitor01,10.20.0.149,127.0.0.1,172.17.0.1,192.168.1.5,::1"
	if n.Key() != want {
		t.Fatalf("got  %s\nwant %s", n.Key(), want)
	}
	// Detection off: only what was listed.
	if n, _ := WantedNames([]string{"monitor.example.net"}, false, d); n.Key() != "localhost,monitor.example.net,127.0.0.1,::1" {
		t.Fatalf("%s", n.Key())
	}
	// Failures of the system calls are not fatal.
	bad := Detector{Interfaces: func() ([]net.Addr, error) { return nil, errors.New("no") }, Hostname: func() (string, error) { return "", errors.New("no") }}
	if n, err := WantedNames(nil, true, bad); err != nil || n.Key() != "localhost,127.0.0.1,::1" {
		t.Fatalf("%s %v", n.Key(), err)
	}
	// A container-style host name that is not a valid DNS name is skipped.
	odd := Detector{Hostname: func() (string, error) { return "bad host!", nil }}
	if n, _ := WantedNames(nil, true, odd); n.Key() != "localhost,127.0.0.1,::1" {
		t.Fatalf("%s", n.Key())
	}
}

func TestSplitList(t *testing.T) {
	got := SplitList("10.20.0.149, monitor.example.net;fd00::5\n x")
	if strings.Join(got, "|") != "10.20.0.149|monitor.example.net|fd00::5|x" {
		t.Fatalf("%v", got)
	}
}

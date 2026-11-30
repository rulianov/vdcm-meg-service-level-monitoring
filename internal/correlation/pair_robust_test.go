package correlation

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/hostid"
)

// The scenario matrix of docs/DESIGN_PATH_PAIR_ROBUST.md section 7, as pure tests on small hand-built inventories. Each test
// names the row of the matrix it proves.

func (s *scenario) host(dev, host string, aliases ...string) *scenario {
	for i := range s.devs {
		if s.devs[i].ID == dev {
			h, al, addrs := DeviceHosts(host, "", "", s.devs[i].Addrs)
			s.devs[i].Host, s.devs[i].Aliases, s.devs[i].Addrs = h, append(al, aliases...), addrs
		}
	}
	return s
}

func (s *scenario) dns(name string, state string, addrs ...string) *scenario {
	if s.hosts == nil {
		s.hosts = map[string]hostid.Resolution{}
	}
	s.hosts[name] = hostid.Resolution{Addrs: addrs, State: state}
	return s
}

// linkSet is "from -> to" of every link, sorted.
func linkSet(out Output) []string {
	var l []string
	for _, k := range out.Links {
		l = append(l, k.From+" -> "+k.To)
	}
	sort.Strings(l)
	return l
}

func hasLink(out Output, from, to string) *Link {
	for i, l := range out.Links {
		if l.From == from && l.To == to {
			return &out.Links[i]
		}
	}
	return nil
}

func devicesOfLinks(out Output, snap Snapshot) map[string]bool {
	dev := map[string]string{}
	for _, e := range snap.Entities {
		dev[e.ID] = e.VDCMID
	}
	m := map[string]bool{}
	for _, l := range out.Links {
		m[dev[l.From]+">"+dev[l.To]] = true
	}
	return m
}

// twinPair builds the two devices of an HA pair that carry the same service: the same name, the same SRT listener, the same label
// on the source, the input service and the outputs.
func twinPair(s *scenario, group, mode string, label func(dev string) (inLabel, outLabel string)) (e, w chainIDs) {
	s.device("E", "192.0.2.71").device("W", "198.51.100.17").pair(group, "pair", mode, "E", "W")
	mk := func(dev, ip string) chainIDs {
		inL, outL := label(dev)
		in := []Key{peerKey("srt", DirIn, ip, 10000, "listener")}
		out := []Key{peerKey("srt", DirOut, ip, 10001, "listener")}
		if inL != "" {
			in = append(in, chanKey(DirIn, inL))
		}
		if outL != "" {
			out = append(out, chanKey(DirOut, outL))
		}
		c := s.chain(dev, "OCI", 1, in, out)
		c.src.Attrs["mode"], c.src.Attrs["receptionPort"], c.src.Protocol = "Listener", float64(10000), "SRT"
		return c
	}
	return mk("E", "192.0.2.71"), mk("W", "198.51.100.17")
}

// Matrix 13 and the owner's case: the label of the services rides on both devices; one source still says the old name, so the label
// matches one way only. Whatever the labels say, two devices of one HA group are never chained by them.
func TestPairLabelAsymmetricIsNoLink(t *testing.T) {
	s := newScenario()
	e, w := twinPair(s, "ha", "active_active", func(dev string) (string, string) {
		if dev == "E" {
			return "tsx", "oci" // the source of E was not renamed
		}
		return "oci", "oci"
	})
	out := s.run()
	if l := linkSet(out); len(l) != 0 {
		t.Fatalf("the label between the two devices of a pair made links: %v", l)
	}
	if hasLink(out, e.ots.ID, w.src.ID) != nil {
		t.Fatal("the owner's link is back")
	}
	if len(out.Services.Services) != 1 || len(out.Services.Services[0].VDCMs) != 2 {
		t.Fatalf("the pair is one service by the label twin: %v", serviceSummary(out))
	}
}

func TestPairLabelSymmetricIsNoLink(t *testing.T) {
	s := newScenario()
	twinPair(s, "ha", "active_standby", func(string) (string, string) { return "oci", "oci" })
	if l := linkSet(s.run()); len(l) != 0 {
		t.Fatalf("links: %v", l)
	}
}

// Matrix 3: a pool is a group too.
func TestPoolMembersAreNotChainedByALabel(t *testing.T) {
	s := newScenario()
	for _, d := range []string{"A", "B", "C"} {
		s.device(d, "10.0.0."+string(d[0]-'A'+1))
		s.chain(d, "X", 1, []Key{chanKey(DirIn, "x")}, []Key{chanKey(DirOut, "x")})
	}
	s.haGroup("pool", "A", "B", "C")
	for i := range s.devs {
		s.devs[i].HAType = "pool"
	}
	if l := linkSet(s.run()); len(l) != 0 {
		t.Fatalf("links: %v", l)
	}
}

// Matrix 4: devices that are no HA group: a label that matches both ways between two devices names no direction.
func TestLabelThatMatchesBothWaysNamesNoDirection(t *testing.T) {
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2")
	s.chain("A", "X", 1, []Key{chanKey(DirIn, "x")}, []Key{chanKey(DirOut, "x")})
	s.chain("B", "X", 1, []Key{chanKey(DirIn, "x")}, []Key{chanKey(DirOut, "x")})
	out := s.run()
	if l := linkSet(out); len(l) != 0 {
		t.Fatalf("links: %v", l)
	}
	snap := s.snapshot()
	var in string
	for _, e := range snap.Entities {
		if e.VDCMID == "B" && e.Kind == "source" {
			in = e.ID
		}
	}
	ex, ok := Explain(snap, in)
	if !ok {
		t.Fatal("no explain")
	}
	found := false
	for _, c := range ex.Trace.Candidates {
		if c.Fate == FateLabelSymmetric {
			found = true
		}
	}
	if !found {
		t.Fatalf("Explain does not say why: %+v", ex.Trace)
	}
	if !strings.Contains(strings.Join(ex.Summary, " "), "names no direction") {
		t.Fatalf("summary: %v", ex.Summary)
	}
}

// The label chain that is real stays: one direction only, between devices of no group.
func TestOneWayLabelChainBetweenUnrelatedDevicesStays(t *testing.T) {
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2")
	a := s.chain("A", "X", 1, []Key{chanKey(DirIn, "z")}, []Key{chanKey(DirOut, "x")})
	b := s.chain("B", "X", 1, []Key{chanKey(DirIn, "x")}, []Key{chanKey(DirOut, "y")})
	out := s.run()
	if l := hasLink(out, a.ots.ID, b.src.ID); l == nil || l.Rule != "channel_id" {
		t.Fatalf("a chain by label alone between unrelated devices is unchanged: %v", linkSet(out))
	}
}

// Matrix 10: a relay, main to backup, by a wire: the link is kept, flagged, and the chain is drawn honestly.
func TestRelayByAWireInsideAPairIsKept(t *testing.T) {
	s := newScenario().device("E", "192.0.2.71").device("W", "198.51.100.17").pair("ha", "pair", "active_standby", "E", "W")
	e := s.chain("E", "X", 1, []Key{peerKey("srt", DirIn, "192.0.2.71", 10000, "listener")}, []Key{peerKey("srt", DirOut, "198.51.100.17", 10000, "caller")})
	w := s.chain("W", "X", 1, []Key{peerKey("srt", DirIn, "198.51.100.17", 10000, "listener")}, []Key{peerKey("srt", DirOut, "10.9.9.9", 5000, "caller")})
	out := s.run()
	l := hasLink(out, e.ots.ID, w.src.ID)
	if l == nil {
		t.Fatalf("the relay link was dropped: %v", linkSet(out))
	}
	if !contains(l.Explanation.Notes, "group_internal") || l.Rule != "srt" {
		t.Fatalf("link: %+v", l)
	}
}

// Matrix 10 by FQDN: the caller of E names W by its registered host.
func TestRelayByFQDNInsideAPair(t *testing.T) {
	s := newScenario().device("E", "192.0.2.71").device("W", "198.51.100.17").pair("ha", "pair", "active_standby", "E", "W")
	s.host("W", "w.example.com")
	e := s.chain("E", "X", 1, []Key{peerKey("srt", DirIn, "192.0.2.71", 10000, "listener")}, []Key{peerKey("srt", DirOut, "w.example.com", 10000, "caller")})
	w := s.chain("W", "X", 1, []Key{peerKey("srt", DirIn, "198.51.100.17", 10000, "listener")}, nil)
	out := s.run()
	l := hasLink(out, e.ots.ID, w.src.ID)
	if l == nil || l.Explanation.Evidence[0].Via != "registered w.example.com" {
		t.Fatalf("%v %+v", linkSet(out), l)
	}
}

// Matrix 10: wires both ways between the two devices are a loop, not a relay.
func TestWiresBothWaysInsideAPairAreNoRelay(t *testing.T) {
	s := newScenario().device("E", "192.0.2.71").device("W", "198.51.100.17").pair("ha", "pair", "active_standby", "E", "W")
	s.chain("E", "X", 1, []Key{peerKey("srt", DirIn, "192.0.2.71", 10000, "listener")}, []Key{peerKey("srt", DirOut, "198.51.100.17", 10000, "caller")})
	s.chain("W", "X", 1, []Key{peerKey("srt", DirIn, "198.51.100.17", 10000, "listener")}, []Key{peerKey("srt", DirOut, "192.0.2.71", 10000, "caller")})
	if l := linkSet(s.run()); len(l) != 0 {
		t.Fatalf("links: %v", l)
	}
}

// Matrix 11: both devices send and listen to the same group: symmetry, not a relay.
func TestTwinOutputsOfOneGroupThatTheTwinAlsoListensToAreNoRelay(t *testing.T) {
	s := newScenario().device("E", "192.0.2.71").device("W", "198.51.100.17").pair("ha", "pair", "active_active", "E", "W")
	s.chain("E", "X", 1, []Key{udpIn("233.1.1.1", 5000, "")}, []Key{udpOut("233.1.1.1", 5000, "192.0.2.71")})
	s.chain("W", "X", 1, []Key{udpIn("233.1.1.1", 5000, "")}, []Key{udpOut("233.1.1.1", 5000, "198.51.100.17")})
	if l := linkSet(s.run()); len(l) != 0 {
		t.Fatalf("links: %v", l)
	}
	// With the twin not listening to it, the same wire is a relay.
	s2 := newScenario().device("E", "192.0.2.71").device("W", "198.51.100.17").pair("ha", "pair", "active_active", "E", "W")
	e := s2.chain("E", "X", 1, []Key{udpIn("233.9.9.9", 5000, "")}, []Key{udpOut("233.1.1.1", 5000, "192.0.2.71")})
	w := s2.chain("W", "X", 1, []Key{udpIn("233.1.1.1", 5000, "")}, []Key{udpOut("233.2.2.2", 5000, "198.51.100.17")})
	if hasLink(s2.run(), e.ots.ID, w.src.ID) == nil {
		t.Fatal("a multicast from one twin to the other is a relay")
	}
}

// Matrix 1, 2, 5, 6: the pair fed by a caller that names its devices by FQDN, IP, or both; one link per device, none between them.
func TestPairFedByCallersNamingThemByFQDNOrIP(t *testing.T) {
	for _, tc := range []struct {
		name         string
		toE, toW     string
		hostE, hostW string
		wantE, wantW bool
	}{
		{"by name", "e.example.com", "w.example.com", "e.example.com", "w.example.com", true, true},
		{"by IP", "192.0.2.71", "198.51.100.17", "e.example.com", "w.example.com", true, true},
		{"mixed", "e.example.com", "198.51.100.17", "e.example.com", "w.example.com", true, true},
		{"registered by IP, caller by name: nobody knows the name", "e.example.com", "w.example.com", "192.0.2.71", "198.51.100.17", false, false},
		{"case and trailing dot", "E.Example.COM.", "W.EXAMPLE.com", "e.example.com", "w.example.com", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScenario().device("U", "10.1.1.1").device("E", "192.0.2.71").device("W", "198.51.100.17").pair("ha", "pair", "active_active", "E", "W")
			s.host("E", tc.hostE).host("W", tc.hostW)
			u := s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, strings.ToLower(strings.TrimSuffix(tc.toE, ".")), 10000, "caller")})
			u2 := s.add("U", "output_ts", "out2", nil, peerKey("srt", DirOut, strings.ToLower(strings.TrimSuffix(tc.toW, ".")), 10000, "caller"))
			s.edge(u2.ID, u.osvc.ID, "contains")
			e := s.chain("E", "OCI", 1, []Key{peerKey("srt", DirIn, "192.0.2.71", 10000, "listener")}, nil)
			w := s.chain("W", "OCI", 1, []Key{peerKey("srt", DirIn, "198.51.100.17", 10000, "listener")}, nil)
			out := s.run()
			if got := hasLink(out, u.ots.ID, e.src.ID) != nil; got != tc.wantE {
				t.Errorf("U -> E: %v, links %v", got, linkSet(out))
			}
			if got := hasLink(out, u2.ID, w.src.ID) != nil; got != tc.wantW {
				t.Errorf("U -> W: %v, links %v", got, linkSet(out))
			}
			if d := devicesOfLinks(out, s.snapshot()); d["E>W"] || d["W>E"] {
				t.Errorf("a link between the devices of the pair: %v", d)
			}
		})
	}
}

// Matrix 15 and 5: DNS. A name that resolves to an address of a device links; an unresolved, pending or negative name does not; a
// stale answer (the last good one while DNS fails) still does; the answer is a snapshot input, so the run is deterministic.
func TestDNSNamesLinkOnlyWhenTheTableSaysSo(t *testing.T) {
	build := func(state string, addrs ...string) (Output, *Entity, *Entity) {
		s := newScenario().device("U", "10.1.1.1").device("T", "172.20.0.5")
		u := s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, "target.example.org", 9000, "caller")})
		tt := s.chain("T", "S", 1, []Key{peerKey("srt", DirIn, "172.20.0.5", 9000, "listener")}, nil)
		if state != "" {
			s.dns("target.example.org", state, addrs...)
		}
		return s.run(), u.ots, tt.src
	}
	for _, c := range []struct {
		state string
		addrs []string
		want  bool
	}{
		{hostid.StateOK, []string{"172.20.0.5"}, true},
		{hostid.StateStale, []string{"172.20.0.5"}, true},
		{hostid.StateNegative, nil, false},
		{hostid.StatePending, nil, false},
		{hostid.StateOK, []string{"203.0.113.9"}, false}, // resolves to an address of nobody
		{"", nil, false},
	} {
		out, from, to := build(c.state, c.addrs...)
		l := hasLink(out, from.ID, to.ID)
		if (l != nil) != c.want {
			t.Errorf("state %q %v: link %v, want %v", c.state, c.addrs, l != nil, c.want)
		}
		if l != nil && !strings.HasPrefix(l.Explanation.Evidence[0].Via, "dns target.example.org") {
			t.Errorf("via: %q", l.Explanation.Evidence[0].Via)
		}
	}
}

// The public address of a gateway that no interface lists: DNS of the device's own registered name makes it the device's address.
func TestCallerByThePublicAddressOfAGatewayLinks(t *testing.T) {
	s := newScenario().device("U", "10.1.1.1").device("G", "192.0.2.71")
	s.host("G", "gw.example.com")
	s.dns("gw.example.com", hostid.StateOK, "203.0.113.10")
	u := s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, "203.0.113.10", 10000, "caller")})
	g := s.chain("G", "S", 1, []Key{peerKey("srt", DirIn, "192.0.2.71", 10000, "listener"), peerKey("srt", DirIn, "203.0.113.10", 10000, "listener")}, nil)
	out := s.run()
	if hasLink(out, u.ots.ID, g.src.ID) == nil {
		t.Fatalf("%v", linkSet(out))
	}
}

// Matrix 17: the same private address at two sites. An IP literal reaches both (two groups: ambiguous); a name reaches its own.
func TestDuplicatePrivateAddressesNeedANameToTellThemApart(t *testing.T) {
	build := func(dest string) (Output, *Entity, *Entity, *Entity) {
		s := newScenario().device("U", "10.1.1.1").device("A", "192.0.2.71").device("B", "192.0.2.71")
		s.host("A", "a.site1.example").host("B", "b.site2.example")
		u := s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, dest, 10000, "caller")})
		a := s.chain("A", "S", 1, []Key{peerKey("srt", DirIn, "192.0.2.71", 10000, "listener")}, nil)
		b := s.chain("B", "S", 1, []Key{peerKey("srt", DirIn, "192.0.2.71", 10000, "listener")}, nil)
		return s.run(), u.ots, a.src, b.src
	}
	out, u, a, b := build("192.0.2.71")
	la, lb := hasLink(out, u.ID, a.ID), hasLink(out, u.ID, b.ID)
	if la == nil || lb == nil || la.Status != StatusAmbiguous || lb.Status != StatusAmbiguous {
		t.Fatalf("an address of two sites is ambiguous: %v", linkNames(out))
	}
	out, u, a, b = build("a.site1.example")
	if l := hasLink(out, u.ID, a.ID); l == nil || l.Status != StatusAuto {
		t.Fatalf("the name of site 1 reaches site 1: %v", linkNames(out))
	}
	if hasLink(out, u.ID, b.ID) != nil {
		t.Fatalf("and not the same address at site 2")
	}
}

// Matrix 22 (P6): localhost, loopback, unspecified hosts and port 0 identify nothing outside the device.
func TestLoopbackAndPortZeroAreNoCrossDeviceKeys(t *testing.T) {
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2").device("C", "10.0.0.3")
	httpOut := func(host string) Key {
		return Key{Type: "http_ts", Value: "http_ts:http://" + host + ":8091/delta/x", Direction: DirOut}
	}
	httpIn := func(host string) Key {
		return Key{Type: "http_ts", Value: "http_ts:http://" + host + ":8091/delta/x", Direction: DirIn}
	}
	a := s.chain("A", "X", 1, nil, []Key{httpOut("localhost")})
	b := s.chain("B", "Y", 1, nil, []Key{httpOut("127.0.0.1")})
	c := s.chain("C", "Z", 1, []Key{httpIn("localhost")}, nil)
	out := s.run()
	if l := linkSet(out); len(l) != 0 {
		t.Fatalf("localhost matched across devices: %v (%v %v %v)", l, a.ots.ID, b.ots.ID, c.src.ID)
	}
	// An output on localhost is the device serving: a pull by the device's address links.
	s2 := newScenario().device("A", "10.0.0.1").device("C", "10.0.0.3")
	a2 := s2.chain("A", "X", 1, nil, []Key{httpOut("localhost")})
	c2 := s2.chain("C", "Z", 1, []Key{httpIn("10.0.0.1")}, nil)
	l := hasLink(s2.run(), a2.ots.ID, c2.src.ID)
	if l == nil || l.Explanation.Evidence[0].Via != "self localhost" {
		t.Fatalf("a pull by address of a localhost server: %+v", l)
	}
	// Port 0 and unspecified hosts.
	s3 := newScenario().device("A", "10.0.0.1").device("C", "10.0.0.3")
	s3.chain("A", "X", 1, nil, []Key{peerKey("srt", DirOut, "10.0.0.3", 0, "caller")})
	s3.chain("C", "Z", 1, []Key{peerKey("srt", DirIn, "10.0.0.3", 0, "listener")}, nil)
	s3.chain("A", "W", 2, nil, []Key{peerKey("srt", DirOut, "0.0.0.0", 9000, "caller")})
	s3.chain("C", "V", 2, []Key{peerKey("srt", DirIn, "0.0.0.0", 9000, "listener")}, nil)
	if l := linkSet(s3.run()); len(l) != 0 {
		t.Fatalf("port 0 or 0.0.0.0 matched: %v", l)
	}
}

// Matrix 21: IPv6 literals match in any spelling; a link-local address names no device.
func TestIPv6LiteralsMatchInAnySpelling(t *testing.T) {
	s := newScenario().device("U", "10.1.1.1").device("T", "2001:db8::5")
	u := s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, "[2001:0DB8:0::5]", 9000, "caller")})
	tt := s.chain("T", "S", 1, []Key{peerKey("srt", DirIn, "[2001:db8::5]", 9000, "listener")}, nil)
	if hasLink(s.run(), u.ots.ID, tt.src.ID) == nil {
		t.Fatal("2001:0DB8:0::5 is 2001:db8::5")
	}
	// The same link-local address on two devices is no owner.
	tb := hostid.Build([]hostid.Device{{ID: "a", Addrs: []string{"fe80::1"}}, {ID: "b", Addrs: []string{"fe80::1"}}}, nil)
	if len(tb.OwnerOf("fe80::1").Devices) != 0 {
		t.Fatal("link-local must not own")
	}
}

// Determinism (P5): every scenario above gives the same links whatever the order of the snapshot, and twice in a row.
func TestScenariosAreOrderIndependent(t *testing.T) {
	s := newScenario().device("U", "10.1.1.1").device("E", "192.0.2.71").device("W", "198.51.100.17").pair("ha", "pair", "active_active", "E", "W")
	s.host("E", "e.example.com").host("W", "w.example.com")
	s.dns("far.example.org", hostid.StateOK, "192.0.2.71")
	u := s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, "e.example.com", 10000, "caller")})
	u2 := s.add("U", "output_ts", "out2", nil, peerKey("srt", DirOut, "far.example.org", 10000, "caller"))
	s.edge(u2.ID, u.osvc.ID, "contains")
	twinPair(s, "ha", "active_active", func(dev string) (string, string) {
		if dev == "E" {
			return "tsx", "oci"
		}
		return "oci", "oci"
	})
	base := s.run()
	want := fmt.Sprint(linkNames(base), serviceSummary(base))
	for seed := int64(1); seed <= 40; seed++ {
		got := Run(s.shuffled(seed))
		if g := fmt.Sprint(linkNames(got), serviceSummary(got)); g != want {
			t.Fatalf("seed %d: %s != %s", seed, g, want)
		}
	}
	if again := s.run(); !reflect.DeepEqual(linkNames(again), linkNames(base)) {
		t.Fatal("two runs differ")
	}
}

// Matrix 14: a device that moves to another address, or whose registered host changes: the link follows the snapshot, with no state.
func TestDeviceReIPAndRegistryChangeMoveTheLink(t *testing.T) {
	build := func(devIP, hostName string) (Output, *Entity, *Entity) {
		s := newScenario().device("U", "10.1.1.1").device("T", devIP)
		s.host("T", hostName)
		u := s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, "t.example.com", 9000, "caller")})
		tt := s.chain("T", "S", 1, []Key{peerKey("srt", DirIn, devIP, 9000, "listener")}, nil)
		return s.run(), u.ots, tt.src
	}
	if out, f, to := build("172.20.0.5", "t.example.com"); hasLink(out, f.ID, to.ID) == nil {
		t.Fatal("registered under the name the caller uses: linked")
	}
	if out, f, to := build("172.20.0.9", "t.example.com"); hasLink(out, f.ID, to.ID) == nil {
		t.Fatal("the device was re-addressed (its keys follow): still linked by the name")
	}
	if out, f, to := build("172.20.0.5", "other.example.com"); hasLink(out, f.ID, to.ID) != nil {
		t.Fatal("registered under another name: the caller's name belongs to nobody")
	}
}

// A short name is the first label of a registered FQDN, when it is unique; a short name that two devices share matches neither alone.
func TestShortNameNeedsAUniqueFirstLabel(t *testing.T) {
	build := func(second string) Output {
		s := newScenario().device("U", "10.1.1.1").device("A", "172.20.0.5").device("B", "172.20.0.6")
		s.host("A", "gw1.east.example.com").host("B", second)
		s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, "gw1", 9000, "caller")})
		s.chain("A", "S", 1, []Key{peerKey("srt", DirIn, "172.20.0.5", 9000, "listener")}, nil)
		s.chain("B", "S", 1, []Key{peerKey("srt", DirIn, "172.20.0.6", 9000, "listener")}, nil)
		return s.run()
	}
	if n := len(build("gw2.west.example.com").Links); n != 1 {
		t.Fatalf("a unique first label: %d links", n)
	}
	// Two devices answer to gw1: the name stands for both, deterministically (two links, one per device that claims it).
	if out := build("gw1.west.example.com"); len(out.Links) != 2 {
		t.Fatalf("a short name that two devices share stands for both: %v", linkSet(out))
	}
}

// S1 of an internal note that is not part of this repository: right after a restart every name is pending. A stored link that only a DNS answer supported
// stays until the name is answered; it goes when the answer no longer leads there, the name does not resolve, or no key names it.
func TestStoredDNSLinkSurvivesAPendingName(t *testing.T) {
	build := func(state string, addrs ...string) (Snapshot, Output, *Entity, *Entity) {
		s := newScenario().device("U", "10.1.1.1").device("T", "172.20.0.5")
		u := s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, "target.example.org", 9000, "caller")})
		tt := s.chain("T", "S", 1, []Key{peerKey("srt", DirIn, "172.20.0.5", 9000, "listener")}, nil)
		s.dns("target.example.org", state, addrs...)
		return s.snapshot(), s.run(), u.ots, tt.src
	}
	_, steady, from, to := build(hostid.StateOK, "172.20.0.5")
	l := hasLink(steady, from.ID, to.ID)
	if l == nil {
		t.Fatal("no link in the steady state")
	}
	stored := []StoredLink{{From: l.From, To: l.To, Rule: l.Rule, Confidence: l.Confidence, Status: l.Status, Explanation: l.Explanation}}
	for _, c := range []struct {
		state string
		addrs []string
		want  bool
	}{
		{hostid.StatePending, nil, true},
		{hostid.StateNegative, nil, false},
		{hostid.StateOK, []string{"203.0.113.9"}, false},
		{hostid.StateOK, []string{"172.20.0.5"}, true},
	} {
		snap, _, _, _ := build(c.state, c.addrs...)
		snap.Links = stored
		out := Run(snap)
		if got := hasLink(out, from.ID, to.ID) != nil; got != c.want {
			t.Errorf("state %s %v: link %v, want %v", c.state, c.addrs, got, c.want)
		}
		if c.state == hostid.StatePending {
			if len(out.Services.Services) != 1 || len(out.Services.Services[0].VDCMs) != 2 {
				t.Errorf("the service must stay joined while the name is pending: %v", serviceSummary(out))
			}
		}
	}
	// No pending entry in the table at all (a name no key carries any more, or no resolver): the stored link is not kept.
	snap, _, _, _ := build(hostid.StatePending)
	snap.Links, snap.Hosts = stored, nil
	if hasLink(Run(snap), from.ID, to.ID) != nil {
		t.Error("without a pending entry the link is not kept")
	}
	// A link a name of the registry supports does not wait for anything.
	snap, _, _, _ = build(hostid.StatePending)
	snap.Links = []StoredLink{{From: l.From, To: l.To, Rule: l.Rule, Confidence: l.Confidence, Status: l.Status,
		Explanation: Explanation{Evidence: []Evidence{{Rule: "srt", Key: "srt:172.20.0.5:9000", Via: "registered target.example.org"}}}}}
	if hasLink(Run(snap), from.ID, to.ID) != nil {
		t.Error("a registered name is a fact: nothing to wait for")
	}
}

// S3: an address that a second site owns, without a listener on that port, is no candidate: one auto link, as the engine always made.
func TestSharedAddressWithoutAListenerStaysAnAutoLink(t *testing.T) {
	s := newScenario().device("U", "10.1.1.1").device("A", "192.0.2.71").device("B", "192.0.2.71")
	u := s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, "192.0.2.71", 10000, "caller")})
	a := s.chain("A", "S", 1, []Key{peerKey("srt", DirIn, "192.0.2.71", 10000, "listener")}, nil)
	s.chain("B", "S2", 1, []Key{peerKey("srt", DirIn, "192.0.2.71", 20000, "listener")}, nil)
	out := s.run()
	l := hasLink(out, u.ots.ID, a.src.ID)
	if l == nil || l.Status != StatusAuto || len(out.Links) != 1 {
		t.Fatalf("%v", linkNames(out))
	}
	if len(out.Services.Services) < 1 {
		t.Fatal("no services")
	}
	joinedUA := false
	for _, x := range out.Services.Services {
		if _, ok := x.Members[u.ots.ID]; ok {
			_, joinedUA = x.Members[a.src.ID]
		}
	}
	if !joinedUA {
		t.Fatal("U and A must be one service")
	}
	// Many callers of one listener are no ambiguity either.
	s2 := newScenario().device("L", "10.0.0.9").device("C1", "10.0.0.1").device("C2", "10.0.0.2")
	l1 := s2.chain("L", "S", 1, nil, []Key{peerKey("srt", DirOut, "10.0.0.9", 9000, "listener")})
	s2.chain("C1", "S", 1, []Key{peerKey("srt", DirIn, "10.0.0.9", 9000, "caller")}, nil)
	s2.chain("C2", "S", 1, []Key{peerKey("srt", DirIn, "10.0.0.9", 9000, "caller")}, nil)
	for _, k := range s2.run().Links {
		if k.From == l1.ots.ID && k.Status != StatusAuto {
			t.Fatalf("two callers of one listener: %+v", k)
		}
	}
}

// S6: a wire chain whose labels ride end to end: the reverse label link is not a link.
func TestReverseLabelNextToAWireIsNoLink(t *testing.T) {
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2")
	a := s.chain("A", "X", 1, []Key{chanKey(DirIn, "x")}, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1"), chanKey(DirOut, "x")})
	b := s.chain("B", "X", 1, []Key{udpIn("233.1.1.1", 5000, ""), chanKey(DirIn, "x")}, []Key{chanKey(DirOut, "x")})
	out := s.run()
	if hasLink(out, a.ots.ID, b.src.ID) == nil {
		t.Fatalf("the wire is gone: %v", linkNames(out))
	}
	if hasLink(out, b.ots.ID, a.src.ID) != nil {
		t.Fatalf("the label that rides on the chain made a reverse link: %v", linkNames(out))
	}
}

// S9: a twin loop written with a name is recognised as the loop it is.
func TestTwinLoopWrittenWithANameIsRecognised(t *testing.T) {
	s := newScenario().device("E", "192.0.2.71").device("W", "198.51.100.17").pair("ha", "pair", "active_active", "E", "W")
	s.host("W", "w.example.com")
	e := s.chain("E", "X", 1, []Key{peerKey("srt", DirIn, "192.0.2.71", 10000, "listener")}, []Key{peerKey("srt", DirOut, "w.example.com", 10000, "caller")})
	w := s.chain("W", "X", 1, []Key{peerKey("srt", DirIn, "198.51.100.17", 10000, "listener")}, []Key{peerKey("srt", DirOut, "w.example.com", 10000, "caller")})
	if hasLink(s.run(), e.ots.ID, w.src.ID) != nil {
		t.Fatal("E and W send the very key E would send to W: twin symmetry, no relay")
	}
}

// S7: the kill switch of the host identity: keys match as stored. The label rules stay (they are not host identity).
func TestHostFormsOffMatchesKeysAsStored(t *testing.T) {
	s := newScenario().device("U", "10.1.1.1").device("T", "172.20.0.5")
	s.host("T", "t.example.com")
	u := s.chain("U", "S", 1, nil, []Key{peerKey("srt", DirOut, "t.example.com", 9000, "caller")})
	tt := s.chain("T", "S", 1, []Key{peerKey("srt", DirIn, "172.20.0.5", 9000, "listener")}, nil)
	if hasLink(s.run(), u.ots.ID, tt.src.ID) == nil {
		t.Fatal("on: the registered name links")
	}
	snap := s.snapshot()
	snap.NoHostForms = true
	if hasLink(Run(snap), u.ots.ID, tt.src.ID) != nil {
		t.Fatal("off: a name matches only an equal key text")
	}
	// Loopback keys match as stored again (the old behaviour) with the switch off.
	s2 := newScenario().device("A", "10.0.0.1").device("C", "10.0.0.3")
	k := Key{Type: "http_ts", Value: "http_ts:http://localhost:8091/x", Direction: DirOut}
	ki := Key{Type: "http_ts", Value: "http_ts:http://localhost:8091/x", Direction: DirIn}
	a := s2.chain("A", "X", 1, nil, []Key{k})
	c := s2.chain("C", "Z", 1, []Key{ki}, nil)
	snap = s2.snapshot()
	if hasLink(Run(snap), a.ots.ID, c.src.ID) != nil {
		t.Fatal("on: localhost is no cross-device key")
	}
	snap.NoHostForms = true
	if hasLink(Run(snap), a.ots.ID, c.src.ID) == nil {
		t.Fatal("off: the stored keys are equal")
	}
}

// fanoutDevice adds, on dev, one input (a source with one input service) processed by two processing services that deliver differently named
// output services on output TSs of their own: the programme split of docs/DESIGN_PROGRAMME_LEVEL.md.
func fanoutDevice(s *scenario, dev string, in []Key, outA, outB []Key) (src, otsA, otsB *Entity) {
	src = s.add(dev, "source", "in", nil, in...)
	isvc := s.add(dev, "input_service", "Soccer", map[string]any{"serviceId": float64(1), "serviceSystemName": "Soccer", "sourceId": src.NativeID})
	s.edge(src.ID, isvc.ID, "contains")
	for _, p := range []struct {
		name string
		out  []Key
		ots  **Entity
	}{{"Soccer", outA, &otsA}, {"OCI", outB, &otsB}} {
		pr := s.add(dev, "processing_service", p.name, map[string]any{"sid": float64(1)})
		os := s.add(dev, "output_service", p.name, map[string]any{"sid": float64(1)})
		ts := s.add(dev, "output_ts", "out "+p.name, nil, p.out...)
		*p.ots = ts
		s.edge(isvc.ID, pr.ID, "processes")
		s.edge(pr.ID, os.ID, "routes")
		s.edge(ts.ID, os.ID, "contains")
	}
	return src, otsA, otsB
}

func holdingService(out Output, id string) *XService {
	for i, x := range out.Services.Services {
		if _, ok := x.Members[id]; ok {
			return &out.Services.Services[i]
		}
	}
	return nil
}

// A link out of one programme joins only that programme.
func TestLinkJoinsOnlyTheProgrammeWhoseOutputItCarries(t *testing.T) {
	s := newScenario().device("D", "10.0.0.1").device("T", "10.0.0.2")
	_, soccer, oci := fanoutDevice(s, "D", []Key{udpIn("233.1.1.1", 5000, "")}, []Key{udpOut("233.9.1.1", 5000, "10.0.0.1")}, []Key{udpOut("233.9.2.2", 5000, "10.0.0.1")})
	tt := s.chain("T", "OCI", 1, []Key{udpIn("233.9.2.2", 5000, "")}, []Key{udpOut("233.8.8.8", 5000, "10.0.0.2")})
	for _, off := range []bool{false, true} {
		snap := s.snapshot()
		snap.NoProgrammeSplit = off
		out := Run(snap)
		a, b, tsvc := holdingService(out, soccer.ID), holdingService(out, oci.ID), holdingService(out, tt.src.ID)
		if a == nil || b == nil || tsvc == nil {
			t.Fatalf("off=%v: something is in no service", off)
		}
		if off {
			if a.Anchor != b.Anchor || tsvc.Anchor != a.Anchor {
				t.Fatalf("switched off the fan-out and what it feeds are one service")
			}
			continue
		}
		if a.Anchor == b.Anchor {
			t.Fatalf("two programmes, one service")
		}
		if tsvc.Anchor != b.Anchor {
			t.Fatalf("the downstream device joins the OCI programme only: %q holds it, OCI is %q, Soccer %q", tsvc.Name, b.Name, a.Name)
		}
		if len(a.VDCMs) != 1 {
			t.Fatalf("the Soccer programme stays on its own device: %v", a.VDCMs)
		}
	}
}

// What feeds the shared input feeds both programmes (it is the input of both chains): the feeding service, the two programmes and what they feed
// are one service, as a fan-out downstream of one upstream always was. The split keeps programmes apart where they have no common upstream (the
// lab's file input); a shared upstream is documented as the limit of it.
func TestUpstreamOfASharedInputReachesBothProgrammes(t *testing.T) {
	s := newScenario().device("D", "10.0.0.1").device("U", "10.0.0.3")
	_, soccer, oci := fanoutDevice(s, "D", []Key{udpIn("233.1.1.1", 5000, "")}, []Key{udpOut("233.9.1.1", 5000, "10.0.0.1")}, []Key{udpOut("233.9.2.2", 5000, "10.0.0.1")})
	up := s.chain("U", "Feed", 1, []Key{udpIn("233.7.7.7", 5000, "")}, []Key{udpOut("233.1.1.1", 5000, "10.0.0.3")})
	out := s.run()
	a, b, u := holdingService(out, soccer.ID), holdingService(out, oci.ID), holdingService(out, up.ots.ID)
	if a == nil || b == nil || u == nil || a.Anchor != b.Anchor || u.Anchor != a.Anchor {
		t.Fatalf("%v", serviceSummary(out))
	}
}

// an internal note that is not part of this repository S2: both devices of an HA pair fan the same input out into two programmes. The pair is two services of two devices
// (Soccer on both, OCI on both), whatever joins the twins (a channel label, the same input key, the name and the input); never four services
// (a channel label counted twice for the shared source) and never one (every twin edge matching every pair).
func TestPairThatFansOutTheSameInputIsOneTwoDeviceServicePerProgramme(t *testing.T) {
	for name, in := range map[string]func(ip string) []Key{
		"channel label only (SRT listeners on each device's own address)": func(ip string) []Key {
			return []Key{peerKey("srt", DirIn, ip, 10000, "listener"), chanKey(DirIn, "tsx")}
		},
		"the same multicast input key on both": func(string) []Key { return []Key{udpIn("233.1.1.1", 5000, "")} },
		"nothing but names and the input (listener ports)": func(ip string) []Key {
			return []Key{peerKey("srt", DirIn, ip, 10000, "listener")}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newScenario().device("E", "192.0.2.71").device("W", "198.51.100.17").pair("ha", "pair", "active_active", "E", "W")
			ps := map[string][2]*Entity{}
			for _, d := range []struct{ dev, ip string }{{"E", "192.0.2.71"}, {"W", "198.51.100.17"}} {
				src, soccer, oci := fanoutDevice(s, d.dev, in(d.ip), []Key{chanKey(DirOut, "soccer")}, []Key{chanKey(DirOut, "oci")})
				src.Attrs["mode"], src.Attrs["receptionPort"], src.Protocol = "Listener", float64(10000), "SRT"
				ps[d.dev] = [2]*Entity{soccer, oci}
			}
			for _, model := range []string{"", "groups"} {
				snap := s.snapshot()
				snap.Model = model
				out := Run(snap)
				for k := 0; k < 2; k++ {
					a, b := holdingService(out, ps["E"][k].ID), holdingService(out, ps["W"][k].ID)
					if a == nil || b == nil || a.Anchor != b.Anchor || len(a.VDCMs) != 2 {
						t.Fatalf("model %q: programme %d is not one two-device service: %v", model, k, serviceSummary(out))
					}
				}
				if holdingService(out, ps["E"][0].ID).Anchor == holdingService(out, ps["E"][1].ID).Anchor {
					t.Fatalf("model %q: the two programmes became one service: %v", model, serviceSummary(out))
				}
				if n := len(out.Services.Services); n != 2 {
					t.Fatalf("model %q: %d services, want 2: %v", model, n, serviceSummary(out))
				}
			}
			// The switch off is the old picture: the fan-out of both devices is one service.
			snap := s.snapshot()
			snap.NoProgrammeSplit = true
			if n := len(Run(snap).Services.Services); n != 1 {
				t.Fatalf("switched off: %d services, want 1", n)
			}
		})
	}
}

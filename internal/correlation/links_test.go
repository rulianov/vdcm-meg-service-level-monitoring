package correlation

import (
	"fmt"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// want describes one expected link; status "" means auto.
type want struct {
	from, to   *Entity
	status     string
	minConf    float64
	maxConf    float64
	provisonal bool
}

func checkLinks(t *testing.T, out Output, exp ...want) {
	t.Helper()
	got := linkMap(out)
	if len(got) != len(exp) {
		t.Errorf("got %d links, want %d: %v", len(got), len(exp), linkNames(out))
	}
	for _, w := range exp {
		l, ok := got[w.from.ID+" -> "+w.to.ID]
		if !ok {
			t.Errorf("missing link %s -> %s; have %v", w.from.ID, w.to.ID, linkNames(out))
			continue
		}
		st := w.status
		if st == "" {
			st = StatusAuto
		}
		if l.Status != st {
			t.Errorf("%s -> %s: status %s, want %s", w.from.ID, w.to.ID, l.Status, st)
		}
		if w.minConf > 0 && l.Confidence < w.minConf-0.001 {
			t.Errorf("%s -> %s: confidence %.2f, want at least %.2f (%+v)", w.from.ID, w.to.ID, l.Confidence, w.minConf, l.Explanation.Adjustments)
		}
		if w.maxConf > 0 && l.Confidence > w.maxConf+0.001 {
			t.Errorf("%s -> %s: confidence %.2f, want at most %.2f", w.from.ID, w.to.ID, l.Confidence, w.maxConf)
		}
		if w.provisonal != l.Explanation.Provisional {
			t.Errorf("%s -> %s: provisional=%v, want %v", w.from.ID, w.to.ID, l.Explanation.Provisional, w.provisonal)
		}
	}
}

func TestMulticastChain(t *testing.T) { // COR-01
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1")
	g := s.chain("G", "news", 1, []Key{plainKey("ts_ident", DirIn, "1:1")}, []Key{udpOut("233.31.1.11", 50000, "10.0.0.1")})
	x := s.chain("X", "news", 1, []Key{udpIn("233.31.1.11", 50000, "")}, nil)
	out := s.run()
	checkLinks(t, out, want{from: g.ots, to: x.src, minConf: 0.90})
	if out.Links[0].Rule != "udp" || out.Links[0].Explanation.Resolution != "single" {
		t.Errorf("rule/resolution: %+v", out.Links[0])
	}
}

func TestNoSelfLink(t *testing.T) {
	s := newScenario().device("G", "10.0.0.1")
	s.chain("G", "loop", 1, []Key{udpIn("233.1.1.1", 5000, "")}, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
	if out := s.run(); len(out.Links) != 0 {
		t.Errorf("a device linked to itself: %v", linkNames(out))
	}
}

func TestSenderAddressResolvesGroupAmbiguity(t *testing.T) {
	// Two gateways on different data networks send the same group; the
	// transcoder's source names the sender (docs/ARCHITECTURE.md §7.6).
	build := func(sender string) (*scenario, *Entity, *Entity, *Entity) {
		s := newScenario().device("A", "203.0.113.109").device("B", "198.51.100.102").device("X", "198.51.100.12")
		a := s.chain("A", "c", 1, nil, []Key{udpOut("233.36.1.1", 50000, "203.0.113.109")})
		b := s.chain("B", "c", 1, nil, []Key{udpOut("233.36.1.1", 50000, "198.51.100.102")})
		x := s.chain("X", "c", 1, []Key{udpIn("233.36.1.1", 50000, sender)}, nil)
		return s, a.ots, b.ots, x.src
	}
	t.Run("sender names A", func(t *testing.T) {
		s, a, _, x := build("203.0.113.109")
		checkLinks(t, s.run(), want{from: a, to: x, minConf: 0.94})
	})
	t.Run("sender names B", func(t *testing.T) {
		s, _, b, x := build("198.51.100.102")
		checkLinks(t, s.run(), want{from: b, to: x, minConf: 0.94})
	})
	t.Run("no sender is ambiguous", func(t *testing.T) {
		s, a, b, x := build("")
		out := s.run()
		checkLinks(t, out, want{from: a, to: x, status: StatusAmbiguous, provisonal: true}, want{from: b, to: x, status: StatusAmbiguous})
		if out.Links[0].Explanation.Candidates != 2 || out.Links[0].Explanation.Resolution != "ambiguous" {
			t.Errorf("explanation: %+v", out.Links[0].Explanation)
		}
	})
	t.Run("sender owned by the device but not the output", func(t *testing.T) {
		// B sends from a second interface address; the output's own sender
		// attribute says another one.
		s, a, b, x := build("198.51.100.103")
		s.devs[1].Addrs = canonAddrs(append(s.devs[1].Addrs, "198.51.100.103"))
		_ = a
		out := s.run()
		checkLinks(t, out, want{from: b, to: x, minConf: 0.93})
		if st := out.Links[0].Explanation.Sender.State; st != "device" {
			t.Errorf("sender state %q, want device", st)
		}
	})
	t.Run("sender nobody owns keeps the candidates with a penalty", func(t *testing.T) {
		s, a, b, x := build("10.9.9.9")
		out := s.run()
		checkLinks(t, out, want{from: a, to: x, status: StatusAmbiguous, provisonal: true, maxConf: 0.82}, want{from: b, to: x, status: StatusAmbiguous, maxConf: 0.82})
		if !strings.Contains(strings.Join(out.Links[0].Explanation.Notes, ","), "sender_mismatch") {
			t.Errorf("notes %v", out.Links[0].Explanation.Notes)
		}
	})
	t.Run("sender is the input's own device: loopback, no link", func(t *testing.T) {
		s, _, _, _ := build("198.51.100.12")
		if out := s.run(); len(out.Links) != 0 {
			t.Errorf("links for a loopback input: %v", linkNames(out))
		}
	})
}

func TestSSMSameGroupDifferentSenders(t *testing.T) { // COR-02
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2").device("X", "10.0.1.1").device("Y", "10.0.1.2")
	a := s.chain("A", "s", 1, nil, []Key{udpOut("232.1.1.1", 5000, "10.0.0.1")})
	b := s.chain("B", "s", 1, nil, []Key{udpOut("232.1.1.1", 5000, "10.0.0.2")})
	x := s.chain("X", "s", 1, []Key{udpIn("232.1.1.1", 5000, "10.0.0.1")}, nil)
	y := s.chain("Y", "s", 1, []Key{udpIn("232.1.1.1", 5000, "10.0.0.2")}, nil)
	checkLinks(t, s.run(), want{from: a.ots, to: x.src, minConf: 0.94}, want{from: b.ots, to: y.src, minConf: 0.94})
}

func TestUnicastToInterfaceAlias(t *testing.T) { // COR-03
	// The upstream sends to 10.0.1.50, an alias of X's data interface; X's
	// unicast input is keyed by every address of the interface.
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1", "10.0.1.50")
	g := s.chain("G", "u", 1, nil, []Key{udpOut("10.0.1.50", 6000, "10.0.0.1")})
	in := []Key{
		{Type: "udp", Value: "udp:10.0.1.1:6000", Direction: DirIn, Attrs: map[string]string{"unicast": "true"}},
		{Type: "udp", Value: "udp:10.0.1.50:6000", Direction: DirIn, Attrs: map[string]string{"unicast": "true"}},
	}
	x := s.chain("X", "u", 1, in, nil)
	checkLinks(t, s.run(), want{from: g.ots, to: x.src, minConf: 0.90})
}

func TestSRT(t *testing.T) {
	tests := []struct {
		name    string
		out, in Key
		linked  bool
	}{
		{"caller out to listener in (COR-04)", peerKey("srt", DirOut, "10.0.3.20", 7001, "caller"), peerKey("srt", DirIn, "10.0.3.20", 7001, "listener"), true},
		{"listener out from caller in, stream ID on the caller (COR-05)", peerKey("srt", DirOut, "10.0.0.9", 9000, "listener"), peerKey("srt", DirIn, "10.0.0.9", 9000, "caller", "streamId", "abc"), true},
		{"two listeners never connect", peerKey("srt", DirOut, "10.0.3.20", 7001, "listener"), peerKey("srt", DirIn, "10.0.3.20", 7001, "listener"), false},
		{"two callers never connect", peerKey("srt", DirOut, "10.0.3.20", 7001, "caller"), peerKey("srt", DirIn, "10.0.3.20", 7001, "caller"), false},
		{"other port", peerKey("srt", DirOut, "10.0.3.20", 7002, "caller"), peerKey("srt", DirIn, "10.0.3.20", 7001, "listener"), false},
		{"differing stream IDs", peerKey("srt", DirOut, "10.0.3.20", 7001, "caller", "streamId", "a"), peerKey("srt", DirIn, "10.0.3.20", 7001, "listener", "streamId", "b"), false},
		{"rist (COR-06)", peerKey("rist", DirOut, "10.0.3.20", 7001, "caller"), peerKey("rist", DirIn, "10.0.3.20", 7001, "listener"), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newScenario().device("A", "10.0.0.1").device("B", "10.0.3.20")
			a := s.chain("A", "c", 1, nil, []Key{tc.out})
			b := s.chain("B", "c", 1, []Key{tc.in}, nil)
			out := s.run()
			if !tc.linked {
				if len(out.Links) != 0 {
					t.Fatalf("unexpected links %v", linkNames(out))
				}
				return
			}
			checkLinks(t, out, want{from: a.ots, to: b.src, minConf: 0.90})
		})
	}
}

func TestWeakKeysHaveLowerConfidence(t *testing.T) { // COR-06, COR-07
	tests := []struct {
		name    string
		out, in Key
		max     float64
	}{
		{"zixi by name only", plainKey("zixi", DirOut, "zixi:news"), plainKey("zixi", DirIn, "zixi:news"), 0.80},
		{"zixi with address", plainKey("zixi", DirOut, "zixi:10.0.0.1:2077/news"), plainKey("zixi", DirIn, "zixi:10.0.0.1:2077/news"), 0},
		{"rtmp stream key only", Key{Type: "rtmp", Value: "rtmp:abc", Direction: DirOut, Attrs: map[string]string{"form": "stream_key"}}, Key{Type: "rtmp", Value: "rtmp:abc", Direction: DirIn, Attrs: map[string]string{"form": "stream_key"}}, 0.80},
		{"http ts by url", plainKey("http_ts", DirOut, "http_ts:http://10.0.0.1:8080/live/a"), plainKey("http_ts", DirIn, "http_ts:http://10.0.0.1:8080/live/a"), 0},
		{"abr url", plainKey("abr_url", DirOut, "abr_url:http://10.0.0.1/hls/a"), plainKey("abr_url", DirIn, "abr_url:http://10.0.0.1/hls/a"), 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newScenario().device("A", "10.0.0.1").device("B", "10.0.3.20")
			a := s.chain("A", "c", 1, nil, []Key{tc.out})
			b := s.chain("B", "c", 1, []Key{tc.in}, nil)
			out := s.run()
			checkLinks(t, out, want{from: a.ots, to: b.src, minConf: 0.6, maxConf: tc.max})
		})
	}
}

func TestChannelID(t *testing.T) {
	t.Run("channel ID alone links at 0.95 or more (label only)", func(t *testing.T) {
		s := newScenario().device("A", "10.0.0.1").device("B", "10.0.3.20")
		a := s.chain("A", "c", 1, nil, []Key{chanKey(DirOut, "ultra")})
		b := s.chain("B", "c", 1, []Key{chanKey(DirIn, "ultra")}, nil)
		out := s.run()
		checkLinks(t, out, want{from: a.ots, to: b.src, minConf: 0.95, maxConf: 0.99})
		if !contains(out.Links[0].Explanation.Notes, "label_only") {
			t.Errorf("notes %v", out.Links[0].Explanation.Notes)
		}
	})
	t.Run("channel and protocol agree: confidence raised", func(t *testing.T) {
		s := newScenario().device("A", "10.0.0.1").device("B", "10.0.3.20")
		a := s.chain("A", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1"), chanKey(DirOut, "ultra")})
		b := s.chain("B", "c", 1, []Key{udpIn("233.1.1.1", 5000, ""), chanKey(DirIn, "ultra")}, nil)
		checkLinks(t, s.run(), want{from: a.ots, to: b.src, minConf: 0.98})
	})
	t.Run("different channel IDs lower a protocol match and are reported (COR-09)", func(t *testing.T) {
		s := newScenario().device("A", "10.0.0.1").device("B", "10.0.3.20")
		a := s.chain("A", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1"), chanKey(DirOut, "ultra")})
		b := s.chain("B", "c", 1, []Key{udpIn("233.1.1.1", 5000, ""), chanKey(DirIn, "nba")}, nil)
		out := s.run()
		checkLinks(t, out, want{from: a.ots, to: b.src, minConf: 0.6, maxConf: 0.65})
		if !contains(out.Links[0].Explanation.Notes, "channel_conflict") {
			t.Errorf("notes %v", out.Links[0].Explanation.Notes)
		}
		// A protocol-only match scores higher.
		s2 := newScenario().device("A", "10.0.0.1").device("B", "10.0.3.20")
		s2.chain("A", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
		s2.chain("B", "c", 1, []Key{udpIn("233.1.1.1", 5000, "")}, nil)
		if p := s2.run().Links[0].Confidence; p <= out.Links[0].Confidence {
			t.Errorf("protocol-only %.2f should beat conflicting channels %.2f", p, out.Links[0].Confidence)
		}
	})
	t.Run("a channel carried end to end does not link non-adjacent hops", func(t *testing.T) {
		s := newScenario().device("G", "10.0.0.1").device("T", "10.0.1.1").device("P", "10.0.2.1")
		s.chain("G", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1"), chanKey(DirOut, "x")})
		tc := s.chain("T", "c", 1, []Key{udpIn("233.1.1.1", 5000, ""), chanKey(DirIn, "x")}, []Key{udpOut("233.2.2.2", 5000, "10.0.1.1"), chanKey(DirOut, "x")})
		p := s.chain("P", "c", 1, []Key{udpIn("233.2.2.2", 5000, ""), chanKey(DirIn, "x")}, nil)
		out := s.run()
		if len(out.Links) != 2 {
			t.Fatalf("links: %v", linkNames(out))
		}
		l := linkMap(out)[tc.ots.ID+" -> "+p.src.ID]
		if l.Status != StatusAuto {
			t.Errorf("T -> P should be auto, got %+v", l)
		}
	})
	t.Run("placeholder channel IDs are ignored (COR-10)", func(t *testing.T) {
		s := newScenario()
		for i := 0; i < 30; i++ {
			d := fmt.Sprintf("D%d", i)
			s.device(d, fmt.Sprintf("10.0.%d.1", i))
			s.chain(d, "c", 1, []Key{chanKey(DirIn, "content_name")}, []Key{chanKey(DirOut, "content_name")})
		}
		out := s.run()
		if len(out.Links) != 0 || len(out.NonIdentifying) != 0 {
			t.Errorf("placeholder produced links %v or non-identifying keys %v", linkNames(out), out.NonIdentifying)
		}
		for _, x := range out.Services.Services {
			if len(x.VDCMs) > 1 {
				t.Errorf("giant component: %v", x.VDCMs)
			}
		}
	})
}

func TestTwoCandidatesInOneHAGroupAreLegs(t *testing.T) { // COR-15
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2").device("X", "10.0.1.1").haGroup("g1", "A", "B")
	a := s.chain("A", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
	b := s.chain("B", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.2")})
	x := s.chain("X", "c", 1, []Key{udpIn("233.1.1.1", 5000, "")}, nil)
	out := s.run()
	checkLinks(t, out, want{from: a.ots, to: x.src, minConf: 0.90}, want{from: b.ots, to: x.src, minConf: 0.90})
	if r := out.Links[0].Explanation.Resolution; r != "legs" {
		t.Errorf("resolution %q, want legs", r)
	}
}

func TestPinRejectSurviveRuns(t *testing.T) { // COR-17
	build := func() (*scenario, *Entity, *Entity, *Entity) {
		s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2").device("X", "10.0.1.1")
		a := s.chain("A", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
		b := s.chain("B", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.2")})
		x := s.chain("X", "c", 1, []Key{udpIn("233.1.1.1", 5000, "")}, nil)
		return s, a.ots, b.ots, x.src
	}
	t.Run("pin one candidate: it wins, the other disappears", func(t *testing.T) {
		s, a, b, x := build()
		s.links = []StoredLink{{ID: "1", From: b.ID, To: x.ID, Status: StatusPinned, DecidedBy: "ann"}}
		checkLinks(t, s.run(), want{from: b, to: x, status: StatusPinned})
		_ = a
	})
	t.Run("reject one candidate: the other is the single candidate", func(t *testing.T) {
		s, a, b, x := build()
		s.links = []StoredLink{{ID: "1", From: b.ID, To: x.ID, Status: StatusRejected, DecidedBy: "ann"}}
		checkLinks(t, s.run(), want{from: a, to: x})
	})
	t.Run("a pinned link stays when its keys change", func(t *testing.T) {
		s, a, b, x := build()
		s.links = []StoredLink{{ID: "1", From: b.ID, To: x.ID, Rule: "udp", Confidence: 0.9, Status: StatusPinned, DecidedBy: "ann"}}
		s.byID(x.ID).Keys = []Key{udpIn("239.9.9.9", 1, "")} // the input moved to another group
		checkLinks(t, s.run(), want{from: b, to: x, status: StatusPinned})
		_ = a
	})
	t.Run("a pinned link to an HA twin keeps the twin as a leg", func(t *testing.T) {
		s, a, b, x := build()
		s.haGroup("g", "A", "B")
		s.links = []StoredLink{{ID: "1", From: b.ID, To: x.ID, Status: StatusPinned}}
		checkLinks(t, s.run(), want{from: b, to: x, status: StatusPinned}, want{from: a, to: x})
	})
}

func TestNonIdentifyingKey(t *testing.T) { // COR-20
	s := newScenario().device("D", "10.0.0.250")
	for i := 0; i < 20; i++ {
		d := fmt.Sprintf("S%d", i)
		s.device(d, fmt.Sprintf("10.0.%d.1", i))
		s.chain(d, "c", 1, []Key{udpIn("233.9.9.9", 1000, "")}, nil)
	}
	s.chain("D", "c", 1, nil, []Key{udpOut("233.9.9.9", 1000, "10.0.0.250")})
	out := s.run()
	if len(out.Links) != 0 {
		t.Errorf("links from a key on 21 endpoints: %v", linkNames(out))
	}
	if len(out.NonIdentifying) != 1 || out.NonIdentifying[0].Count != 21 || out.NonIdentifying[0].Value != "udp:233.9.9.9:1000" {
		t.Errorf("non-identifying: %+v", out.NonIdentifying)
	}
}

func TestMTUSkippedKindsAreNotEndpoints(t *testing.T) {
	// Keys on services inside a stream do not create links.
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2")
	a := s.add("A", vdcm.KindOutputService, "svc", nil, chanKey(DirOut, "x"))
	b := s.add("B", vdcm.KindInputService, "svc", nil, chanKey(DirIn, "x"))
	_ = a
	_ = b
	if out := s.run(); len(out.Links) != 0 {
		t.Errorf("links between service entities: %v", linkNames(out))
	}
}

func TestSIDAgreementRaisesConfidence(t *testing.T) {
	mk := func(upSID, downSID int) float64 {
		s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2")
		s.chain("A", "c", upSID, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
		s.chain("B", "c", downSID, []Key{udpIn("233.1.1.1", 5000, "")}, nil)
		return s.run().Links[0].Confidence
	}
	if same, diff := mk(1, 1), mk(1, 2); same <= diff {
		t.Errorf("agreeing SIDs %.2f should beat different %.2f", same, diff)
	}
}

func TestRemovedDeviceCreatesNoLinks(t *testing.T) {
	s := newScenario().device("A", "10.0.0.1")
	s.chain("A", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
	s.chain("GONE", "c", 1, []Key{udpIn("233.1.1.1", 5000, "")}, nil) // no such device
	if out := s.run(); len(out.Links) != 0 {
		t.Errorf("link to an unregistered device: %v", linkNames(out))
	}
}

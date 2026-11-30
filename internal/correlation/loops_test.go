package correlation

import (
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// The origin rule and the loop rule (an internal note that is not part of this repository): a label that rides along a chain is not a wire
// back into its head.

func linksOf(out Output, s *scenario) []string {
	var got []string
	for _, l := range out.Links {
		f, to := s.byID(l.From), s.byID(l.To)
		note := ""
		if len(l.Explanation.Notes) > 0 {
			note = " " + strings.Join(l.Explanation.Notes, ",")
		}
		got = append(got, f.VDCMID+" -> "+to.VDCMID+" "+l.Status+" "+l.Rule+note)
	}
	sort.Strings(got)
	return got
}

func wantLinks(t *testing.T, got []string, want ...string) {
	t.Helper()
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("links:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

// A chain of four devices fed from outside the monitor, every hop labelled with the programme's channel ID on the way out and the head
// labelled on its input: the later hops must not feed the head.
func TestNetworkOriginChainIsNotFedBackByItsLabel(t *testing.T) {
	build := func() *scenario {
		s := newScenario().device("O", "10.0.0.1").device("A", "10.0.0.2").device("B", "10.0.0.3").device("C", "10.0.0.4")
		s.chain("O", "news", 1, []Key{udpIn("233.1.1.1", 50000, ""), chanKey(DirIn, "news")}, []Key{udpOut("233.2.2.2", 50000, "10.0.0.1"), chanKey(DirOut, "news")})
		s.chain("A", "news", 1, []Key{udpIn("233.2.2.2", 50000, "")}, []Key{udpOut("233.3.3.3", 50000, "10.0.0.2"), chanKey(DirOut, "news")})
		s.chain("B", "news", 1, []Key{udpIn("233.3.3.3", 50000, "")}, []Key{udpOut("233.4.4.4", 50000, "10.0.0.3"), chanKey(DirOut, "news")})
		s.chain("C", "news", 1, []Key{udpIn("233.4.4.4", 50000, "")}, []Key{udpOut("233.5.5.5", 50000, "10.0.0.4"), chanKey(DirOut, "news")})
		return s
	}
	s := build()
	wantLinks(t, linksOf(s.run(), s), "O -> A auto udp", "A -> B auto udp", "B -> C auto udp")
	// The same on every shuffle of the snapshot.
	for seed := int64(1); seed <= 20; seed++ {
		snap := s.shuffled(seed)
		wantLinks(t, linksOf(Run(snap), s), "O -> A auto udp", "A -> B auto udp", "B -> C auto udp")
	}
}

// The same chain, with a transcode in the middle (input service -> processing service -> output service) and a ladder (processing service ->
// profile -> output service): the stream is followed through both.
func TestLoopRuleFollowsTheStreamThroughProcessingAndProfiles(t *testing.T) {
	s := newScenario().device("O", "10.0.0.1").device("A", "10.0.0.2").device("B", "10.0.0.3").device("C", "10.0.0.4")
	s.chain("O", "news", 1, []Key{udpIn("233.1.1.1", 50000, ""), chanKey(DirIn, "news")}, []Key{udpOut("233.2.2.2", 50000, "10.0.0.1"), chanKey(DirOut, "news")})
	// A: source -> input service -> processing service -> output service -> output TS
	src := s.add("A", vdcm.KindSource, "in news", nil, udpIn("233.2.2.2", 50000, ""))
	isvc := s.add("A", vdcm.KindInputService, "news", map[string]any{"serviceId": float64(1), "serviceSystemName": "news"})
	ps := s.add("A", vdcm.KindProcessingService, "news", nil)
	osvc := s.add("A", vdcm.KindOutputService, "news", map[string]any{"sid": float64(1)})
	ots := s.add("A", vdcm.KindOutputTS, "out news", nil, udpOut("233.3.3.3", 50000, "10.0.0.2"), chanKey(DirOut, "news"))
	s.edge(src.ID, isvc.ID, vdcm.EdgeContains)
	s.edge(isvc.ID, ps.ID, vdcm.EdgeProcesses)
	s.edge(ps.ID, osvc.ID, vdcm.EdgeRoutes)
	s.edge(ots.ID, osvc.ID, vdcm.EdgeContains)
	// B: through a profile
	src = s.add("B", vdcm.KindSource, "in news", nil, udpIn("233.3.3.3", 50000, ""))
	isvc = s.add("B", vdcm.KindInputService, "news", map[string]any{"serviceId": float64(1), "serviceSystemName": "news"})
	ps = s.add("B", vdcm.KindProcessingService, "news", nil)
	pr := s.add("B", vdcm.KindProfile, "720p", nil)
	osvc = s.add("B", vdcm.KindOutputService, "news", map[string]any{"sid": float64(1)})
	ots = s.add("B", vdcm.KindOutputTS, "out news", nil, udpOut("233.4.4.4", 50000, "10.0.0.3"), chanKey(DirOut, "news"))
	s.edge(src.ID, isvc.ID, vdcm.EdgeContains)
	s.edge(isvc.ID, ps.ID, vdcm.EdgeProcesses)
	s.edge(ps.ID, pr.ID, vdcm.EdgeContains)
	s.edge(pr.ID, osvc.ID, vdcm.EdgeRoutes)
	s.edge(ots.ID, osvc.ID, vdcm.EdgeContains)
	s.chain("C", "news", 1, []Key{udpIn("233.4.4.4", 50000, "")}, []Key{udpOut("233.5.5.5", 50000, "10.0.0.4"), chanKey(DirOut, "news")})
	wantLinks(t, linksOf(s.run(), s), "O -> A auto udp", "A -> B auto udp", "B -> C auto udp")
}

// Different programmes on the same devices: the stream of the input is followed, not the device. B -> C carries "news"; C sends a second
// programme "sport" to the second input of A by a label alone (its address is not one the monitor can match). The wire A -> B -> C does not
// carry "sport", so that link stays.
func TestLoopRuleKeepsALabelLinkOfAnotherProgramme(t *testing.T) {
	s := newScenario().device("A", "10.0.0.2").device("B", "10.0.0.3").device("C", "10.0.0.4")
	s.chain("A", "news", 1, []Key{udpIn("233.1.1.1", 50000, "")}, []Key{udpOut("233.2.2.2", 50000, "10.0.0.2")})
	s.chain("B", "news", 1, []Key{udpIn("233.2.2.2", 50000, "")}, []Key{udpOut("233.3.3.3", 50000, "10.0.0.3")})
	s.chain("C", "news", 1, []Key{udpIn("233.3.3.3", 50000, "")}, []Key{udpOut("233.4.4.4", 50000, "10.0.0.4")})
	// the other programme, C -> A, by a label alone
	s.chain("A", "sport", 2, []Key{udpIn("233.8.8.8", 50000, ""), chanKey(DirIn, "sport")}, nil)
	s.chain("C", "sport", 2, nil, []Key{udpOut("233.9.9.9", 50000, "10.0.0.4"), chanKey(DirOut, "sport")})
	wantLinks(t, linksOf(s.run(), s), "A -> B auto udp", "B -> C auto udp", "C -> A auto channel_id label_only")
}

// An operator's pin is a statement: a pinned label link that closes a loop stays.
func TestLoopRuleKeepsAPinnedLink(t *testing.T) {
	s := newScenario().device("O", "10.0.0.1").device("A", "10.0.0.2").device("B", "10.0.0.3")
	o := s.chain("O", "news", 1, []Key{udpIn("233.1.1.1", 50000, ""), chanKey(DirIn, "news")}, []Key{udpOut("233.2.2.2", 50000, "10.0.0.1"), chanKey(DirOut, "news")})
	s.chain("A", "news", 1, []Key{udpIn("233.2.2.2", 50000, "")}, []Key{udpOut("233.3.3.3", 50000, "10.0.0.2"), chanKey(DirOut, "news")})
	b := s.chain("B", "news", 1, []Key{udpIn("233.3.3.3", 50000, "")}, []Key{udpOut("233.4.4.4", 50000, "10.0.0.3"), chanKey(DirOut, "news")})
	s.links = []StoredLink{{From: b.ots.ID, To: o.src.ID, Status: StatusPinned}}
	wantLinks(t, linksOf(s.run(), s), "O -> A auto udp", "A -> B auto udp", "B -> O pinned channel_id label_only")
}

// A label-only link into an input that is not a loop is unchanged: this is what the engine has always done for a feed whose address the monitor
// cannot match, and the loop rule does not touch it.
func TestLabelOnlyLinkWithoutALoopIsUnchanged(t *testing.T) {
	s := newScenario().device("U", "10.0.0.1").device("D", "10.0.0.2")
	s.chain("U", "news", 1, nil, []Key{udpOut("233.2.2.2", 50000, "10.0.0.1"), chanKey(DirOut, "news")})
	s.chain("D", "news", 1, []Key{udpIn("233.7.7.7", 50000, ""), chanKey(DirIn, "news")}, nil)
	wantLinks(t, linksOf(s.run(), s), "U -> D auto channel_id label_only")
}

// A TS file or a tuner has no upstream: nothing feeds it, whatever channel ID it shares. ASI and SDI inputs, which a cable can join to
// another device's output, and every network input keep their candidates.
func TestOriginOnlyInputsGetNoLink(t *testing.T) {
	for _, tc := range []struct {
		protocol, inputType string
		linked              bool
	}{
		{"TSFILE", "TSFILE", false},
		{"ISDB-T", "ISDB-T", false},
		{"ATSC1", "ATSC1", false},
		{"ATSC3", "ATSC3", false},
		{"DVB-T", "DVB-T", false},
		{"", "TSFILE", false}, // only the REST input type is known
		{"ASI", "ASI", true},
		{"SDI", "SDI", true},
		{"UDP", "XGRESS", true},
		{"SRT", "SRT", true},
	} {
		t.Run(tc.protocol+"/"+tc.inputType, func(t *testing.T) {
			s := newScenario().device("U", "10.0.0.1").device("D", "10.0.0.2")
			s.chain("U", "news", 1, nil, []Key{udpOut("233.2.2.2", 50000, "10.0.0.1"), chanKey(DirOut, "news")})
			d := s.chain("D", "news", 1, []Key{chanKey(DirIn, "news")}, nil)
			src := s.byID(d.src.ID)
			src.Protocol = tc.protocol
			src.Attrs["inputType"] = tc.inputType
			got := linksOf(s.run(), s)
			if tc.linked {
				wantLinks(t, got, "U -> D auto channel_id label_only")
			} else {
				wantLinks(t, got)
			}
		})
	}
}

// Explain says why: the candidates of a TS file input carry the fate origin_input and the resolution is "origin".
func TestExplainSaysAFileInputIsAnOrigin(t *testing.T) {
	s := newScenario().device("U", "10.0.0.1").device("D", "10.0.0.2")
	s.chain("U", "news", 1, nil, []Key{udpOut("233.2.2.2", 50000, "10.0.0.1"), chanKey(DirOut, "news")})
	d := s.chain("D", "news", 1, []Key{chanKey(DirIn, "news")}, nil)
	src := s.byID(d.src.ID)
	src.Protocol = "TSFILE"
	ex, ok := Explain(s.snapshot(), src.ID)
	if !ok {
		t.Fatal("not a source")
	}
	if ex.Trace.Resolution != "origin" || len(ex.Trace.Candidates) != 1 || ex.Trace.Candidates[0].Fate != FateOriginInput {
		t.Fatalf("trace %+v", ex.Trace)
	}
	if ex.Class != ClassOrigin {
		t.Errorf("class %q, want origin", ex.Class)
	}
	found := false
	for _, line := range ex.Summary {
		if strings.Contains(line, "TS file") {
			found = true
		}
	}
	if !found {
		t.Errorf("no sentence about the file in %q", ex.Summary)
	}
}

// Explain says why a label did not become a link when it would close a loop.
func TestExplainSaysALabelLoopIsNoLink(t *testing.T) {
	s := newScenario().device("O", "10.0.0.1").device("A", "10.0.0.2").device("B", "10.0.0.3")
	o := s.chain("O", "news", 1, []Key{udpIn("233.1.1.1", 50000, ""), chanKey(DirIn, "news")}, []Key{udpOut("233.2.2.2", 50000, "10.0.0.1"), chanKey(DirOut, "news")})
	s.chain("A", "news", 1, []Key{udpIn("233.2.2.2", 50000, "")}, []Key{udpOut("233.3.3.3", 50000, "10.0.0.2"), chanKey(DirOut, "news")})
	s.chain("B", "news", 1, []Key{udpIn("233.3.3.3", 50000, "")}, []Key{udpOut("233.4.4.4", 50000, "10.0.0.3"), chanKey(DirOut, "news")})
	ex, _ := Explain(s.snapshot(), o.src.ID)
	fates := map[string]int{}
	for _, c := range ex.Trace.Candidates {
		fates[c.Fate]++
	}
	if fates[FateLabelLoop] != 1 || fates[FateLabelReverse] != 1 {
		t.Fatalf("fates %v, want one label_reverse (A, wired directly) and one label_loop (B, two hops away)", fates)
	}
	if ex.Trace.Resolution != "dropped" {
		t.Errorf("resolution %q, want dropped", ex.Trace.Resolution)
	}
	found := false
	for _, line := range ex.Summary {
		if strings.Contains(line, "feed itself") {
			found = true
		}
	}
	if !found {
		t.Errorf("no sentence about the loop in %q", ex.Summary)
	}
}

// Two gateways play the same file to the same group and port; a transcoder chain of four hangs behind one of them, one group per hop, the
// same port on every hop, with the channel ID on the TS file inputs and on every output (the lab's service "Eunet", built by hand).
func eunetByHand(sender string) (*scenario, map[string]*Entity) {
	s := newScenario().device("G1", "203.0.113.109").device("G2", "198.51.100.102").
		device("X3", "198.51.100.12").device("X2", "198.51.100.11").device("X4", "198.51.100.15").device("X5", "198.51.100.16")
	for _, g := range []struct{ dev, addr string }{{"G1", "203.0.113.109"}, {"G2", "198.51.100.102"}} {
		c := s.chain(g.dev, "news", 1, []Key{chanKey(DirIn, "news"), plainKey("ts_ident", DirIn, "1:1")}, []Key{udpOut("233.34.1.7", 50000, g.addr), plainKey("ts_ident", DirOut, "1:1")})
		src := s.byID(c.src.ID)
		src.Protocol, src.Attrs["inputType"] = "TSFILE", "TSFILE"
	}
	hop := func(dev, in, out, outSender string) *Entity {
		c := s.chain(dev, "news", 1, []Key{udpIn(in, 50000, map[bool]string{true: sender}[dev == "X3"])}, []Key{udpOut(out, 50000, outSender), chanKey(DirOut, "news")})
		return s.byID(c.ots.ID)
	}
	return s, map[string]*Entity{
		"x3": hop("X3", "233.34.1.7", "232.100.1.1", "198.51.100.12"),
		"x2": hop("X2", "232.100.1.1", "232.100.1.2", "198.51.100.11"),
		"x4": hop("X4", "232.100.1.2", "232.100.1.3", "198.51.100.15"),
		"x5": hop("X5", "232.100.1.3", "232.100.1.4", "198.51.100.16"),
	}
}

func TestDuplicateOriginMulticastWithAChainBehindIt(t *testing.T) {
	chain := []string{"X2 -> X4 auto udp", "X3 -> X2 auto udp", "X4 -> X5 auto udp"}
	t.Run("the transcoder names the sender", func(t *testing.T) {
		s, _ := eunetByHand("203.0.113.109")
		wantLinks(t, linksOf(s.run(), s), append([]string{"G1 -> X3 auto udp"}, chain...)...)
	})
	t.Run("it names the other gateway", func(t *testing.T) {
		s, _ := eunetByHand("198.51.100.102")
		wantLinks(t, linksOf(s.run(), s), append([]string{"G2 -> X3 auto udp"}, chain...)...)
	})
	t.Run("it names nobody: both gateways are candidates, the review queue decides, and the chain does not change", func(t *testing.T) {
		s, _ := eunetByHand("")
		out := s.run()
		got := linksOf(out, s)
		wantLinks(t, got, append([]string{"G1 -> X3 ambiguous udp group_only", "G2 -> X3 ambiguous udp group_only"}, chain...)...)
		provisional := 0
		for _, l := range out.Links {
			if l.Explanation.Provisional {
				provisional++
			}
		}
		if provisional != 1 {
			t.Errorf("%d provisional links, want exactly one", provisional)
		}
	})
	t.Run("every shuffle of the snapshot gives the same links", func(t *testing.T) {
		s, _ := eunetByHand("203.0.113.109")
		want := linksOf(s.run(), s)
		for seed := int64(1); seed <= 25; seed++ {
			if got := linksOf(Run(s.shuffled(seed)), s); strings.Join(got, "|") != strings.Join(want, "|") {
				t.Fatalf("seed %d: %v, want %v", seed, got, want)
			}
		}
	})
}

// The services: the chain behind the named gateway is one service of five devices and five stages; the other gateway plays to nobody and is a
// service of its own (it was merged into the chain's service only by the two bogus links).
func TestDuplicateOriginServicesAreSplitByTheSender(t *testing.T) {
	s, _ := eunetByHand("203.0.113.109")
	out := s.run()
	var chainSvc, loneSvc *XService
	for i := range out.Services.Services {
		x := &out.Services.Services[i]
		switch len(x.VDCMs) {
		case 5:
			chainSvc = x
		case 1:
			if x.VDCMs[0] == "G2" {
				loneSvc = x
			}
		}
	}
	if chainSvc == nil || chainSvc.Stages != 5 {
		t.Fatalf("services %+v", out.Services.Services)
	}
	if loneSvc == nil || loneSvc.Stages != 1 {
		t.Fatalf("the second gateway is not a service of its own: %+v", out.Services.Services)
	}
}

// The live test that an internal note that is not part of this repository section 9.3 asks the owner to run, built by hand: a labelled TS file on the
// gateway, a pass-through chain of two transcoders behind it. The gateway already feeds the first transcoder with another programme (the old guard
// then sees a wire between the two devices and hides that candidate), and does not feed the last one: its output used to become the "upstream" of the file.
func TestLiveTestChainOfThreeEndsAtTheDeviceNoGatewayFeeds(t *testing.T) {
	s := newScenario().device("G", "203.0.113.109").device("X3", "198.51.100.12").device("X4", "198.51.100.15")
	zz := s.chain("G", "zztest", 1, []Key{chanKey(DirIn, "zztest")}, []Key{udpOut("233.99.1.1", 50000, "203.0.113.109")})
	s.byID(zz.src.ID).Protocol = "TSFILE"
	s.chain("G", "other", 2, nil, []Key{udpOut("233.30.1.1", 50000, "203.0.113.109")}) // the programme that makes G a sender to X3
	s.chain("X3", "other", 2, []Key{udpIn("233.30.1.1", 50000, "203.0.113.109")}, nil)
	s.chain("X3", "zztest", 1, []Key{udpIn("233.99.1.1", 50000, "203.0.113.109")}, []Key{udpOut("232.101.1.1", 50000, "198.51.100.12"), chanKey(DirOut, "zztest")})
	s.chain("X4", "zztest", 1, []Key{udpIn("232.101.1.1", 50000, "")}, []Key{udpOut("232.101.1.2", 50000, "198.51.100.15"), chanKey(DirOut, "zztest")})
	wantLinks(t, linksOf(s.run(), s), "G -> X3 auto udp", "G -> X3 auto udp", "X3 -> X4 auto udp")
}

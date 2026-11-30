package correlation

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func xservice(t *testing.T, out Output, vdcms ...string) XService {
	t.Helper()
	var found []XService
	for _, x := range out.Services.Services {
		if reflect.DeepEqual(x.VDCMs, vdcms) {
			found = append(found, x)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want one service on %v, found %d in %v", vdcms, len(found), serviceSummary(out))
	}
	return found[0]
}

func TestChainJoinsThreeDevicesIntoOneService(t *testing.T) { // ARCHITECTURE §7.6, chained
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1").device("P", "10.0.2.1")
	s.chain("G", "news", 1, nil, []Key{udpOut("233.31.1.11", 50000, "10.0.0.1")})
	s.chain("X", "news hd", 1, []Key{udpIn("233.31.1.11", 50000, "")}, []Key{peerKey("srt", DirOut, "10.0.2.1", 7001, "caller")})
	s.chain("P", "news packaged", 1, []Key{peerKey("srt", DirIn, "10.0.2.1", 7001, "listener")}, nil)
	out := s.run()
	if len(out.Services.Services) != 1 {
		t.Fatalf("services: %v", serviceSummary(out))
	}
	x := out.Services.Services[0]
	if !reflect.DeepEqual(x.VDCMs, []string{"G", "P", "X"}) || x.Stages != 3 || x.Name != "news packaged" {
		t.Errorf("service %+v", x)
	}
	if !strings.HasPrefix(x.Anchor, "xd:G:") {
		t.Errorf("anchor %q should name the origin", x.Anchor)
	}
}

func TestUnlinkedDevicesStaySeparate(t *testing.T) {
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1")
	s.chain("G", "a", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
	s.chain("X", "b", 1, []Key{udpIn("233.2.2.2", 5000, "")}, nil)
	out := s.run()
	if len(out.Services.Services) != 2 {
		t.Fatalf("services: %v", serviceSummary(out))
	}
	for _, x := range out.Services.Services {
		if len(x.Segments) != 1 || !strings.HasPrefix(x.Anchor, x.VDCMs[0]+":") {
			t.Errorf("single-device service %+v should keep the Syncer's anchor form", x)
		}
	}
}

func TestMPTSLinkYieldsOneServicePerProgramme(t *testing.T) { // COR-11
	sid := func(i int) int { return i + 1 }
	name := func(i int) string { return fmt.Sprintf("prog %d", i+1) }
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1")
	s.mpts("G", 10, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")}, sid, name)
	s.mpts("X", 10, []Key{udpIn("233.1.1.1", 5000, "")}, nil, sid, name)
	out := s.run()
	if len(out.Services.Services) != 10 {
		t.Fatalf("want 10 services, got %d: %v", len(out.Services.Services), serviceSummary(out))
	}
	for _, x := range out.Services.Services {
		if !reflect.DeepEqual(x.VDCMs, []string{"G", "X"}) {
			t.Errorf("service %s on %v", x.Name, x.VDCMs)
		}
	}
}

func TestSIDRemappedIsMatchedByName(t *testing.T) { // COR-12
	name := func(i int) string { return fmt.Sprintf("prog %d", i+1) }
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1")
	s.mpts("G", 3, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")}, func(i int) int { return i + 1 }, name)
	s.mpts("X", 3, []Key{udpIn("233.1.1.1", 5000, "")}, nil, func(i int) int { return 100 + i }, name)
	out := s.run()
	if len(out.Services.Services) != 3 {
		t.Fatalf("services: %v", serviceSummary(out))
	}
	for _, x := range out.Services.Services {
		if len(x.VDCMs) != 2 {
			t.Errorf("service %s was not stitched: %v", x.Name, x.VDCMs)
		}
	}
}

func TestSingleServiceOnEachSideMatchesRegardless(t *testing.T) {
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1")
	s.chain("G", "alpha", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
	s.chain("X", "omega", 9, []Key{udpIn("233.1.1.1", 5000, "")}, nil)
	if out := s.run(); len(out.Services.Services) != 1 {
		t.Errorf("services: %v", serviceSummary(out))
	}
}

func TestMPTSIsMatchedBySIDWhenNamesDiffer(t *testing.T) {
	s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1")
	s.mpts("G", 2, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")}, func(i int) int { return i + 1 }, func(i int) string { return fmt.Sprintf("g%d", i) })
	s.mpts("X", 2, []Key{udpIn("233.1.1.1", 5000, "")}, nil, func(i int) int { return i + 1 }, func(i int) string { return fmt.Sprintf("x%d", i) })
	out := s.run()
	if len(out.Services.Services) != 2 {
		t.Fatalf("services: %v", serviceSummary(out))
	}
	for _, x := range out.Services.Services {
		if len(x.VDCMs) != 2 {
			t.Errorf("%s not stitched by SID: %v", x.Name, x.VDCMs)
		}
	}
}

func pairScenario(syncA, syncB string, chA, chB string) (*scenario, chainIDs, chainIDs) {
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2").haGroup("g", "A", "B")
	mk := func(dev, sync, ch string) chainIDs {
		in := []Key{udpIn("233.9.9.9", 5000, "")}
		if ch != "" {
			in = append(in, chanKey(DirIn, ch))
		}
		c := s.chain(dev, "ultra", 1, in, []Key{udpOut("233.1.1.1", 5000, s.devs[map[string]int{"A": 0, "B": 1}[dev]].Addrs[0])})
		if sync != "" {
			s.byID(c.isvc.ID).Keys = append(s.byID(c.isvc.ID).Keys, plainKey("sync_id", DirIn, sync))
		}
		return c
	}
	return s, mk("A", syncA, chA), mk("B", syncB, chB)
}

func TestPairTwinning(t *testing.T) {
	t.Run("sync ID joins the pair (COR-13)", func(t *testing.T) {
		s, _, _ := pairScenario("ultra-cl", "ultra-cl", "", "")
		out := s.run()
		x := xservice(t, out, "A", "B")
		if x.Stages != 1 || x.Twins != 1 || len(out.Services.Services) != 1 {
			t.Errorf("service %+v of %v", x, serviceSummary(out))
		}
	})
	t.Run("different sync IDs, same input key and SID (COR-14)", func(t *testing.T) {
		s, _, _ := pairScenario("", "", "", "")
		xservice(t, s.run(), "A", "B")
	})
	t.Run("same channel ID", func(t *testing.T) {
		s, a, b := pairScenario("", "", "ultra", "ultra")
		// Different input keys, so only the channel can join them.
		s.byID(a.src.ID).Keys[0] = udpIn("233.9.9.1", 5000, "")
		s.byID(b.src.ID).Keys[0] = udpIn("233.9.9.2", 5000, "")
		xservice(t, s.run(), "A", "B")
	})
	t.Run("not in one HA group: no twin", func(t *testing.T) {
		s, _, _ := pairScenario("ultra-cl", "ultra-cl", "", "")
		s.haGroup("", "A", "B")
		for i := range s.devs {
			s.devs[i].HAGroup = ""
		}
		if out := s.run(); len(out.Services.Services) != 2 {
			t.Errorf("services: %v", serviceSummary(out))
		}
	})
	t.Run("two services with the same channel on one device cannot be told apart", func(t *testing.T) {
		s, _, _ := pairScenario("", "", "", "")
		// A second service on A with the channel the pair's B service has.
		for i := range s.ents {
			if s.ents[i].VDCMID == "B" && s.ents[i].Kind == vdcm.KindSource {
				s.ents[i].Keys[0] = udpIn("233.7.7.7", 1, "")
				s.ents[i].Keys = append(s.ents[i].Keys, chanKey(DirIn, "x"))
			}
			if s.ents[i].VDCMID == "A" && s.ents[i].Kind == vdcm.KindSource {
				s.ents[i].Keys = append(s.ents[i].Keys, chanKey(DirIn, "x"))
			}
		}
		s.chain("A", "other", 2, []Key{udpIn("233.8.8.8", 1, ""), chanKey(DirIn, "x")}, nil)
		if out := s.run(); len(out.Services.Services) != 3 {
			t.Errorf("services: %v", serviceSummary(out))
		}
	})
}

func TestPairFeedsDownstreamAsLegs(t *testing.T) { // ARCHITECTURE §7.6, 1:1 pair
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2").device("X", "10.0.1.1").haGroup("g", "A", "B")
	for _, d := range []string{"A", "B"} {
		c := s.chain(d, "ultra", 1, []Key{udpIn("233.9.9.9", 5000, "")}, []Key{udpOut("233.1.1.1", 5000, map[string]string{"A": "10.0.0.1", "B": "10.0.0.2"}[d])})
		s.byID(c.isvc.ID).Keys = append(s.byID(c.isvc.ID).Keys, plainKey("sync_id", DirIn, "ultra"))
	}
	s.chain("X", "ultra hd", 1, []Key{udpIn("233.1.1.1", 5000, "")}, nil)
	out := s.run()
	if len(out.Services.Services) != 1 {
		t.Fatalf("services: %v", serviceSummary(out))
	}
	x := out.Services.Services[0]
	if len(x.VDCMs) != 3 || x.Stages != 2 || x.Twins != 1 {
		t.Errorf("service %+v", x)
	}
}

func TestOverrides(t *testing.T) {
	build := func() (*scenario, chainIDs, chainIDs) {
		s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1")
		g := s.chain("G", "a", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
		x := s.chain("X", "b", 1, []Key{udpIn("233.1.1.1", 5000, "")}, nil)
		return s, g, x
	}
	t.Run("never_merge keeps linked services apart", func(t *testing.T) {
		s, g, x := build()
		s.ovr = []Override{{ID: "1", Type: "never_merge", EntityIDs: []string{g.osvc.ID, x.osvc.ID}}}
		if out := s.run(); len(out.Services.Services) != 2 || len(out.Links) != 1 {
			t.Errorf("services %v links %v", serviceSummary(out), linkNames(out))
		}
	})
	t.Run("same_service joins unlinked services", func(t *testing.T) {
		s := newScenario().device("G", "10.0.0.1").device("X", "10.0.1.1")
		g := s.chain("G", "a", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
		x := s.chain("X", "b", 1, []Key{udpIn("233.7.7.7", 5000, "")}, nil)
		s.ovr = []Override{{ID: "1", Type: "same_service", EntityIDs: []string{g.osvc.ID, x.isvc.ID}}}
		if out := s.run(); len(out.Services.Services) != 1 {
			t.Errorf("services %v", serviceSummary(out))
		}
	})
}

func TestAmbiguousProvisionalLinkStitchesOnlyTheBest(t *testing.T) {
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2").device("X", "10.0.1.1")
	s.chain("A", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.1")})
	s.chain("B", "c", 1, nil, []Key{udpOut("233.1.1.1", 5000, "10.0.0.2")})
	s.chain("X", "c", 1, []Key{udpIn("233.1.1.1", 5000, "")}, nil)
	out := s.run()
	if len(out.Services.Services) != 2 { // A+X and B alone
		t.Errorf("services %v", serviceSummary(out))
	}
	xservice(t, out, "A", "X")
}

func TestOversizedComponentIsSplitAtItsWeakestLink(t *testing.T) {
	s := newScenario()
	prev := ""
	for i := 0; i < 8; i++ {
		d := fmt.Sprintf("D%d", i)
		s.device(d, fmt.Sprintf("10.0.%d.1", i))
		var in []Key
		if prev != "" {
			in = []Key{udpIn(fmt.Sprintf("233.1.1.%d", i), 5000, "")}
		}
		s.chain(d, "c", 1, in, []Key{udpOut(fmt.Sprintf("233.1.1.%d", i+1), 5000, fmt.Sprintf("10.0.%d.1", i))})
		prev = d
	}
	snap := s.snapshot()
	snap.Limits = Limits{MaxSegments: 3}
	out := Run(snap)
	if len(out.Services.Oversized) != 1 {
		t.Fatalf("oversized: %v", out.Services.Oversized)
	}
	total := 0
	for _, x := range out.Services.Services {
		total += len(x.Segments)
		if len(x.Segments) > 3 || !x.Review {
			t.Errorf("service %+v exceeds the limit or is not flagged", x)
		}
	}
	if total != 8 {
		t.Errorf("segments after the split: %d", total)
	}
	// Without limits the chain is one service.
	if out := s.run(); len(out.Services.Services) != 1 {
		t.Errorf("services: %v", serviceSummary(out))
	}
}

func TestResultsDoNotDependOnInputOrder(t *testing.T) {
	s := newScenario().device("A", "10.0.0.1").device("B", "10.0.0.2").device("X", "10.0.1.1").device("P", "10.0.2.1").haGroup("g", "A", "B")
	for _, d := range []string{"A", "B"} {
		c := s.chain(d, "ultra", 1, []Key{udpIn("233.9.9.9", 5000, "")}, []Key{udpOut("233.1.1.1", 5000, map[string]string{"A": "10.0.0.1", "B": "10.0.0.2"}[d])})
		s.byID(c.isvc.ID).Keys = append(s.byID(c.isvc.ID).Keys, plainKey("sync_id", DirIn, "ultra"))
	}
	s.chain("X", "x", 1, []Key{udpIn("233.1.1.1", 5000, "")}, []Key{peerKey("srt", DirOut, "10.0.2.1", 7001, "caller")})
	s.chain("P", "p", 1, []Key{peerKey("srt", DirIn, "10.0.2.1", 7001, "listener")}, nil)
	s.mpts("X", 4, []Key{udpIn("233.5.5.5", 1, "")}, nil, func(i int) int { return i + 1 }, func(i int) string { return fmt.Sprint("m", i) })
	base := Run(s.snapshot())
	want := summarise(base)
	for seed := int64(1); seed <= 20; seed++ {
		if got := summarise(Run(s.shuffled(seed))); !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: results differ\n got %v\nwant %v", seed, got, want)
		}
	}
}

// summarise reduces an output to what must be order independent.
func summarise(o Output) []string {
	out := linkNames(o)
	for _, x := range o.Services.Services {
		ids := make([]string, 0, len(x.Members))
		for id, r := range x.Members {
			ids = append(ids, id+"="+r)
		}
		sort.Strings(ids)
		out = append(out, fmt.Sprintf("%s|%s|%v|%d|%d|%s", x.Anchor, x.Name, x.VDCMs, x.Stages, x.Twins, strings.Join(ids, ",")))
	}
	return out
}

// The lab's MUX 01 and MUX 02: two devices that were never put in an HA group receive the same multicast
// from one transcoder. Each input has exactly one sender, so both links are single and automatic, and the
// service holds both receivers at the same stage. A third device that has the same address on another
// port is not joined: only the group and port together identify the stream.
func TestTwoReceiversOfOneMulticastBothJoinTheService(t *testing.T) {
	s := newScenario().device("X", "10.0.0.1").device("M1", "10.0.1.1").device("M2", "10.0.1.2").device("M3", "10.0.1.3")
	x := s.chain("X", "gold plaza", 1, nil, []Key{udpOut("232.2.1.0", 49410, "10.0.0.1")})
	m1 := s.chain("M1", "gold plaza", 1, []Key{udpIn("232.2.1.0", 49410, "10.0.0.1")}, []Key{udpOut("232.1.1.99", 49410, "10.0.1.1")})
	m2 := s.chain("M2", "gold plaza", 1, []Key{udpIn("232.2.1.0", 49410, "10.0.0.1")}, []Key{udpOut("232.1.1.99", 49410, "10.0.1.2")})
	s.chain("M3", "gold plaza", 1, []Key{udpIn("232.2.1.0", 49411, "10.0.0.1")}, []Key{udpOut("232.1.1.99", 49411, "10.0.1.3")})
	out := s.run()
	checkLinks(t, out, want{from: x.ots, to: m1.src, minConf: 0.90}, want{from: x.ots, to: m2.src, minConf: 0.90})
	for _, l := range out.Links {
		if l.Explanation.Resolution != "single" {
			t.Errorf("%s -> %s resolved %q, want single", l.From, l.To, l.Explanation.Resolution)
		}
	}
	svc := xservice(t, out, "M1", "M2", "X")
	if svc.Stages != 2 {
		t.Errorf("stages = %d, want X at stage 1 and both receivers at stage 2", svc.Stages)
	}
	for _, id := range []string{m1.isvc.ID, m2.isvc.ID, x.osvc.ID} {
		if _, ok := svc.Members[id]; !ok {
			t.Errorf("entity %s is not a member of the service", id)
		}
	}
	// M3 stays out: a different port is a different stream.
	if len(out.Services.Services) != 2 {
		t.Errorf("services: %v", serviceSummary(out))
	}
}

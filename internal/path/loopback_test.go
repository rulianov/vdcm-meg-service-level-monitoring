package path

import (
	"bytes"
	"math/rand"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
)

// an internal note that is not part of this repository. On 2026-11-23 the owner turned on a loopback on xCoder-03 of the lab service "Eunet":
// a second input of xCoder-03 takes its own output 232.100.1.1:50000 back (it names xCoder-03 as the sender), transcodes it (HD_Transcode)
// and sends it to 232.101.1.1:50000, which nobody receives. The correlation makes no link of it (same device), so the input starts a service
// of its own ("Eunet", d0fdd95d), and the chain (92c4cda5) keeps its picture. The ids are the lab's.

const (
	labChainService = "92c4cda5-8c0d-4ccf-873c-a69dd2a2d047"
	labLoopService  = "d0fdd95d-6fa2-4bf2-912c-075a77200c94"
)

// loopEnds are the members of the loopback service on xCoder-03.
type loopEnds struct{ src, in, proc, osvc, ts string }

// loopbackMembers adds the loopback service's entities on xCoder-03 to f (lab ids, first eight characters).
func loopbackMembers(f *fixture, dev string) loopEnds {
	l := loopEnds{src: "e38247dd", in: "60d8bf8b", proc: "f46d5d4e", osvc: "9e42f3fc", ts: "118ff600"}
	f.member(Member{ID: l.src, VDCMID: dev, Kind: vdcm.KindSource, NativeID: l.src, Name: "232.100.1.1:50000 (Data1)", Protocol: "UDP", Role: "source",
		Attrs: map[string]any{"metricTS": "232.100.1.1:50000", "inputType": "XGRESS", "channelId": "Eunet"}})
	f.member(Member{ID: l.in, VDCMID: dev, Kind: vdcm.KindInputService, NativeID: l.in, Name: "Eunet", Protocol: "UDP", Role: "input"})
	f.member(Member{ID: l.proc, VDCMID: dev, Kind: vdcm.KindProcessingService, NativeID: l.proc, Name: "Eunet", Role: "processing",
		Attrs: map[string]any{"family": "linear_transcode", "processingType": "HD_Transcode", "blocks": []string{"transcoding"}}})
	f.member(Member{ID: l.osvc, VDCMID: dev, Kind: vdcm.KindOutputService, NativeID: l.osvc, Name: "Eunet", Protocol: "UDP", Role: "output",
		Attrs: map[string]any{"blocks": []string{"passthrough"}}})
	f.member(Member{ID: l.ts, VDCMID: dev, Kind: vdcm.KindOutputTS, NativeID: l.ts, Name: "UDP 232.101.1.1:50000", Protocol: "UDP", Role: "output_ts",
		Attrs: map[string]any{"metricTS": "232.101.1.1:50000"}})
	f.edge(l.src, l.in, vdcm.EdgeContains, nil)
	f.edge(l.in, l.proc, vdcm.EdgeProcesses, bptr(true))
	f.edge(l.in, l.osvc, vdcm.EdgeRoutes, bptr(true))
	f.edge(l.ts, l.osvc, vdcm.EdgeContains, nil)
	return l
}

func memberOf(in Input, id string) Member {
	for _, m := range in.Members {
		if m.ID == id {
			return m
		}
	}
	return Member{}
}

// loopbackFact is the fact the loader finds in the lab: xCoder-03's output 232.100.1.1:50000 (in the chain) taken back by its input
// 232.100.1.1:50000 (in the loopback service).
func loopbackFact(out, in Member) LoopbackFact {
	return LoopbackFact{Output: out, Input: in,
		OutputServices: []ServiceRef{{ID: labChainService, Name: "Eunet"}},
		InputServices:  []ServiceRef{{ID: labLoopService, Name: "Eunet"}}}
}

// eunetLoopbackChain is the chain service as the lab has it after the loopback: the chain of the fixed engine (no alarm is open), and
// the loopback the loader finds on xCoder-03's output.
func eunetLoopbackChain() (Input, eunet) {
	in, e := eunetInput(false, false)
	in.ServiceID = labChainService
	lf := newFixture()
	l := loopbackMembers(lf, e.d03)
	in.Loopbacks = []LoopbackFact{loopbackFact(memberOf(in, e.x03.ts), memberOf(lf.in, l.src))}
	return in, e
}

// eunetLoopbackService is the service the loopback input starts on xCoder-03, with the same fact.
func eunetLoopbackService() (Input, loopEnds) {
	chain, e := eunetInput(false, false)
	f := newFixture()
	f.in.ServiceID = labLoopService
	f.device(e.d03, "CX vDCM-xCoder-03")
	l := loopbackMembers(f, e.d03)
	f.in.Functions = []string{"passthrough", "transcode"}
	f.in.Loopbacks = []LoopbackFact{loopbackFact(memberOf(chain, e.x03.ts), memberOf(f.in, l.src))}
	return f.in, l
}

func withoutLoopbacks(in Input) Input {
	in.Loopbacks = nil
	return in
}

// The chain keeps its picture byte for byte (stages, links, health); the only addition is the loopback on xCoder-03's output, which
// names the input that takes it back and the service that holds that input.
func TestEunetLoopbackLeavesTheChainAndNamesTheReturn(t *testing.T) {
	in, e := eunetLoopbackChain()
	g := BuildChecked(in)
	base := BuildChecked(withoutLoopbacks(in))
	if base.Loopbacks != nil {
		t.Fatalf("a path without a loopback fact has loopbacks: %+v", base.Loopbacks)
	}
	if len(g.Loopbacks) != 1 {
		t.Fatalf("loopbacks %+v, want one", g.Loopbacks)
	}
	lb := g.Loopbacks[0]
	g.Loopbacks = nil
	if !bytes.Equal(encode(t, g), encode(t, base)) {
		t.Fatal("the loopback changed the picture of the chain")
	}
	want := []string{"vDCM-Source-01", "CX vDCM-xCoder-03", "CX vDCM-xCoder-02", "CX vDCM-xCoder-04", "CX vDCM-xCoder-05"}
	if got := stageOrder(g); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("stages %v, want %v", got, want)
	}
	assertDrawable(t, g)
	if lb.ID != "lb:"+e.x03.ts+">e38247dd" || lb.Side != LoopbackOutput || lb.Address != "232.100.1.1:50000" {
		t.Errorf("loopback %+v", lb)
	}
	if lb.Output.Label != "OUT 232.100.1.1:50000" || lb.Output.VDCMName != "CX vDCM-xCoder-03" || lb.Input.Label != "IN 232.100.1.1:50000" ||
		lb.Input.VDCMID != e.d03 || lb.Input.Kind != string(vdcm.KindSource) {
		t.Errorf("ends %+v / %+v", lb.Output, lb.Input)
	}
	if len(lb.Services) != 1 || lb.Services[0] != (ServiceRef{ID: labLoopService, Name: "Eunet"}) {
		t.Errorf("services %+v, want the loopback service", lb.Services)
	}
}

// The service of the loopback input: one stage on xCoder-03, nothing unresolved and no finding, and the loopback on its input names the
// output it takes back and the chain that holds it.
func TestEunetLoopbackServiceSaysWhereItsInputComesFrom(t *testing.T) {
	in, l := eunetLoopbackService()
	g := BuildChecked(in)
	if got := stageOrder(g); strings.Join(got, "|") != "CX vDCM-xCoder-03" {
		t.Fatalf("stages %v", got)
	}
	if len(g.Unresolved) != 0 || len(g.Diagnostics) != 0 || len(crossEdges(g)) != 0 {
		t.Fatalf("unresolved %+v diagnostics %+v links %+v", g.Unresolved, g.Diagnostics, crossEdges(g))
	}
	if len(g.Loopbacks) != 1 {
		t.Fatalf("loopbacks %+v", g.Loopbacks)
	}
	lb := g.Loopbacks[0]
	if lb.Side != LoopbackInput || lb.Input.EntityID != l.src || lb.Output.Label != "OUT 232.100.1.1:50000" {
		t.Errorf("loopback %+v", lb)
	}
	if len(lb.Services) != 1 || lb.Services[0].ID != labChainService {
		t.Errorf("services %+v, want the chain", lb.Services)
	}
	base := BuildChecked(withoutLoopbacks(in))
	g.Loopbacks = nil
	if !bytes.Equal(encode(t, g), encode(t, base)) {
		t.Error("the loopback changed the picture of the loopback service")
	}
}

// Both ends in one service (an operator override, or a programme join, puts the loopback service into the chain): the loopback is named
// once with side "both" and no other service, xCoder-03 keeps one card at stage 2 that holds both of its inputs, every link still runs
// from a stage to the next, and nothing is reported as a loop of devices. Without the fact the input that takes the output back would
// be drawn as a second origin at stage 1, on a second card of xCoder-03.
func TestLoopbackWithBothEndsInOneServiceDistortsNothing(t *testing.T) {
	in, e := eunetLoopbackChain()
	lf := newFixture()
	l := loopbackMembers(lf, e.d03)
	in.Members = append(in.Members, lf.in.Members...)
	in.Edges = append(in.Edges, lf.in.Edges...)
	in.Loopbacks[0].InputServices = []ServiceRef{{ID: labChainService, Name: "Eunet"}}
	g := BuildChecked(in)
	want := []string{"vDCM-Source-01", "CX vDCM-xCoder-03", "CX vDCM-xCoder-02", "CX vDCM-xCoder-04", "CX vDCM-xCoder-05"}
	if got := stageOrder(g); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("stages %v, want %v", got, want)
	}
	assertDrawable(t, g)
	if len(crossEdges(g)) != 4 || len(g.Diagnostics) != 0 || len(g.Unresolved) != 0 {
		t.Fatalf("links %d diagnostics %+v unresolved %+v", len(crossEdges(g)), g.Diagnostics, g.Unresolved)
	}
	if len(g.Loopbacks) != 1 || g.Loopbacks[0].Side != LoopbackBoth || g.Loopbacks[0].Services != nil {
		t.Fatalf("loopbacks %+v", g.Loopbacks)
	}
	cards := 0
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			if h.VDCM.ID != e.d03 {
				continue
			}
			cards++
			ins := map[string]bool{}
			for _, n := range h.Inputs {
				ins[n.Entity.EntityID] = true
			}
			if st.Index != 2 || !ins[e.x03.src] || !ins[l.src] || len(h.Lanes) < 2 {
				t.Errorf("xCoder-03 at stage %d with inputs %v and %d lanes, want stage 2, both inputs, a lane each", st.Index, ins, len(h.Lanes))
			}
		}
	}
	if cards != 1 {
		t.Errorf("xCoder-03 has %d cards, want 1", cards)
	}
	if old := stageOrder(BuildChecked(withoutLoopbacks(in))); old[0] != "CX vDCM-xCoder-03+vDCM-Source-01" {
		t.Errorf("without the fact the stages are %v: the test no longer shows what the fact prevents", old)
	}
}

// A fact whose ends the path does not draw, or whose ends are on two devices, is no loopback of this path.
func TestLoopbackFactsOutsideThePathAreLeftOut(t *testing.T) {
	in, e := eunetLoopbackChain()
	far := Member{ID: "x-src", VDCMID: "x-dev", Kind: vdcm.KindSource, Protocol: "UDP", Attrs: map[string]any{"metricTS": "232.100.1.1:50000"}}
	farOut := Member{ID: "x-ts", VDCMID: "x-dev", Kind: vdcm.KindOutputTS, Protocol: "UDP", Attrs: map[string]any{"metricTS": "232.100.1.1:50000"}}
	in.Loopbacks = []LoopbackFact{
		{Output: memberOf(in, e.x03.ts), Input: far},      // two devices
		{Output: farOut, Input: far},                      // neither end drawn
		{Output: memberOf(in, e.x02.ts), Input: Member{}}, // no input
	}
	if g := BuildChecked(in); g.Loopbacks != nil {
		t.Fatalf("loopbacks %+v, want none", g.Loopbacks)
	}
}

// The order of the facts and of their services does not matter, and a fact found twice (two keys) is named once.
func TestLoopbacksAreDeterministic(t *testing.T) {
	in, _ := eunetLoopbackChain()
	want := encode(t, BuildChecked(in))
	f := in.Loopbacks[0]
	f.InputServices = []ServiceRef{{ID: "zz", Name: "Zulu"}, {ID: labLoopService, Name: "Eunet"}, {ID: "aa", Name: "Alpha"}}
	in.Loopbacks = []LoopbackFact{f, f}
	g := BuildChecked(in)
	if len(g.Loopbacks) != 1 {
		t.Fatalf("loopbacks %+v", g.Loopbacks)
	}
	names := []string{}
	for _, s := range g.Loopbacks[0].Services {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "Alpha,Eunet,Zulu" {
		t.Errorf("services %v, want by name", names)
	}
	in2, _ := eunetLoopbackChain()
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 10; i++ {
		r.Shuffle(len(in2.Members), func(a, b int) { in2.Members[a], in2.Members[b] = in2.Members[b], in2.Members[a] })
		if got := encode(t, BuildChecked(in2)); !bytes.Equal(got, want) {
			t.Fatal("the graph depends on the order of the members")
		}
	}
}

// In the groups model (the lab's) the loopback is named the same way and changes nothing else either.
func TestLoopbackInTheGroupsModel(t *testing.T) {
	for _, mk := range []func() Input{
		func() Input { in, _ := eunetLoopbackChain(); return in },
		func() Input { in, _ := eunetLoopbackService(); return in },
	} {
		in := mk()
		in.Model = appsettings.ModelGroups
		g, err := Checked(in, BuildGroups)
		if err != nil {
			t.Fatal(err)
		}
		base, err := Checked(withoutLoopbacks(in), BuildGroups)
		if err != nil {
			t.Fatal(err)
		}
		if len(g.Loopbacks) != 1 {
			t.Fatalf("loopbacks %+v", g.Loopbacks)
		}
		g.Loopbacks = nil
		if !bytes.Equal(encode(t, g), encode(t, base)) {
			t.Error("the loopback changed the groups picture")
		}
	}
}

// The topology hash moves when a loopback appears (one new path version) and not between two builds of the same state.
func TestLoopbackIsPartOfTheTopology(t *testing.T) {
	in, _ := eunetLoopbackChain()
	a, _ := TopologyHash(BuildChecked(in))
	b, _ := TopologyHash(BuildChecked(in))
	c, _ := TopologyHash(BuildChecked(withoutLoopbacks(in)))
	if a != b {
		t.Error("two builds of one state hash differently")
	}
	if a == c {
		t.Error("a loopback does not change the topology hash")
	}
}

// The merged picture of several services keeps the loopbacks of each, once, and says which end it holds.
func TestSharedUnionKeepsTheLoopbacks(t *testing.T) {
	in, _ := eunetLoopbackChain()
	g := BuildChecked(in)
	u, skipped := Union([]sharedPart{{ID: labChainService, Graph: g}, {ID: labChainService, Graph: g}})
	if len(skipped) != 0 {
		t.Fatalf("skipped %+v", skipped)
	}
	if len(u.Loopbacks) != 1 || u.Loopbacks[0].Side != LoopbackOutput || len(u.Loopbacks[0].Services) != 1 {
		t.Fatalf("loopbacks of the union %+v", u.Loopbacks)
	}
	if plain, _ := Union([]sharedPart{{ID: "svc-1", Graph: BuildChecked(withoutLoopbacks(in))}}); plain.Loopbacks != nil {
		t.Fatalf("a union without loopbacks has some: %+v", plain.Loopbacks)
	}
}

// The loader's sender rule: an input that names no sender, or names the sender the output states, takes the output back; an input that
// names another sender, or a sender while the output states none, does not.
func TestLoopbackPairsFollowTheSender(t *testing.T) {
	got := LoopbackPairs([]LoopbackKey{
		{Type: "udp", Output: "o1", Input: "i1", OutputSender: "198.51.100.12", InputSender: "198.51.100.12"}, // the lab
		{Type: "udp", Output: "o2", Input: "i2", OutputSender: "10.0.0.1", InputSender: ""},                   // no sender named
		{Type: "udp", Output: "o3", Input: "i3", OutputSender: "10.0.0.1", InputSender: "10.0.0.9"},           // another sender
		{Type: "udp", Output: "o4", Input: "i4", OutputSender: "", InputSender: "10.0.0.1"},                   // the output states none
		{Type: "udp", Output: "o5", Input: "i5", OutputSender: "10.0.0.1", InputSender: "10.0.0.9, 10.0.0.1"}, // one of several
		{Type: "udp", Output: "o1", Input: "i1", OutputSender: "198.51.100.12", InputSender: ""},              // the same pair by a second key
	}, nil)
	var s []string
	for _, p := range got {
		s = append(s, p.Output+">"+p.Input)
	}
	if strings.Join(s, " ") != "o1>i1 o2>i2 o5>i5" {
		t.Fatalf("pairs %v", s)
	}
}

// The owner read the loopback service as "input -> transcode -> 232.101.1.1". The device says otherwise, and so does the signal (doc section 10):
// the output service of 232.101.1.1 is routed from the input service (pass-through, its bit rate equals the input's), and the HD_Transcode on the
// input is routed to no output. The picture must keep that truth: the pass-through lane holds 232.101.1.1, the transcode lane holds no output and
// says "no outputs routed", and no edge leaves the transcode block.
func TestEunetLoopbackServiceDrawsWhatTheDeviceRoutes(t *testing.T) {
	in, l := eunetLoopbackService()
	g := BuildChecked(in)
	h := g.Stages[0].Hops[0]
	lanes := map[string]Lane{}
	for _, ln := range h.Lanes {
		lanes[ln.Kind] = ln
	}
	if pt := lanes[OriginPassthrough]; len(pt.Outputs) != 1 || pt.Outputs[0] != l.ts {
		t.Errorf("pass-through lane %+v, want the output 232.101.1.1", pt)
	}
	if tc := lanes[OriginProcessed]; len(tc.Outputs) != 0 || tc.Summary != "no outputs routed" || len(tc.Blocks) != 1 || tc.Blocks[0] != l.proc {
		t.Errorf("transcode lane %+v, want the transcode alone, no outputs routed", tc)
	}
	for _, e := range g.Edges {
		if e.FromEntity == l.proc {
			t.Errorf("an edge leaves the transcode: %+v", e)
		}
		if e.ToEntity == l.ts && !strings.HasPrefix(e.FromEntity, "blk:passthrough:") {
			t.Errorf("232.101.1.1 is fed by %s, want the pass-through", e.FromEntity)
		}
	}
}

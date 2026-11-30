package path

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Pass-through outputs are grouped by the inputs they share, not all into one lane. The inventory knows the pairing:
// every output service is routed (edge `routes`) from one input service, whose source is the input of the path.

// pair adds one source, its input service, an output TS and its output service routed from that input service: a
// device that plays one TS file to one output. The output services carry the hints the adapter stores.
type pairIDs struct{ src, in, svc, ts string }

func (f *fixture) pair(dev, tag, inProto, inAddr, outProto, outAddr string) pairIDs {
	p := pairIDs{src: tag + "-src", in: tag + "-in", svc: tag + "-svc", ts: tag + "-ts"}
	f.member(Member{ID: p.src, VDCMID: dev, Kind: vdcm.KindSource, NativeID: p.src, Protocol: inProto, Role: "source", Attrs: map[string]any{"metricTS": inAddr}})
	f.member(Member{ID: p.in, VDCMID: dev, Kind: vdcm.KindInputService, NativeID: p.in, Name: tag, Role: "input"})
	f.member(Member{ID: p.svc, VDCMID: dev, Kind: vdcm.KindOutputService, NativeID: p.svc, Name: tag, Role: "output",
		Attrs: map[string]any{"blocks": []string{"passthrough", "protocol_conversion"}, "origin": "passthrough"}})
	f.member(Member{ID: p.ts, VDCMID: dev, Kind: vdcm.KindOutputTS, NativeID: p.ts, Protocol: outProto, Role: "output_ts", Attrs: map[string]any{"metricTS": outAddr}})
	f.edge(p.src, p.in, vdcm.EdgeContains, nil)
	f.edge(p.ts, p.svc, vdcm.EdgeContains, nil)
	f.edge(p.in, p.svc, vdcm.EdgeRoutes, nil)
	return p
}

// scenarioSourceDevice is the lab device "Source" of service "HD MPEG4 02": two TS files, played to two UDP outputs,
// each output from its own file. (The old engine drew one pass-through lane with both inputs and both outputs.)
func scenarioSourceDevice() (*fixture, pairIDs, pairIDs) {
	f := newFixture()
	f.device("v-src", "Source")
	a := f.pair("v-src", "a", "TSFILE", ":25013", "UDP", "233.32.1.8:50000")
	b := f.pair("v-src", "b", "TSFILE", ":25016", "UDP", "233.33.1.2:50000")
	return f, a, b
}

func scenarioSourceFiles() Input {
	f, _, _ := scenarioSourceDevice()
	return f.in
}

// scenarioMultiplex is a playout device that multiplexes two inputs into one output TS (two services).
func scenarioMultiplex() Input {
	f, _, _ := multiplexDevice()
	return f.in
}

func multiplexDevice() (*fixture, pairIDs, pairIDs) {
	f := newFixture()
	f.device("v", "Playout")
	a := f.pair("v", "a", "SRT", ":9101", "UDP", "239.9.9.9:6000")
	b := f.pair("v", "b", "UDP", "239.1.1.2:5000", "UDP", "239.7.7.7:6000")
	// The second service joins the first one's output TS.
	f.in.Edges = filterEdges(f.in.Edges, func(e DeviceEdge) bool { return !(e.From == b.ts && e.To == b.svc) })
	f.edge(a.ts, b.svc, vdcm.EdgeContains, nil)
	f.in.Members = filterMembers(f.in.Members, b.ts)
	return f, a, b
}

func passthroughLanes(h Hop) []Lane {
	var out []Lane
	for _, l := range h.Lanes {
		if isPassthroughLane(l.ID) {
			out = append(out, l)
		}
	}
	return out
}

func TestSourceDeviceHasOnePassthroughLanePerFile(t *testing.T) {
	f, a, b := scenarioSourceDevice()
	g := Build(f.in)
	h := hopOnly(t, g)

	ls := passthroughLanes(h)
	if len(ls) != 2 || len(h.Lanes) != 2 {
		t.Fatalf("want two pass-through lanes, got %+v", h.Lanes)
	}
	want := []struct {
		in, out string
	}{{a.src, a.ts}, {b.src, b.ts}}
	sort.Slice(want, func(i, j int) bool { return want[i].in < want[j].in })
	for i, l := range ls {
		if l.ID != laneIDPassthrough+":"+want[i].in || l.Kind != OriginPassthrough || l.Label != "Pass-through" {
			t.Errorf("lane %d: %+v", i, l)
		}
		if !reflect.DeepEqual(l.Inputs, []string{want[i].in}) || !reflect.DeepEqual(l.Outputs, []string{want[i].out}) {
			t.Errorf("lane %s pairs %v with %v, want %s with %s", l.ID, l.Inputs, l.Outputs, want[i].in, want[i].out)
		}
		if l.Summary != "1 output · protocol conversion" {
			t.Errorf("summary %q", l.Summary)
		}
		if len(l.Blocks) != 2 {
			t.Errorf("each lane has its own pass-through and conversion: %v", l.Blocks)
		}
		o := outputByID(t, h, want[i].out).Origin
		if o == nil || o.Lane != l.ID || o.Kind != OriginPassthrough || !o.Converted || o.Feeders != nil {
			t.Errorf("origin of %s: %+v", want[i].out, o)
		}
	}
	// Block IDs are unique across the hop and every block sits in the lane that names it.
	seen := map[string]bool{}
	for _, bl := range h.Blocks {
		if seen[bl.ID] {
			t.Errorf("block %s twice", bl.ID)
		}
		seen[bl.ID] = true
		if !isPassthroughLane(bl.Lane) || !strings.HasSuffix(bl.ID, strings.TrimPrefix(bl.Lane, laneIDPassthrough)) {
			t.Errorf("block %s in lane %s", bl.ID, bl.Lane)
		}
	}
	// Two parallel chains: nothing joins the files. input -> its own blocks -> its own output, per lane.
	for _, l := range ls {
		for _, other := range ls {
			if other.ID == l.ID {
				continue
			}
			for _, e := range g.Edges {
				if e.Lane == l.ID && (contains(other.Inputs, e.FromEntity) || contains(other.Outputs, e.ToEntity) || contains(other.Blocks, e.FromEntity) || contains(other.Blocks, e.ToEntity)) {
					t.Errorf("edge %s of lane %s touches lane %s", e.ID, l.ID, other.ID)
				}
			}
		}
	}
	if hasEdge(g, a.src, ls[1].Blocks[0]) && ls[1].Inputs[0] != a.src || hasEdge(g, b.src, ls[0].Blocks[0]) && ls[0].Inputs[0] != b.src {
		t.Error("an input must not feed the pass-through of the other file")
	}
	var direct int
	for _, e := range g.Edges {
		if e.Lane != "" {
			direct++
		}
	}
	if direct != 6 { // per lane: input -> pass-through -> conversion -> output
		t.Errorf("want 6 in-device edges, got %d: %+v", direct, g.Edges)
	}
}

// The health of a lane's blocks follows its own input only: a failing file does not turn the other file's chain.
func TestSourceDeviceLaneHealthIsPerFile(t *testing.T) {
	f, a, b := scenarioSourceDevice()
	f.alarm(b.src, "input_loss", "major")
	h := hopOnly(t, Build(f.in))
	for _, l := range passthroughLanes(h) {
		want := HealthOK
		if l.Inputs[0] == b.src {
			want = HealthWarning
		}
		for _, id := range l.Blocks {
			for _, bl := range h.Blocks {
				if bl.ID == id && bl.Health != want {
					t.Errorf("lane of %s: block %s is %s, want %s", l.Inputs[0], id, bl.Health, want)
				}
			}
		}
	}
	_ = a
}

func TestPairingIsDeterministic(t *testing.T) {
	f, _, _ := scenarioSourceDevice()
	base := hashOf(t, Build(f.in))
	// The same inventory in another order of members and edges gives the same bytes.
	g := newFixture()
	g.device("v-src", "Source")
	g.in.Members = append([]Member(nil), f.in.Members...)
	g.in.Edges = append([]DeviceEdge(nil), f.in.Edges...)
	for i, j := 0, len(g.in.Members)-1; i < j; i, j = i+1, j-1 {
		g.in.Members[i], g.in.Members[j] = g.in.Members[j], g.in.Members[i]
	}
	for i, j := 0, len(g.in.Edges)-1; i < j; i, j = i+1, j-1 {
		g.in.Edges[i], g.in.Edges[j] = g.in.Edges[j], g.in.Edges[i]
	}
	if got := hashOf(t, Build(g.in)); got != base {
		t.Error("the path changes with the order of the inventory")
	}
	if hashOf(t, Build(f.in)) != base {
		t.Error("Build is not repeatable")
	}
}

// One input to two outputs is one lane: the plain ID, as before.
func TestOneInputToTwoOutputsIsOneLane(t *testing.T) {
	f := newFixture()
	f.device("v", "Source")
	a := f.pair("v", "a", "TSFILE", ":25013", "UDP", "233.32.1.8:50000")
	f.member(Member{ID: "a2-ts", VDCMID: "v", Kind: vdcm.KindOutputTS, NativeID: "a2-ts", Protocol: "UDP", Role: "output_ts", Attrs: map[string]any{"metricTS": "233.32.1.9:50000"}})
	f.member(Member{ID: "a2-svc", VDCMID: "v", Kind: vdcm.KindOutputService, NativeID: "a2-svc", Name: "a", Role: "output", Attrs: map[string]any{"blocks": []string{"passthrough", "protocol_conversion"}}})
	f.edge("a2-ts", "a2-svc", vdcm.EdgeContains, nil)
	f.edge(a.in, "a2-svc", vdcm.EdgeRoutes, nil)
	h := hopOnly(t, Build(f.in))
	if len(h.Lanes) != 1 || h.Lanes[0].ID != laneIDPassthrough {
		t.Fatalf("lanes: %+v", h.Lanes)
	}
	if !reflect.DeepEqual(h.Lanes[0].Inputs, []string{a.src}) || len(h.Lanes[0].Outputs) != 2 {
		t.Errorf("lane: %+v", h.Lanes[0])
	}
	for _, bl := range h.Blocks {
		if bl.ID != "blk:"+bl.Type+":"+h.Blocks[0].ID[strings.LastIndex(h.Blocks[0].ID, ":")+1:] {
			t.Errorf("a single lane keeps the plain block IDs: %s", bl.ID)
		}
	}
}

// A main TS and the backup TS behind it are one input: two outputs from the main are still one lane.
func TestMainAndBackupTSAreOneInput(t *testing.T) {
	f := newFixture()
	f.device("v", "Source")
	a := f.pair("v", "a", "UDP", "233.1.1.1:5", "UDP", "233.2.2.2:5")
	b := f.pair("v", "b", "UDP", "233.1.1.2:5", "UDP", "233.2.2.3:5")
	f.member(Member{ID: "a-bk", VDCMID: "v", Kind: vdcm.KindSource, NativeID: "a-bk", Protocol: "UDP", Role: "source", Attrs: map[string]any{"metricTS": "233.1.1.9:5"}})
	f.edge(a.src, "a-bk", vdcm.EdgeTSBackup, bptr(false))
	h := hopOnly(t, Build(f.in))
	ls := passthroughLanes(h)
	if len(ls) != 2 {
		t.Fatalf("a and its backup are one lane, b the other: %+v", h.Lanes)
	}
	for _, l := range ls {
		switch {
		case contains(l.Inputs, a.src):
			if !reflect.DeepEqual(l.Inputs, []string{"a-bk", a.src}) && !reflect.DeepEqual(l.Inputs, []string{a.src, "a-bk"}) {
				t.Errorf("lane of a: %v", l.Inputs)
			}
			if !reflect.DeepEqual(l.Outputs, []string{a.ts}) {
				t.Errorf("lane of a: %v", l.Outputs)
			}
		case contains(l.Inputs, b.src):
			if len(l.Inputs) != 1 {
				t.Errorf("lane of b: %v", l.Inputs)
			}
		default:
			t.Errorf("lane %+v", l)
		}
	}
}

// An output TS whose services are routed from two inputs is a multiplex: one lane, both inputs, and the output says so.
func TestMultiplexOutputNamesItsFeeders(t *testing.T) {
	f, a, b := multiplexDevice()
	h := hopOnly(t, Build(f.in))
	if len(h.Lanes) != 1 || h.Lanes[0].ID != laneIDPassthrough {
		t.Fatalf("lanes: %+v", h.Lanes)
	}
	if got := h.Lanes[0].Inputs; len(got) != 2 || !contains(got, a.src) || !contains(got, b.src) {
		t.Errorf("inputs: %v", got)
	}
	o := outputByID(t, h, a.ts).Origin
	if o == nil || len(o.Feeders) != 2 || !contains(o.Feeders, a.src) || !contains(o.Feeders, b.src) {
		t.Fatalf("a multiplex of two inputs says so: %+v", o)
	}
}

// Two inputs into one output as alternate legs of the same service are not a multiplex.
func TestAlternateInputIsNotAFeeder(t *testing.T) {
	f := newFixture()
	f.device("v", "Source")
	a := f.pair("v", "a", "UDP", "233.1.1.1:5", "UDP", "233.2.2.2:5")
	b := f.pair("v", "b", "UDP", "233.1.1.2:5", "UDP", "233.2.2.3:5")
	f.in.Members = filterMembers(f.in.Members, b.svc)
	f.in.Edges = filterEdges(f.in.Edges, func(e DeviceEdge) bool { return e.To != b.svc && e.From != b.svc })
	f.edge(b.in, a.svc, vdcm.EdgeAlternate, nil)
	h := hopOnly(t, Build(f.in))
	o := outputByID(t, h, a.ts).Origin
	if o == nil || o.Feeders != nil || o.Alternates != 1 {
		t.Errorf("origin: %+v", o)
	}
}

// Outputs of different pass-through lanes are never one output of another hop's lane: two lanes plus a processing lane.
func TestPairedLanesNextToProcessingLane(t *testing.T) {
	f := newFixture()
	f.device("v-n", "xCoder 01")
	f.novax("v-n")
	f.pair("v-n", "p", "TSFILE", ":25100", "UDP", "233.1.2.3:50000")
	h := hopOnly(t, Build(f.in))
	// n-src feeds the novax pass-through and the ABR service, p-src only its own output.
	ids := []string{}
	for _, l := range h.Lanes {
		ids = append(ids, l.ID)
	}
	if len(passthroughLanes(h)) != 2 || len(h.Lanes) != 3 {
		t.Fatalf("lanes %v", ids)
	}
	if h.Lanes[0].Kind != OriginPassthrough || h.Lanes[1].Kind != OriginPassthrough || h.Lanes[2].Kind != OriginProcessed {
		t.Errorf("order: %v", ids)
	}
}

func filterEdges(es []DeviceEdge, keep func(DeviceEdge) bool) []DeviceEdge {
	var out []DeviceEdge
	for _, e := range es {
		if keep(e) {
			out = append(out, e)
		}
	}
	return out
}

func filterMembers(ms []Member, drop string) []Member {
	var out []Member
	for _, m := range ms {
		if m.ID != drop {
			out = append(out, m)
		}
	}
	return out
}

// Two services that each play their own file on one device have lanes of their own in the path of the merged
// service too, and the same file in both services is one branch.
func TestUnionKeepsPassthroughOfDifferentInputsApart(t *testing.T) {
	mk := func(dev string, tags ...string) Graph {
		f := newFixture()
		f.device(dev, "Source")
		for _, tag := range tags {
			f.pair(dev, tag, "TSFILE", ":"+tag, "UDP", "233.1.1."+tag+":50000")
		}
		return Build(f.in)
	}
	// Service A plays file 1 (one lane, the plain ID); service B plays files 1 and 2 (two lanes, named after their input).
	ga := mk("v", "1")
	gb := mk("v", "1", "2")
	if l := hopOnly(t, ga).Lanes; len(l) != 1 || l[0].ID != laneIDPassthrough {
		t.Fatalf("A: %+v", l)
	}
	g, skipped := Union([]sharedPart{{ID: "a", Graph: ga}, {ID: "b", Graph: gb}})
	if len(skipped) != 0 {
		t.Fatal(skipped)
	}
	h := mustHop(t, g)
	if len(h.Lanes) != 2 {
		t.Fatalf("file 1 is one lane, file 2 the other: %+v", h.Lanes)
	}
	for _, l := range h.Lanes {
		if len(l.Inputs) != 1 {
			t.Errorf("a lane joined two files: %+v", l)
		}
	}
	// Every edge and block names a lane that is there.
	lanes := map[string]bool{}
	for _, l := range h.Lanes {
		lanes[l.ID] = true
	}
	for _, e := range g.Edges {
		if e.Lane != "" && !lanes[e.Lane] {
			t.Errorf("edge %s names the lane %s that is not there", e.ID, e.Lane)
		}
	}
	for _, o := range h.Outputs {
		if o.Origin == nil || !lanes[o.Origin.Lane] {
			t.Errorf("output %s: %+v", o.Entity.EntityID, o.Origin)
		}
	}
	for _, bl := range h.Blocks {
		if !lanes[bl.Lane] {
			t.Errorf("block %s names the lane %s that is not there", bl.ID, bl.Lane)
		}
	}
}

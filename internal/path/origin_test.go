package path

import (
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// novax is the lab service that started this: one input, an ABR processing
// service with two profiles of which only the first is routed, an SRT and a
// packaged UDP output fed by that profile, and a pass-through SRT output.
func (f *fixture) novax(dev string) {
	f.member(Member{ID: "n-src", VDCMID: dev, Kind: vdcm.KindSource, NativeID: "n-src", Protocol: "TSFILE", Role: "source", Attrs: map[string]any{"metricTS": ":25000"}})
	f.member(Member{ID: "n-in", VDCMID: dev, Kind: vdcm.KindInputService, NativeID: "n-in", Name: "novax", Role: "input"})
	f.edge("n-src", "n-in", vdcm.EdgeContains, nil)
	f.member(Member{ID: "n-proc", VDCMID: dev, Kind: vdcm.KindProcessingService, NativeID: "n-proc", Name: "novax", Role: "processing",
		Attrs: map[string]any{"family": "abr", "processingType": "ABR", "profileCount": 2, "blocks": []string{"abr"}}})
	f.edge("n-in", "n-proc", vdcm.EdgeProcesses, nil)
	for i, p := range []struct {
		h, v int
		fr   string
		kbps int
	}{{1920, 1080, "29.97", 6000}, {1280, 720, "29.97", 3000}} {
		id := "n-p" + itoa(i+1)
		f.member(Member{ID: id, VDCMID: dev, Kind: vdcm.KindProfile, NativeID: id, Name: "VideoProfile#" + itoa(i+1), Role: "profile",
			Attrs: map[string]any{"hResolution": p.h, "vResolution": p.v, "frameRate": p.fr, "esRateKbps": p.kbps, "codec": "H264"}})
		f.edge("n-proc", id, vdcm.EdgeContains, nil)
	}
	out := func(tag, proto, addr, upstream string, blocks []string, from string) {
		ts, svc := "n-ts-"+tag, "n-os-"+tag
		attrs := map[string]any{"metricTS": addr}
		if proto == "SRT" {
			attrs["mode"] = "listener"
		}
		f.member(Member{ID: ts, VDCMID: dev, Kind: vdcm.KindOutputTS, NativeID: ts, Protocol: proto, Role: "output_ts", Attrs: attrs})
		f.member(Member{ID: svc, VDCMID: dev, Kind: vdcm.KindOutputService, NativeID: svc, Name: "novax", Role: "output",
			Attrs: map[string]any{"blocks": blocks, "upstreamKind": upstream}})
		f.edge(ts, svc, vdcm.EdgeContains, nil)
		f.edge(from, svc, vdcm.EdgeRoutes, nil)
	}
	out("pass", "SRT", ":26005", "input", []string{"passthrough", "protocol_conversion"}, "n-in")
	out("srt", "SRT", ":26001", "processed", []string{"abr"}, "n-p1")
	out("udp", "UDP", "235.1.1.1:49410", "processed", []string{"abr", "packaging"}, "n-p1")
	f.member(Member{ID: "n-pkg", VDCMID: dev, Kind: vdcm.KindPackager, NativeID: "n-pkg", Name: "ru", Role: "packager"})
	f.member(Member{ID: "n-hls", VDCMID: dev, Kind: vdcm.KindPackagerFormat, NativeID: "n-hls", Role: "packager", Attrs: map[string]any{"formatType": "HLS"}})
	f.edge("n-pkg", "n-hls", vdcm.EdgeContains, nil)
	f.edge("n-pkg", "n-ts-udp", vdcm.EdgePackages, nil)
}

func scenarioNovax() Input {
	f := newFixture()
	f.device("v-n", "xCoder 01")
	f.novax("v-n")
	f.in.Functions = []string{"abr", "passthrough", "protocol_conversion", "transcode"}
	return f.in
}

// scenarioMPTSMixed adds an MPTS: one output TS with a pass-through service
// and a service fed by the first profile.
func scenarioMPTSMixed() Input {
	f := newFixture()
	f.device("v-n", "xCoder 01")
	f.novax("v-n")
	f.member(Member{ID: "n-ts-mpts", VDCMID: "v-n", Kind: vdcm.KindOutputTS, NativeID: "n-ts-mpts", Protocol: "UDP", Role: "output_ts", Attrs: map[string]any{"metricTS": "235.1.1.1:50010"}})
	for _, s := range []struct{ id, from, up string }{{"n-os-m1", "n-in", "input"}, {"n-os-m2", "n-p1", "processed"}} {
		f.member(Member{ID: s.id, VDCMID: "v-n", Kind: vdcm.KindOutputService, NativeID: s.id, Name: "novax", Role: "output", Attrs: map[string]any{"upstreamKind": s.up}})
		f.edge("n-ts-mpts", s.id, vdcm.EdgeContains, nil)
		f.edge(s.from, s.id, vdcm.EdgeRoutes, nil)
	}
	return f.in
}

func hopOnly(t *testing.T, g Graph) Hop {
	t.Helper()
	if len(g.Stages) != 1 || len(g.Stages[0].Hops) != 1 {
		t.Fatalf("want one hop: %+v", g.Stages)
	}
	return g.Stages[0].Hops[0]
}

func outputByID(t *testing.T, h Hop, id string) Node {
	t.Helper()
	for _, n := range h.Outputs {
		if n.Entity.EntityID == id {
			return n
		}
	}
	t.Fatalf("no output %s", id)
	return Node{}
}

func laneByID(t *testing.T, h Hop, id string) Lane {
	t.Helper()
	for _, l := range h.Lanes {
		if l.ID == id {
			return l
		}
	}
	t.Fatalf("no lane %s in %+v", id, h.Lanes)
	return Lane{}
}

func hasEdge(g Graph, from, to string) bool {
	for _, e := range g.Edges {
		if e.FromEntity == from && e.ToEntity == to {
			return true
		}
	}
	return false
}

func blockByType(h Hop, t string) *Block {
	for i := range h.Blocks {
		if h.Blocks[i].Type == t {
			return &h.Blocks[i]
		}
	}
	return nil
}

func TestNovaxOriginOfEveryOutput(t *testing.T) {
	g := Build(scenarioNovax())
	h := hopOnly(t, g)

	pass := outputByID(t, h, "n-ts-pass").Origin
	if pass == nil || pass.Kind != OriginPassthrough || pass.Lane != laneIDPassthrough || pass.Profile != nil || !pass.Converted {
		t.Errorf("pass-through output: %+v", pass)
	}
	for _, id := range []string{"n-ts-srt", "n-ts-udp"} {
		o := outputByID(t, h, id).Origin
		if o == nil || o.Kind != OriginProcessed || o.Lane != laneIDProcPrefix+"n-proc" || o.Converted {
			t.Fatalf("%s: %+v", id, o)
		}
		if o.Profile == nil || o.Profile.Label != "1080p29.97 @ 6 Mb/s" || o.Profile.Name != "VideoProfile#1" || o.Profile.Height != 1080 || o.Profile.Kbps != 6000 {
			t.Errorf("%s profile: %+v", id, o.Profile)
		}
	}

	if got := outputByID(t, h, "n-ts-udp").Origin.Packagers; !reflect.DeepEqual(got, []string{"n-pkg"}) {
		t.Errorf("the UDP output is packaged: %v", got)
	}
	if got := outputByID(t, h, "n-ts-srt").Origin.Packagers; len(got) != 0 {
		t.Errorf("the SRT output is not packaged: %v", got)
	}

	// Lanes: pass-through first, then the processing service.
	if len(h.Lanes) != 2 || h.Lanes[0].ID != laneIDPassthrough || h.Lanes[1].ID != laneIDProcPrefix+"n-proc" {
		t.Fatalf("lanes: %+v", h.Lanes)
	}
	pl, al := h.Lanes[0], h.Lanes[1]
	if !reflect.DeepEqual(pl.Outputs, []string{"n-ts-pass"}) || !reflect.DeepEqual(pl.Inputs, []string{"n-src"}) {
		t.Errorf("pass-through lane: %+v", pl)
	}
	if !reflect.DeepEqual(al.Outputs, []string{"n-ts-srt", "n-ts-udp"}) || !reflect.DeepEqual(al.Packagers, []string{"n-pkg"}) || !reflect.DeepEqual(al.Blocks, []string{"n-proc"}) {
		t.Errorf("ABR lane: %+v", al)
	}
	if al.Label != "ABR transcode ×2 · novax" || al.Summary != "2 outputs · 2 rungs · 1 unrouted rung" {
		t.Errorf("ABR lane text: %q / %q", al.Label, al.Summary)
	}
	if len(al.Unrouted) != 1 || al.Unrouted[0].Label != "720p29.97 @ 3 Mb/s" {
		t.Errorf("unrouted rung: %+v", al.Unrouted)
	}
	if pl.Summary != "1 output · protocol conversion" || pl.Label != "Pass-through" {
		t.Errorf("pass-through lane text: %q / %q", pl.Label, pl.Summary)
	}

	// The flow: pass-through output is never wired to the ABR block, and the
	// protocol conversion belongs to the pass-through lane alone.
	for _, e := range []struct{ from, to string }{
		{"n-proc", "n-ts-pass"}, {"n-src", "n-ts-srt"}, {"n-src", "n-ts-pass"},
		{"blk:passthrough:n-in", "n-ts-srt"}, {"n-proc", "blk:passthrough:n-in"},
	} {
		if hasEdge(g, e.from, e.to) {
			t.Errorf("unexpected edge %s -> %s", e.from, e.to)
		}
	}
	pt, pc := "blk:passthrough:"+h.Blocks[0].ID[len("blk:passthrough:"):], ""
	for _, bl := range h.Blocks {
		switch bl.Type {
		case BlockPassthrough:
			pt = bl.ID
		case BlockProtoConv:
			pc = bl.ID
		}
	}
	for _, e := range []struct{ from, to string }{
		{"n-src", pt}, {pt, pc}, {pc, "n-ts-pass"}, {"n-src", "n-proc"}, {"n-proc", "n-ts-srt"}, {"n-proc", "n-ts-udp"}, {"n-proc", "n-pkg"},
	} {
		if !hasEdge(g, e.from, e.to) {
			t.Errorf("missing edge %s -> %s", e.from, e.to)
		}
	}
	if hasEdge(g, "n-pkg", "n-ts-pass") || hasEdge(g, pc, "n-pkg") {
		t.Error("the packager is fed from the ABR lane only")
	}
	conv := blockByType(h, BlockProtoConv)
	if conv == nil || conv.Label != "Protocol conversion TSFILE → SRT" || conv.Lane != laneIDPassthrough ||
		!reflect.DeepEqual(conv.Detail["to"], []string{"SRT"}) || !reflect.DeepEqual(conv.Detail["from"], []string{"TSFILE"}) {
		t.Errorf("protocol conversion block: %+v", conv)
	}
	if abr := blockByType(h, BlockABR); abr == nil || abr.Lane != laneIDProcPrefix+"n-proc" {
		t.Errorf("abr block: %+v", abr)
	}
	if pk := blockByType(h, BlockPackager); pk == nil || pk.Lane != laneIDProcPrefix+"n-proc" {
		t.Errorf("packager block: %+v", pk)
	}
	for _, e := range g.Edges {
		if e.Lane == "" || e.Origin == "" {
			t.Errorf("edge without lane: %+v", e)
		}
		if (e.Lane == laneIDPassthrough) != (e.Origin == OriginPassthrough) {
			t.Errorf("edge origin: %+v", e)
		}
	}
}

// An alarm stays on the entity that owns it: it must not colour the derived
// blocks of its lane, which show the signal reaching them (their inputs).
func TestDerivedBlocksShowTheirInputsNotTheirOutputs(t *testing.T) {
	in := scenarioNovax()
	in.Alarms = []Alarm{{EntityID: "n-ts-srt", Category: "etr290_p1", Severity: "major"}}
	h := hopOnly(t, Build(in))
	for _, bl := range h.Blocks {
		if bl.Lane == laneIDPassthrough && bl.Health != HealthOK {
			t.Errorf("pass-through block %s is %s", bl.ID, bl.Health)
		}
	}
	if h.Health != HealthAlarm {
		t.Errorf("the hop is still failing: %s", h.Health)
	}
	// An alarm on the pass-through's own output stays on that output, and
	// the blocks and edges of the lane stay healthy (fan-out siblings too).
	in.Alarms = []Alarm{{EntityID: "n-ts-pass", Category: "etr290_p1", Severity: "major"}}
	g := Build(in)
	h = hopOnly(t, g)
	for _, bl := range h.Blocks {
		if strings.HasPrefix(bl.ID, "blk:") && bl.Health != HealthOK {
			t.Errorf("block %s is %s, the alarm is on an output", bl.ID, bl.Health)
		}
	}
	if outputByID(t, h, "n-ts-pass").Health != HealthAlarm {
		t.Error("the output that owns the alarm must show it")
	}
	// A failing input degrades the blocks it feeds (affected, not the owner).
	in.Alarms = []Alarm{{EntityID: "n-in", Category: "loss", Severity: "critical"}}
	h = hopOnly(t, Build(in))
	if bl := blockByType(h, BlockPassthrough); bl.Health != HealthWarning {
		t.Errorf("the pass-through block of a failing input is %s, want WARNING", bl.Health)
	}
}

func TestMPTSOfSeveralLanesIsMixed(t *testing.T) {
	g := Build(scenarioMPTSMixed())
	h := hopOnly(t, g)
	o := outputByID(t, h, "n-ts-mpts").Origin
	if o == nil || o.Kind != OriginMixed || o.Lane != laneIDPassthrough || o.Profile != nil || o.Converted {
		t.Fatalf("mixed origin: %+v", o)
	}
	if !contains(laneByID(t, h, laneIDPassthrough).Outputs, "n-ts-mpts") || contains(laneByID(t, h, laneIDProcPrefix+"n-proc").Outputs, "n-ts-mpts") {
		t.Error("a mixed output is listed once, in its first lane")
	}
	// Both lanes feed it.
	if !hasEdge(g, "n-proc", "n-ts-mpts") || !hasEdge(g, blockByType(h, BlockProtoConv).ID, "n-ts-mpts") {
		t.Error("a mixed output is wired from every lane that feeds it")
	}
	if !strings.Contains(laneByID(t, h, laneIDProcPrefix+"n-proc").Summary, "3 outputs") {
		t.Errorf("summary counts the mixed output in both lanes: %q", laneByID(t, h, laneIDProcPrefix+"n-proc").Summary)
	}
}

// Only the main route decides the lane; the other legs are counted and their
// inputs are inputs of the lane.
func TestAlternateBackupAndMergeLegs(t *testing.T) {
	f := newFixture()
	f.device("v-n", "xCoder 01")
	f.novax("v-n")
	for _, id := range []string{"n-src2", "n-src3", "n-src4"} {
		f.member(Member{ID: id, VDCMID: "v-n", Kind: vdcm.KindSource, NativeID: id, Protocol: "UDP", Role: "source", Attrs: map[string]any{"metricTS": "233.1.1.1:5"}})
		in := id + "-in"
		f.member(Member{ID: in, VDCMID: "v-n", Kind: vdcm.KindInputService, NativeID: in, Name: "novax", Role: "input"})
		f.edge(id, in, vdcm.EdgeContains, nil)
	}
	f.edge("n-src2-in", "n-os-pass", vdcm.EdgeAlternate, nil)
	f.edge("n-src3-in", "n-os-pass", vdcm.EdgeBackup, nil)
	f.edge("n-src4-in", "n-os-pass", vdcm.EdgeMerge, nil)
	f.edge("n-src2-in", "n-proc", vdcm.EdgeAlternate, nil) // an alternate input of the transcoder only
	g := Build(f.in)
	h := hopOnly(t, g)
	if o := outputByID(t, h, "n-ts-pass").Origin; o.Kind != OriginPassthrough || o.Alternates != 3 {
		t.Errorf("origin: %+v", o)
	}
	if o := outputByID(t, h, "n-ts-srt").Origin; o.Alternates != 0 || o.Kind != OriginProcessed {
		t.Errorf("origin: %+v", o)
	}
	if got := laneByID(t, h, laneIDPassthrough).Inputs; !reflect.DeepEqual(got, []string{"n-src", "n-src4", "n-src2", "n-src3"}) {
		t.Errorf("pass-through inputs: %v", got)
	}
	if got := laneByID(t, h, laneIDProcPrefix+"n-proc").Inputs; !reflect.DeepEqual(got, []string{"n-src", "n-src2"}) {
		t.Errorf("ABR inputs: %v", got)
	}
	if hasEdge(g, "n-src3", "n-proc") {
		t.Error("an input of the pass-through output only must not feed the transcoder")
	}
}

func TestDescrambledLane(t *testing.T) {
	f := newFixture()
	f.device("v-d", "Descrambler")
	g := f.gateway("v-d", "d", "UDP", "233.1.1.1:5", "UDP", "233.2.2.2:5")
	f.in.Members[2].Attrs = map[string]any{"blocks": []string{"descrambling"}, "origin": "descrambled"}
	h := hopOnly(t, Build(f.in))
	o := outputByID(t, h, g.ts).Origin
	if o == nil || o.Kind != OriginDescrambled || o.Lane != laneIDDescrambled {
		t.Fatalf("origin: %+v", o)
	}
	if blockByType(h, BlockDescramble) == nil || blockByType(h, BlockPassthrough) != nil {
		t.Errorf("blocks: %+v", h.Blocks)
	}
	if h.Lanes[0].Label != "Descrambled" {
		t.Errorf("lane: %+v", h.Lanes[0])
	}
	// The older attribute names the same thing.
	f.in.Members[2].Attrs = map[string]any{"blocks": []string{"descrambling"}, "upstreamKind": "descrambled"}
	if o := outputByID(t, hopOnly(t, Build(f.in)), g.ts).Origin; o.Kind != OriginDescrambled {
		t.Errorf("upstreamKind: %+v", o)
	}
}

func TestDecodeOutputIsDecoded(t *testing.T) {
	f := newFixture()
	f.device("v-d", "Decoder")
	f.member(Member{ID: "d-src", VDCMID: "v-d", Kind: vdcm.KindSource, NativeID: "d-src", Protocol: "SRT", Role: "source", Attrs: map[string]any{"metricTS": ":2"}})
	f.member(Member{ID: "d-in", VDCMID: "v-d", Kind: vdcm.KindInputService, NativeID: "d-in", Name: "dec", Role: "input"})
	f.member(Member{ID: "d-proc", VDCMID: "v-d", Kind: vdcm.KindProcessingService, NativeID: "d-proc", Name: "dec", Role: "processing",
		Attrs: map[string]any{"family": "decode", "blocks": []string{"decoding"}}})
	f.member(Member{ID: "d-out", VDCMID: "v-d", Kind: vdcm.KindDecodeOutput, NativeID: "d-out", Name: "SDI 1", Protocol: "SDI", Role: "decode_output"})
	f.edge("d-src", "d-in", vdcm.EdgeContains, nil)
	f.edge("d-in", "d-proc", vdcm.EdgeProcesses, nil)
	f.edge("d-proc", "d-out", vdcm.EdgeProcesses, nil)
	g := Build(f.in)
	h := hopOnly(t, g)
	o := outputByID(t, h, "d-out").Origin
	if o == nil || o.Kind != OriginDecoded || o.Lane != laneIDProcPrefix+"d-proc" {
		t.Fatalf("origin: %+v", o)
	}
	if len(h.Blocks) != 1 || h.Blocks[0].Type != BlockDecode || !hasEdge(g, "d-src", "d-proc") || !hasEdge(g, "d-proc", "d-out") {
		t.Errorf("decode chain: %+v %+v", h.Blocks, g.Edges)
	}
	if h.Lanes[0].Kind != OriginDecoded {
		t.Errorf("lane: %+v", h.Lanes[0])
	}
}

func TestLoopThroughIsPassthrough(t *testing.T) {
	h := hopOnly(t, Build(scenarioLoopThrough()))
	o := h.Outputs[0].Origin
	if o == nil || o.Kind != OriginPassthrough || !o.Converted || len(h.Lanes) != 1 || h.Lanes[0].Inputs[0] != "g-src" {
		t.Errorf("loop-through: %+v %+v", o, h.Lanes)
	}
}

// An inventory without routing edges (older ones) keeps today's flat chain and
// no lanes at all.
func TestMissingRoutingEdgesFallBackToTheFlatChain(t *testing.T) {
	in := scenarioNovax()
	var kept []DeviceEdge
	for _, e := range in.Edges {
		if e.Kind != vdcm.EdgeRoutes {
			kept = append(kept, e)
		}
	}
	in.Edges = kept
	g := Build(in)
	h := hopOnly(t, g)
	if len(h.Lanes) != 0 {
		t.Fatalf("lanes: %+v", h.Lanes)
	}
	for _, n := range h.Outputs {
		if n.Origin != nil {
			t.Errorf("origin without lanes: %+v", n)
		}
	}
	for _, e := range g.Edges {
		if e.Lane != "" || e.Origin != "" {
			t.Errorf("edge with a lane: %+v", e)
		}
	}
	// One flat chain, the last block into every output: the old picture,
	// which is all an inventory without routings can support.
	if !hasEdge(g, "n-proc", "n-ts-pass") || !hasEdge(g, "n-proc", "n-pkg") {
		t.Error("the flat chain feeds every output from the last block")
	}
	if blockByType(h, BlockABR) == nil || blockByType(h, BlockPassthrough) == nil {
		t.Errorf("flat chain blocks: %+v", h.Blocks)
	}
	raw, _ := Canonical(g)
	if strings.Contains(string(raw), `"lanes"`) || strings.Contains(string(raw), `"origin"`) || strings.Contains(string(raw), `"lane"`) {
		t.Error("the old shape must not gain new keys")
	}
}

// One output whose routing is missing in a hop that has lanes goes to the
// lane "Other" and is wired from the inputs nobody else uses.
func TestUntracedOutputGoesToOtherLane(t *testing.T) {
	in := scenarioNovax()
	var kept []DeviceEdge
	for _, e := range in.Edges {
		if !(e.Kind == vdcm.EdgeRoutes && e.To == "n-os-srt") {
			kept = append(kept, e)
		}
	}
	in.Edges = kept
	g := Build(in)
	h := hopOnly(t, g)
	o := outputByID(t, h, "n-ts-srt").Origin
	if o == nil || o.Kind != OriginUnknown || o.Lane != laneIDOther {
		t.Fatalf("origin: %+v", o)
	}
	last := h.Lanes[len(h.Lanes)-1]
	if last.ID != laneIDOther || last.Label != "Other" || !reflect.DeepEqual(last.Outputs, []string{"n-ts-srt"}) || len(last.Blocks) != 0 {
		t.Errorf("other lane: %+v", last)
	}
	// The input is used by the other lanes, so Other falls back to all inputs.
	if !hasEdge(g, "n-src", "n-ts-srt") {
		t.Error("the untraced output is wired from the inputs")
	}
	if hasEdge(g, "n-proc", "n-ts-srt") {
		t.Error("an untraced output must not be wired to the ABR block")
	}
	// profile n-p1 still feeds the UDP output.
	if len(laneByID(t, h, laneIDProcPrefix+"n-proc").Unrouted) != 1 {
		t.Errorf("unrouted: %+v", laneByID(t, h, laneIDProcPrefix+"n-proc").Unrouted)
	}
}

// A profile that feeds nothing is shown on the lane, not as an error.
func TestProcessingLaneWithoutOutputs(t *testing.T) {
	in := scenarioNovax()
	var kept []DeviceEdge
	for _, e := range in.Edges {
		if !(e.Kind == vdcm.EdgeRoutes && e.From == "n-p1") {
			kept = append(kept, e)
		}
	}
	in.Edges = kept
	h := hopOnly(t, Build(in))
	l := laneByID(t, h, laneIDProcPrefix+"n-proc")
	if len(l.Outputs) != 0 || !strings.HasPrefix(l.Summary, "no outputs routed") || len(l.Unrouted) != 2 {
		t.Errorf("lane: %+v", l)
	}
	if h.Health != HealthOK {
		t.Errorf("an unrouted rung is not an error: %s", h.Health)
	}
}

func TestRateLabel(t *testing.T) {
	for kbps, want := range map[int]string{6000: "6 Mb/s", 4500: "4.5 Mb/s", 1234: "1.23 Mb/s", 800: "800 kb/s", 1000: "1 Mb/s"} {
		if got := rateLabel(kbps); got != want {
			t.Errorf("rateLabel(%d) = %q, want %q", kbps, got, want)
		}
	}
	b := &builder{members: map[string]*Member{"p": {ID: "p", Name: "VideoProfile#9", Attrs: map[string]any{"ladder": "640x360p25 @ 800 kbps"}}, "q": {ID: "q", Name: "VideoProfile#8"}}}
	if p := b.profileRef("p"); p.Label != "640x360p25 @ 800 kbps" {
		t.Errorf("ladder fallback: %+v", p)
	}
	if p := b.profileRef("q"); p.Label != "VideoProfile#8" {
		t.Errorf("name fallback: %+v", p)
	}
}

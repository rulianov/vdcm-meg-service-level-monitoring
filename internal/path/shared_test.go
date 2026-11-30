package path

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// labGateway is the loop-through service of the lab case: the source passed straight to an output TS.
func labGateway(f *fixture, dev, src, ltts string) {
	f.member(Member{ID: src, VDCMID: dev, Kind: vdcm.KindSource, NativeID: src, Protocol: "HTTP", Role: "source", Attrs: map[string]any{"metricTS": ":25000"}})
	f.member(Member{ID: src + "-in", VDCMID: dev, Kind: vdcm.KindInputService, NativeID: src + "-in", Name: "Halcyon Channel", Role: "input"})
	f.member(Member{ID: ltts, VDCMID: dev, Kind: vdcm.KindOutputLTTS, NativeID: ltts, Protocol: "UDP", Role: "output_ts", Attrs: map[string]any{"metricTS": "224.223.222.2:2000"}})
	f.edge(src, src+"-in", vdcm.EdgeContains, nil)
	f.edge(src, ltts, vdcm.EdgeTSRoutes, nil)
}

// labDecoder is the decoding service of the lab case: the same source, descrambled to a UDP and an ASI output, and
// two decoders to SDI and HDMI.
func labDecoder(f *fixture, dev, src string) {
	f.member(Member{ID: src, VDCMID: dev, Kind: vdcm.KindSource, NativeID: src, Protocol: "HTTP", Role: "source", Attrs: map[string]any{"metricTS": ":25000"}})
	f.member(Member{ID: src + "-in", VDCMID: dev, Kind: vdcm.KindInputService, NativeID: src + "-in", Name: "Halcyon Channel", Role: "input"})
	f.edge(src, src+"-in", vdcm.EdgeContains, nil)
	for _, o := range []struct{ tag, proto, addr string }{{"udp", "UDP", "224.223.222.1:2000"}, {"asi", "ASI", "ASI_P4"}} {
		ts, svc := "d-ts-"+o.tag, "d-os-"+o.tag
		f.member(Member{ID: ts, VDCMID: dev, Kind: vdcm.KindOutputTS, NativeID: ts, Protocol: o.proto, Role: "output_ts", Attrs: map[string]any{"metricTS": o.addr}})
		f.member(Member{ID: svc, VDCMID: dev, Kind: vdcm.KindOutputService, NativeID: svc, Name: "Halcyon Channel", Role: "output",
			Attrs: map[string]any{"upstreamKind": "descrambled", "blocks": []string{"descrambling"}}})
		f.edge(ts, svc, vdcm.EdgeContains, nil)
		f.edge(src+"-in", svc, vdcm.EdgeRoutes, nil)
	}
	for i, o := range []struct{ name, proto string }{{"SDI3", "SDI"}, {"HDMI-1", "HDMI"}} {
		p, out := "d-proc"+strconv.Itoa(i), "d-dec"+strconv.Itoa(i)
		name := "Halcyon Channel"
		if i > 0 {
			name += "#1"
		}
		f.member(Member{ID: p, VDCMID: dev, Kind: vdcm.KindProcessingService, NativeID: p, Name: name, Role: "processing",
			Attrs: map[string]any{"family": "decode", "processingType": "Decode", "blocks": []string{"decoding"}}})
		f.member(Member{ID: out, VDCMID: dev, Kind: vdcm.KindDecodeOutput, NativeID: out, Name: o.name, Protocol: o.proto, Role: "decode_output"})
		f.edge(src+"-in", p, vdcm.EdgeProcesses, nil)
		f.edge(p, out, vdcm.EdgeProcesses, nil)
	}
}

func halcyonPair(t *testing.T) (gw, dec Graph) {
	t.Helper()
	a := newFixture()
	a.device("v-m", "MEG Gridcast")
	labGateway(a, "v-m", "src", "lt")
	a.in.ServiceID = "svc-gw"
	b := newFixture()
	b.device("v-m", "MEG Gridcast")
	labDecoder(b, "v-m", "src")
	b.in.ServiceID = "svc-dec"
	return Build(a.in), Build(b.in)
}

func partsOf(gw, dec Graph) []sharedPart {
	return []sharedPart{{ID: "svc-dec", Graph: dec}, {ID: "svc-gw", Graph: gw}}
}

func mustHop(t *testing.T, g Graph) Hop {
	t.Helper()
	if len(g.Stages) != 1 || len(g.Stages[0].Hops) != 1 {
		t.Fatalf("want one stage with one hop, got %+v", g.Stages)
	}
	return g.Stages[0].Hops[0]
}

func hashOf(t *testing.T, g Graph) string {
	t.Helper()
	h, err := Hash(g)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestUnionLabCase(t *testing.T) {
	gw, dec := halcyonPair(t)
	gwHash, decHash := hashOf(t, gw), hashOf(t, dec)
	g, skipped := Union(partsOf(gw, dec))
	if len(skipped) != 0 {
		t.Fatalf("skipped: %+v", skipped)
	}
	h := mustHop(t, g)
	if len(h.Inputs) != 1 || h.Inputs[0].Entity.EntityID != "src" {
		t.Fatalf("the shared source must be one input: %+v", h.Inputs)
	}
	if got := h.Inputs[0].Services; len(got) != 2 {
		t.Errorf("the shared input belongs to both services: %v", got)
	}
	// Four branches, in the engine's order: pass-through, descrambled, then the two decoders.
	kinds := []string{}
	for _, l := range h.Lanes {
		kinds = append(kinds, l.Kind)
	}
	want := []string{OriginPassthrough, OriginDescrambled, OriginDecoded, OriginDecoded}
	if len(kinds) != 4 {
		t.Fatalf("lanes %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Errorf("lane %d is %s, want %s (%v)", i, kinds[i], want[i], kinds)
		}
	}
	if Branches(g) != 4 {
		t.Errorf("branches: %d", Branches(g))
	}
	own := func(l Lane) string {
		if len(l.Services) != 1 {
			t.Errorf("lane %s must belong to one service: %v", l.ID, l.Services)
			return ""
		}
		return l.Services[0]
	}
	if own(h.Lanes[0]) != "svc-gw" || own(h.Lanes[1]) != "svc-dec" || own(h.Lanes[2]) != "svc-dec" {
		t.Errorf("lane owners: %+v", h.Lanes)
	}
	if len(h.Outputs) != 5 {
		t.Errorf("outputs: %d", len(h.Outputs))
	}
	for _, o := range h.Outputs {
		if len(o.Services) != 1 {
			t.Errorf("output %s owners %v", o.Entity.Label, o.Services)
		}
		if o.Entity.EntityID == "lt" && o.Services[0] != "svc-gw" {
			t.Errorf("the loop-through output belongs to the gateway: %v", o.Services)
		}
	}
	// Every output is listed in exactly one lane, every block once.
	seen := map[string]int{}
	for _, l := range h.Lanes {
		for _, o := range l.Outputs {
			seen[o]++
		}
	}
	for _, o := range h.Outputs {
		if seen[o.Entity.EntityID] != 1 {
			t.Errorf("output %s is in %d lanes", o.Entity.EntityID, seen[o.Entity.EntityID])
		}
	}
	ids := map[string]bool{}
	for _, b := range h.Blocks {
		if ids[b.ID] {
			t.Errorf("block %s twice", b.ID)
		}
		ids[b.ID] = true
	}
	if len(g.Stages[0].Hops[0].Services) != 2 {
		t.Errorf("the card belongs to both services: %v", h.Services)
	}
	// The inputs of the merge are untouched.
	if hashOf(t, gw) != gwHash || hashOf(t, dec) != decHash {
		t.Error("Union changed a service's own graph")
	}
	for _, st := range dec.Stages {
		for _, hp := range st.Hops {
			if hp.Services != nil {
				t.Error("a stored graph must not carry services")
			}
		}
	}
}

func TestUnionKeepsHealthOfEachService(t *testing.T) {
	a := newFixture()
	a.device("v-m", "MEG Gridcast")
	labGateway(a, "v-m", "src", "lt")
	a.alarm("lt", "loss", "critical")
	b := newFixture()
	b.device("v-m", "MEG Gridcast")
	labDecoder(b, "v-m", "src")
	gw, dec := Build(a.in), Build(b.in)
	if mustHop(t, dec).Health != HealthOK {
		t.Fatalf("the decoder service is healthy on its own: %s", mustHop(t, dec).Health)
	}
	g, _ := Union(partsOf(gw, dec))
	h := mustHop(t, g)
	for _, o := range h.Outputs {
		want := HealthOK
		if o.Entity.EntityID == "lt" {
			want = HealthAlarm
		}
		if o.Health != want {
			t.Errorf("output %s is %s, want %s", o.Entity.Label, o.Health, want)
		}
		if o.AffectedBy != "" {
			t.Errorf("no cross-service root cause expected: %+v", o)
		}
	}
	for _, l := range h.Lanes {
		for _, bl := range h.Blocks {
			if bl.Lane == l.ID && bl.Health != HealthOK {
				t.Errorf("block %s of %s must stay OK", bl.ID, l.ID)
			}
		}
	}
	// A card says the worst on it, and the decoder service's own graph still says OK.
	if h.Health != HealthAlarm {
		t.Errorf("card health: %s", h.Health)
	}
	if mustHop(t, dec).Health != HealthOK {
		t.Error("the decoder service's graph must not change")
	}
}

func TestUnionAlarmOnSharedInputShowsOnBoth(t *testing.T) {
	a := newFixture()
	a.device("v-m", "MEG Gridcast")
	labGateway(a, "v-m", "src", "lt")
	a.alarm("src", "loss", "critical")
	b := newFixture()
	b.device("v-m", "MEG Gridcast")
	labDecoder(b, "v-m", "src")
	b.alarm("src", "loss", "critical")
	g, _ := Union(partsOf(Build(a.in), Build(b.in)))
	h := mustHop(t, g)
	if h.Inputs[0].Health != HealthAlarm || !h.Inputs[0].RootCause {
		t.Errorf("the shared input is the root cause: %+v", h.Inputs[0])
	}
	if h.Inputs[0].AlarmCount != 1 {
		t.Errorf("one alarm on one entity is counted once, got %d", h.Inputs[0].AlarmCount)
	}
}

func TestUnionLeavesOutWhatSharesNothing(t *testing.T) {
	gw, dec := halcyonPair(t)
	o := newFixture()
	o.device("v-o", "Other")
	o.gateway("v-o", "z", "UDP", "233.1.1.1:5", "UDP", "233.2.2.2:5")
	_, skipped := Union([]sharedPart{{ID: "svc-dec", Graph: dec}, {ID: "svc-gw", Graph: gw}, {ID: "svc-z", Graph: Build(o.in)}})
	if len(skipped) != 1 || skipped[0].ID != "svc-z" {
		t.Fatalf("skipped: %+v", skipped)
	}
}

func TestUnionRefusesSharedEntityOnAnotherDevice(t *testing.T) {
	gw, dec := halcyonPair(t)
	b := newFixture()
	b.device("v-other", "Other")
	labGateway(b, "v-other", "src", "lt2") // same entity id, claimed on another device
	_, skipped := Union([]sharedPart{{ID: "svc-dec", Graph: dec}, {ID: "svc-gw2", Graph: Build(b.in)}})
	if len(skipped) != 1 {
		t.Fatalf("skipped: %+v", skipped)
	}
	_ = gw
}

func TestUnionKeepsClashingPassThroughLanesApart(t *testing.T) {
	// Two gateways on one source: one converts HTTP to UDP, the other to SRT. Both have a pass-through lane with a
	// protocol-conversion block of the same ID but not the same meaning.
	a := newFixture()
	a.device("v-m", "MEG Gridcast")
	labGateway(a, "v-m", "src", "lt")
	b := newFixture()
	b.device("v-m", "MEG Gridcast")
	labGateway(b, "v-m", "src", "lt-srt")
	for i := range b.in.Members {
		if b.in.Members[i].ID == "lt-srt" {
			b.in.Members[i].Protocol = "SRT"
		}
	}
	ga, gb := Build(a.in), Build(b.in)
	g, skipped := Union([]sharedPart{{ID: "a", Graph: ga}, {ID: "b", Graph: gb}})
	if len(skipped) != 0 {
		t.Fatal(skipped)
	}
	h := mustHop(t, g)
	if len(h.Lanes) != 2 {
		t.Fatalf("different conversions must stay two lanes: %+v", h.Lanes)
	}
	lanes, blocks, edges := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, l := range h.Lanes {
		if lanes[l.ID] {
			t.Errorf("lane id %s twice", l.ID)
		}
		lanes[l.ID] = true
		if len(l.Services) != 1 {
			t.Errorf("lane %s owners %v", l.ID, l.Services)
		}
		for _, id := range l.Blocks {
			if blocks[id] {
				t.Errorf("block %s is in two lanes", id)
			}
			blocks[id] = true
		}
	}
	for _, e := range g.Edges {
		if edges[e.ID] {
			t.Errorf("edge %s twice", e.ID)
		}
		edges[e.ID] = true
		if e.Lane != "" && !lanes[e.Lane] {
			t.Errorf("edge %s names the unknown lane %s", e.ID, e.Lane)
		}
		for _, id := range []string{e.FromEntity, e.ToEntity} {
			if len(id) > 4 && id[:4] == "blk:" && !blocks[id] {
				t.Errorf("edge %s points at the unknown block %s", e.ID, id)
			}
		}
	}
	for _, o := range h.Outputs {
		if o.Origin == nil || !lanes[o.Origin.Lane] {
			t.Errorf("output %s names a lane that is not there: %+v", o.Entity.Label, o.Origin)
		}
	}
	if len(h.Blocks) != 4 {
		t.Errorf("each service keeps its two blocks: %d", len(h.Blocks))
	}
}

func TestUnionMergesEqualPassThroughLanes(t *testing.T) {
	a := newFixture()
	a.device("v-m", "MEG Gridcast")
	labGateway(a, "v-m", "src", "lt")
	b := newFixture()
	b.device("v-m", "MEG Gridcast")
	labGateway(b, "v-m", "src", "lt2")
	g, skipped := Union([]sharedPart{{ID: "a", Graph: Build(a.in)}, {ID: "b", Graph: Build(b.in)}})
	if len(skipped) != 0 {
		t.Fatal(skipped)
	}
	h := mustHop(t, g)
	if len(h.Lanes) != 1 || len(h.Lanes[0].Outputs) != 2 || len(h.Lanes[0].Services) != 2 {
		t.Fatalf("one pass-through lane for both outputs: %+v", h.Lanes)
	}
	if h.Lanes[0].Summary != "2 outputs · protocol conversion" {
		t.Errorf("summary: %q", h.Lanes[0].Summary)
	}
	// The second output hangs on the same conversion block as the first, and the shared edge is one edge.
	into, shared := map[string]string{}, 0
	for _, e := range g.Edges {
		into[e.ToEntity] = e.FromEntity
		if e.FromEntity == "src" && len(e.Services) == 2 {
			shared++
		}
	}
	if into["lt"] == "" || into["lt"] != into["lt2"] || shared != 1 {
		t.Errorf("edges: %+v", g.Edges)
	}
}

func TestUnionAloneIsTheService(t *testing.T) {
	_, dec := halcyonPair(t)
	g, skipped := Union([]sharedPart{{ID: "svc-dec", Graph: dec}})
	if len(skipped) != 0 {
		t.Fatal(skipped)
	}
	if Branches(g) != 3 {
		t.Errorf("branches: %d", Branches(g))
	}
	// Apart from the owners, the graph is the service's own.
	strip := func(g Graph) []byte {
		g = clone(g)
		for si := range g.Stages {
			for hi := range g.Stages[si].Hops {
				h := &g.Stages[si].Hops[hi]
				h.Services = nil
				for i := range h.Inputs {
					h.Inputs[i].Services = nil
				}
				for i := range h.Outputs {
					h.Outputs[i].Services = nil
				}
				for i := range h.Blocks {
					h.Blocks[i].Services = nil
				}
				for i := range h.Lanes {
					h.Lanes[i].Services = nil
				}
			}
		}
		for i := range g.Edges {
			g.Edges[i].Services = nil
		}
		b, _ := json.Marshal(g)
		return b
	}
	if string(strip(g)) != string(strip(dec)) {
		t.Errorf("a service alone must draw as itself\n%s\n%s", strip(g), strip(dec))
	}
}

func TestUnionIsDeterministic(t *testing.T) {
	gw, dec := halcyonPair(t)
	a, _ := Union(partsOf(gw, dec))
	b, _ := Union(partsOf(gw, dec))
	if hashOf(t, a) != hashOf(t, b) {
		t.Error("the same graphs must give the same union")
	}
}

func TestCapMembers(t *testing.T) {
	// The list arrives worst first (members sorts it): the alarming service is first and survives the cap.
	var all []SharedService
	for i := 0; i < 12; i++ {
		h := HealthOK
		if i == 0 {
			h = HealthAlarm
		}
		all = append(all, SharedService{ID: "id" + strconv.Itoa(100+i), Name: "svc " + strconv.Itoa(100+i), Health: h})
	}
	kept, omitted := capMembers(all, MaxSharedServices)
	if len(kept) != MaxSharedServices || omitted != 12-MaxSharedServices {
		t.Fatalf("kept %d omitted %d", len(kept), omitted)
	}
	if kept[0].Health != HealthAlarm {
		t.Error("the alarming service must survive the cap")
	}
	if k, o := capMembers(all[:3], MaxSharedServices); len(k) != 3 || o != 0 {
		t.Errorf("under the cap nothing is omitted: %d %d", len(k), o)
	}
}

func TestUnionStageShift(t *testing.T) {
	// The other service's path has an upstream hop, so the shared source is on its stage 2.
	gw, dec := halcyonPair(t)
	shifted := clone(gw)
	shifted.Stages[0].Index = 2
	shifted.Stages = append([]Stage{{Index: 1, Redundancy: RedNone, Hops: []Hop{{
		VDCM: VDCMRef{ID: "v-up", Name: "Upstream", Reachable: true}, Leg: LegMain, Active: true, Health: HealthOK,
		Inputs: []Node{}, Blocks: []Block{}, Outputs: []Node{{Entity: EntityRef{EntityID: "up-out", VDCMID: "v-up", Kind: "output_ts", Label: "OUT x"}, Health: HealthOK, Role: RoleMain, Active: true}},
	}}}}, shifted.Stages...)
	g, skipped := Union([]sharedPart{{ID: "svc-dec", Graph: dec}, {ID: "svc-gw", Graph: shifted}})
	if len(skipped) != 0 {
		t.Fatal(skipped)
	}
	// The viewed service keeps its stage; the upstream hop of the sibling goes before it (renumbered from 1).
	if len(g.Stages) != 2 || g.Stages[0].Hops[0].VDCM.ID != "v-up" || g.Stages[1].Hops[0].VDCM.ID != "v-m" {
		t.Fatalf("stages: %+v", g.Stages)
	}
	for i, st := range g.Stages {
		if st.Index != i+1 {
			t.Errorf("stage %d is numbered %d", i, st.Index)
		}
	}
}

// The whole-input path of the lab case, as the API sends it. The web tests read this file, so a change to the shape
// shows up there (run with -update to accept).
func TestGoldenSharedPath(t *testing.T) {
	gw, dec := halcyonPair(t)
	g, skipped := Union(partsOf(gw, dec))
	if len(skipped) != 0 {
		t.Fatal(skipped)
	}
	sh := Shared{
		ServiceID: "svc-dec", Version: 7, ComputedAt: time.Date(2026, 11, 5, 21, 3, 0, 0, time.UTC), Graph: g,
		Label: "Halcyon Channel", Branches: Branches(g), Skipped: []SharedSkipped{},
		Services: []SharedService{
			{ID: "svc-dec", Name: "Halcyon Channel", Functions: []string{"decode", "protocol_conversion"}, Health: HealthOK},
			{ID: "svc-gw", Name: "Halcyon Channel", Functions: []string{"passthrough", "protocol_conversion"}, Health: HealthOK},
		},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(sh); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join("testdata", "shared_halcyon.golden.json")
	if *update {
		if err := os.WriteFile(file, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/path -update)", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Errorf("the whole-input path differs from %s (run with -update to accept)\n%s", file, buf.Bytes())
	}
}

package path

import (
	"bytes"
	"os"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
)

// an internal note that is not part of this repository. The lab service "Eunet" with the ids and the stored links of the lab (path version 7):
// two gateways play the same TS file to 233.34.1.7:50000 (the transcoder names the sender of vDCM-Source-01), and four transcoders are
// chained behind it, one multicast group per hop, port 50000 on every hop, pass-through everywhere:
//
//	vDCM-Source-01 -> xCoder-03 -> xCoder-02 -> xCoder-04 -> xCoder-05      (Source plays the same group to nobody)
//
// The correlation engine of the lab image also stored two links it must never make: an output of xCoder-04 into the TS file input of each
// gateway, by the channel ID "Eunet" alone (bogus). They close a loop through vDCM-Source-01 and hang xCoder-04's alarm banner on a
// gateway that is upstream of it.

type eunet struct {
	f                                                           *fixture
	s01, src, x03, x02, x04, x05                                gw
	dS01, dSrc, d03, d02, d04, d05                              string
	bogusToS01, bogusToSrc, l03to02, l02to04, l04to05, lS01to03 string
}

// labGateway is f.gateway with the ids of the lab's entities (the first eight characters of each id): the stage numbers of a path with a
// loop depend on the order of the ids, so the replay of the lab needs the lab's order. ids are source, input service, output service, output TS.
func (f *fixture) labGateway(dev string, ids [4]string, inProto, inAddr, outProto, outAddr string) gw {
	g := gw{src: ids[0], in: ids[1], svc: ids[2], ts: ids[3]}
	blocks := []string{"passthrough"}
	if inProto != outProto {
		blocks = append(blocks, "protocol_conversion")
	}
	f.member(Member{ID: g.src, VDCMID: dev, Kind: vdcm.KindSource, NativeID: g.src, Protocol: inProto, Role: "source", Attrs: map[string]any{"metricTS": inAddr}})
	f.member(Member{ID: g.in, VDCMID: dev, Kind: vdcm.KindInputService, NativeID: g.in, Name: "Eunet", Role: "input"})
	f.member(Member{ID: g.svc, VDCMID: dev, Kind: vdcm.KindOutputService, NativeID: g.svc, Name: "Eunet", Role: "output", Attrs: map[string]any{"blocks": blocks}})
	f.member(Member{ID: g.ts, VDCMID: dev, Kind: vdcm.KindOutputTS, NativeID: g.ts, Protocol: outProto, Role: "output_ts", Attrs: map[string]any{"metricTS": outAddr}})
	f.edge(g.src, g.in, vdcm.EdgeContains, nil)
	f.edge(g.in, g.svc, vdcm.EdgeRoutes, nil)
	f.edge(g.ts, g.svc, vdcm.EdgeContains, nil)
	return g
}

// eunetInput builds the service. bogus builds what the lab's engine stored: the two label links, and the gateway "Source" merged into the
// service by them (the fixed engine keeps it out: it plays the group to nobody). alarms puts the lab's alarms on it.
func eunetInput(bogus, alarms bool) (Input, eunet) {
	f := newFixture()
	e := eunet{f: f, dS01: "eaee71f0-f3bb-442a-8d8d-fc602eac1a20", dSrc: "52380700-96c5-42b7-8884-2c189084316d", d03: "f8586a8b-dae4-45ab-96b0-d59931e8babf",
		d02: "ba0bb3aa-90a6-4ba5-8bb6-24cbdcad12ce", d04: "98597b6d-d37b-414a-b6a5-53062ec6ddd0", d05: "69191c67-8d01-46c7-b015-403d21e7c856"}
	f.device(e.dS01, "vDCM-Source-01")
	if bogus { // the old engine merged the gateway that plays to nobody into the service; the fixed one does not
		f.device(e.dSrc, "Source")
	}
	f.device(e.d03, "CX vDCM-xCoder-03")
	f.device(e.d02, "CX vDCM-xCoder-02")
	f.device(e.d04, "CX vDCM-xCoder-04")
	f.device(e.d05, "CX vDCM-xCoder-05")
	e.s01 = f.labGateway(e.dS01, [4]string{"7103398d", "aa102af7", "a23b8b26", "7febfad0"}, "TSFILE", ":25030", "UDP", "233.34.1.7:50000")
	if bogus {
		e.src = f.labGateway(e.dSrc, [4]string{"fd5fc007", "f3ab0f78", "fc568d7b", "0b5f1c1c"}, "TSFILE", ":25040", "UDP", "233.34.1.7:50000")
	}
	e.x03 = f.labGateway(e.d03, [4]string{"53687d1a", "2a49e2b0", "c14bb1ca", "1458817d"}, "UDP", "233.34.1.7:50000", "UDP", "232.100.1.1:50000")
	e.x02 = f.labGateway(e.d02, [4]string{"b5812953", "94fae305", "083cd0d6", "1f9923a4"}, "UDP", "232.100.1.1:50000", "UDP", "232.100.1.2:50000")
	e.x04 = f.labGateway(e.d04, [4]string{"0dd6c7d3", "69fa6f2b", "aba24a84", "1503d4e7"}, "UDP", "232.100.1.2:50000", "UDP", "232.100.1.3:50000")
	e.x05 = f.labGateway(e.d05, [4]string{"3642858a", "aacfe32d", "8a593c7d", "7088717a"}, "UDP", "232.100.1.3:50000", "UDP", "232.100.1.4:50000")
	for _, id := range []string{e.s01.src, e.src.src} { // the lab's file inputs carry the raw input type
		if id != "" {
			f.attrs(id, map[string]any{"inputType": "TSFILE"})
		}
	}
	e.lS01to03, e.l03to02, e.l02to04, e.l04to05 = "l-s01-03", "l-03-02", "l-02-04", "l-04-05"
	f.link(e.lS01to03, e.s01.ts, e.x03.src, "auto", "udp:233.34.1.7:50000", false)
	f.link(e.l03to02, e.x03.ts, e.x02.src, "auto", "udp:232.100.1.1:50000", false)
	f.link(e.l02to04, e.x02.ts, e.x04.src, "auto", "udp:232.100.1.2:50000", false)
	f.link(e.l04to05, e.x04.ts, e.x05.src, "auto", "udp:232.100.1.3:50000", false)
	if bogus {
		e.bogusToS01, e.bogusToSrc = "l-04-s01", "l-04-src"
		f.in.Links = append(f.in.Links,
			Link{ID: e.bogusToS01, From: e.x04.ts, To: e.s01.src, Status: "auto", Confidence: 0.98, Key: "eunet", Label: true},
			Link{ID: e.bogusToSrc, From: e.x04.ts, To: e.src.src, Status: "auto", Confidence: 0.98, Key: "eunet", Label: true})
	}
	if alarms { // the lab: no signal on xCoder-02's input and output, xCoder-04's input and output, xCoder-05's input and output
		for _, id := range []string{e.x02.src, e.x02.ts, e.x04.src, e.x04.ts, e.x05.src, e.x05.ts} {
			f.alarm(id, "loss", "major")
		}
	}
	f.in.Functions = []string{"passthrough", "protocol_conversion"}
	return f.in, e
}

func stageOrder(g Graph) []string {
	var out []string
	for _, st := range g.Stages {
		var names []string
		for _, h := range st.Hops {
			names = append(names, h.VDCM.Name)
		}
		sort.Strings(names)
		out = append(out, strings.Join(names, "+"))
	}
	return out
}

func crossEdges(g Graph) []Edge {
	var out []Edge
	for _, e := range g.Edges {
		if strings.HasPrefix(e.ID, "x:") {
			out = append(out, e)
		}
	}
	return out
}

// stageOfEntity maps an entity id to the stage index of the hop that holds it.
func stageOfEntity(g Graph) map[string]int {
	m := map[string]int{}
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, n := range append(append([]Node(nil), h.Inputs...), h.Outputs...) {
				m[n.Entity.EntityID] = st.Index
			}
		}
	}
	return m
}

// Every link between devices runs from a stage to the next one and none ends upstream of its sender: the picture the Flow view can draw.
func assertDrawable(t *testing.T, g Graph) {
	t.Helper()
	at := stageOfEntity(g)
	for _, e := range crossEdges(g) {
		if at[e.ToEntity] != at[e.FromEntity]+1 {
			t.Errorf("link %s -> %s runs from stage %d to stage %d: the Flow view cannot draw it", e.FromEntity, e.ToEntity, at[e.FromEntity], at[e.ToEntity])
		}
	}
}

// What the lab's engine stored, drawn as it is: with the lab's ids the unchecked build gives the very picture of path version 7 of the service (stage 1:
// xCoder-02, xCoder-05, Source, vDCM-Source-01; stage 2: xCoder-03, xCoder-04), in which only two of the six links run from a stage to the next:
// xCoder-02 -> xCoder-04 and vDCM-Source-01 -> xCoder-03.
func TestEunetStoredLinksOfTheOldEngineScrambleTheUncheckedBuild(t *testing.T) {
	in, e := eunetInput(true, true)
	g := Build(in)
	want := []string{"CX vDCM-xCoder-02+CX vDCM-xCoder-05+Source+vDCM-Source-01", "CX vDCM-xCoder-03+CX vDCM-xCoder-04"}
	if got := stageOrder(g); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("stages %v, want the lab's picture %v", got, want)
	}
	at := stageOfEntity(g)
	var backwards int
	for _, x := range crossEdges(g) {
		if at[x.ToEntity] <= at[x.FromEntity] {
			backwards++
		}
	}
	if backwards != 4 {
		t.Errorf("%d of the 6 links run to the same or an earlier stage, want 4 (the drawn ones are %s -> %s and %s -> %s)", backwards, e.x02.ts, e.x04.src, e.s01.ts, e.x03.src)
	}
}

// The path check is the second wall: stored links that a TS file input cannot have, or that close a loop through a label, are left out of
// the drawing and reported, whatever engine wrote them.
func TestEunetPathCheckDrawsTheChainFromTheStoredLinks(t *testing.T) {
	in, e := eunetInput(true, true)
	g := BuildChecked(in)
	want := []string{"Source+vDCM-Source-01", "CX vDCM-xCoder-03", "CX vDCM-xCoder-02", "CX vDCM-xCoder-04", "CX vDCM-xCoder-05"}
	if got := stageOrder(g); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("stages %v, want %v", got, want)
	}
	assertDrawable(t, g)
	xs := crossEdges(g)
	if len(xs) != 4 {
		t.Fatalf("%d links between devices, want the 4 of the chain: %+v", len(xs), xs)
	}
	for _, x := range xs {
		if x.FromEntity == e.x04.ts && x.ToEntity != e.x05.src {
			t.Errorf("an output of xCoder-04 feeds %s", x.ToEntity)
		}
	}
	codes := map[string]int{}
	for _, d := range g.Diagnostics {
		codes[d.Code]++
	}
	if codes[DiagLinkIntoOrigin] != 2 || codes[DiagLinkLabelLoop] != 0 {
		// vDCM-Source-01's file input is both a file input and on the loop: it is reported once, as what it is
		t.Errorf("diagnostics %+v", g.Diagnostics)
	}
}

// The links the fixed engine stores: the same chain, nothing else to drop, no diagnostic, and the byte-for-byte graph of the unchecked build.
func TestEunetChainFromTheFixedEngine(t *testing.T) {
	in, e := eunetInput(false, true)
	g := BuildChecked(in)
	want := []string{"vDCM-Source-01", "CX vDCM-xCoder-03", "CX vDCM-xCoder-02", "CX vDCM-xCoder-04", "CX vDCM-xCoder-05"}
	if got := stageOrder(g); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("stages %v, want %v", got, want)
	}
	if len(g.Diagnostics) != 0 {
		t.Fatalf("diagnostics %+v", g.Diagnostics)
	}
	assertDrawable(t, g)
	xs := crossEdges(g)
	if len(xs) != 4 {
		t.Fatalf("%d links, want 4", len(xs))
	}
	if string(encode(t, g)) != string(encode(t, Build(in))) {
		t.Error("the check changed a clean picture")
	}

	// Banners come from the real upstream only. The loss on xCoder-02's input is its own root cause (the link from xCoder-03, which is OK,
	// carries ALARM because its far end does), xCoder-04's input is affected by it, xCoder-04's output is a root cause of its own, and
	// nothing of the gateway or of xCoder-03 is touched by any alarm.
	nodes := map[string]Node{}
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, n := range append(append([]Node(nil), h.Inputs...), h.Outputs...) {
				nodes[n.Entity.EntityID] = n
			}
			if (h.VDCM.ID == e.dS01 || h.VDCM.ID == e.d03) && h.Health != HealthOK {
				t.Errorf("%s is %s, want OK", h.VDCM.Name, h.Health)
			}
		}
	}
	for _, id := range []string{e.s01.src, e.s01.ts, e.x03.src, e.x03.ts} {
		if n := nodes[id]; n.Health != HealthOK || n.AffectedBy != "" || n.RootCause {
			t.Errorf("%s: health %s rootCause %v affectedBy %q, want a clean OK node", id, n.Health, n.RootCause, n.AffectedBy)
		}
	}
	if n := nodes[e.x02.src]; !n.RootCause {
		t.Errorf("xCoder-02's input must be a root cause: %+v", n)
	}
	if n := nodes[e.x04.src]; n.AffectedBy == "" || n.Health != HealthAlarm {
		t.Errorf("xCoder-04's input is affected by an upstream root cause: %+v", n)
	}
	// Every alarmed link names its real sender: the sender of an edge is the output of the upstream device, in the stage before.
	at := stageOfEntity(g)
	for _, x := range xs {
		if at[x.FromEntity] != at[x.ToEntity]-1 {
			t.Errorf("link %s -> %s does not come from the stage before", x.FromEntity, x.ToEntity)
		}
	}
	_ = vdcm.KindSource
}

// A loop that only labels close is cut in the drawing, whatever the origin of the chain is: here a chain fed from outside the monitor, its
// last hop fed back into the head by a channel ID.
func TestPathCheckCutsALabelLoopOfANetworkOrigin(t *testing.T) {
	f := newFixture()
	for _, d := range []string{"a", "b", "c"} {
		f.device("v-"+d, "dev "+d)
	}
	a := f.gateway("v-a", "a", "UDP", "233.1.1.1:50000", "UDP", "233.2.2.2:50000")
	b := f.gateway("v-b", "b", "UDP", "233.2.2.2:50000", "UDP", "233.3.3.3:50000")
	c := f.gateway("v-c", "c", "UDP", "233.3.3.3:50000", "UDP", "233.4.4.4:50000")
	f.link("l-ab", a.ts, b.src, "auto", "udp:233.2.2.2:50000", false)
	f.link("l-bc", b.ts, c.src, "auto", "udp:233.3.3.3:50000", false)
	f.in.Links = append(f.in.Links, Link{ID: "l-ca", From: c.ts, To: a.src, Status: "auto", Confidence: 0.98, Key: "news", Label: true})
	g := BuildChecked(f.in)
	if got := stageOrder(g); len(got) != 3 || got[0] != "dev a" || got[2] != "dev c" {
		t.Fatalf("stages %v", got)
	}
	assertDrawable(t, g)
	if len(crossEdges(g)) != 2 {
		t.Fatalf("links drawn: %+v", crossEdges(g))
	}
	if len(g.Diagnostics) != 1 || g.Diagnostics[0].Code != DiagLinkLabelLoop || len(g.Diagnostics[0].Devices) != 3 {
		t.Fatalf("diagnostics %+v", g.Diagnostics)
	}
}

// A pinned label link is a statement of the operator: drawn, and the loop it closes is reported (stage numbers of a loop mean nothing).
func TestPathCheckKeepsAPinnedLinkAndReportsTheLoop(t *testing.T) {
	f := newFixture()
	for _, d := range []string{"a", "b", "c"} {
		f.device("v-"+d, "dev "+d)
	}
	a := f.gateway("v-a", "a", "UDP", "233.1.1.1:50000", "UDP", "233.2.2.2:50000")
	b := f.gateway("v-b", "b", "UDP", "233.2.2.2:50000", "UDP", "233.3.3.3:50000")
	c := f.gateway("v-c", "c", "UDP", "233.3.3.3:50000", "UDP", "233.4.4.4:50000")
	f.link("l-ab", a.ts, b.src, "auto", "udp:233.2.2.2:50000", false)
	f.link("l-bc", b.ts, c.src, "auto", "udp:233.3.3.3:50000", false)
	f.in.Links = append(f.in.Links, Link{ID: "l-ca", From: c.ts, To: a.src, Status: "pinned", Confidence: 0.98, Key: "news", Label: true})
	g := BuildChecked(f.in)
	if len(crossEdges(g)) != 3 {
		t.Fatalf("the pinned link must be drawn: %+v", crossEdges(g))
	}
	if len(g.Diagnostics) != 1 || g.Diagnostics[0].Code != DiagLinkCycle || len(g.Diagnostics[0].Devices) != 3 {
		t.Fatalf("diagnostics %+v", g.Diagnostics)
	}
}

// A loop of wires is a configuration that the check cannot cut: it is drawn as the stored links say and reported.
func TestPathCheckReportsAWireLoopOfThreeDevices(t *testing.T) {
	f := newFixture()
	for _, d := range []string{"a", "b", "c"} {
		f.device("v-"+d, "dev "+d)
	}
	a := f.gateway("v-a", "a", "UDP", "233.4.4.4:50000", "UDP", "233.2.2.2:50000")
	b := f.gateway("v-b", "b", "UDP", "233.2.2.2:50000", "UDP", "233.3.3.3:50000")
	c := f.gateway("v-c", "c", "UDP", "233.3.3.3:50000", "UDP", "233.4.4.4:50000")
	f.link("l-ab", a.ts, b.src, "auto", "udp:233.2.2.2:50000", false)
	f.link("l-bc", b.ts, c.src, "auto", "udp:233.3.3.3:50000", false)
	f.link("l-ca", c.ts, a.src, "auto", "udp:233.4.4.4:50000", false)
	g := BuildChecked(f.in)
	if len(crossEdges(g)) != 3 {
		t.Fatalf("wires are never cut: %+v", crossEdges(g))
	}
	if len(g.Diagnostics) != 1 || g.Diagnostics[0].Code != DiagLinkCycle || len(g.Diagnostics[0].Devices) != 3 {
		t.Fatalf("diagnostics %+v", g.Diagnostics)
	}
}

// Two devices linked both ways keep the message and the shape they had.
func TestPathCheckTwoDeviceCycleIsReportedAsBefore(t *testing.T) {
	f := newFixture()
	f.device("v-a", "dev a")
	f.device("v-b", "dev b")
	a := f.gateway("v-a", "a", "UDP", "233.2.2.2:50000", "UDP", "233.1.1.1:50000")
	b := f.gateway("v-b", "b", "UDP", "233.1.1.1:50000", "UDP", "233.2.2.2:50000")
	f.link("l-ab", a.ts, b.src, "auto", "udp:233.1.1.1:50000", false)
	f.link("l-ba", b.ts, a.src, "auto", "udp:233.2.2.2:50000", false)
	g := BuildChecked(f.in)
	if len(g.Diagnostics) != 1 || g.Diagnostics[0].Code != DiagLinkCycle || !strings.Contains(g.Diagnostics[0].Detail, "both ways") {
		t.Fatalf("diagnostics %+v", g.Diagnostics)
	}
}

// A pinned link into a file input is kept: a pin is a statement.
func TestPathCheckKeepsAPinnedLinkIntoAFileInput(t *testing.T) {
	in, e := eunetInput(true, false)
	for i := range in.Links { // the old engine's two label links are the operator's pins here
		if in.Links[i].Label {
			in.Links[i].Status = "pinned"
		}
	}
	g := BuildChecked(in)
	found := false
	for _, x := range crossEdges(g) {
		if x.FromEntity == e.x04.ts && x.ToEntity == e.src.src {
			found = true
		}
	}
	if !found {
		t.Error("the pinned link is not drawn")
	}
	for _, d := range g.Diagnostics {
		if d.Code == DiagLinkIntoOrigin || d.Code == DiagLinkLabelLoop {
			t.Errorf("a pinned link is no finding: %+v", d)
		}
	}
}

// Every link of a graph that has no finding is untouched by the check: the unchecked and the checked graphs are byte-identical.
func TestPathCheckLeavesEveryOtherPictureByteIdentical(t *testing.T) {
	in, _ := eunetInput(false, true)
	if string(encode(t, BuildChecked(in))) != string(encode(t, Build(in))) {
		t.Fatal("differs")
	}
}

// The picture of the lab before the fix, as the old engine's links drew it (unchecked build): kept as a golden so that the web tests can draw it.
func TestGoldenEunetUncheckedScrambled(t *testing.T) {
	in, _ := eunetInput(true, true)
	got := encode(t, Build(in))
	file := "testdata/eunet_unchecked_scrambled.golden.json"
	if *update {
		if err := os.WriteFile(file, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/path -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("differs from %s (run with -update to accept)", file)
	}
}

// The lab runs the redundancy model "groups": the same pictures, built by BuildGroups under the check.
func TestEunetInTheGroupsModel(t *testing.T) {
	for _, bogus := range []bool{false, true} {
		want := []string{"vDCM-Source-01", "CX vDCM-xCoder-03", "CX vDCM-xCoder-02", "CX vDCM-xCoder-04", "CX vDCM-xCoder-05"}
		if bogus {
			want[0] = "Source+vDCM-Source-01"
		}
		in, _ := eunetInput(bogus, true)
		in.Model = appsettings.ModelGroups
		g, err := Checked(in, BuildGroups)
		if err != nil {
			t.Fatal(err)
		}
		if got := stageOrder(g); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("bogus=%v: stages %v, want %v", bogus, got, want)
		}
		assertDrawable(t, g)
		if len(crossEdges(g)) != 4 {
			t.Errorf("bogus=%v: %d links, want 4", bogus, len(crossEdges(g)))
		}
		if (len(g.Diagnostics) == 0) == bogus {
			t.Errorf("bogus=%v: diagnostics %+v", bogus, g.Diagnostics)
		}
	}
}

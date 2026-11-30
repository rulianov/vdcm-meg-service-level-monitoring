package path

import (
	"bytes"
	"encoding/json"
	"flag"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func encode(t *testing.T, g Graph) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(g); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGoldenPaths(t *testing.T) {
	for name, mk := range scenarios() {
		t.Run(name, func(t *testing.T) {
			got := encode(t, Build(mk()))
			file := filepath.Join("testdata", name+".golden.json")
			if *update {
				if err := os.MkdirAll("testdata", 0o755); err != nil {
					t.Fatal(err)
				}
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
				t.Errorf("%s differs from %s (run with -update to accept)\n%s", name, file, got)
			}
		})
	}
}

// shuffled returns the input with every slice in another order.
func shuffled(in Input, r *rand.Rand) Input {
	out := in
	out.Members = append([]Member(nil), in.Members...)
	out.Edges = append([]DeviceEdge(nil), in.Edges...)
	out.Links = append([]Link(nil), in.Links...)
	out.Outside = append([]Member(nil), in.Outside...)
	out.Devices = append([]Device(nil), in.Devices...)
	out.Groups = append([]Group(nil), in.Groups...)
	out.Alarms = append([]Alarm(nil), in.Alarms...)
	r.Shuffle(len(out.Members), func(i, j int) { out.Members[i], out.Members[j] = out.Members[j], out.Members[i] })
	r.Shuffle(len(out.Edges), func(i, j int) { out.Edges[i], out.Edges[j] = out.Edges[j], out.Edges[i] })
	r.Shuffle(len(out.Links), func(i, j int) { out.Links[i], out.Links[j] = out.Links[j], out.Links[i] })
	r.Shuffle(len(out.Devices), func(i, j int) { out.Devices[i], out.Devices[j] = out.Devices[j], out.Devices[i] })
	r.Shuffle(len(out.Alarms), func(i, j int) { out.Alarms[i], out.Alarms[j] = out.Alarms[j], out.Alarms[i] })
	return out
}

// Identical input, in any order, gives the identical graph and hash: the
// storage layer relies on it to write no new version.
func TestBuildIsDeterministic(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for name, mk := range scenarios() {
		want := Build(mk())
		wantHash, err := Hash(want)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 20; i++ {
			g := Build(shuffled(mk(), r))
			h, _ := Hash(g)
			if h != wantHash {
				t.Fatalf("%s: shuffle %d changed the hash\n%s\nvs\n%s", name, i, encode(t, want), encode(t, g))
			}
		}
	}
}

func TestHashChangesWithTheGraph(t *testing.T) {
	in := scenarioChain()
	h1, _ := Hash(Build(in))
	in.Alarms = in.Alarms[1:] // one alarm cleared
	h2, _ := Hash(Build(in))
	if h1 == h2 {
		t.Fatal("a cleared alarm must change the hash")
	}
	h3, _ := Hash(Build(in))
	if h2 != h3 {
		t.Fatal("same input, different hash")
	}
}

func hopsOf(g Graph) map[string]Hop {
	out := map[string]Hop{}
	for _, s := range g.Stages {
		for _, h := range s.Hops {
			out[h.VDCM.Name] = h
		}
	}
	return out
}

func edgeBy(t *testing.T, g Graph, id string) Edge {
	t.Helper()
	for _, e := range g.Edges {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("no edge %s", id)
	return Edge{}
}

func TestChainStagesAndRootCause(t *testing.T) {
	g := Build(scenarioChain())
	if len(g.Stages) != 3 {
		t.Fatalf("stages = %d, want 3", len(g.Stages))
	}
	for i, s := range g.Stages {
		if s.Index != i+1 || len(s.Hops) != 1 || s.Redundancy != RedNone {
			t.Errorf("stage %d: %+v", i, s)
		}
	}
	h := hopsOf(g)
	a, b, c := h["vDCM-A"], h["vDCM-B"], h["vDCM-C"]
	if !a.Inputs[0].RootCause || a.Inputs[0].AffectedBy != "" {
		t.Errorf("A input must be the root cause: %+v", a.Inputs[0])
	}
	if b.Inputs[0].RootCause || b.Inputs[0].AffectedBy != "a-src" {
		t.Errorf("B input is affected by a-src: %+v", b.Inputs[0])
	}
	if c.Inputs[0].AffectedBy != "a-src" || c.Outputs[0].AffectedBy != "a-src" {
		t.Errorf("C is affected by a-src: %+v %+v", c.Inputs[0], c.Outputs[0])
	}
	// An ETR 290 P1 alarm is a failing node but never a root of its own here.
	if c.Outputs[0].Health != HealthAlarm || c.Outputs[0].RootCause {
		t.Errorf("C output: %+v", c.Outputs[0])
	}
	if a.Health != HealthAlarm || c.Health != HealthAlarm {
		t.Errorf("hop health %s %s", a.Health, c.Health)
	}
	e := edgeBy(t, g, "x:a-ts>b-src")
	if e.LinkID != "l-ab" || e.Label != "233.31.1.11:50000" || e.Protocol != "UDP" || e.Health != HealthAlarm || !e.Active || e.Ambiguous {
		t.Errorf("edge a->b: %+v", e)
	}
	if got := len(g.Unresolved); got != 0 {
		t.Errorf("unresolved = %d", got)
	}
	// The gateway of C converts UDP to SRT.
	types := []string{}
	for _, bl := range c.Blocks {
		types = append(types, bl.Type)
	}
	if len(types) != 2 || types[0] != BlockPassthrough || types[1] != BlockProtoConv {
		t.Errorf("C blocks = %v", types)
	}
}

func TestPairLegsAndActivity(t *testing.T) {
	g := Build(scenarioPair())
	if len(g.Stages) != 2 {
		t.Fatalf("stages = %d", len(g.Stages))
	}
	s1 := g.Stages[0]
	if s1.Redundancy != RedPair || len(s1.Hops) != 2 || s1.HAGroup == nil || s1.HAGroup.Type != "pair" {
		t.Fatalf("stage 1: %+v", s1)
	}
	main, backup := s1.Hops[0], s1.Hops[1]
	if main.Leg != LegMain || main.Active || backup.Leg != LegBackup || !backup.Active {
		t.Errorf("legs: main %s/%v backup %s/%v", main.Leg, main.Active, backup.Leg, backup.Active)
	}
	if main.Inputs[0].Active || !backup.Inputs[0].Active {
		t.Error("input activity must follow the hop")
	}
	x := g.Stages[1].Hops[0]
	if len(x.Inputs) != 2 || x.Inputs[0].Role != RoleMain || x.Inputs[0].Active || x.Inputs[1].Role != RoleAlternate || !x.Inputs[1].Active {
		t.Errorf("x inputs: %+v", x.Inputs)
	}
	if e := edgeBy(t, g, "x:m-ts>x-srcA"); e.Active || e.Health != HealthAlarm {
		t.Errorf("main edge: %+v", e)
	}
	if e := edgeBy(t, g, "x:k-ts>x-srcB"); !e.Active || e.Health != HealthOK {
		t.Errorf("backup edge: %+v", e)
	}
	// The root is the main's input; the standby input of the transcoder is affected, the active path is not.
	if !main.Inputs[0].RootCause {
		t.Error("m-src must be the root cause")
	}
	if x.Inputs[0].AffectedBy != "m-src" {
		t.Errorf("x-srcA: %+v", x.Inputs[0])
	}
	for _, bl := range x.Blocks {
		if bl.Type == BlockABR && (bl.AffectedBy != "" || bl.RootCause) {
			t.Errorf("abr block is fed by the healthy backup and must not be marked: %+v", bl)
		}
		// A packager alarm is not in the loss family: failing, but no root cause.
		if bl.Type == BlockPackager && (bl.Health != HealthAlarm || bl.RootCause || bl.AffectedBy != "") {
			t.Errorf("packager block: %+v", bl)
		}
	}
}

func TestPoolTakeover(t *testing.T) {
	g := Build(scenarioPoolTakeover())
	s1 := g.Stages[0]
	if s1.Redundancy != RedPool || len(s1.Hops) != 2 || s1.HAGroup == nil {
		t.Fatalf("stage 1: %+v", s1)
	}
	m, b := s1.Hops[0], s1.Hops[1]
	if m.Leg != LegMain || m.Active || m.Health != HealthUnknown || m.VDCM.Reachable {
		t.Errorf("failed main: %+v", m)
	}
	if b.Leg != LegBackup || !b.Active || b.Health != HealthOK {
		t.Errorf("backup: %+v", b)
	}
	if e := edgeBy(t, g, "x:m-ts>d-src"); e.Active {
		t.Error("the failed main's link is inactive")
	}
	if e := edgeBy(t, g, "x:b-ts>d-src"); !e.Active {
		t.Error("the backup's link is active")
	}
}

func TestAmbiguousAndPartial(t *testing.T) {
	g := Build(scenarioAmbiguous())
	if e := edgeBy(t, g, "x:p-ts>x-srcA"); !e.Ambiguous || !e.Active {
		t.Errorf("provisional edge: %+v", e)
	}
	if len(g.Unresolved) != 1 || g.Unresolved[0].Reason != ReasonAmbiguous || len(g.Unresolved[0].Candidates) != 1 ||
		g.Unresolved[0].Candidates[0].VDCMName != "Gateway-Q" || g.Unresolved[0].Stage != 2 {
		t.Errorf("unresolved: %+v", g.Unresolved)
	}
	g = Build(scenarioPartial())
	if len(g.Edges) == 0 || len(g.Unresolved) != 1 || g.Unresolved[0].Reason != ReasonUnmatched || g.Unresolved[0].Entity != "x-srcA" ||
		g.Unresolved[0].Candidates[0].VDCMName != "Upstream-A" || g.Unresolved[0].Candidates[0].Label != "OUT 233.50.1.1:50000" {
		t.Errorf("unresolved: %+v", g.Unresolved)
	}
	for _, e := range g.Edges {
		if e.LinkID != "" {
			t.Errorf("a dangling link must not become an edge: %+v", e)
		}
	}
}

func TestSingleDeviceBlocksAndInputs(t *testing.T) {
	g := Build(scenarioSingle())
	if len(g.Stages) != 1 || len(g.Stages[0].Hops) != 1 {
		t.Fatalf("stages: %+v", g.Stages)
	}
	h := g.Stages[0].Hops[0]
	if len(h.Inputs) != 2 || h.Inputs[0].Role != RoleMain || !h.Inputs[0].Active || h.Inputs[1].Role != RoleAlternate || h.Inputs[1].Active {
		t.Errorf("inputs: %+v", h.Inputs)
	}
	if len(h.Outputs) != 2 || len(h.Blocks) != 2 || h.Blocks[0].Type != BlockABR || h.Blocks[1].Type != BlockPackager {
		t.Fatalf("hop: %+v", h)
	}
	if h.Blocks[0].Label != "ABR transcode ×2" || h.Blocks[1].Label != "Packager DASH + HLS" {
		t.Errorf("labels: %q %q", h.Blocks[0].Label, h.Blocks[1].Label)
	}
	if got := h.Outputs[1].Entity.Label; got != "OUT SRT listener :34003" && h.Outputs[0].Entity.Label != "OUT SRT listener :34003" {
		t.Errorf("srt label: %v", h.Outputs)
	}
}

func TestLoopThroughAndOutputOnly(t *testing.T) {
	h := Build(scenarioLoopThrough()).Stages[0].Hops[0]
	if len(h.Inputs) != 1 || len(h.Outputs) != 1 || len(h.Blocks) != 2 ||
		h.Blocks[0].Type != BlockPassthrough || h.Blocks[1].Type != BlockProtoConv {
		t.Errorf("loop-through hop: %+v", h)
	}
	g := Build(scenarioOutputOnly())
	if len(g.Stages) != 1 || len(g.Stages[0].Hops[0].Outputs) != 1 || len(g.Stages[0].Hops[0].Inputs) != 0 {
		t.Errorf("output-only: %+v", g)
	}
	if g := Build(Input{}); len(g.Stages) != 0 || g.Edges == nil || g.Unresolved == nil {
		t.Errorf("empty input: %+v", g)
	}
}

func TestLiveLiveRunsBothLegs(t *testing.T) {
	g := Build(scenarioLiveLive())
	hs := g.Stages[0].Hops
	if len(hs) != 2 || !hs[0].Active || !hs[1].Active || g.Stages[0].Redundancy != RedPair {
		t.Errorf("live-live: %+v", g.Stages[0])
	}
}

// Without any device claiming to be active, the main leg is assumed active.
func TestPairWithoutActivityInformation(t *testing.T) {
	in := scenarioPair()
	for i := range in.Devices {
		in.Devices[i].NodeActive = nil
	}
	hs := Build(in).Stages[0].Hops
	if !hs[0].Active || hs[1].Active {
		t.Errorf("main %v backup %v", hs[0].Active, hs[1].Active)
	}
}

func TestTSBackupAndFlag(t *testing.T) {
	f := newFixture()
	f.device("v", "Gw")
	g := f.gateway("v", "a", "UDP", "233.1.1.1:5", "UDP", "233.2.2.2:5")
	f.member(Member{ID: "a-bk", VDCMID: "v", Kind: vdcm.KindSource, NativeID: "a-bk", Protocol: "UDP", Role: "source", Attrs: map[string]any{"metricTS": "233.1.1.9:5"}})
	f.edge(g.src, "a-bk", vdcm.EdgeTSBackup, bptr(false))
	in := f.in
	h := Build(in).Stages[0].Hops[0]
	if len(h.Inputs) != 2 || h.Inputs[0].Entity.EntityID != "a-src" || !h.Inputs[0].Active || h.Inputs[1].Role != RoleBackup || h.Inputs[1].Active {
		t.Fatalf("main carrying: %+v", h.Inputs)
	}
	// The status gauge is fresher than the stored edge.
	in.Flags = map[string]map[string]float64{"a-src": {"Input_InBackup": 1}}
	h = Build(in).Stages[0].Hops[0]
	if h.Inputs[0].Active || !h.Inputs[1].Active {
		t.Errorf("backup carrying: %+v", h.Inputs)
	}
}

func TestRejectedAndLoopsTerminate(t *testing.T) {
	// Two devices feeding each other: stages must be finite and Build must return.
	f := newFixture()
	f.device("v-a", "A")
	f.device("v-b", "B")
	a := f.gateway("v-a", "a", "UDP", "233.1.1.1:5", "UDP", "233.2.2.2:5")
	b := f.gateway("v-b", "b", "UDP", "233.2.2.2:5", "UDP", "233.1.1.1:5")
	f.link("l1", a.ts, b.src, "auto", "udp:233.2.2.2:5", false)
	f.link("l2", b.ts, a.src, "auto", "udp:233.1.1.1:5", false)
	f.alarm(a.src, "loss", "critical")
	f.alarm(b.src, "loss", "critical")
	g := Build(f.in)
	if len(g.Stages) == 0 || len(g.Edges) == 0 {
		t.Fatal("loop gave no path")
	}
	// A rejected link is not drawn.
	f2 := newFixture()
	f2.device("v-a", "A")
	f2.device("v-b", "B")
	a2 := f2.gateway("v-a", "a", "UDP", "233.1.1.1:5", "UDP", "233.2.2.2:5")
	b2 := f2.gateway("v-b", "b", "UDP", "233.2.2.2:5", "UDP", "233.1.1.1:5")
	f2.link("l1", a2.ts, b2.src, "rejected", "udp:233.2.2.2:5", false)
	g2 := Build(f2.in)
	if len(g2.Stages) != 1 || len(g2.Stages[0].Hops) != 2 || len(g2.Unresolved) != 0 {
		t.Errorf("rejected link: %+v", g2.Stages)
	}
	for _, e := range g2.Edges {
		if e.LinkID != "" {
			t.Errorf("rejected link drawn: %+v", e)
		}
	}
}

// Where the alarm engine has rolled the alarms up, its roles win over the
// provisional rule (internal/incident, task M5-03): here it says that B's loss
// is a root of its own (it opened long after A's, outside the time window) and
// that C's losses are consequences of B's.
func TestAnItemIsNeverAffectedByItself(t *testing.T) {
	// A consequential alarm whose root entity is the item that carries it (the
	// lab's packager: "Origin Server Not Connected" is a consequence of a sibling
	// alarm on the same packager) is not "affected by upstream".
	in := scenarioChain()
	for i := range in.Alarms {
		a := &in.Alarms[i]
		if a.EntityID == "c-src" {
			a.Role, a.RootEntityID = "consequential", "c-src"
		}
	}
	c := hopsOf(Build(in))["vDCM-C"]
	if c.Inputs[0].AffectedBy == "c-src" {
		t.Errorf("C input is affected by itself: %+v", c.Inputs[0])
	}
}

// The root of a consequential alarm can be an entity that is not a member of this service (the lab's xCoder 01 / Source
// alarms root in another service): Build must not panic, the item is then affected by that foreign root.
func TestAConsequentialAlarmWhoseRootIsNotAMemberDoesNotPanic(t *testing.T) {
	in := scenarioChain()
	for i := range in.Alarms {
		a := &in.Alarms[i]
		if a.EntityID == "c-src" {
			a.Role, a.RootEntityID = "consequential", "not-in-this-service"
		}
	}
	c := hopsOf(Build(in))["vDCM-C"]
	if c.Inputs[0].AffectedBy != "not-in-this-service" {
		t.Errorf("C input should name the foreign root: %+v", c.Inputs[0])
	}
}

func TestRolledUpRolesOverrideTheProvisionalRule(t *testing.T) {
	in := scenarioChain()
	for i := range in.Alarms {
		a := &in.Alarms[i]
		switch a.EntityID {
		case "a-src":
			a.Role = "root"
		case "b-src":
			a.Role = "root"
		case "c-src", "c-svc":
			a.Role, a.RootEntityID = "consequential", "b-src"
		}
	}
	h := hopsOf(Build(in))
	a, b, c := h["vDCM-A"], h["vDCM-B"], h["vDCM-C"]
	if !a.Inputs[0].RootCause || !b.Inputs[0].RootCause || b.Inputs[0].AffectedBy != "" {
		t.Errorf("A and B are roots: %+v %+v", a.Inputs[0], b.Inputs[0])
	}
	if c.Inputs[0].RootCause || c.Inputs[0].AffectedBy != "b-src" || c.Outputs[0].AffectedBy != "b-src" {
		t.Errorf("C is affected by B, not A: %+v %+v", c.Inputs[0], c.Outputs[0])
	}
	// Without roles the provisional rule still applies (the goldens depend on it).
	plain := hopsOf(Build(scenarioChain()))
	if plain["vDCM-C"].Inputs[0].AffectedBy != "a-src" {
		t.Errorf("provisional rule changed: %+v", plain["vDCM-C"].Inputs[0])
	}
}

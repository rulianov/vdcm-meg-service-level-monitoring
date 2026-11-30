package path

import (
	"encoding/json"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// The lab case: Source sends FIESTA on 233.30.1.3 and Jackpot on 233.30.1.4; xCoder 01 takes FIESTA as the main input and
// the Jackpot stream as the TS backup input "x-srcB". FIESTA's own path stops at x-srcB; Jackpot's has the whole way
// (the Source gateway) and holds x-srcB as a receive-only input of xCoder 01.
const viaB = "x-srcB"

func fiestaFixture(mutate ...func(*fixture)) Input {
	f := newFixture()
	f.in.ServiceID = "svc-fiesta"
	f.device("v-s", "Source")
	f.device("v-x", "xCoder 01")
	g := f.gateway("v-s", "f", "SRT", ":25004", "UDP", "233.30.1.3:50000")
	x := f.gateway("v-x", "x", "UDP", "233.30.1.3:50000", "UDP", "235.1.1.1:50000")
	f.member(Member{ID: viaB, VDCMID: "v-x", Kind: vdcm.KindSource, NativeID: viaB, Protocol: "UDP", Role: "source",
		Attrs: map[string]any{"metricTS": "233.30.1.4:50000"}})
	f.edge(x.src, viaB, vdcm.EdgeTSBackup, bptr(false))
	f.link("l-f", g.ts, x.src, "auto", "udp:233.30.1.3:50000", false)
	for _, m := range mutate {
		m(f)
	}
	return f.in
}

// jackpotFixture is the backup service. upstream puts an encoder before the Source gateway (a chain of two stages).
func jackpotFixture(upstream bool, mutate ...func(*fixture)) Input {
	f := newFixture()
	f.in.ServiceID = "svc-jeo"
	f.device("v-s", "Source")
	f.device("v-x", "xCoder 01")
	j := f.gateway("v-s", "j", "SRT", ":25005", "UDP", "233.30.1.4:50000")
	f.gateway("v-s", "k", "SRT", ":25006", "UDP", "233.30.1.5:50000") // another output of Source, not on the way to xCoder
	f.member(Member{ID: viaB, VDCMID: "v-x", Kind: vdcm.KindSource, NativeID: viaB, Protocol: "UDP", Role: service.RoleReceiver,
		Attrs: map[string]any{"metricTS": "233.30.1.4:50000"}})
	f.member(Member{ID: "x-inB", VDCMID: "v-x", Kind: vdcm.KindInputService, NativeID: "x-inB", Name: "Jackpot", Role: service.RoleReceiver})
	f.edge(viaB, "x-inB", vdcm.EdgeContains, nil)
	f.link("l-j", j.ts, viaB, "auto", "udp:233.30.1.4:50000", false)
	if upstream {
		f.device("v-e", "Encoder")
		e := f.gateway("v-e", "e", "UDP", "233.30.0.1:50000", "UDP", "233.30.0.9:50000")
		f.link("l-e", e.ts, j.src, "auto", "udp:233.30.0.9:50000", false)
	}
	for _, m := range mutate {
		m(f)
	}
	return f.in
}

func chainOf(g Graph, active bool) backupChain {
	return backupChain{ID: "svc-jeo", Graph: g, Via: []string{viaB}, Active: active}
}

func mainPart(g Graph) []sharedPart { return []sharedPart{{ID: "svc-fiesta", Graph: g}} }

func ownedBy(services []string, id string) bool { return len(services) == 1 && services[0] == id }

func TestCutChainKeepsWhatLeadsToTheBackupInput(t *testing.T) {
	jeo := Build(jackpotFixture(false, func(f *fixture) { f.alarm("k-ts", "loss", "critical") }))
	before := hashOf(t, jeo)
	if len(jeo.Stages) != 2 || !jeo.Stages[1].ReceiveOnly {
		t.Fatalf("the backup service is the Source hop and a receive-only end: %+v", jeo.Stages)
	}
	if h := hopOf(t, jeo, 1, "Source"); h.Health != HealthAlarm || len(h.Lanes) != 2 {
		t.Fatalf("the Source hop carries the alarm of the other output: %+v", h)
	}
	cut, last, reason := cutChain(jeo, []string{viaB})
	if reason != "" || last != 1 {
		t.Fatalf("cut: last %d, reason %q", last, reason)
	}
	if len(cut.Stages) != 1 || cut.Stages[0].Index != 1 || cut.Stages[0].ReceiveOnly {
		t.Fatalf("the hop of the backup input is not part of the chain: %+v", cut.Stages)
	}
	h := mustHop(t, cut)
	if len(h.Inputs) != 1 || h.Inputs[0].Entity.EntityID != "j-src" || len(h.Outputs) != 1 || h.Outputs[0].Entity.EntityID != "j-ts" {
		t.Errorf("inputs %+v outputs %+v", h.Inputs, h.Outputs)
	}
	for _, b := range h.Blocks {
		if !strings.Contains(b.ID, ":j-") && b.ID != "j-svc" {
			t.Errorf("block %s is not of the chain", b.ID)
		}
	}
	if len(h.Blocks) == 0 || len(h.Lanes) != 1 || len(h.Lanes[0].Outputs) != 1 || h.Lanes[0].Outputs[0] != "j-ts" {
		t.Errorf("blocks %+v lanes %+v", h.Blocks, h.Lanes)
	}
	if h.Lanes[0].Summary != "1 output · protocol conversion" {
		t.Errorf("summary %q", h.Lanes[0].Summary)
	}
	// The alarm of the other output is not the chain's: the hop is healthy.
	if h.Health != HealthOK {
		t.Errorf("hop health %s, the other branch's alarm must not colour the chain", h.Health)
	}
	// The edges are the chain's, and the one into the backup input stays.
	into := false
	for _, e := range cut.Edges {
		if strings.Contains(e.FromEntity, "k-") || strings.Contains(e.ToEntity, "k-") {
			t.Errorf("edge %s is not on the chain", e.ID)
		}
		if e.ToEntity == viaB && e.FromEntity == "j-ts" {
			into = true
		}
	}
	if !into {
		t.Errorf("the edge into the backup input is gone: %+v", cut.Edges)
	}
	if hashOf(t, jeo) != before {
		t.Error("the cut changed the stored graph")
	}
	// Nothing leads to an input the path does not hold, or to one without a stream.
	if _, _, r := cutChain(jeo, []string{"nope"}); r == "" {
		t.Error("an unknown input has no chain")
	}
	loose := Build(jackpotFixture(false, func(f *fixture) { f.in.Links = nil }))
	if _, _, r := cutChain(loose, []string{viaB}); r == "" {
		t.Error("an input without a stream has no chain")
	}
}

func TestCutChainKeepsTheHealthOfTheChain(t *testing.T) {
	jeo := Build(jackpotFixture(false, func(f *fixture) { f.alarm("j-ts", "loss", "critical") }))
	cut, _, _ := cutChain(jeo, []string{viaB})
	h := mustHop(t, cut)
	if h.Health != HealthAlarm || h.Outputs[0].Health != HealthAlarm || !h.Outputs[0].RootCause || h.Outputs[0].AlarmCount != 1 {
		t.Errorf("the alarm of the chain stays: %+v", h)
	}
}

func TestBackupChainIsDrawnBeforeTheBackupInput(t *testing.T) {
	fiesta, jeo := Build(fiestaFixture()), Build(jackpotFixture(false, func(f *fixture) { f.alarm("j-ts", "loss", "critical") }))
	fiestaHash, jeoHash := hashOf(t, fiesta), hashOf(t, jeo)
	g, skipped, via := UnionWithBackups(mainPart(fiesta), []backupChain{chainOf(jeo, false)})
	if len(skipped) != 0 || via["svc-jeo"] != viaB {
		t.Fatalf("skipped %+v via %v", skipped, via)
	}
	if len(g.Stages) != 2 {
		t.Fatalf("the chain joins the Source stage: %d stages", len(g.Stages))
	}
	src := hopOf(t, g, 1, "Source")
	// Both services have a hop on Source at stage 1: one card, owned by both, with a lane of each.
	if len(src.Services) != 2 || len(src.Lanes) != 2 {
		t.Fatalf("Source hop: owners %v lanes %d", src.Services, len(src.Lanes))
	}
	seen := map[string][]string{}
	for _, n := range src.Inputs {
		seen[n.Entity.EntityID] = n.Services
	}
	for _, n := range src.Outputs {
		seen[n.Entity.EntityID] = n.Services
	}
	if !ownedBy(seen["f-src"], "svc-fiesta") || !ownedBy(seen["f-ts"], "svc-fiesta") || !ownedBy(seen["j-src"], "svc-jeo") || !ownedBy(seen["j-ts"], "svc-jeo") {
		t.Errorf("owners %v", seen)
	}
	if _, drawn := seen["k-ts"]; drawn {
		t.Error("an output that does not lead to the backup input is not drawn")
	}
	for _, l := range src.Lanes {
		if len(l.Services) != 1 {
			t.Errorf("lane %s owners %v", l.ID, l.Services)
		}
	}
	for _, b := range src.Blocks {
		if len(b.Services) != 1 {
			t.Errorf("block %s owners %v", b.ID, b.Services)
		}
	}
	// The main's own hop is not touched by the chain: its owner, its health and its activity.
	x := hopOf(t, g, 2, "xCoder 01")
	if !ownedBy(x.Services, "svc-fiesta") || x.Health != HealthOK || !x.Active {
		t.Errorf("xCoder hop: %+v", x)
	}
	b := 0
	for _, n := range x.Inputs {
		if n.Entity.EntityID == viaB {
			b++
			if !ownedBy(n.Services, "svc-fiesta") {
				t.Errorf("the backup input belongs to the main: %v", n.Services)
			}
		}
	}
	if b != 1 {
		t.Errorf("the backup input is drawn %d times", b)
	}
	// The edge into the backup input is the chain's, and the picture has no other edge of it.
	var wire *Edge
	for i, e := range g.Edges {
		if e.ToEntity == viaB {
			wire = &g.Edges[i]
		}
		if strings.Contains(e.ID, "svc-") {
			t.Errorf("edge %s", e.ID)
		}
	}
	if wire == nil || !ownedBy(wire.Services, "svc-jeo") || wire.FromEntity != "j-ts" {
		t.Fatalf("wire into the backup input: %+v", wire)
	}
	// Standby: nothing of the chain is active, and its alarm is still there.
	if wire.Active {
		t.Error("the wire of a standby chain is not active")
	}
	for _, n := range src.Inputs {
		if ownedBy(n.Services, "svc-jeo") && n.Active {
			t.Errorf("input %s of a standby chain is active", n.Entity.EntityID)
		}
	}
	for _, n := range src.Outputs {
		switch n.Entity.EntityID {
		case "j-ts":
			if n.Active || n.Health != HealthAlarm || !n.RootCause || n.AlarmCount != 1 {
				t.Errorf("standby output keeps its health and loses its activity: %+v", n)
			}
		case "f-ts":
			if !n.Active || n.Health != HealthOK {
				t.Errorf("the main's output: %+v", n)
			}
		}
	}
	if !src.Active {
		t.Error("the card of the main stays active")
	}
	// The stored graphs did not change.
	if hashOf(t, fiesta) != fiestaHash || hashOf(t, jeo) != jeoHash {
		t.Error("the composition changed a service's own graph")
	}
}

func TestBackupChainOnAirKeepsItsOwnActivity(t *testing.T) {
	fiesta, jeo := Build(fiestaFixture()), Build(jackpotFixture(false))
	g, skipped, _ := UnionWithBackups(mainPart(fiesta), []backupChain{chainOf(jeo, true)})
	if len(skipped) != 0 {
		t.Fatal(skipped)
	}
	src := hopOf(t, g, 1, "Source")
	for _, n := range src.Outputs {
		if !n.Active {
			t.Errorf("output %s of the chain on air is active", n.Entity.EntityID)
		}
	}
	for _, e := range g.Edges {
		if e.ToEntity == viaB && !strings.HasPrefix(e.ID, "x:") {
			t.Errorf("edge %+v", e)
		}
	}
}

func TestBackupChainLongerThanTheRoomMovesThePicture(t *testing.T) {
	fiesta, jeo := Build(fiestaFixture()), Build(jackpotFixture(true))
	if len(jeo.Stages) != 3 {
		t.Fatalf("the backup path has three stages: %+v", jeo.Stages)
	}
	g, skipped, _ := UnionWithBackups(mainPart(fiesta), []backupChain{chainOf(jeo, false)})
	if len(skipped) != 0 {
		t.Fatal(skipped)
	}
	if len(g.Stages) != 3 {
		t.Fatalf("stages: %d", len(g.Stages))
	}
	for i, st := range g.Stages {
		if st.Index != i+1 {
			t.Errorf("stage %d is numbered %d", i, st.Index)
		}
	}
	enc, src, x := hopOf(t, g, 1, "Encoder"), hopOf(t, g, 2, "Source"), hopOf(t, g, 3, "xCoder 01")
	if !ownedBy(enc.Services, "svc-jeo") || len(src.Services) != 2 || !ownedBy(x.Services, "svc-fiesta") {
		t.Errorf("owners: %v %v %v", enc.Services, src.Services, x.Services)
	}
	// Every unresolved marker, edge end and lane output names something that is drawn.
	ids := map[string]bool{}
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, n := range append(append([]Node(nil), h.Inputs...), h.Outputs...) {
				ids[n.Entity.EntityID] = true
			}
			for _, b := range h.Blocks {
				ids[b.ID] = true
			}
		}
	}
	for _, e := range g.Edges {
		if !ids[e.FromEntity] || !ids[e.ToEntity] {
			t.Errorf("edge %s hangs on nothing: %s > %s", e.ID, e.FromEntity, e.ToEntity)
		}
	}
	if len(g.Edges) == 0 {
		t.Error("no edges")
	}
}

func TestBackupChainReplacesTheUnresolvedStub(t *testing.T) {
	stub := func(g Graph) Graph {
		g.Unresolved = append(g.Unresolved,
			Unresolved{ID: "u-b", Side: "upstream", Stage: 2, Entity: viaB, Reason: ReasonUnmatched},
			Unresolved{ID: "u-a", Side: "upstream", Stage: 2, Entity: viaB, Reason: ReasonAmbiguous})
		return g
	}
	fiesta, jeo := stub(Build(fiestaFixture())), Build(jackpotFixture(false))
	g, _, _ := UnionWithBackups(mainPart(fiesta), []backupChain{chainOf(jeo, false)})
	if len(g.Unresolved) != 1 || g.Unresolved[0].ID != "u-a" {
		t.Errorf("the chain feeds the input; only the marker that says more is possible stays: %+v", g.Unresolved)
	}
	// A chain that is left out leaves the marker.
	g, skipped, _ := UnionWithBackups(mainPart(fiesta), []backupChain{{ID: "svc-jeo", Graph: jeo, Via: []string{"elsewhere"}}})
	if len(skipped) != 1 || len(g.Unresolved) != 2 {
		t.Errorf("skipped %+v unresolved %+v", skipped, g.Unresolved)
	}
}

func TestBackupChainIsLeftOutWithAReason(t *testing.T) {
	fiesta, jeo := Build(fiestaFixture()), Build(jackpotFixture(false))
	for name, c := range map[string]struct {
		main  Graph
		chain backupChain
	}{
		"the main does not hold the input":    {fiesta, backupChain{ID: "svc-jeo", Graph: jeo, Via: []string{"elsewhere"}}},
		"the backup path has no stream to it": {fiesta, chainOf(Build(jackpotFixture(false, func(f *fixture) { f.in.Links = nil })), false)},
		"no path":                             {fiesta, chainOf(Graph{}, false)},
		"no lanes to place it next to": {func() Graph {
			g := clone(fiesta)
			g.Stages[0].Hops[0].Lanes = nil
			return g
		}(), chainOf(jeo, false)},
	} {
		g, skipped, via := UnionWithBackups(mainPart(c.main), []backupChain{c.chain})
		if len(skipped) != 1 || skipped[0].ID != "svc-jeo" || skipped[0].Reason == "" || len(via) != 0 {
			t.Errorf("%s: skipped %+v via %v", name, skipped, via)
			continue
		}
		base, _ := Union(mainPart(c.main))
		if hashOf(t, g) != hashOf(t, base) {
			t.Errorf("%s: a chain that is left out must change nothing", name)
		}
	}
	// A service whose graph shares an entity with the picture on another device or stage cannot be placed.
	odd := clone(jeo)
	raw, _ := json.Marshal(odd)
	_ = json.Unmarshal([]byte(strings.ReplaceAll(string(raw), `"j-src"`, `"f-src"`)), &odd) // the main's input, on another device
	odd.Stages[0].Hops[0].VDCM.ID = "v-e"
	if _, skipped, _ := UnionWithBackups(mainPart(fiesta), []backupChain{chainOf(odd, false)}); len(skipped) != 1 || skipped[0].Reason != "it places a shared entity on another device" {
		t.Errorf("an entity on another device: %+v", skipped)
	}
}

// No chain: the composition is the merge, byte for byte.
func TestUnionWithoutBackupsIsUnion(t *testing.T) {
	gw, dec := halcyonPair(t)
	a, _ := Union(partsOf(gw, dec))
	b, _, _ := UnionWithBackups(partsOf(gw, dec), nil)
	c, _, _ := UnionWithBackups(partsOf(gw, dec), []backupChain{})
	if hashOf(t, a) != hashOf(t, b) || hashOf(t, a) != hashOf(t, c) {
		t.Error("UnionWithBackups without chains must be Union")
	}
	if g, sk, _ := UnionWithBackups(nil, []backupChain{chainOf(Graph{}, true)}); len(g.Stages) != 0 || sk != nil {
		t.Errorf("nothing to draw on: %+v %+v", g, sk)
	}
}

// A same-programme backup is part of the service's own path (step 4a): nothing to compose, nothing changes.
func TestSameProgrammeBackupNeedsNoChain(t *testing.T) {
	g := Build(backupSource(nil, nil, bptr(false)))
	a, _ := Union([]sharedPart{{ID: "svc-1", Graph: g}})
	b, _, _ := UnionWithBackups([]sharedPart{{ID: "svc-1", Graph: g}}, nil)
	if hashOf(t, a) != hashOf(t, b) || len(a.Stages) != len(g.Stages) {
		t.Error("a path with its own backup leg is composed as it is")
	}
}

func TestPlanBackups(t *testing.T) {
	rel := func(main, backup, via string, index int, active bool) service.BackupRelation {
		return service.BackupRelation{MainID: main, BackupID: backup, BackupEntity: via, Index: index, Active: active}
	}
	drawn := []string{"m1", "m2"}
	rels := []service.BackupRelation{
		rel("m2", "b-late", "v3", 2, false),
		rel("m1", "b-one", "v1", 1, false),
		rel("m1", "b-one", "v1b", 1, true), // a twin device of the same backup service: one chain, active
		rel("m2", "b-two", "v2", 1, false),
		rel("m1", "b-three", "v4", 3, false),
		rel("m9", "b-other", "v5", 1, false), // the main is not drawn
		rel("m1", "m2", "v6", 1, false),      // the backup is itself drawn
		rel("m1", "b-extra", "v7", 4, false),
		rel("m1", "b-six", "v8", 5, false),
		rel("m1", "b-seven", "v9", 6, false),
	}
	plans, omitted := planBackups(rels, drawn, MaxBackupChains)
	var got []string
	for _, p := range plans {
		got = append(got, p.ID)
	}
	// The cap is five chains (a channel has up to 7 TS backups and 8 service backups): the sixth and seventh are counted.
	if MaxBackupChains != 5 || strings.Join(got, ",") != "b-one,b-two,b-late,b-three,b-extra" || omitted != 2 {
		t.Fatalf("plans %v omitted %d", got, omitted)
	}
	if p := plans[0]; len(p.Vias) != 2 || p.Vias[0] != "v1" || !p.Active {
		t.Errorf("one chain for both backup inputs of a service, active when one is: %+v", p)
	}
	if plans[1].Active {
		t.Error("b-two is on standby")
	}
	if p, o := planBackups(nil, drawn, MaxBackupChains); len(p) != 0 || o != 0 {
		t.Errorf("no relations: %v %d", p, o)
	}
}

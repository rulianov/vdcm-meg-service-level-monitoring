package path

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/redgroup"
)

func TestGoldenPathsV3(t *testing.T) {
	for name, mk := range scenariosV3() {
		t.Run(name, func(t *testing.T) {
			got := encode(t, Build(mk()))
			file := filepath.Join("testdata", name+".golden.json")
			if *update {
				if err := os.WriteFile(file, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("%v (run go test ./internal/path -run V3 -update)", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s differs from %s (run with -update to accept)\n%s", name, file, got)
			}
		})
	}
}

// The groups builder is deterministic like the legacy one: any order of the inputs gives the same graph and topology hash.
func TestBuildGroupsIsDeterministic(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	for name, mk := range scenariosV3() {
		want := Build(mk())
		wantHash, err := TopologyHash(want)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 20; i++ {
			in := shuffled(mk(), r)
			in.RGroups = append([]redgroup.Group(nil), in.RGroups...)
			r.Shuffle(len(in.RGroups), func(a, b int) { in.RGroups[a], in.RGroups[b] = in.RGroups[b], in.RGroups[a] })
			g := Build(in)
			if h, _ := TopologyHash(g); h != wantHash {
				t.Fatalf("%s: shuffle %d changed the hash\n%s\nvs\n%s", name, i, encode(t, want), encode(t, g))
			}
		}
	}
}

// With the model not "groups" the groups are not read: the graph is the legacy one, whatever RGroups holds.
func TestLegacyModelIgnoresGroups(t *testing.T) {
	for name, mk := range scenariosV3() {
		in := mk()
		legacy := in
		legacy.Model, legacy.RGroups = "", nil
		for _, model := range []string{"", appsettings.ModelLegacy, appsettings.ModelShadow} {
			in.Model = model
			got, want := Build(in), Build(legacy)
			if !bytes.Equal(encode(t, got), encode(t, want)) {
				t.Errorf("%s in model %q is not the legacy graph", name, model)
			}
			if got.Schema != 0 {
				t.Errorf("%s: schema %d in model %q", name, got.Schema, model)
			}
		}
	}
}

func groupsOf(g Graph) map[string]RGroup {
	out := map[string]RGroup{}
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, rg := range h.Groups {
				out[rg.ID] = rg
			}
		}
	}
	return out
}

func inputByLabel(t *testing.T, g Graph, label string) Node {
	t.Helper()
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, n := range h.Inputs {
				if n.Entity.Label == label {
					return n
				}
			}
		}
	}
	t.Fatalf("no input %q", label)
	return Node{}
}

func TestGoldPlazaGroups(t *testing.T) {
	g := Build(scenarioGoldPlaza())
	if g.Schema != SchemaV3 {
		t.Fatalf("schema %d", g.Schema)
	}
	if len(g.Unresolved) != 0 {
		t.Errorf("a leg whose sender is another service is not unresolved: %+v", g.Unresolved)
	}
	gs := groupsOf(g)
	if len(gs) != 3 {
		t.Fatalf("%d groups", len(gs))
	}
	ts, alt, out := gs["gpA-src:input_ts"], gs["gp-proc:svc_alternate"], gs["gp-osvc:out_alternate"]
	if ts.Selection != redgroup.SelectionSelect || ts.Policy.Mode != "Floating" || ts.Owner != "gpA-src" || len(ts.Legs) != 2 {
		t.Fatalf("input group: %+v", ts)
	}
	a, b := ts.Legs[0], ts.Legs[1]
	if a.Role != "main" || !a.Active || a.Upstream != UpstreamInService || b.Role != "backup" || b.Active || b.Upstream != UpstreamExternal ||
		b.Parent == nil || *b.Parent != 0 || len(b.Candidates) != 1 || b.Candidates[0].EntityID != "nova-ts" {
		t.Errorf("input legs: %+v", ts.Legs)
	}
	if alt.Owner != "gp-proc" || alt.Legs[0].Entity != "gpA-src" || alt.Legs[0].Via != "gpA-in" || alt.Legs[1].Entity != "gpJ-src" ||
		alt.Legs[1].Via != "gpJ-in" || alt.Legs[1].Active || alt.Legs[1].Upstream != UpstreamExternal {
		t.Errorf("alternate group: %+v", alt)
	}
	if out.Owner != "gp-ts" || out.Legs[0].Entity != "gp-proc" || !out.Legs[0].Active || out.Legs[1].Entity != "gpS-src" || out.Legs[1].Active {
		t.Errorf("output group: %+v", out)
	}
	for _, rg := range gs {
		if rg.Lane != "lane:proc:gp-proc" {
			t.Errorf("group %s is in lane %q", rg.ID, rg.Lane)
		}
	}
	// Node.Role and Node.Active come from the first group; the standby legs stand by and the main carries.
	if n := inputByLabel(t, g, "IN SRT caller :25011"); n.Role != RoleMain || !n.Active || len(n.Groups) != 2 {
		t.Errorf("A: %+v", n)
	}
	if n := inputByLabel(t, g, "IN SRT caller :55012"); n.Role != RoleBackup || n.Active || len(n.Groups) != 1 {
		t.Errorf("B: %+v", n)
	}
	// No Origin.Alternates in the groups model: the groups say what the other routes are.
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			for _, o := range h.Outputs {
				if o.Origin != nil && o.Origin.Alternates != 0 {
					t.Errorf("Origin.Alternates set: %+v", o.Origin)
				}
			}
		}
	}
	if len(g.Stages) != 2 {
		t.Fatalf("stages %d", len(g.Stages))
	}
	lane := g.Stages[1].Hops[0].Lanes[0]
	if !reflect.DeepEqual(lane.Groups, []string{"gpA-src:input_ts", "gp-proc:svc_alternate", "gp-osvc:out_alternate"}) {
		t.Errorf("lane groups: %v", lane.Groups)
	}
	// The same input with the legacy model gives the old picture: no groups, the foreign senders unresolved.
	in := scenarioGoldPlaza()
	in.Model = ""
	if lg := Build(in); lg.Schema != 0 || len(groupsOf(lg)) != 0 {
		t.Errorf("legacy graph has groups")
	}
}

func TestSameNameBackupStaysSimple(t *testing.T) {
	g := Build(scenarioGroupsSameName())
	gs := groupsOf(g)
	if len(gs) != 1 {
		t.Fatalf("%d groups, want one", len(gs))
	}
	for _, rg := range gs {
		if len(rg.Legs) != 2 || rg.Legs[0].Upstream != UpstreamInService || rg.Legs[1].Upstream != UpstreamInService {
			t.Errorf("legs: %+v", rg.Legs)
		}
		for _, l := range rg.Legs {
			if len(l.Candidates) != 0 {
				t.Errorf("a same-programme leg has no external sender: %+v", l)
			}
		}
	}
	if len(g.Unresolved) != 0 {
		t.Errorf("unresolved: %+v", g.Unresolved)
	}
	x := hopsOf(g)["Gateway"]
	if len(x.Inputs) != 2 || x.Inputs[0].Role != RoleMain || !x.Inputs[0].Active || x.Inputs[1].Role != RoleBackup || x.Inputs[1].Active {
		t.Errorf("inputs: %+v", x.Inputs)
	}
	// The sender of the standby leg is part of the stage before: its hop is the backup leg of that stage.
	if n := len(g.Stages); n != 2 || len(g.Stages[0].Hops) != 2 {
		t.Fatalf("stages: %+v", g.Stages)
	}
}

func TestActiveLegsOfChains(t *testing.T) {
	cases := []struct {
		name string
		in   Input
		want map[string][]bool // group id -> Active of each leg
	}{
		{"three backups, the second carries", backupsGateway("Revertive", 3, 2), map[string][]bool{"x-src:input_ts": {false, false, true, false}}},
		{"main carries", backupsGateway("Floating", 3, 0), map[string][]bool{"x-src:input_ts": {true, false, false, false}}},
		{"alternate with backups, main on air", scenarioAlternateBackups(), map[string][]bool{"x-proc:svc_alternate": {true, false, false, false}}},
		{"switched program: the alternate carries", scenarioSwitchedProgram(), map[string][]bool{"x-proc:svc_alternate": {false, true}}},
		{"virtual alternate, main on air", scenarioVirtualAlternate(), map[string][]bool{"x-proc:svc_alternate": {true, false}}},
		// A merged chain is always on air: its carrying leg is the deepest active leg, here its backup.
		{"merged chain with a backup", scenarioMergedBackup(), map[string][]bool{"x-proc:svc_alternate": {true, false, true}}},
		{"hitless merge: every leg carries", scenarioHitlessMerge(), map[string][]bool{"m-src:input_merge": {true, true}, "x-ts:out_merge": {true, true}}},
	}
	for _, c := range cases {
		gs := groupsOf(Build(c.in))
		for id, want := range c.want {
			rg, ok := gs[id]
			if !ok {
				t.Errorf("%s: no group %s in %v", c.name, id, keysOf(gs))
				continue
			}
			var got []bool
			for _, l := range rg.Legs {
				got = append(got, l.Active)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s: active %v, want %v", c.name, got, want)
			}
		}
	}
}

func keysOf(m map[string]RGroup) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestVirtualAlternateLeg(t *testing.T) {
	rg := groupsOf(Build(scenarioVirtualAlternate()))["x-proc:svc_alternate"]
	v := rg.Legs[1]
	if v.Role != "virtual" || v.Entity != "" || v.Name != VirtualAlternateName || v.Upstream != UpstreamNone || v.Parent != nil {
		t.Errorf("virtual leg: %+v", v)
	}
}

func TestSharedBackupIsALegOfTwoGroups(t *testing.T) {
	g := Build(scenarioSharedBackup())
	if gs := groupsOf(g); len(gs) != 2 {
		t.Fatalf("groups %v", keysOf(gs))
	}
	n := inputByLabel(t, g, "IN SRT :25009")
	if n.Role != RoleBackup || len(n.Groups) != 2 {
		t.Errorf("the shared backup is a leg of both groups: %+v", n)
	}
	// Node.Active is the first group's (the shared source stands by there), the second group has it carrying.
	if n.Active {
		t.Error("the shared backup stands by in the first group")
	}
	gs := groupsOf(g)
	if gs["a2-src:input_ts"].Legs[1].Active != true || gs["a1-src:input_ts"].Legs[1].Active != false {
		t.Errorf("each group has its own active leg")
	}
}

func TestPairKeepsGroupsPerHop(t *testing.T) {
	g := Build(scenarioPairGroups())
	if len(g.Stages) != 1 || len(g.Stages[0].Hops) != 2 {
		t.Fatalf("stages: %+v", g.Stages)
	}
	total := 0
	for _, h := range g.Stages[0].Hops {
		if len(h.Groups) != 1 {
			t.Errorf("hop %s has %d groups", h.VDCM.Name, len(h.Groups))
		}
		total += len(h.Groups)
		if h.Groups[0].Level != redgroup.LevelInputTS || len(h.Groups[0].Legs) != 2 {
			t.Errorf("hop %s group: %+v", h.VDCM.Name, h.Groups[0])
		}
	}
	if total != 2 {
		t.Errorf("a pair of two devices has two groups, not their product: %d", total)
	}
	// The standby device's legs do not carry (Hop.Active is applied).
	for _, l := range g.Stages[0].Hops[1].Groups[0].Legs {
		if l.Active {
			t.Errorf("a leg of an inactive hop carries: %+v", l)
		}
	}
}

// The gauge "in backup" is fresher than the stored flags: the first backup carries and the main does not.
func TestInBackupGaugeMovesTheCarryingLeg(t *testing.T) {
	in := backupsGateway("Floating", 2, 0)
	in.Flags["x-src"] = map[string]float64{"Input_InBackup": 1}
	rg := groupsOf(Build(in))["x-src:input_ts"]
	if rg.Legs[0].Active || rg.Legs[1].Active || rg.Legs[2].Active {
		// Two backups and the gauge alone: the leg is unknown, so nobody is named.
		t.Errorf("legs with two backups: %+v", rg.Legs)
	}
	in = backupsGateway("Floating", 1, 0)
	in.Flags["x-src"] = map[string]float64{"Input_InBackup": 1}
	rg = groupsOf(Build(in))["x-src:input_ts"]
	if rg.Legs[0].Active || !rg.Legs[1].Active {
		t.Errorf("the only backup carries when the gauge says in backup: %+v", rg.Legs)
	}
}

// A leg the service holds as a leg whose group is not drawn stands by and is not drawn as the main input.
func TestLegWithoutGroupStandsBy(t *testing.T) {
	in := scenarioGroupsSameName()
	in.RGroups = nil
	g := Build(in)
	x := hopsOf(g)["Gateway"]
	if len(x.Inputs) != 2 {
		t.Fatalf("inputs %+v", x.Inputs)
	}
	for _, n := range x.Inputs {
		if strings.HasSuffix(n.Entity.EntityID, "xb-src") && (n.Role != RoleBackup || n.Active) {
			t.Errorf("a leg with no group stands by: %+v", n)
		}
	}
	if g.Schema != 0 {
		t.Error("no group, no schema")
	}
}

// The output alternate group carries the output service's own failover policy into the stored path, like the other levels
// (OutputServices serviceBackup); without it (a stored group from before, a device that does not say) the policy stays
// empty and the path is the one of the golden file.
func TestGoldPlazaOutputAlternateCarriesItsPolicy(t *testing.T) {
	in := scenarioGoldPlaza()
	in.RGroups = append([]redgroup.Group(nil), in.RGroups...)
	d3, d45 := 3, 45
	n := 0
	for i, g := range in.RGroups {
		if g.Level == redgroup.LevelOutAlternate {
			in.RGroups[i].Policy = redgroup.Policy{Mode: "Revertive", DelayMainToBackupS: &d3, DelayBackupToMainS: &d45}
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d out_alternate groups in the fixture", n)
	}
	withPolicy := Build(in)
	gs := groupsOf(withPolicy)
	out := gs["gp-osvc:out_alternate"]
	if out.Policy.Mode != "Revertive" || out.Policy.DelayMainToBackupS == nil || *out.Policy.DelayMainToBackupS != 3 ||
		out.Policy.DelayBackupToMainS == nil || *out.Policy.DelayBackupToMainS != 45 || out.Policy.Activation != "" {
		t.Errorf("out_alternate policy %+v", out.Policy)
	}
	// The other two groups are as they were, and the stored policy is a copy (no aliasing of the caller's delays).
	if gs["gp-proc:svc_alternate"].Policy.Mode != "NonRevertive" || gs["gpA-src:input_ts"].Policy.Mode != "Floating" {
		t.Errorf("other policies changed: %+v %+v", gs["gp-proc:svc_alternate"].Policy, gs["gpA-src:input_ts"].Policy)
	}
	d3 = 99
	if *groupsOf(withPolicy)["gp-osvc:out_alternate"].Policy.DelayMainToBackupS != 3 {
		t.Error("the path aliases the caller's delay")
	}
	d3 = 3
	// The wire form (web/src/api/path.ts PathGroupPolicy) names the mode and the delays.
	raw := string(encode(t, withPolicy))
	for _, want := range []string{`"mode": "Revertive"`, `"delayMainToBackupS": 3`, `"delayBackupToMainS": 45`} {
		if !strings.Contains(raw, want) {
			t.Errorf("wire form lacks %s", want)
		}
	}
	// The policy is part of the topology: a changed mode is a new path version, an unchanged one is not.
	h1, _ := TopologyHash(withPolicy)
	h0, _ := TopologyHash(Build(scenarioGoldPlaza()))
	h2, _ := TopologyHash(Build(in))
	if h1 == h0 || h1 != h2 {
		t.Errorf("topology hash: with policy %s, without %s, again %s", h1, h0, h2)
	}
}

// An input_url group is drawn as the list of its URLs: the device states no active URL, so no leg carries (even if a stored
// leg says it does), the URL names stay on the legs, and the group has no state.
func TestInputURLGroupHasNoActiveLeg(t *testing.T) {
	f := newFixture()
	f.device("v-x", "xCoder 01")
	src, is := f.input("v-x", "m", "HTTP", ":25004", "", "News", "source")
	proc, _, _ := f.processor("v-x", "x", "News", ":26007")
	f.edge(is, proc, vdcm.EdgeProcesses, bptr(true))
	main := gleg(src, redgroup.RoleMain, 0, -1, bptr(true))
	main.Sub, main.Name = "url:main", "http://a/x.ts?token=***"
	b1 := gleg(src, redgroup.RoleBackup, 1, 0, bptr(true)) // a stored statement the builder must not draw
	b1.Sub, b1.Name = "url:backup", "http://b/x.ts"
	b2 := gleg(src, redgroup.RoleBackup, 2, 0, nil)
	b2.Sub, b2.Name = "url:secondary_backup", "http://c/x.ts"
	id := f.group3(redgroup.LevelInputURL, src, redgroup.SelectionSelect, redgroup.Policy{}, main, b1, b2)
	f.in.Functions = []string{"transcode"}

	g := Build(f.in)
	rg, ok := groupsOf(g)[id]
	if !ok || len(rg.Legs) != 3 || rg.State != nil || g.Schema != SchemaV3 {
		t.Fatalf("%+v", rg)
	}
	for i, l := range rg.Legs {
		if l.Active {
			t.Errorf("leg %d carries: %+v", i, l)
		}
	}
	if rg.Legs[0].Name != "http://a/x.ts?token=***" || rg.Legs[1].Sub != "url:backup" || rg.Legs[1].Name != "http://b/x.ts" || rg.Legs[2].Name != "http://c/x.ts" {
		t.Errorf("legs %+v", rg.Legs)
	}
	// The group is a list of URLs for the protection view too: all by itself it is a service with three URLs.
	if v := Protection(g); v == nil || v.Status != ProtectionNone || v.OnAir != "" || v.Backups != 0 || v.URLs == nil || v.URLs.Configured != 3 || v.URLs.Of != 4 {
		t.Errorf("%+v", v)
	}
}

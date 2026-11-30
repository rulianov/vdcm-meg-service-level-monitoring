package path

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Two services that read the same input and carry the same groups draw each group once in the merged picture.
func TestUnionMergesGroupsOfOneHop(t *testing.T) {
	g := Build(scenarioGoldPlaza())
	u, skipped := Union([]sharedPart{{ID: "svc-1", Graph: g}, {ID: "svc-2", Graph: g}})
	if len(skipped) != 0 {
		t.Fatalf("skipped: %+v", skipped)
	}
	if u.Schema != SchemaV3 {
		t.Errorf("schema %d", u.Schema)
	}
	gs := 0
	for _, st := range u.Stages {
		for _, h := range st.Hops {
			gs += len(h.Groups)
			for _, l := range h.Lanes {
				seen := map[string]bool{}
				for _, id := range l.Groups {
					if seen[id] {
						t.Errorf("lane %s lists group %s twice", l.ID, id)
					}
					seen[id] = true
				}
			}
			for _, n := range h.Inputs {
				seen := map[string]bool{}
				for _, id := range n.Groups {
					if seen[id] {
						t.Errorf("input %s lists group %s twice", n.Entity.Label, id)
					}
					seen[id] = true
				}
			}
		}
	}
	if gs != 3 {
		t.Errorf("%d groups in the picture, want 3", gs)
	}
	// A picture of a plain service has no schema.
	plain, _ := Union([]sharedPart{{ID: "svc-1", Graph: Build(scenarioChain())}})
	if plain.Schema != 0 {
		t.Errorf("schema %d", plain.Schema)
	}
}

// A backup chain is drawn as the plain way the stream takes: the groups of the backup service's own devices are not drawn.
func TestBackupChainDropsGroups(t *testing.T) {
	g := Build(scenarioGoldPlaza())
	cut, _, reason := cutChain(clone(g), []string{"gpA-src"})
	if reason != "" {
		t.Fatal(reason)
	}
	for _, st := range cut.Stages {
		for _, h := range st.Hops {
			if len(h.Groups) != 0 {
				t.Errorf("a chain draws no groups: %+v", h.Groups)
			}
			for _, n := range append(append([]Node(nil), h.Inputs...), h.Outputs...) {
				if len(n.Groups) != 0 {
					t.Errorf("node %s names a group", n.Entity.EntityID)
				}
			}
		}
	}
}

// liveAt is left out of an answer that has none (a struct value is never empty for encoding/json), so a legacy
// path is byte-for-byte what it was; stateFrozen too.
func TestStoredLiveFieldsAreOmittedWhenEmpty(t *testing.T) {
	st := Stored{ServiceID: "s", Version: 2, ComputedAt: time.Unix(0, 0).UTC(), Graph: Build(scenarioChain())}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"liveAt"`, `"stateFrozen"`, `"schema"`, `"Hash"`} {
		if strings.Contains(string(b), k) {
			t.Errorf("%s in %s", k, b[:200])
		}
	}
	if !strings.HasPrefix(string(b), `{"serviceId":"s","version":2,"computedAt":"1970-01-01T00:00:00Z","stages":`) {
		t.Errorf("the legacy shape changed: %s", b[:120])
	}
	st.LiveAt, st.StateFrozen = time.Unix(5, 0).UTC(), true
	b, _ = json.Marshal(st)
	if !strings.Contains(string(b), `"liveAt":"1970-01-01T00:00:05Z"`) || !strings.Contains(string(b), `"stateFrozen":true`) {
		t.Errorf("live fields missing: %s", b[:200])
	}
	var back Stored
	if err := json.Unmarshal(b, &back); err != nil || !back.LiveAt.Equal(st.LiveAt) || !back.StateFrozen || len(back.Stages) != len(st.Stages) {
		t.Errorf("round trip: %v %+v", err, back.LiveAt)
	}
}

func TestHashRules(t *testing.T) {
	g := Build(scenarioGoldPlaza())
	legacy, _ := Hash(g)
	topo, _ := TopologyHash(g)
	if ruleOfHash(legacy) != ruleLegacy || ruleOfHash(topo) != ruleTopology || ruleOfHash("") != ruleLegacy {
		t.Error("the prefix says which rule wrote a hash")
	}
	if h, _ := hashBy(ruleLegacy, g); h != legacy {
		t.Error("legacy rule")
	}
	if h, _ := hashBy(ruleTopology, g); h != topo {
		t.Error("topology rule")
	}
	// A graph that went through its stored form hashes the same: the migration relies on it.
	raw, _ := Canonical(g)
	var back Graph
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if h, _ := TopologyHash(back); h != topo {
		t.Error("topology hash of the stored form differs")
	}
	if h, _ := Hash(back); h != legacy {
		t.Error("legacy hash of the stored form differs")
	}
}

func TestShadowDiffNamesTheGroups(t *testing.T) {
	in := scenarioGoldPlaza()
	lin := in
	lin.Model = ""
	diff := diffGraphs(Build(lin), Build(in))
	joined := strings.Join(diff, "\n")
	for _, want := range []string{"+ stage 2 xCoder 01 group gpA-src:input_ts", "+ stage 2 xCoder 01 group gp-proc:svc_alternate", "gp-osvc:out_alternate"} {
		if !strings.Contains(joined, want) {
			t.Errorf("diff lacks %q:\n%s", want, joined)
		}
	}
	if same := diffGraphs(Build(in), Build(in)); len(same) != 0 {
		t.Errorf("equal graphs differ: %v", same)
	}
	many := diffGraphs(Graph{}, Build(scenarioPairGroups()))
	if len(many) == 0 || len(many) > maxDiffLines+1 {
		t.Errorf("diff size %d", len(many))
	}
}

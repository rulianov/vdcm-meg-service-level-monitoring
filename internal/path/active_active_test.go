package path

import (
	"encoding/json"
	"strings"
	"testing"

	"vdcm-monitor/internal/appsettings"
)

// aaGraph returns the graph with every stage marked as an active/active pair, as Build does for a pair group.
func aaGraph(g Graph) Graph {
	out := Graph{Stages: make([]Stage, len(g.Stages)), Edges: g.Edges, Unresolved: g.Unresolved}
	for i, st := range g.Stages {
		st.HAGroup = &GroupRef{ID: "g", Name: "pair", Type: "pair", Mode: HAModeActiveActive}
		out.Stages[i] = st
	}
	return out
}

// scenarioActiveActive is scenarioPair's two gateways with the pair running the given mode; the second device
// reports itself active and the first does not (the pair of the real lab that showed the "backup leg is active"
// warning).
func scenarioActiveActive(mode string, main, backup func(*Device)) Input {
	f := newFixture()
	f.device("v-1", "DGW 01", inGroup("g-a", "main", bptr(false)), main)
	f.device("v-2", "DGW 02", inGroup("g-a", "backup", bptr(true)), backup)
	f.in.Groups = append(f.in.Groups, Group{ID: "g-a", Name: "DGW pair", Type: "pair", SpareTotal: 1, Mode: mode})
	f.gateway("v-1", "a", "UDP", "233.80.1.1:50000", "UDP", "233.81.1.1:50000")
	f.gateway("v-2", "b", "UDP", "233.80.1.1:50000", "UDP", "233.81.2.1:50000")
	return f.in
}

func noop(*Device) {}

func TestActiveActivePairBothHopsCarry(t *testing.T) {
	g := Build(scenarioActiveActive("active_active", noop, noop))
	st := g.Stages[0]
	if st.Redundancy != RedPair || !st.ActiveActive() || st.HAGroup.Mode != HAModeActiveActive {
		t.Fatalf("stage %+v group %+v", st, st.HAGroup)
	}
	for _, h := range st.Hops {
		if !h.Active {
			t.Errorf("%s (%s) is not active: both devices of an active/active pair carry the service whatever node_active says", h.VDCM.Name, h.Leg)
		}
	}
	// The legs keep their names.
	if st.Hops[0].Leg != LegMain || st.Hops[1].Leg != LegBackup {
		t.Errorf("legs %s %s", st.Hops[0].Leg, st.Hops[1].Leg)
	}
	for _, mode := range []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
		if r := ProtectionReasons(g, mode); len(r) != 0 {
			t.Errorf("mode %s: an active/active pair is not running on its backup: %+v", mode, r)
		}
	}
}

func TestActiveActivePartnerDown(t *testing.T) {
	g := Build(scenarioActiveActive("active_active", func(d *Device) { d.Reachable = false }, noop))
	st := g.Stages[0]
	if st.Hops[0].Active || !st.Hops[1].Active {
		t.Fatalf("main down: main active=%v backup active=%v", st.Hops[0].Active, st.Hops[1].Active)
	}
	if r := ProtectionReasons(g, appsettings.ProtectionAnyBackup); len(r) != 0 {
		t.Errorf("the backup carrying while the main is down is no backup state in active/active: %+v", r)
	}
	g = Build(scenarioActiveActive("active_active", noop, func(d *Device) { d.Reachable = false }))
	if st := g.Stages[0]; !st.Hops[0].Active || st.Hops[1].Active {
		t.Fatalf("backup down: %+v", st.Hops)
	}
}

// The same fixture as active/standby is exactly today's behaviour: the backup leg takes over and is protected.
func TestActiveStandbyPairIsUnchanged(t *testing.T) {
	for _, mode := range []string{"", "active_standby"} {
		g := Build(scenarioActiveActive(mode, noop, noop))
		st := g.Stages[0]
		if st.HAGroup == nil || st.HAGroup.Mode != "" || st.ActiveActive() {
			t.Fatalf("mode %q: the graph must not carry a mode: %+v", mode, st.HAGroup)
		}
		if st.Hops[0].Active || !st.Hops[1].Active {
			t.Errorf("mode %q: main active=%v backup active=%v, want the backup to have taken over", mode, st.Hops[0].Active, st.Hops[1].Active)
		}
		if r := ProtectionReasons(g, appsettings.ProtectionFailover); len(r) != 1 || r[0].Kind != ReasonBackupLeg {
			t.Errorf("mode %q: %+v", mode, r)
		}
		raw, _ := json.Marshal(g)
		if strings.Contains(string(raw), `"mode"`) {
			t.Errorf("mode %q: the stored graph names a mode: %s", mode, raw)
		}
	}
}

// A pool never runs active/active, whatever the group row says. A group with one hop in the stage is no pair, but the pair still
// runs Active / Active: a service that only the pair's "backup" device carries is not on a backup (an internal note that is not part of this repository,
// ESPORT 1080 SDR N on the oci pair was PROTECTED and ON BACKUP).
func TestActiveActiveOnlyForPairsWithTwoHops(t *testing.T) {
	in := scenarioActiveActive("active_active", noop, noop)
	in.Groups[0].Type = "pool"
	if st := Build(in).Stages[0]; st.ActiveActive() {
		t.Errorf("a pool is never active/active: %+v", st.HAGroup)
	}
	f := newFixture()
	f.device("v-1", "DGW 01", inGroup("g-a", "backup", bptr(true)))
	f.in.Groups = append(f.in.Groups, Group{ID: "g-a", Name: "DGW pair", Type: "pair", Mode: "active_active"})
	f.gateway("v-1", "a", "UDP", "233.80.1.1:50000", "UDP", "233.81.1.1:50000")
	g := Build(f.in)
	st := g.Stages[0]
	if st.Redundancy != RedNone {
		t.Errorf("one hop is no pair: %+v", st)
	}
	if !st.ActiveActive() || st.Hops[0].Leg != LegBackup {
		t.Errorf("the stage keeps the mode of the pair and the leg of the device: %+v %+v", st.HAGroup, st.Hops[0])
	}
	for _, mode := range []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
		if r := ProtectionReasons(g, mode); len(r) != 0 {
			t.Errorf("mode %s: the lone hop on the second device of an Active / Active pair is on a backup: %+v", mode, r)
		}
	}
	if v := Protection(g); v == nil || v.Status != ProtectionNone || v.OnAir == OnAirBackup {
		t.Errorf("protection view %+v, want none and not on a backup", v)
	}
	// The same device in an Active / Standby pair: the hop is the backup leg and carries, so the service runs on its backup.
	f.in.Groups[0].Mode = ""
	if r := ProtectionReasons(Build(f.in), appsettings.ProtectionFailover); len(r) != 1 || r[0].Kind != ReasonBackupLeg {
		t.Errorf("active/standby: %+v", r)
	}
}

// Only a graph that has an active/active pair changes its content hash; every other keeps it, so enabling the
// feature creates no path versions by itself.
func TestModeChangesTheHashOnlyForActiveActive(t *testing.T) {
	std, _ := Hash(Build(scenarioActiveActive("active_standby", noop, noop)))
	none, _ := Hash(Build(scenarioActiveActive("", noop, noop)))
	aa, _ := Hash(Build(scenarioActiveActive("active_active", noop, noop)))
	if std != none {
		t.Errorf("active_standby and no mode must hash alike")
	}
	if std == aa {
		t.Errorf("an active/active pair must change the hash")
	}
}

// In an active/active stage the leg never counts and every active hop carries, so both modes agree: only the
// active backup inputs are reasons.
func TestProtectionReasonsActiveActiveStage(t *testing.T) {
	for _, c := range []struct {
		name string
		g    Graph
		want int // reasons, all of kind backup_input
	}{
		{"both carry, MUX 01 on its backup input", labPair(true, true, true), 1},
		{"both carry, MUX 02 on its backup input", labPair(true, true, false), 1},
		{"main out, backup carries on its main input", labPair(false, true, true), 0},
		{"main out, backup carries on its backup input", labPair(false, true, false), 1},
		{"backup out, main on its main input", labPair(true, false, false), 0},
		{"backup out, main on its backup input", labPair(true, false, true), 1},
		{"both out", labPair(false, false, false), 0},
	} {
		g := aaGraph(c.g)
		for _, mode := range []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
			rs := ProtectionReasons(g, mode)
			if len(rs) != c.want {
				t.Errorf("%s, %s: %d reasons %+v, want %d", c.name, mode, len(rs), rs, c.want)
			}
			for _, r := range rs {
				if r.Kind != ReasonBackupInput {
					t.Errorf("%s, %s: reason %+v: the backup leg must never count", c.name, mode, r)
				}
			}
			if Protected(g, mode) != (c.want > 0) {
				t.Errorf("%s, %s: Protected disagrees", c.name, mode)
			}
		}
		if Protected(g, appsettings.ProtectionOff) {
			t.Errorf("%s: off never protects", c.name)
		}
	}
	// The same graphs as active/standby keep today's answer: a backup leg that takes over is protected.
	if !Protected(labPair(false, true, false), appsettings.ProtectionFailover) || !Protected(labPair(true, true, false), appsettings.ProtectionAnyBackup) {
		t.Error("active/standby behaviour changed")
	}
}

// A stage of the same graph that is not active/active keeps the old rule, next to an active/active one.
func TestActiveActiveIsPerStage(t *testing.T) {
	g := labPair(false, true, true)
	g.Stages[0].Index = 1
	other := labPair(false, true, true).Stages[0]
	other.Index = 2
	g.Stages = append(g.Stages, other)
	g.Stages[0].HAGroup = &GroupRef{ID: "g", Type: "pair", Mode: HAModeActiveActive}
	rs := ProtectionReasons(g, appsettings.ProtectionFailover)
	if len(rs) != 1 || rs[0].Stage != 1 || rs[0].Kind != ReasonBackupLeg {
		t.Fatalf("only the active/standby stage is on its backup: %+v", rs)
	}
}

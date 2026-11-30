package path

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/redgroup"
)

// stateful is a graph with every piece of live state set to something: health, alarm counts, root cause, affected-by,
// bit rate, reachability, the splice state of the outputs and the state of the groups.
func stateful(g Graph) Graph {
	c := clone(g)
	rate := 4.2e6
	for si := range c.Stages {
		for hi := range c.Stages[si].Hops {
			h := &c.Stages[si].Hops[hi]
			h.Health = HealthAlarm
			h.VDCM.Reachable = !h.VDCM.Reachable
			for _, ns := range []*[]Node{&h.Inputs, &h.Outputs} {
				for i := range *ns {
					n := &(*ns)[i]
					n.Health, n.AlarmCount, n.RootCause, n.AffectedBy, n.Bitrate = HealthWarning, 7, true, "elsewhere", &rate
				}
			}
			for i := range h.Outputs {
				h.Outputs[i].Splice = []redgroup.SpliceState{{ServiceEntityID: "o", Name: "ad", State: "insertion"}}
			}
			for i := range h.Blocks {
				b := &h.Blocks[i]
				b.Health, b.AlarmCount, b.RootCause, b.AffectedBy = HealthAlarm, 3, true, "x"
			}
			for i := range h.Groups {
				h.Groups[i].State = &redgroup.GroupState{GroupID: h.Groups[i].ID, State: redgroup.StateBothLost, Health: "ALARM"}
			}
		}
	}
	for i := range c.Edges {
		c.Edges[i].Health, c.Edges[i].Bitrate = HealthAlarm, &rate
	}
	return c
}

func TestTopologyHashIgnoresState(t *testing.T) {
	for name, mk := range scenariosV3() {
		g := Build(mk())
		want, err := TopologyHash(g)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(want, "t2:") || len(want) != 3+64 {
			t.Errorf("%s: hash %q", name, want)
		}
		s := stateful(g)
		before, _ := Hash(s)
		if got, _ := TopologyHash(s); got != want {
			t.Errorf("%s: state changed the topology hash", name)
		}
		if after, _ := Hash(s); after != before {
			t.Errorf("%s: TopologyHash changed the graph it was given", name)
		}
		if legacy, _ := Hash(g); legacy == before {
			t.Errorf("%s: the legacy hash must see the state", name)
		}
	}
}

// State from the loader: an alarm changes the legacy hash and not the topology hash.
func TestTopologyHashIgnoresAlarms(t *testing.T) {
	quiet := scenarioGoldPlaza()
	noisy := scenarioGoldPlaza()
	noisy.Alarms = []Alarm{{EntityID: "gpA-src", Category: "loss", Severity: "critical"}, {EntityID: "gp-proc", Category: "av", Severity: "major"}}
	noisy.Devices[1].Reachable = false
	hq, _ := TopologyHash(Build(quiet))
	hn, _ := TopologyHash(Build(noisy))
	if hq != hn {
		t.Error("alarms and reachability are state, not topology")
	}
	lq, _ := Hash(Build(quiet))
	ln, _ := Hash(Build(noisy))
	if lq == ln {
		t.Error("the legacy hash sees them")
	}
}

// The hash changes when the carrying leg changes, and when the topology does.
func TestTopologyHashFollowsTheActiveLeg(t *testing.T) {
	seen := map[string]int{}
	for active := 0; active <= 3; active++ {
		h, _ := TopologyHash(Build(backupsGateway("Floating", 3, active)))
		seen[h]++
	}
	if len(seen) != 4 {
		t.Errorf("each carrying leg is its own topology: %d hashes for 4 legs", len(seen))
	}
	a, _ := TopologyHash(Build(backupsGateway("Floating", 3, 1)))
	b, _ := TopologyHash(Build(backupsGateway("Floating", 3, 1)))
	if a != b {
		t.Error("same topology, different hash")
	}
	// A switched program is a different topology too.
	m, _ := TopologyHash(Build(scenarioAlternateBackups()))
	sw, _ := TopologyHash(Build(scenarioSwitchedProgram()))
	if m == sw {
		t.Error("alternate on air must change the hash")
	}
	// The policy is topology (it is in the group).
	in := backupsGateway("Floating", 1, 0)
	h1, _ := TopologyHash(Build(in))
	in2 := backupsGateway("Revertive", 1, 0)
	h2, _ := TopologyHash(Build(in2))
	if h1 == h2 {
		t.Error("the redundancy mode is part of the group")
	}
}

// Node.Splice is state: it does not change the hash, and it is not part of the stored form of a version.
func TestSpliceDoesNotChangeTheHash(t *testing.T) {
	g := Build(scenarioGoldPlaza())
	want, _ := TopologyHash(g)
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			for oi := range g.Stages[si].Hops[hi].Outputs {
				g.Stages[si].Hops[hi].Outputs[oi].Splice = []redgroup.SpliceState{{ServiceEntityID: "x", State: "insertion"}}
			}
		}
	}
	if got, _ := TopologyHash(g); got != want {
		t.Error("splice state changed the topology hash")
	}
}

func TestSnapshotAndOverlayState(t *testing.T) {
	in := scenarioGoldPlaza()
	in.Alarms = []Alarm{{EntityID: "gpA-src", Category: "loss", Severity: "critical"}}
	live := Build(in)
	live = stateful(live) // adds group states and splice, health and counts
	snap := SnapshotState(live)
	snap.Version = 4
	if len(snap.Groups) != 3 || len(snap.Hops) != 2 || len(snap.Nodes) == 0 || len(snap.Edges) == 0 {
		t.Fatalf("snapshot: %+v", snap)
	}
	// It survives its JSON form, which is how incident_path_state keeps it.
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var back StateSnapshot
	if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back, snap) {
		t.Fatalf("round trip: %v\n%+v\n%+v", err, back, snap)
	}
	// Laid over a quiet graph of the same topology it gives the state the snapshot had.
	quiet := Build(scenarioGoldPlaza())
	quietBefore := encode(t, quiet)
	over := OverlayState(quiet, back)
	if string(encode(t, quiet)) != string(quietBefore) {
		t.Error("OverlayState changed the graph it was given")
	}
	got := SnapshotState(over)
	got.Version = snap.Version
	if !reflect.DeepEqual(got, snap) {
		t.Errorf("overlay does not give the snapshot back:\n%+v\n%+v", got, snap)
	}
	if h1, _ := TopologyHash(over); h1 == "" {
		t.Fatal("no hash")
	}
	if a, _ := TopologyHash(over); func() bool { b, _ := TopologyHash(quiet); return a != b }() {
		t.Error("the overlay changed the topology")
	}
	// A snapshot that knows less leaves the rest as the graph had it.
	partial := OverlayState(quiet, StateSnapshot{Nodes: map[string]NodeState{"gpA-src": {Health: HealthAlarm, AlarmCount: 2}}})
	if n := inputByLabel(t, partial, "IN SRT caller :25011"); n.Health != HealthAlarm || n.AlarmCount != 2 {
		t.Errorf("node: %+v", n)
	}
	if n := inputByLabel(t, partial, "IN SRT caller :55012"); n.Health != HealthOK {
		t.Errorf("an unknown node keeps its health: %+v", n)
	}
}

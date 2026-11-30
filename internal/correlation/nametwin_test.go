package correlation

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Tests of the name twin (nametwin.go): the same name and the same input on the two devices of one HA pair.

// pair declares the HA group g of the given type and mode over the devices.
func (s *scenario) pair(g, typ, mode string, devs ...string) *scenario {
	s.haGroup(g, devs...)
	for i := range s.devs {
		if s.devs[i].HAGroup == g {
			s.devs[i].HAType, s.devs[i].HAMode, s.devs[i].HAName = typ, mode, "grp-"+g
		}
	}
	return s
}

// tsxOpt tunes the chain of tsx.
type tsxOpt struct {
	proto, mode string // source protocol (default SRT) and mode (default Listener)
	port        int    // reception port of a listener, remote port of a caller, group port of UDP (default 10000)
	host        string // remote host of a caller, group of UDP
	inName      string // input service name (default: the service name)
	procName    string // processing service name (default: the service name)
	sid         int    // service ID (default 1; -1: none)
	keys        []Key  // stored keys of the source
}

// tsx adds the chain of the lab: source -> input service -> processing service -> two output services on two output
// TSs. It returns the input service, the output services and the source.
func (s *scenario) tsx(dev, name string, o tsxOpt) (src, isvc string, outs [2]string) {
	if o.proto == "" {
		o.proto = "SRT"
	}
	if o.mode == "" {
		o.mode = "Listener"
	}
	if o.port == 0 {
		o.port = 10000
	}
	if o.inName == "" {
		o.inName = name
	}
	if o.procName == "" {
		o.procName = name
	}
	sid := o.sid
	if sid == 0 {
		sid = 1
	}
	attrs := map[string]any{"mode": o.mode, "targetUdp": float64(25000 + s.n)}
	switch o.proto {
	case "SRT", "RIST":
		if strings.EqualFold(o.mode, "listener") {
			attrs["receptionPort"] = float64(o.port)
		} else {
			attrs["sourceIp"], attrs["sourceUdp"] = o.host, float64(o.port)
		}
	case "UDP":
		attrs["targetIp"], attrs["targetUdp"] = o.host, float64(o.port)
	}
	se := s.add(dev, vdcm.KindSource, "in "+name, attrs, o.keys...)
	srcID, srcNative := se.ID, se.NativeID
	s.byID(srcID).Protocol = o.proto
	ia := map[string]any{"sourceId": srcNative}
	if sid > 0 {
		ia["serviceId"] = float64(sid)
	}
	ie := s.add(dev, vdcm.KindInputService, o.inName, ia)
	isvcID := ie.ID
	pe := s.add(dev, vdcm.KindProcessingService, o.procName, map[string]any{"sid": float64(1)})
	procID := pe.ID
	s.edge(srcID, isvcID, vdcm.EdgeContains)
	s.edge(isvcID, procID, vdcm.EdgeProcesses)
	for i := range outs {
		ot := s.add(dev, vdcm.KindOutputTS, fmt.Sprintf("out %d %s", i, name), nil)
		otID := ot.ID
		oe := s.add(dev, vdcm.KindOutputService, name, map[string]any{"sid": float64(1)})
		outs[i] = oe.ID
		s.edge(otID, oe.ID, vdcm.EdgeContains)
		s.edge(procID, oe.ID, vdcm.EdgeRoutes)
	}
	return srcID, isvcID, outs
}

// svcOn returns the computed service that holds the entity.
func svcOn(t *testing.T, out Output, id string) XService {
	t.Helper()
	for _, x := range out.Services.Services {
		if _, ok := x.Members[id]; ok {
			return x
		}
	}
	t.Fatalf("no service holds %s", id)
	return XService{}
}

func joined(out Output, a, b string) bool {
	for _, x := range out.Services.Services {
		_, ha := x.Members[a]
		_, hb := x.Members[b]
		if ha && hb {
			return true
		}
	}
	return false
}

func lab(mode string) (*scenario, [2]string, [2][2]string) {
	s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, mode, "a", "b")
	_, ia, oa := s.tsx("a", "TSX", tsxOpt{})
	_, ib, ob := s.tsx("b", "TSX", tsxOpt{})
	return s, [2]string{ia, ib}, [2][2]string{oa, ob}
}

func TestNameTwinJoinsTheLabChains(t *testing.T) {
	for _, mode := range []string{HAModeActiveActive, HAModeActiveStandby, ""} {
		s, in, outs := lab(mode)
		out := s.run()
		if len(out.Services.Services) != 1 {
			t.Fatalf("mode %q: %v", mode, serviceSummary(out))
		}
		x := out.Services.Services[0]
		if len(x.VDCMs) != 2 || x.Stages != 1 || x.Twins != 1 || len(x.Segments) != 2 {
			t.Fatalf("mode %q: %+v", mode, x)
		}
		for _, id := range []string{in[0], in[1], outs[0][0], outs[0][1], outs[1][0], outs[1][1]} {
			if _, ok := x.Members[id]; !ok {
				t.Errorf("mode %q: %s is not a member", mode, id)
			}
		}
		// Both models agree.
		snap := s.snapshot()
		snap.Model = anchorModelGroups
		if g := Run(snap); len(g.Services.Services) != 1 || g.Services.Services[0].Twins != 1 {
			t.Errorf("groups model: %v", serviceSummary(g))
		}
	}
}

func TestNameTwinKillSwitch(t *testing.T) {
	s, _, _ := lab(HAModeActiveActive)
	snap := s.snapshot()
	snap.NoNameTwin = true
	if out := Run(snap); len(out.Services.Services) != 2 {
		t.Fatalf("switched off: %v", serviceSummary(out))
	}
}

func TestNameTwinNotOnDifferentInputOrName(t *testing.T) {
	cases := []struct {
		name string
		a, b tsxOpt
		na   string // name on b ("" = TSX)
	}{
		{"same name, different listener port", tsxOpt{}, tsxOpt{port: 10001}, ""},
		{"same name, different protocol", tsxOpt{}, tsxOpt{proto: "RIST"}, ""},
		{"same name, listener against caller", tsxOpt{}, tsxOpt{mode: "Caller", host: "10.9.9.9", port: 10000}, ""},
		{"same name, different input service name", tsxOpt{}, tsxOpt{inName: "TSX-IN"}, ""},
		{"same name, different service id", tsxOpt{}, tsxOpt{sid: 7}, ""},
		{"same input, different output name", tsxOpt{}, tsxOpt{}, "OTHER"},
		{"same input, different processing name", tsxOpt{}, tsxOpt{procName: "OTHER"}, ""},
		{"callers of different remote hosts", tsxOpt{mode: "Caller", host: "10.9.9.1", port: 9000}, tsxOpt{mode: "Caller", host: "10.9.9.2", port: 9000}, ""},
		{"udp groups of different ports", tsxOpt{proto: "UDP", host: "233.1.1.1", port: 5000}, tsxOpt{proto: "UDP", host: "233.1.1.1", port: 5001}, ""},
		{"a listener without a reception port", tsxOpt{}, tsxOpt{}, ""},
	}
	for _, c := range cases {
		s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
		nameB := c.na
		if nameB == "" {
			nameB = "TSX"
		}
		s.tsx("a", "TSX", c.a)
		_, ib, _ := s.tsx("b", nameB, c.b)
		if c.name == "a listener without a reception port" {
			delete(s.byID(s.byID(ib).attrSource(s)).Attrs, "receptionPort")
		}
		if n := len(s.run().Services.Services); n != 2 {
			t.Errorf("%s: %d services, want 2", c.name, n)
		}
	}
}

// attrSource finds the entity ID of the source an input service reads (test helper).
func (e *Entity) attrSource(s *scenario) string {
	for _, x := range s.ents {
		if x.VDCMID == e.VDCMID && x.Kind == vdcm.KindSource && x.NativeID == e.attr("sourceId") {
			return x.ID
		}
	}
	return ""
}

func TestNameTwinSameInputsOtherProtocols(t *testing.T) {
	for name, o := range map[string]tsxOpt{
		"udp multicast":   {proto: "UDP", host: "233.1.1.1", port: 5000},
		"udp unicast":     {proto: "UDP", port: 5000},
		"srt caller":      {mode: "Caller", host: "10.9.9.1", port: 9000},
		"rist listener":   {proto: "RIST", port: 10000},
		"zixi by key":     {proto: "ZIXI", keys: []Key{plainKey("zixi", DirIn, "zixi:stream-1")}},
		"sid on one only": {sid: -1},
	} {
		s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveStandby, "a", "b")
		s.tsx("a", "TSX", tsxOpt{proto: o.proto, mode: o.mode, host: o.host, port: o.port, keys: o.keys})
		s.tsx("b", "TSX", o)
		if n := len(s.run().Services.Services); n != 1 {
			t.Errorf("%s: %d services, want 1: %v", name, n, serviceSummary(s.run()))
		}
	}
}

func TestNameTwinCaseAndSpace(t *testing.T) {
	s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
	s.tsx("a", "  TSX ", tsxOpt{})
	s.tsx("b", "tsx", tsxOpt{inName: "Tsx  "})
	if out := s.run(); len(out.Services.Services) != 1 {
		t.Fatalf("%v", serviceSummary(out))
	}
}

func TestNameTwinAmbiguousNeedsNoJoin(t *testing.T) {
	s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
	srcA1, _, _ := s.tsx("a", "TSX", tsxOpt{port: 10000})
	s.tsx("a", "TSX", tsxOpt{port: 10001})
	s.tsx("b", "TSX", tsxOpt{port: 10000})
	out := s.run()
	if n := len(out.Services.Services); n != 3 {
		t.Fatalf("%d services, want 3 (nothing joined): %v", n, serviceSummary(out))
	}
	ex, ok := Explain(s.snapshot(), srcA1)
	if !ok || len(ex.Twins) != 1 {
		t.Fatalf("%+v", ex.Twins)
	}
	tw := ex.Twins[0]
	if tw.Result != "ambiguous" || !contains(tw.Notes, "ambiguous") || tw.Partner != nil {
		t.Fatalf("%+v", tw)
	}
	if !strings.Contains(strings.Join(ex.Summary, "\n"), "ambiguous") {
		t.Fatalf("summary: %v", ex.Summary)
	}
	// Two identical services on one device are as ambiguous.
	s2 := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, HAModeActiveActive, "a", "b")
	s2.tsx("a", "TSX", tsxOpt{})
	s2.tsx("a", "TSX", tsxOpt{})
	s2.tsx("b", "TSX", tsxOpt{})
	if n := len(s2.run().Services.Services); n != 3 {
		t.Fatalf("duplicates: %d services", n)
	}
}

func TestNameTwinOnlyInAPairGroup(t *testing.T) {
	build := func(prep func(s *scenario)) int {
		s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2")
		prep(s)
		s.tsx("a", "TSX", tsxOpt{})
		s.tsx("b", "TSX", tsxOpt{})
		return len(s.run().Services.Services)
	}
	for name, c := range map[string]struct {
		prep func(s *scenario)
		want int
	}{
		"pair":                         {func(s *scenario) { s.pair("g", HAPair, HAModeActiveStandby, "a", "b") }, 1},
		"pool":                         {func(s *scenario) { s.pair("g", HAPool, HAModeActiveStandby, "a", "b") }, 2},
		"group of unknown type":        {func(s *scenario) { s.haGroup("g", "a", "b") }, 2},
		"no group":                     {func(s *scenario) {}, 2},
		"different groups":             {func(s *scenario) { s.pair("g1", HAPair, "", "a").pair("g2", HAPair, "", "b") }, 2},
		"one device in the group only": {func(s *scenario) { s.pair("g", HAPair, "", "a") }, 2},
	} {
		if got := build(c.prep); got != c.want {
			t.Errorf("%s: %d services, want %d", name, got, c.want)
		}
	}
	// A third device in the group makes it no pair.
	s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").device("c", "10.1.0.3").pair("g", HAPair, "", "a", "b", "c")
	s.tsx("a", "TSX", tsxOpt{})
	s.tsx("b", "TSX", tsxOpt{})
	if n := len(s.run().Services.Services); n != 2 {
		t.Errorf("three devices: %d", n)
	}
	// A pool beside a pair does not disturb the pair.
	s = newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").device("c", "10.1.0.3").device("d", "10.1.0.4").
		pair("g", HAPair, "", "a", "b").pair("p", HAPool, "", "c", "d")
	for _, d := range []string{"a", "b", "c", "d"} {
		s.tsx(d, "TSX", tsxOpt{})
	}
	if n := len(s.run().Services.Services); n != 3 {
		t.Errorf("pair and pool: %d services, want 3", n)
	}
}

func TestNameTwinNeverJoinsTwoServicesOfOneDevice(t *testing.T) {
	// Two services of the same name and input on a device of a pair, nothing on the other device.
	s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, "", "a", "b")
	s.tsx("a", "TSX", tsxOpt{})
	s.tsx("a", "TSX", tsxOpt{})
	if n := len(s.run().Services.Services); n != 2 {
		t.Fatalf("%d services", n)
	}
}

func TestNameTwinKeysWin(t *testing.T) {
	syncKey := func(v string) Key { return Key{Type: "sync_id", Value: v, Direction: DirIn} }
	// 1. A sync_id that differs between two services of the same name and input: the name twin is dropped.
	s := newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, "", "a", "b")
	_, ia, _ := s.tsx("a", "TSX", tsxOpt{keys: []Key{syncKey("S1")}})
	s.tsx("b", "TSX", tsxOpt{keys: []Key{syncKey("S2")}})
	if n := len(s.run().Services.Services); n != 2 {
		t.Fatalf("different sync_id: %d services", n)
	}
	ex, _ := Explain(s.snapshot(), s.byID(ia).attrSource(s))
	if len(ex.Twins) != 1 || ex.Twins[0].Result != "dropped" {
		t.Fatalf("%+v", ex.Twins)
	}
	// 2. The same sync_id: joined by the sync_id as before (one twin edge, not two).
	s = newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, "", "a", "b")
	s.tsx("a", "TSX", tsxOpt{keys: []Key{syncKey("S1")}})
	s.tsx("b", "TSX", tsxOpt{keys: []Key{syncKey("S1")}})
	if out := s.run(); len(out.Services.Services) != 1 || out.Services.Services[0].Twins != 1 {
		t.Fatalf("same sync_id: %v %+v", serviceSummary(out), out.Services.Services[0].Twins)
	}
	// 3. A different channel_id.
	s = newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, "", "a", "b")
	s.tsx("a", "TSX", tsxOpt{keys: []Key{chanKey("in", "CH1")}})
	s.tsx("b", "TSX", tsxOpt{keys: []Key{chanKey("in", "CH2")}})
	if n := len(s.run().Services.Services); n != 2 {
		t.Fatalf("different channel_id: %d services", n)
	}
	// 4. A service that sync_id has joined to another one is not joined by name as well: a1 is the sync twin of b2
	//    (other name), and a1 has the name and the input of b1.
	s = newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, "", "a", "b")
	_, ia1, _ := s.tsx("a", "TSX", tsxOpt{keys: []Key{syncKey("S9")}})
	_, ib1, _ := s.tsx("b", "TSX", tsxOpt{})
	_, ib2, _ := s.tsx("b", "OTHER", tsxOpt{port: 10002, keys: []Key{syncKey("S9")}})
	out := s.run()
	if !joined(out, ia1, ib2) || joined(out, ia1, ib1) {
		t.Fatalf("sync verdict must win: %v", serviceSummary(out))
	}
	// 5. The sync_id on one side only is no contradiction.
	s = newScenario().device("a", "10.1.0.1").device("b", "10.1.0.2").pair("g", HAPair, "", "a", "b")
	s.tsx("a", "TSX", tsxOpt{keys: []Key{syncKey("S1")}})
	s.tsx("b", "TSX", tsxOpt{})
	if n := len(s.run().Services.Services); n != 1 {
		t.Fatalf("sync_id on one side: %d services", n)
	}
}

// A never_merge override still holds.
func TestNameTwinHonoursNeverMerge(t *testing.T) {
	s, in, _ := lab(HAModeActiveActive)
	s.ovr = []Override{{ID: "o", Type: "never_merge", EntityIDs: []string{in[0], in[1]}}}
	if n := len(s.run().Services.Services); n != 2 {
		t.Fatalf("%d services", n)
	}
}

func TestNameTwinExplain(t *testing.T) {
	s, _, _ := lab(HAModeActiveActive)
	var src string
	for _, e := range s.ents {
		if e.Kind == vdcm.KindSource && e.VDCMID == "a" {
			src = e.ID
		}
	}
	ex, ok := Explain(s.snapshot(), src)
	if !ok || len(ex.Twins) != 1 {
		t.Fatalf("%+v", ex)
	}
	tw := ex.Twins[0]
	if tw.Result != "twin" || tw.Method != "name_and_input" || tw.Group != "grp-g" || tw.Mode != HAModeActiveActive || tw.Partner == nil ||
		tw.Keys.Device != "a" || tw.Partner.Device != "b" || tw.Keys.Name != "tsx" ||
		len(tw.Keys.Inputs) != 1 || tw.Keys.Inputs[0].Address != "listener :10000" || tw.Keys.Inputs[0].Protocol != "SRT" || tw.Keys.Inputs[0].ServiceID != 1 {
		t.Fatalf("%+v", tw)
	}
	sum := strings.Join(ex.Summary, "\n")
	if !strings.Contains(sum, "twin by name and input within HA pair grp-g") || !strings.Contains(sum, "listener :10000") {
		t.Fatalf("summary: %v", ex.Summary)
	}
	// Switched off, Explain says nothing about it.
	snap := s.snapshot()
	snap.NoNameTwin = true
	if ex, _ := Explain(snap, src); len(ex.Twins) != 0 {
		t.Fatalf("%+v", ex.Twins)
	}
}

// The result does not depend on the order of the input, and a run twice gives the same services.
func TestNameTwinIsDeterministic(t *testing.T) {
	s, _, _ := lab(HAModeActiveActive)
	s.tsx("a", "OTHER", tsxOpt{port: 11000})
	s.tsx("b", "OTHER", tsxOpt{port: 11000})
	s.tsx("a", "AMBIG", tsxOpt{port: 12000})
	s.tsx("a", "AMBIG", tsxOpt{port: 12001})
	s.tsx("b", "AMBIG", tsxOpt{port: 12000})
	want := summarise(s.run())
	for seed := int64(1); seed <= 5; seed++ {
		if got := summarise(Run(s.shuffled(seed))); !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d:\n%v\n%v", seed, got, want)
		}
	}
	if len(want) != 5 { // lab TSX, OTHER (joined), AMBIG x3 (nothing joined)
		t.Fatalf("%v", want)
	}
}

// Sticky and split: the stored service of the pair keeps its identity when the twin joins, and the pieces split again
// when the group goes away.
func TestNameTwinMergeAndSplitIdentity(t *testing.T) {
	s, in, _ := lab(HAModeActiveActive)
	// Before the join (rule off) the two services are stored.
	off := s.snapshot()
	off.NoNameTwin = true
	offOut := Run(off)
	var have []ExistingService
	for i, x := range offOut.Services.Services {
		id := fmt.Sprintf("svc-%d", i+1)
		have = append(have, ExistingService{ID: id, Anchor: x.Anchor, Name: x.Name, NameSource: "derived", Members: x.Members, CreatedAt: testTime(i)})
	}
	sort.Slice(have, func(i, j int) bool { return have[i].ID < have[j].ID })
	// On: one service; the older stored one is kept, the other is retired with forwarded_to.
	on := s.snapshot()
	on.Services = have
	out := Run(on)
	if len(out.Services.Services) != 1 || len(out.Plan.Keep) != 1 || len(out.Plan.Create) != 0 || len(out.Plan.Retire) != 1 {
		t.Fatalf("keep %d create %d retire %d", len(out.Plan.Keep), len(out.Plan.Create), len(out.Plan.Retire))
	}
	keeper := out.Plan.Keep[0].Existing.ID
	if r := out.Plan.Retire[0]; r.ForwardTo != keeper || r.ID == keeper {
		t.Fatalf("retire %+v keeper %s", r, keeper)
	}
	// Stored as one: it stays one while the rule holds (no churn) ...
	one := on
	one.Services = []ExistingService{{ID: keeper, Anchor: out.Services.Services[0].Anchor, Name: out.Services.Services[0].Name, NameSource: "derived", Members: out.Services.Services[0].Members, CreatedAt: testTime(0)}}
	again := Run(one)
	if len(again.Plan.Keep) != 1 || len(again.Plan.Create) != 0 || len(again.Plan.Retire) != 0 {
		t.Fatalf("churn: keep %d create %d retire %d", len(again.Plan.Keep), len(again.Plan.Create), len(again.Plan.Retire))
	}
	// ... and splits when the group goes away: the keeper keeps the part it holds most of, the other part is created.
	split := one
	split.Devices = append([]Device(nil), one.Devices...)
	for i := range split.Devices {
		split.Devices[i].HAGroup, split.Devices[i].HAType, split.Devices[i].HAMode = "", "", ""
	}
	sp := Run(split)
	if len(sp.Services.Services) != 2 || len(sp.Plan.Keep) != 1 || len(sp.Plan.Create) != 1 || len(sp.Plan.Retire) != 0 {
		t.Fatalf("split: services %d keep %d create %d retire %d", len(sp.Services.Services), len(sp.Plan.Keep), len(sp.Plan.Create), len(sp.Plan.Retire))
	}
	events := 0
	for _, e := range sp.Plan.Events {
		if e.Change == "split" {
			events++
		}
	}
	if events != 2 {
		t.Fatalf("split events: %d", events)
	}
	_ = in
}

func testTime(i int) time.Time { return time.Date(2026, 11, 1, 0, 0, i, 0, time.UTC) }

// typedPairs declares the type of every HA group of a snapshot the way a database does (test/corpusdb): two devices
// make a pair, more make a pool. The corpus files predate the name twin and carry no type, so without this the rule
// never looks at them.
func typedPairs(snap Snapshot) Snapshot {
	n := map[string]int{}
	for _, d := range snap.Devices {
		if d.HAGroup != "" {
			n[d.HAGroup]++
		}
	}
	snap.Devices = append([]Device(nil), snap.Devices...)
	for i, d := range snap.Devices {
		switch {
		case d.HAGroup == "":
		case n[d.HAGroup] == 2:
			snap.Devices[i].HAType, snap.Devices[i].HAMode = HAPair, HAModeActiveStandby
		default:
			snap.Devices[i].HAType = HAPool
		}
	}
	return snap
}

// namePairFixtures are the corpora in which the name twin is meant to change something; every other corpus must come
// out identical with the rule on and off, even with its HA groups declared as pairs.
var namePairFixtures = map[string]bool{"pair_name_twin_tsx": true}

// TestNameTwinChangesNoExistingCorpus is the before/after proof: every corpus, in the legacy and the groups model, with
// its HA groups typed as a database types them, gives the same links, services (name, devices, stages, twins,
// members), classes and plan (service IDs kept, created, retired) with the rule off and on.
func TestNameTwinChangesNoExistingCorpus(t *testing.T) {
	for _, name := range corpusNames(t) {
		for _, model := range []string{"", anchorModelGroups} {
			snap := typedPairs(loadCorpus(t, name).Snapshot())
			snap.Model = model
			off := snap
			off.NoNameTwin = true
			// The stored services are the ones the rule-off run made, so the plan says what the rule would do to them.
			for i, x := range Run(off).Services.Services {
				off.Services = append(off.Services, ExistingService{ID: fmt.Sprintf("s%04d", i), Anchor: x.Anchor, Name: x.Name, NameSource: "derived", Members: x.Members, CreatedAt: testTime(i)})
			}
			offOut := Run(off)
			on := snap
			on.NoNameTwin = false
			on.Services = off.Services
			onOut := Run(on)
			same := Golden(off) == Golden(on) && reflect.DeepEqual(offOut.Services, onOut.Services) && reflect.DeepEqual(offOut.Plan, onOut.Plan) &&
				reflect.DeepEqual(offOut.Links, onOut.Links)
			if namePairFixtures[name] {
				if same {
					t.Errorf("%s (%q): the rule changes nothing in the fixture made for it", name, model)
				}
				continue
			}
			if !same {
				t.Errorf("%s (%q): the name twin changes an existing corpus\n--- off ---\n%s\n--- on ---\n%s", name, model, firstLines(Golden(off), 80), firstLines(Golden(on), 80))
			}
		}
	}
}

// The fixture itself: two services without the rule, one pair service with it, in both models.
func TestNameTwinFixtureBeforeAfter(t *testing.T) {
	for _, model := range []string{"", anchorModelGroups} {
		snap := loadCorpus(t, "pair_name_twin_tsx").Snapshot()
		snap.Model = model
		on := Run(snap)
		snap.NoNameTwin = true
		off := Run(snap)
		if len(off.Services.Services) != 2 || len(on.Services.Services) != 1 || on.Services.Services[0].Twins != 1 || on.Services.Services[0].Stages != 1 {
			t.Errorf("model %q: off %d services, on %d", model, len(off.Services.Services), len(on.Services.Services))
		}
	}
}

// In the corpora that hold pairs (the Pylon DGW and Encoders pairs of the lab), the other twin keys already join
// every service of the pair, so the name twin only agrees: its verdict is "twin" for each of them and it adds no edge.
func TestNameTwinOnlyAgreesWithTheExistingPairs(t *testing.T) {
	for _, name := range []string{"pylon_backup_source", "whole_lab"} {
		snap := typedPairs(loadCorpus(t, name).Snapshot())
		out := Run(snap)
		in := ServiceInput{Devices: snap.Devices, Entities: snap.Entities, Edges: snap.Edges, Links: out.Links, Eff: out.Eff}
		segs, segsOf, byID := buildSegments(in)
		tw := nameTwins(in, segs, byID, twinEdges(in, segs, segsOf, byID))
		if len(tw.verdict) == 0 {
			t.Errorf("%s: the name twin saw no segment of a pair", name)
		}
		if len(tw.Edges) != 0 {
			t.Errorf("%s: the name twin adds %d edges to a corpus whose pairs are joined already", name, len(tw.Edges))
		}
		for i, v := range tw.verdict {
			if v.Result != "twin" {
				t.Errorf("%s: segment %s: %s (%s)", name, segs[i].key, v.Result, v.Reason)
			}
		}
	}
}

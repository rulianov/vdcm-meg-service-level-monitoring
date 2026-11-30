package path

import (
	"encoding/json"
	"math/rand"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// receiver adds a receive-only input to the fixture: a source and the input service under it, role "receiver", no
// output. This is "AP Bot" at MUX 01 and MUX 02.
func (f *fixture) receiver(dev, tag, addr string) (src, in string) {
	src, in = tag+"-src", tag+"-in"
	f.member(Member{ID: src, VDCMID: dev, Kind: vdcm.KindSource, NativeID: src, Protocol: "UDP", Role: service.RoleReceiver,
		Attrs: map[string]any{"metricTS": addr}})
	f.member(Member{ID: in, VDCMID: dev, Kind: vdcm.KindInputService, NativeID: in, Name: "AP Bot", Role: service.RoleReceiver})
	f.edge(src, in, vdcm.EdgeContains, nil)
	return src, in
}

// apBot is the lab shape: a gateway sends one multicast, MUX 01 (main) and MUX 02 (backup, neither in an HA group)
// only receive it.
func apBot(mutate ...func(*fixture, gw, [2][2]string)) Input {
	f := newFixture()
	f.device("v-g", "vDCM-Source-01")
	f.device("v-1", "MUX 01", declaredRole("main", bptr(true)))
	f.device("v-2", "MUX 02", declaredRole("backup", bptr(false)))
	g := f.gateway("v-g", "g", "SRT", ":25004", "UDP", "233.31.1.1:50000")
	s1, i1 := f.receiver("v-1", "r1", "233.31.1.1:50000")
	s2, i2 := f.receiver("v-2", "r2", "233.31.1.1:50000")
	f.link("l-1", g.ts, s1, "auto", "udp:233.31.1.1:50000", false)
	f.link("l-2", g.ts, s2, "auto", "udp:233.31.1.1:50000", false)
	f.in.Functions = []string{"passthrough", "protocol_conversion"}
	for _, m := range mutate {
		m(f, g, [2][2]string{{s1, i1}, {s2, i2}})
	}
	return f.in
}

func TestReceiveOnlyIsTheEndStage(t *testing.T) {
	g := Build(apBot())
	if len(g.Stages) != 2 {
		t.Fatalf("stages: %d", len(g.Stages))
	}
	up, end := g.Stages[0], g.Stages[1]
	if up.ReceiveOnly || !end.ReceiveOnly || end.Index != 2 {
		t.Errorf("stage flags: %v %v index %d", up.ReceiveOnly, end.ReceiveOnly, end.Index)
	}
	if len(up.Hops) != 1 || up.Hops[0].VDCM.Name != "vDCM-Source-01" || up.Hops[0].ReceiveOnly {
		t.Errorf("the upstream hop changed: %+v", up.Hops)
	}
	if len(end.Hops) != 2 {
		t.Fatalf("end hops: %d", len(end.Hops))
	}
	for _, h := range end.Hops {
		if !h.ReceiveOnly || len(h.Inputs) != 1 || len(h.Outputs) != 0 || len(h.Blocks) != 0 || len(h.Lanes) != 0 {
			t.Errorf("%s: a receive-only hop is its input and nothing else: %+v", h.VDCM.Name, h)
		}
	}
	// The pair semantics are those of any stage: MUX 01 is main and active, MUX 02 the standby.
	m1, m2 := hopOf(t, g, 2, "MUX 01"), hopOf(t, g, 2, "MUX 02")
	if !m1.Active || m2.Active || m1.Leg != LegMain || m2.Leg != LegBackup || end.Redundancy != RedPair {
		t.Errorf("pair: main active=%v backup active=%v redundancy=%s", m1.Active, m2.Active, end.Redundancy)
	}
	if m1.Inputs[0].Active != true || m2.Inputs[0].Active != false {
		t.Errorf("input activity: %v %v", m1.Inputs[0].Active, m2.Inputs[0].Active)
	}
	// The link edges end at the receiving inputs and are labelled by the address.
	edges := map[string]Edge{}
	for _, e := range g.Edges {
		edges[e.ID] = e
	}
	for _, id := range []string{"x:g-ts>r1-src", "x:g-ts>r2-src"} {
		e, ok := edges[id]
		if !ok || e.Label != "233.31.1.1:50000" {
			t.Errorf("edge %s: %+v", id, e)
		}
	}
	if len(g.Unresolved) != 0 {
		t.Errorf("unresolved: %+v", g.Unresolved)
	}
}

func TestReceiveOnlyHopIsNeverTheRootOfAChainAndForcesNothing(t *testing.T) {
	// A chain A -> B plus a receiver fed from A: the receiver does not push B anywhere, and an upstream hop is not
	// moved by it. Two receivers fed from different stages both sit in the one end stage after B.
	f := newFixture()
	f.device("v-a", "A")
	f.device("v-b", "B")
	f.device("v-r", "R")
	f.device("v-s", "S")
	a := f.gateway("v-a", "a", "SRT", ":25004", "UDP", "233.1.1.1:50000")
	b := f.gateway("v-b", "b", "UDP", "233.1.1.1:50000", "UDP", "233.2.2.2:50000")
	f.link("l-ab", a.ts, b.src, "auto", "udp:233.1.1.1:50000", false)
	rs, _ := f.receiver("v-r", "r", "233.1.1.1:50000")
	ss, _ := f.receiver("v-s", "s", "233.2.2.2:50000")
	f.link("l-ar", a.ts, rs, "auto", "udp:233.1.1.1:50000", false)
	f.link("l-bs", b.ts, ss, "auto", "udp:233.2.2.2:50000", false)
	g := Build(f.in)
	if len(g.Stages) != 3 {
		t.Fatalf("stages %d: %+v", len(g.Stages), g.Stages)
	}
	if hopOf(t, g, 1, "A").ReceiveOnly || hopOf(t, g, 2, "B").ReceiveOnly {
		t.Error("the chain moved")
	}
	hopOf(t, g, 3, "R")
	hopOf(t, g, 3, "S")
	if !g.Stages[2].ReceiveOnly {
		t.Error("stage 3 should be the receive-only stage")
	}

	// Without the receivers the chain is the same two stages.
	f2 := newFixture()
	f2.device("v-a", "A")
	f2.device("v-b", "B")
	a2 := f2.gateway("v-a", "a", "SRT", ":25004", "UDP", "233.1.1.1:50000")
	b2 := f2.gateway("v-b", "b", "UDP", "233.1.1.1:50000", "UDP", "233.2.2.2:50000")
	f2.link("l-ab", a2.ts, b2.src, "auto", "udp:233.1.1.1:50000", false)
	if base := Build(f2.in); len(base.Stages) != 2 {
		t.Errorf("base stages %d", len(base.Stages))
	}
}

func TestReceiveOnlyAlarmsAreCappedAtWarning(t *testing.T) {
	in := apBot(func(f *fixture, g gw, r [2][2]string) {
		f.alarm(r[0][0], "loss", "critical")   // the receiving input loses its signal
		f.alarm(r[0][1], "etr290_p1", "major") // and its programme
		f.alarm(r[1][0], "loss", "critical")   // the standby device too
	})
	g := Build(in)
	m1, m2 := hopOf(t, g, 2, "MUX 01"), hopOf(t, g, 2, "MUX 02")
	if m1.Health != HealthWarning || m2.Health != HealthWarning {
		t.Errorf("hop health %s %s, want WARNING", m1.Health, m2.Health)
	}
	if n := m1.Inputs[0]; n.Health != HealthWarning || n.AlarmCount != 2 {
		t.Errorf("input %+v", n)
	}
	// No health bleeds upstream: the sending hop and its output stay OK.
	up := hopOf(t, g, 1, "vDCM-Source-01")
	if up.Health != HealthOK || up.Outputs[0].Health != HealthOK {
		t.Errorf("upstream hop %s / output %s", up.Health, up.Outputs[0].Health)
	}
	// The connection itself shows the receiver's state (the worse of its ends).
	for _, e := range g.Edges {
		if e.ID == "x:g-ts>r1-src" && e.Health != HealthWarning {
			t.Errorf("edge health %s", e.Health)
		}
	}
	// The loss on the receiver is its own root (nothing upstream is failing).
	if !hopOf(t, g, 2, "MUX 01").Inputs[0].RootCause {
		t.Error("a standalone loss on a receiver is its own root cause")
	}
}

func TestReceiverAlarmIsAffectedByAnUpstreamLoss(t *testing.T) {
	in := apBot(func(f *fixture, g gw, r [2][2]string) {
		f.alarm(g.ts, "loss", "critical")
		f.alarm(r[0][0], "loss", "critical")
	})
	g := Build(in)
	m1 := hopOf(t, g, 2, "MUX 01").Inputs[0]
	if m1.RootCause || m1.AffectedBy != "g-ts" {
		t.Errorf("receiver: root=%v affectedBy=%q", m1.RootCause, m1.AffectedBy)
	}
	up := hopOf(t, g, 1, "vDCM-Source-01")
	if !up.Outputs[0].RootCause || up.Outputs[0].Health != HealthAlarm {
		t.Errorf("upstream output %+v", up.Outputs[0])
	}
}

func TestReceiverOnAnUnreachableDeviceIsUnknownNotAlarm(t *testing.T) {
	in := apBot(func(f *fixture, g gw, r [2][2]string) {
		for i := range f.in.Devices {
			if f.in.Devices[i].ID == "v-1" {
				f.in.Devices[i].Reachable = false
			}
		}
	})
	g := Build(in)
	if h := hopOf(t, g, 2, "MUX 01"); h.Health != HealthUnknown || h.Inputs[0].Health != HealthUnknown {
		t.Errorf("%+v", h)
	}
	if h := hopOf(t, g, 1, "vDCM-Source-01"); h.Health != HealthOK {
		t.Errorf("the sender is %s", h.Health)
	}
}

func TestReceiveOnlyIsLeftOutOfProtection(t *testing.T) {
	// The standby receiving device takes over (MUX 01 inactive, MUX 02 active): nothing is "running on backup".
	in := apBot(func(f *fixture, g gw, r [2][2]string) {
		for i := range f.in.Devices {
			switch f.in.Devices[i].ID {
			case "v-1":
				f.in.Devices[i].NodeActive = bptr(false)
			case "v-2":
				f.in.Devices[i].NodeActive = bptr(true)
			}
		}
	})
	g := Build(in)
	if !hopOf(t, g, 2, "MUX 02").Active || hopOf(t, g, 2, "MUX 01").Active {
		t.Fatal("setup: the backup should be the active one")
	}
	for _, mode := range []string{"", "failover", "any_backup", "off"} {
		if Protected(g, mode) {
			t.Errorf("mode %q: a receiver pair switching over protects the service", mode)
		}
	}
	// The same switch on a stage that is not receive-only counts (the rule is unchanged).
	p := Build(muxPair(declaredRole("main", bptr(false)), declaredRole("backup", bptr(true))))
	if !Protected(p, "failover") {
		t.Error("the normal pair no longer counts")
	}
}

func TestReceiveOnlyJSONIsAdditiveAndLeavesOtherPathsAlone(t *testing.T) {
	// Paths without a receiver keep their exact bytes (no new path version for every service on deploy).
	for name, mk := range scenarios() {
		if strings.HasPrefix(name, "receive_only") {
			continue
		}
		b, _ := json.Marshal(Build(mk()))
		if strings.Contains(string(b), "receiveOnly") || strings.Contains(string(b), "receiversOmitted") {
			t.Errorf("%s: new fields leaked into a path without receivers", name)
		}
	}
	in := apBot()
	in.ReceiversOmitted = 4
	b, _ := json.Marshal(Build(in))
	for _, want := range []string{`"receiveOnly":true`, `"receiversOmitted":4`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s in %s", want, b)
		}
	}
}

func TestReceiveOnlyOrderDoesNotMatter(t *testing.T) {
	in := apBot(func(f *fixture, g gw, r [2][2]string) { f.alarm(r[0][0], "loss", "critical") })
	want := encode(t, Build(in))
	for seed := int64(1); seed <= 8; seed++ {
		if got := encode(t, Build(shuffled(in, rand.New(rand.NewSource(seed))))); string(got) != string(want) {
			t.Fatalf("seed %d changes the path", seed)
		}
	}
}

func TestReceiverMemberAlarmInAMixedSegmentIsCapped(t *testing.T) {
	// A source that is a normal member of the hop and carries an idle input service of its own: the alarm on the
	// idle input service (role receiver) is capped, the alarm on the used one is not.
	f := newFixture()
	f.device("v-g", "G")
	f.device("v-x", "X")
	g := f.gateway("v-g", "g", "SRT", ":25004", "UDP", "233.1.1.1:50000")
	x := f.gateway("v-x", "x", "UDP", "233.1.1.1:50000", "UDP", "233.2.2.2:50000")
	f.member(Member{ID: "x-idle", VDCMID: "v-x", Kind: vdcm.KindInputService, NativeID: "x-idle", Name: "Idle", Role: service.RoleReceiver})
	f.edge(x.src, "x-idle", vdcm.EdgeContains, nil)
	f.link("l", g.ts, x.src, "auto", "udp:233.1.1.1:50000", false)
	f.alarm("x-idle", "loss", "critical")
	out := Build(f.in)
	h := hopOf(t, out, 2, "X")
	if h.ReceiveOnly || h.Inputs[0].Health != HealthWarning {
		t.Errorf("mixed hop: receiveOnly=%v input %s", h.ReceiveOnly, h.Inputs[0].Health)
	}
}

func TestWholeInputViewKeepsTheViewedServicesReceiversAsTheEndStage(t *testing.T) {
	gw, dec := halcyonPair(t)

	// The decoding service also feeds a device that only receives; the gateway service feeds another one.
	withReceiver := func(id, from, tag string) Graph {
		f := newFixture()
		f.device("v-m", "MEG Gridcast")
		f.device("v-"+tag, "Rcv "+tag)
		if id == "svc-dec" {
			labDecoder(f, "v-m", "src")
		} else {
			labGateway(f, "v-m", "src", "lt")
		}
		s, _ := f.receiver("v-"+tag, tag, "224.223.222.1:2000")
		f.link("l-"+tag, from, s, "auto", "udp:224.223.222.1:2000", false)
		f.in.ServiceID = id
		return Build(f.in)
	}
	dec2 := withReceiver("svc-dec", "d-ts-udp", "a")
	gw2 := withReceiver("svc-gw", "lt", "b")
	if !dec2.Stages[len(dec2.Stages)-1].ReceiveOnly || !gw2.Stages[len(gw2.Stages)-1].ReceiveOnly {
		t.Fatal("setup: both services have an end stage")
	}

	merged, skipped := Union(partsOf(gw2, dec2))
	if len(skipped) != 0 {
		t.Fatalf("skipped %v", skipped)
	}
	plain, _ := Union(partsOf(gw, dec))
	if len(merged.Stages) != len(plain.Stages)+1 {
		t.Fatalf("stages %d, want %d", len(merged.Stages), len(plain.Stages)+1)
	}
	end := merged.Stages[len(merged.Stages)-1]
	if !end.ReceiveOnly || len(end.Hops) != 1 || end.Hops[0].VDCM.Name != "Rcv a" || end.Index != len(merged.Stages) {
		t.Errorf("end stage %+v", end)
	}
	if got := end.Hops[0].Services; len(got) != 1 || got[0] != "svc-dec" {
		t.Errorf("owner %v", got)
	}
	for _, e := range merged.Edges {
		if strings.Contains(e.ToEntity, "b-src") || strings.Contains(e.FromEntity, "b-src") {
			t.Errorf("the other service's receiver edge %s is in the picture", e.ID)
		}
	}
	found := false
	for _, e := range merged.Edges {
		found = found || e.ToEntity == "a-src"
	}
	if !found {
		t.Error("the edge to the viewed service's receiver is missing")
	}
	if Branches(merged) != Branches(plain) {
		t.Errorf("branches %d vs %d: receivers are not branches", Branches(merged), Branches(plain))
	}
}

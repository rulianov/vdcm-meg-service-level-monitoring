package path

import (
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/redgroup"
)

// The chain behind the sender of an external leg (feed.go): what leads to the output that feeds the leg on the backup
// service's own path, in signal order, with the live health of its nodes.

func feedKinds(f *redgroup.LegFeed) string {
	var out []string
	for _, n := range f.Nodes {
		out = append(out, n.Kind+":"+n.EntityID)
	}
	return strings.Join(out, " ")
}

func TestFeedChainIsTheProgrammeInSignalOrder(t *testing.T) {
	in := jackpotFixture(true)
	g := Build(in)
	f := feedChainOf(g, &in, "j-ts", nil)
	if f == nil {
		t.Fatal("no chain")
	}
	got := feedKinds(f)
	// Encoder gateway first (stage 1), then the Source gateway; the other output of Source (k-ts) is not in it.
	if !strings.HasPrefix(got, "input:e-src ") || !strings.Contains(got, " output:e-ts input:j-src ") || !strings.HasSuffix(got, " output:j-ts") {
		t.Fatalf("chain %s", got)
	}
	if strings.Contains(got, "k-") || strings.Contains(got, "x-inB") || strings.Contains(got, viaB) {
		t.Fatalf("only the chain of that programme, not the rest of the device nor the receiver: %s", got)
	}
	for _, n := range f.Nodes {
		if n.Health != redgroup.FeedOK || n.VDCMName == "" || n.VDCMID == "" || n.Label == "" {
			t.Fatalf("node %+v", n)
		}
	}
	t.Logf("chain: %s", got)
	if f.Health != redgroup.FeedOK || len(f.Reasons) != 0 {
		t.Fatalf("a healthy chain: %+v", f)
	}
	// the output that is not drawn gives no chain
	if feedChainOf(g, &in, "nope", nil) != nil {
		t.Fatal("an output the path does not draw has no chain")
	}
}

func TestFeedChainHealthAndReasons(t *testing.T) {
	alarm := feedAlarm{name: "Service Loss", severity: "critical", category: "loss"}
	t.Run("an alarm on the output: ALARM with the alarm text", func(t *testing.T) {
		in := jackpotFixture(false, func(f *fixture) { f.alarm("j-svc", "loss", "critical") })
		f := feedChainOf(Build(in), &in, "j-ts", map[string][]feedAlarm{"j-svc": {alarm}})
		if f.Health != redgroup.FeedAlarm || len(f.Reasons) == 0 || !strings.Contains(f.Reasons[0], "alarm Service Loss (critical)") || !strings.Contains(f.Reasons[0], "xCoder 01") && !strings.Contains(f.Reasons[0], "Source") {
			t.Fatalf("%+v", f)
		}
		bad := 0
		for _, n := range f.Nodes {
			if n.Health == redgroup.FeedAlarm {
				bad++
				if n.EntityID != "j-ts" {
					t.Errorf("the alarm sits on the output: %+v", n)
				}
			}
		}
		if bad != 1 {
			t.Fatalf("%d nodes in ALARM: %+v", bad, f.Nodes)
		}
	})
	t.Run("a warning on the input: WARNING", func(t *testing.T) {
		in := jackpotFixture(false, func(f *fixture) { f.alarm("j-src", "redundancy", "minor") })
		f := feedChainOf(Build(in), &in, "j-ts", map[string][]feedAlarm{"j-src": {{name: "Stream Error", severity: "minor", category: "redundancy"}}})
		if f.Health != redgroup.FeedWarning || !strings.Contains(strings.Join(f.Reasons, "|"), "alarm Stream Error (minor)") {
			t.Fatalf("%+v", f)
		}
	})
	t.Run("two alarms on a node: the worse one is named, the count follows", func(t *testing.T) {
		in := jackpotFixture(false, func(f *fixture) { f.alarm("j-svc", "loss", "critical") })
		warn := feedAlarm{name: "Minor thing", severity: "minor", category: "redundancy"}
		f := feedChainOf(Build(in), &in, "j-ts", map[string][]feedAlarm{"j-svc": {warn, alarm}})
		if !strings.Contains(f.Reasons[0], "alarm Service Loss (critical) and 1 more") {
			t.Fatalf("%v", f.Reasons)
		}
	})
	t.Run("a device that does not answer: UNKNOWN, the reason says so", func(t *testing.T) {
		in := jackpotFixture(true, func(f *fixture) {
			for i := range f.in.Devices {
				if f.in.Devices[i].ID == "v-e" {
					f.in.Devices[i].Reachable = false
				}
			}
		})
		f := feedChainOf(Build(in), &in, "j-ts", nil)
		if f.Health != redgroup.FeedUnknown || !strings.Contains(strings.Join(f.Reasons, "|"), "unknown: the device does not answer") {
			t.Fatalf("%+v", f)
		}
		for _, n := range f.Nodes {
			if (n.VDCMName == "Encoder") != (n.Health == redgroup.FeedUnknown) {
				t.Errorf("only the nodes of the unreachable device are unknown: %+v", n)
			}
		}
	})
	t.Run("an alarm and an unreachable device: the alarm wins", func(t *testing.T) {
		in := jackpotFixture(true, func(f *fixture) {
			f.alarm("j-svc", "loss", "critical")
			for i := range f.in.Devices {
				if f.in.Devices[i].ID == "v-e" {
					f.in.Devices[i].Reachable = false
				}
			}
		})
		f := feedChainOf(Build(in), &in, "j-ts", map[string][]feedAlarm{"j-svc": {alarm}})
		if f.Health != redgroup.FeedAlarm || len(f.Reasons) < 2 {
			t.Fatalf("one reason per unhealthy node: %+v", f)
		}
	})
	t.Run("the alarm of another output of the device is not the chain's", func(t *testing.T) {
		in := jackpotFixture(false, func(f *fixture) { f.alarm("k-ts", "loss", "critical") })
		f := feedChainOf(Build(in), &in, "j-ts", nil)
		if f.Health != redgroup.FeedOK {
			t.Fatalf("%+v", f)
		}
	})
}

// What does not carry is not part of the chain: an input that is not carrying, the standby device of a pair.
func TestFeedChainSkipsWhatDoesNotCarry(t *testing.T) {
	in := jackpotFixture(false)
	g := Build(in)
	for si := range g.Stages {
		for hi := range g.Stages[si].Hops {
			for ii := range g.Stages[si].Hops[hi].Inputs {
				g.Stages[si].Hops[hi].Inputs[ii].Active = false
				g.Stages[si].Hops[hi].Inputs[ii].Health = HealthAlarm
			}
		}
	}
	f := feedChainOf(g, &in, "j-ts", nil)
	if f == nil || f.Health != redgroup.FeedOK || strings.Contains(feedKinds(f), "input:") {
		t.Fatalf("a standby input of the backup service's own redundancy is not the chain: %+v", f)
	}
	// the standby hop of a pair
	g = Build(jackpotFixture(false))
	hop := g.Stages[0].Hops[0]
	twin := hop
	twin.Active = false
	twin.VDCM = VDCMRef{ID: "v-twin", Name: "Source twin", Reachable: true}
	twin.Inputs = append([]Node(nil), hop.Inputs...)
	for i := range twin.Inputs {
		twin.Inputs[i].Health = HealthAlarm
	}
	g.Stages[0].Hops = append(g.Stages[0].Hops, twin)
	f = feedChainOf(g, &in, "j-ts", nil)
	for _, n := range f.Nodes {
		if n.VDCMID == "v-twin" {
			t.Fatalf("the standby device of a pair does not carry the programme: %+v", n)
		}
	}
	if f.Health != redgroup.FeedOK {
		t.Fatalf("%+v", f)
	}
}

func TestFeedCarrierMapsAlarmsToTheirNode(t *testing.T) {
	in := jackpotFixture(false)
	for id, want := range map[string]string{"j-svc": "j-ts", "j-in": "j-src", "j-ts": "j-ts", "j-src": "j-src", "unknown-id": "unknown-id"} {
		if got := feedCarrier(&in, id); got != want {
			t.Errorf("%s -> %s, want %s", id, got, want)
		}
	}
	x := newFixture()
	xc := x.xcoder("v-x", "x", "233.1.1.1:50000", "", nil, nil)
	if got := feedCarrier(&x.in, "x-prof0"); got != xc.proc {
		t.Errorf("a profile shows on its processing service: %s", got)
	}
	if got := feedCarrier(&x.in, "x-hls"); got != xc.pkg {
		t.Errorf("a packager format shows on its packager: %s", got)
	}
}

func TestFeedHoldDown(t *testing.T) {
	resetFeedHolds()
	key := feedHoldKey{"g", 1}
	t0 := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	mk := func(h string) *redgroup.LegFeed { return &redgroup.LegFeed{Health: h, Reasons: []string{h}} }

	if f := holdFeed(key, mk("OK"), t0); f.Health != "OK" {
		t.Fatalf("%+v", f)
	}
	if f := holdFeed(key, mk("ALARM"), t0.Add(5*time.Second)); f.Health != "ALARM" {
		t.Fatal("a worse chain is taken at once")
	}
	if f := holdFeed(key, mk("OK"), t0.Add(10*time.Second)); f.Health != "ALARM" || f.Reasons[0] != "ALARM" {
		t.Fatalf("the chain looks better for 5 s: still ALARM, with its reasons: %+v", f)
	}
	if f := holdFeed(key, mk("WARNING"), t0.Add(20*time.Second)); f.Health != "ALARM" {
		t.Fatal("still held at 15 s")
	}
	if f := holdFeed(key, mk("OK"), t0.Add(34*time.Second)); f.Health != "ALARM" {
		t.Fatal("29 s after the last ALARM")
	}
	if f := holdFeed(key, mk("OK"), t0.Add(36*time.Second)); f.Health != "OK" {
		t.Fatalf("30 s without a worse sample: released, %+v", f)
	}
	// a flap restarts the hold
	holdFeed(key, mk("WARNING"), t0.Add(40*time.Second))
	holdFeed(key, mk("OK"), t0.Add(50*time.Second))
	if f := holdFeed(key, mk("OK"), t0.Add(60*time.Second)); f.Health != "WARNING" {
		t.Fatal("held from the last WARNING at 40 s")
	}
	if f := holdFeed(key, mk("OK"), t0.Add(71*time.Second)); f.Health != "OK" {
		t.Fatal("released at 31 s")
	}
	// legs are independent
	if f := holdFeed(feedHoldKey{"g", 2}, mk("OK"), t0.Add(72*time.Second)); f.Health != "OK" {
		t.Fatal("another leg has its own hold")
	}
}

func TestNormFeedHealth(t *testing.T) {
	for in, want := range map[string]string{"OK": "OK", "alarm": "ALARM", "WARNING": "WARNING", "UNKNOWN": "UNKNOWN", "MAINTENANCE": "OK", "": "OK"} {
		if got := normFeedHealth(in); got != want {
			t.Errorf("%q -> %q", in, got)
		}
	}
}

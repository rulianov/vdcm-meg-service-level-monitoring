package splice

import (
	"context"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/redgroup"
)

var t0 = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

func st(state string, since, observed time.Time) redgroup.SpliceState {
	return redgroup.SpliceState{ServiceEntityID: "e", State: state, Since: since, ObservedAt: observed}
}

func TestInInsertionNeedsAFreshInsertion(t *testing.T) {
	cases := []struct {
		name string
		s    redgroup.SpliceState
		want bool
	}{
		{"insertion, fresh", st(StateInsertion, t0.Add(-time.Minute), t0.Add(-10*time.Second)), true},
		{"insertion, stale", st(StateInsertion, t0.Add(-time.Hour), t0.Add(-FreshFor-time.Second)), false},
		{"insertion, never observed", st(StateInsertion, time.Time{}, time.Time{}), false},
		{"primary", st(StatePrimary, t0.Add(-time.Hour), t0), false},
		{"alternate is a program switch, not an insertion", st(StateAlternate, t0.Add(-time.Hour), t0), false},
		{"unknown", st(StateUnknown, time.Time{}, t0), false},
	}
	for _, c := range cases {
		if got := InInsertion(c.s, t0); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSplicingIsAnyInsertion(t *testing.T) {
	prim := st(StatePrimary, t0.Add(-time.Hour), t0)
	ins := st(StateInsertion, t0.Add(-time.Minute), t0)
	if Splicing(nil, t0) || Splicing([]redgroup.SpliceState{prim}, t0) {
		t.Fatal("no insertion, no splicing")
	}
	if !Splicing([]redgroup.SpliceState{prim, ins}, t0) {
		t.Fatal("one channel in insertion is splicing")
	}
}

func TestDuringSplice(t *testing.T) {
	obs := t0.Add(-5 * time.Second)
	cases := []struct {
		name string
		s    []redgroup.SpliceState
		want bool
	}{
		{"none", nil, false},
		{"primary for an hour", []redgroup.SpliceState{st(StatePrimary, t0.Add(-time.Hour), obs)}, false},
		{"insertion for an hour", []redgroup.SpliceState{st(StateInsertion, t0.Add(-time.Hour), obs)}, true},
		{"splice ended 5 s ago", []redgroup.SpliceState{st(StatePrimary, t0.Add(-5*time.Second), obs)}, true},
		{"splice ended exactly RecentChange ago", []redgroup.SpliceState{st(StatePrimary, t0.Add(-RecentChange), obs)}, true},
		{"splice ended 11 s ago", []redgroup.SpliceState{st(StatePrimary, t0.Add(-RecentChange-time.Second), obs)}, false},
		{"changed to unknown 2 s ago is not a splice", []redgroup.SpliceState{st(StateUnknown, t0.Add(-2*time.Second), obs)}, false},
		{"stale insertion", []redgroup.SpliceState{st(StateInsertion, t0.Add(-time.Hour), t0.Add(-time.Hour))}, false},
		{"a second channel decides", []redgroup.SpliceState{st(StatePrimary, t0.Add(-time.Hour), obs), st(StateInsertion, t0.Add(-time.Hour), obs)}, true},
		{"since in the future (clock skew) does not count", []redgroup.SpliceState{st(StatePrimary, t0.Add(time.Minute), obs)}, false},
	}
	for _, c := range cases {
		if got := DuringSplice(c.s, t0); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestUUIDsKeepsOnlyWellFormedAndUnique(t *testing.T) {
	good := "11111111-2222-3333-4444-555555555555"
	got := uuids([]string{good, "", "x", " " + good + " ", "11111111-2222-3333-4444-55555555555G", "AAAAAAAA-2222-3333-4444-555555555555"})
	if len(got) != 2 || got[0] != good || got[1] != "aaaaaaaa-2222-3333-4444-555555555555" {
		t.Fatalf("%v", got)
	}
}

func TestDisabledMode(t *testing.T) {
	for _, m := range []string{"", " ", "Disabled", "disabled", "None"} {
		if !disabledMode(m) {
			t.Errorf("%q should be disabled", m)
		}
	}
	for _, m := range []string{"AdInsertion", "LPI", "SeamlessAlternates", "Enabled", "NGI AdInsertion"} {
		if disabledMode(m) {
			t.Errorf("%q should be on", m)
		}
	}
}

// panicReader fails the test if any device call is made.
type panicReader struct{ t *testing.T }

func (p panicReader) SpliceConfig(context.Context, string) (vdcm.SpliceConfig, bool, error) {
	p.t.Error("a device was called with the setting off")
	return vdcm.SpliceConfig{}, false, nil
}

func (p panicReader) DpiStatus(context.Context, string) (vdcm.DpiStatus, bool, error) {
	p.t.Error("a device was called with the setting off")
	return vdcm.DpiStatus{}, false, nil
}

// With the setting off (Enabled nil or false) a loop does nothing: no device call and no database access (Q is nil, so
// any access would panic).
func TestLoopsDoNothingWhileDisabled(t *testing.T) {
	for name, enabled := range map[string]func() bool{"nil": nil, "false": func() bool { return false }} {
		t.Run(name, func(t *testing.T) {
			l := &Loops{Reader: func(context.Context, string) (Reader, error) { return panicReader{t}, nil }, Enabled: enabled}
			loops := l.Factory()(collector.Target{ID: "00000000-0000-0000-0000-000000000001"})
			if len(loops) != 2 || loops[0].Name != LoopDiscover || loops[1].Name != LoopPoll {
				t.Fatalf("loops: %+v", loops)
			}
			for _, lp := range loops {
				for i := 0; i < 3; i++ {
					if err := lp.Run(context.Background()); err != nil {
						t.Fatalf("%s: %v", lp.Name, err)
					}
				}
				if lp.Class != "" {
					t.Errorf("%s has interface class %q: it must not change reachability", lp.Name, lp.Class)
				}
				if lp.Interval <= 0 || lp.Timeout <= 0 || lp.Timeout > 10*time.Minute {
					t.Errorf("%s: interval %v timeout %v", lp.Name, lp.Interval, lp.Timeout)
				}
			}
		})
	}
}

func TestLoopIntervalsAndBounds(t *testing.T) {
	if PollInterval != 30*time.Second || DefaultPerTick != 20 || DiscoverEvery != time.Hour || NotOfferedFor != time.Hour {
		t.Fatal("the documented bounds changed: update the package doc, docs/DEVICE_LOAD and this test together")
	}
	// The worst case of the poll: DefaultPerTick reads per PollInterval = 40 requests per minute = 0.67 per second.
	perMin := float64(DefaultPerTick) * float64(time.Minute/PollInterval)
	if perMin != 40 {
		t.Fatalf("worst case %v requests per minute", perMin)
	}
	l := &Loops{}
	if l.Poller().perTick() != DefaultPerTick {
		t.Fatal("default PerTick")
	}
	l2 := &Loops{PerTick: 3}
	if l2.Poller().perTick() != 3 {
		t.Fatal("PerTick not passed to the poller")
	}
}

func TestDiscovererDueSchedule(t *testing.T) {
	clk := clock.NewFake(t0)
	d := &Discoverer{Clock: clk}
	if !d.Due("v") {
		t.Fatal("a device never discovered is due")
	}
	d.note("v", true)
	if d.Due("v") {
		t.Fatal("not due right after a round")
	}
	clk.Advance(DiscoverEvery - time.Second)
	if d.Due("v") {
		t.Fatal("not due before the hour")
	}
	clk.Advance(2 * time.Second)
	if !d.Due("v") {
		t.Fatal("due after the hour")
	}
	// A failed round is retried after DiscoverRetry, not every tick.
	d.note("v", false)
	if d.Due("v") {
		t.Fatal("not due right after a failed round")
	}
	clk.Advance(DiscoverRetry + time.Second)
	if !d.Due("v") {
		t.Fatal("a failed round is retried after the retry delay")
	}
	if !d.Due("other") {
		t.Fatal("state is per device")
	}
}

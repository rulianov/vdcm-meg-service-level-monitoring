package collector

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

func TestNewValidatesConfig(t *testing.T) {
	if _, err := New(Config{Factory: func(Target) []Loop { return nil }}); err == nil {
		t.Error("missing registry accepted")
	}
	if _, err := New(Config{Registry: newFakeRegistry()}); err == nil {
		t.Error("missing factory accepted")
	}
}

func TestSingleReplicaOwnsEverything(t *testing.T) {
	var l Leaser = SingleReplica{}
	if !l.Owns(context.Background(), "anything") {
		t.Error("SingleReplica must own every target")
	}
	if l.Changes() != nil {
		t.Error("SingleReplica never signals changes")
	}
}

func TestRunOnlyOnce(t *testing.T) {
	clk := clock.NewFake(t0)
	h := newHarness(t, clk, nil, one("x", sec, func(context.Context) error { return nil }))
	if err := h.sup.Run(context.Background()); err == nil {
		t.Fatal("second Run accepted")
	}
}

func TestInvalidLoopsAreIgnored(t *testing.T) {
	clk := clock.NewFake(t0)
	var ok atomic.Int32
	factory := func(Target) []Loop {
		return []Loop{
			{Name: "", Interval: sec, Run: func(context.Context) error { return nil }},
			{Name: "no-interval", Run: func(context.Context) error { return nil }},
			{Name: "no-run", Interval: sec},
			{Name: "good", Interval: sec, Run: func(context.Context) error { ok.Add(1); return nil }},
			{Name: "good", Interval: sec, Run: func(context.Context) error { t.Error("duplicate ran"); return nil }},
		}
	}
	h := newHarness(t, clk, []Target{enabled("a")}, factory)
	h.waitCompletions("a", "good", 1)
	if got := len(h.sup.Status()); got != 1 {
		t.Fatalf("%d loops running, want 1", got)
	}
}

// A black-holed vDCM must not delay any other: 50 targets, one blocks until
// its context is cancelled.
func TestBlockedTargetDoesNotDelayOthers(t *testing.T) {
	const n = 50
	clk := clock.NewFake(t0)
	counts := make([]atomic.Int32, n)
	blockedCancelled := make(chan struct{})
	var targets []Target
	for i := range n {
		targets = append(targets, enabled(fmt.Sprintf("v%02d", i)))
	}
	index := func(id string) int {
		var i int
		fmt.Sscanf(id, "v%d", &i)
		return i
	}
	factory := func(tg Target) []Loop {
		i := index(tg.ID)
		return []Loop{{Name: "poll", Interval: 10 * sec, Timeout: time.Hour, Run: func(ctx context.Context) error {
			counts[i].Add(1)
			if i == 0 {
				<-ctx.Done()
				close(blockedCancelled)
				return ctx.Err()
			}
			return nil
		}}}
	}
	var seq atomic.Int64
	h := newHarness(t, clk, targets, factory, func(c *Config) {
		// Spread the first runs over the interval, deterministically.
		c.Rand = fnRand(func(max int64) int64 { return (seq.Add(1) * 190 * int64(time.Millisecond)) % max })
	})
	h.waitFor("all loops scheduled", func() bool {
		sched := 0
		for _, s := range h.sup.Status() {
			if s.Scheduled {
				sched++
			}
		}
		return sched == n
	})

	const rounds = 4
	for round := 1; round <= rounds; round++ {
		clk.Advance(10 * sec)
		for i := 1; i < n; i++ {
			h.waitCompletions(fmt.Sprintf("v%02d", i), "poll", uint64(round))
		}
		for i := 1; i < n; i++ {
			if got := counts[i].Load(); got != int32(round) {
				t.Fatalf("round %d: v%02d ran %d times", round, i, got)
			}
		}
	}
	if got := counts[0].Load(); got != 1 {
		t.Fatalf("blocked target started %d runs, want 1", got)
	}
	st, _ := h.status("v00", "poll")
	if st.Skips != rounds-1 {
		t.Fatalf("blocked target skips = %d, want %d", st.Skips, rounds-1)
	}
	h.stop()
	select {
	case <-blockedCancelled:
	default:
		t.Fatal("blocked run was not cancelled on shutdown")
	}
}

func TestDisablingTargetStopsLoopsAndReenablingRestarts(t *testing.T) {
	clk := clock.NewFake(t0)
	var calls callLog
	cancelled := make(chan struct{}, 1)
	var blockA atomic.Bool
	factory := func(tg Target) []Loop {
		return []Loop{{Name: "poll", Interval: 10 * sec, Timeout: time.Hour, Run: func(ctx context.Context) error {
			calls.add(clk.Now())
			if tg.ID == "a" && blockA.Load() {
				<-ctx.Done()
				cancelled <- struct{}{}
				return ctx.Err()
			}
			return nil
		}}}
	}
	h := newHarness(t, clk, []Target{enabled("a"), enabled("b")}, factory)
	h.waitCompletions("a", "poll", 1)
	h.waitCompletions("b", "poll", 1)

	// Disable "a" while one of its runs is in flight: the run is cancelled.
	blockA.Store(true)
	clk.Advance(10 * sec)
	h.waitStarts("a", "poll", 2)
	h.waitCompletions("b", "poll", 2)
	a := enabled("a")
	a.Enabled = false
	h.reg.set(a, enabled("b"))
	h.waitTargets("b")
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight run of the disabled target was not cancelled")
	}
	if _, ok := h.status("a", "poll"); ok {
		t.Fatal("a is still listed")
	}

	blockA.Store(false)
	before := calls.count()
	clk.Advance(10 * sec)
	h.waitCompletions("b", "poll", 3)
	settle()
	if got := calls.count() - before; got != 1 {
		t.Fatalf("%d runs after disabling a, want only b's", got)
	}

	// Re-enable: a starts again from scratch.
	h.reg.set(enabled("a"), enabled("b"))
	h.waitTargets("a", "b")
	st := h.waitCompletions("a", "poll", 1)
	if st.Starts != 1 {
		t.Fatalf("restarted runner status = %+v", st)
	}
	clk.Advance(10 * sec)
	h.waitCompletions("a", "poll", 2)
}

func TestRegistryChangeAddsAndRemovesTargets(t *testing.T) {
	clk := clock.NewFake(t0)
	var created atomic.Int32
	factory := func(tg Target) []Loop {
		created.Add(1)
		return []Loop{{Name: "poll", Interval: 10 * sec, Run: func(context.Context) error { return nil }}}
	}
	h := newHarness(t, clk, []Target{enabled("a")}, factory)
	h.waitTargets("a")

	h.reg.set(enabled("a"), enabled("b"))
	h.waitTargets("a", "b")
	h.waitCompletions("b", "poll", 1)
	if created.Load() != 2 {
		t.Fatalf("factory called %d times, want 2 (a unchanged)", created.Load())
	}

	h.reg.set(enabled("b")) // a removed
	h.waitTargets("b")
	if created.Load() != 2 {
		t.Fatalf("factory called %d times after removal", created.Load())
	}
}

func TestChangedTargetRestartsItsLoops(t *testing.T) {
	clk := clock.NewFake(t0)
	var seen sync.Map // revision -> run count
	factory := func(tg Target) []Loop {
		return []Loop{{Name: "poll", Interval: 10 * sec, Run: func(context.Context) error {
			v, _ := seen.LoadOrStore(tg.Revision, new(atomic.Int32))
			v.(*atomic.Int32).Add(1)
			return nil
		}}}
	}
	a := enabled("a")
	h := newHarness(t, clk, []Target{a}, factory)
	h.waitCompletions("a", "poll", 1)

	a.Revision = 1
	a.Address = "10.0.0.9"
	h.reg.set(a)
	h.waitFor("restart", func() bool {
		st, ok := h.status("a", "poll")
		return ok && st.Completions >= 1 && st.Starts == 1 && st.Scheduled && h.sup.Syncs() >= 2
	})
	clk.Advance(10 * sec)
	h.waitCompletions("a", "poll", 2)
	// Old revision ran only before the restart; new revision runs afterwards.
	v0, _ := seen.Load(int64(0))
	v1, _ := seen.Load(int64(1))
	if v0 == nil || v1 == nil || v0.(*atomic.Int32).Load() != 1 {
		t.Fatalf("revision runs: old=%v new=%v", v0, v1)
	}
}

func TestRestartKeepsPublishedReachability(t *testing.T) {
	clk := clock.NewFake(t0)
	factory := func(Target) []Loop {
		return []Loop{{Name: "live", Class: ClassREST, Interval: 10 * sec, Run: func(context.Context) error { return nil }}}
	}
	a := enabled("a")
	h := newHarness(t, clk, []Target{a}, factory)
	h.waitCompletions("a", "live", 1)
	a.Revision = 7
	h.reg.set(a)
	h.waitFor("restart", func() bool { return h.sup.Syncs() >= 2 })
	st := h.waitCompletions("a", "live", 1)
	_ = st
	if ev := h.sink.all(); len(ev) != 1 {
		t.Fatalf("restart republished reachability: %+v", ev)
	}
}

func TestLosingOwnershipStopsLoops(t *testing.T) {
	clk := clock.NewFake(t0)
	var calls callLog
	h := newHarness(t, clk, []Target{enabled("a"), enabled("b")}, one("poll", 10*sec, func(context.Context) error {
		calls.add(clk.Now())
		return nil
	}))
	h.waitCompletions("a", "poll", 1)
	h.waitCompletions("b", "poll", 1)

	h.leaser.setOwned("a", false)
	h.waitTargets("b")
	before := calls.count()
	clk.Advance(10 * sec)
	h.waitCompletions("b", "poll", 2)
	settle()
	if got := calls.count() - before; got != 1 {
		t.Fatalf("%d runs after ownership loss, want only b's", got)
	}

	h.leaser.setOwned("a", true)
	h.waitTargets("a", "b")
	h.waitCompletions("a", "poll", 1)
}

func TestUnownedTargetIsNotStarted(t *testing.T) {
	clk := clock.NewFake(t0)
	var started atomic.Int32
	factory := func(Target) []Loop {
		started.Add(1)
		return nil
	}
	sup, err := New(Config{
		Registry: newFakeRegistry(enabled("a")), Factory: factory, Clock: clk,
		Leaser: leaserFunc(func(string) bool { return false }), ResyncInterval: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- sup.Run(ctx) }()
	for sup.Syncs() < 1 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if started.Load() != 0 || len(sup.Targets()) != 0 {
		t.Fatal("unowned target started")
	}
}

type leaserFunc func(id string) bool

func (f leaserFunc) Owns(_ context.Context, id string) bool { return f(id) }
func (leaserFunc) Changes() <-chan struct{}                 { return nil }

func TestRegistryErrorIsRetried(t *testing.T) {
	clk := clock.NewFake(t0)
	reg := newFakeRegistry(enabled("a"))
	reg.err = errors.New("db down")
	sup, err := New(Config{
		Registry: reg, Clock: clk, ResyncInterval: -1, RetryDelay: 5 * sec, Rand: zeroJitter,
		Factory: one("poll", 10*sec, func(context.Context) error { return nil }),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- sup.Run(ctx) }()
	defer func() { cancel(); <-done }()

	for sup.Syncs() < 1 {
		time.Sleep(time.Millisecond)
	}
	if len(sup.Targets()) != 0 {
		t.Fatal("started despite registry error")
	}
	reg.mu.Lock()
	reg.err = nil
	reg.mu.Unlock()
	// The retry timer is armed right after the failed sync; Advance until it
	// has fired (it may not be armed yet when the first Advance happens).
	deadline := time.Now().Add(5 * time.Second)
	for len(sup.Targets()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("registry error was not retried")
		}
		clk.Advance(5 * sec)
		time.Sleep(time.Millisecond)
	}
}

func TestResyncPicksUpSilentRegistryChange(t *testing.T) {
	clk := clock.NewFake(t0)
	h := newHarness(t, clk, nil, one("poll", 10*sec, func(context.Context) error { return nil }), func(c *Config) {
		c.ResyncInterval = time.Minute
	})
	h.reg.mu.Lock()
	h.reg.targets = []Target{enabled("a")} // no change signal
	h.reg.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for len(h.sup.Targets()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("resync did not pick up the target")
		}
		clk.Advance(time.Minute)
		time.Sleep(time.Millisecond)
	}
}

func TestShutdownLeavesNoGoroutines(t *testing.T) {
	// Let goroutines of earlier tests drain before taking the baseline.
	time.Sleep(50 * time.Millisecond)
	base := runtime.NumGoroutine()

	clk := clock.NewFake(t0)
	var targets []Target
	for i := range 10 {
		targets = append(targets, enabled(fmt.Sprintf("v%d", i)))
	}
	factory := func(tg Target) []Loop {
		hang := tg.ID == "v0"
		return []Loop{
			{Name: "fast", Interval: 10 * sec, Run: func(context.Context) error { return nil }},
			{Name: "slow", Interval: 10 * sec, Timeout: time.Hour, Run: func(ctx context.Context) error {
				if hang {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}},
		}
	}
	h := newHarness(t, clk, targets, factory)
	for _, tg := range targets {
		h.waitCompletions(tg.ID, "fast", 1)
	}
	h.waitStarts("v0", "slow", 1)
	if runtime.NumGoroutine() <= base {
		t.Fatal("expected supervisor goroutines to be running")
	}

	h.stop() // Run returning proves the WaitGroup drained
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > base+2 {
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<16)
			buf = buf[:runtime.Stack(buf, true)]
			t.Fatalf("goroutines: %d > baseline %d\n%s", runtime.NumGoroutine(), base, buf)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(h.sup.Status()) != 0 {
		t.Fatal("loops still listed after shutdown")
	}
}

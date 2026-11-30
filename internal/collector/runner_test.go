package collector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

func TestBackoffTable(t *testing.T) {
	cases := []struct {
		interval, limit time.Duration
		n               int
		want            time.Duration
	}{
		{10 * sec, 60 * sec, 1, 10 * sec},
		{10 * sec, 60 * sec, 2, 20 * sec},
		{10 * sec, 60 * sec, 3, 40 * sec},
		{10 * sec, 60 * sec, 4, 60 * sec},
		{10 * sec, 60 * sec, 50, 60 * sec},
		{5 * sec, 60 * sec, 5, 60 * sec},
		// An interval above the cap is never shortened by back-off.
		{5 * time.Minute, 5 * time.Minute, 3, 5 * time.Minute},
	}
	for _, c := range cases {
		if got := backoff(c.interval, c.limit, c.n); got != c.want {
			t.Errorf("backoff(%s,%s,%d) = %s, want %s", c.interval, c.limit, c.n, got, c.want)
		}
	}
}

func TestLoopFiresAtIntervalWithJitter(t *testing.T) {
	clk := clock.NewFake(t0)
	var calls callLog
	h := newHarness(t, clk, []Target{enabled("a")}, one("poll", 10*sec, func(context.Context) error {
		calls.add(clk.Now())
		return nil
	}), func(c *Config) {
		c.Rand = fnRand(func(n int64) int64 {
			if n != int64(10*sec) {
				t.Errorf("jitter bound = %d, want the interval", n)
			}
			return int64(3 * sec)
		})
	})
	h.waitScheduled("a", "poll")

	clk.Advance(2900 * time.Millisecond)
	settle()
	if calls.count() != 0 {
		t.Fatal("ran before its jittered start")
	}
	clk.Advance(100 * time.Millisecond)
	h.waitCompletions("a", "poll", 1)

	clk.Advance(9900 * time.Millisecond)
	settle()
	if calls.count() != 1 {
		t.Fatal("ran before the interval elapsed")
	}
	clk.Advance(100 * time.Millisecond)
	h.waitCompletions("a", "poll", 2)

	want := []time.Time{t0.Add(3 * sec), t0.Add(13 * sec)}
	got := calls.all()
	if len(got) != 2 || !got[0].Equal(want[0]) || !got[1].Equal(want[1]) {
		t.Fatalf("run times = %v, want %v", got, want)
	}
	if m := h.metrics.Loop("a", "poll"); m.Runs != 2 || m.Errors != 0 {
		t.Fatalf("metrics = %+v", m)
	}
}

func TestDefaultJitterStaysWithinInterval(t *testing.T) {
	s, err := New(Config{Registry: newFakeRegistry(), Factory: func(Target) []Loop { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	for range 2000 {
		if j := s.jitter(10 * sec); j < 0 || j >= 10*sec {
			t.Fatalf("jitter %s outside [0, 10s)", j)
		}
	}
}

func TestFailingLoopBacksOffAndRecovers(t *testing.T) {
	clk := clock.NewFake(t0)
	var calls callLog
	var n atomic.Int32
	h := newHarness(t, clk, []Target{enabled("a")}, one("poll", 10*sec, func(context.Context) error {
		calls.add(clk.Now())
		switch n.Add(1) {
		case 1, 2, 3, 4, 5, 6:
			return errBoom
		case 7:
			return nil
		default:
			return errBoom
		}
	}))

	// Run 1 happens at once (zero jitter); then the delays are 1x, 2x, 4x,
	// then capped at 60 s.
	h.waitCompletions("a", "poll", 1)
	var elapsed time.Duration
	var want = []time.Duration{0}
	for i, d := range []time.Duration{10 * sec, 20 * sec, 40 * sec, 60 * sec, 60 * sec} {
		clk.Advance(d - time.Millisecond)
		settle()
		if got := calls.count(); got != i+1 {
			t.Fatalf("run %d started %s early", got, time.Millisecond)
		}
		clk.Advance(time.Millisecond)
		h.waitCompletions("a", "poll", uint64(i+2))
		elapsed += d
		want = append(want, elapsed)
	}
	// Run 7 succeeds: the failure streak resets.
	clk.Advance(60 * sec)
	st := h.waitCompletions("a", "poll", 7)
	elapsed += 60 * sec
	want = append(want, elapsed)
	if st.ConsecutiveFailures != 0 || st.LastError != "" {
		t.Fatalf("status after recovery = %+v", st)
	}
	// After success the cadence is the plain interval again.
	clk.Advance(10 * sec)
	st = h.waitCompletions("a", "poll", 8)
	elapsed += 10 * sec
	want = append(want, elapsed)
	if st.ConsecutiveFailures != 1 {
		t.Fatalf("failures = %d, want 1", st.ConsecutiveFailures)
	}
	// And the first failure after recovery backs off by 1x only.
	clk.Advance(10 * sec)
	h.waitCompletions("a", "poll", 9)
	elapsed += 10 * sec
	want = append(want, elapsed)

	got := calls.all()
	if len(got) != len(want) {
		t.Fatalf("got %d runs, want %d", len(got), len(want))
	}
	for i := range want {
		if !got[i].Equal(t0.Add(want[i])) {
			t.Errorf("run %d at +%s, want +%s", i+1, got[i].Sub(t0), want[i])
		}
	}
	if m := h.metrics.Loop("a", "poll"); m.Runs != 9 || m.Errors != 8 {
		t.Fatalf("metrics = %+v", m)
	}
}

func TestBreakerOpensAfterFiveFailuresAndClosesOnSuccess(t *testing.T) {
	clk := clock.NewFake(t0)
	var n atomic.Int32
	h := newHarness(t, clk, []Target{enabled("a")}, one("poll", 10*sec, func(context.Context) error {
		if n.Add(1) <= 5 {
			return errBoom
		}
		return nil
	}))

	h.waitCompletions("a", "poll", 1)
	for i := 2; i <= 5; i++ {
		clk.Advance(60 * sec)
		st := h.waitCompletions("a", "poll", uint64(i))
		if i < 5 && st.Breaker != BreakerClosed {
			t.Fatalf("breaker open after %d failures", i)
		}
	}
	st, _ := h.status("a", "poll")
	if st.Breaker != BreakerOpen || st.ConsecutiveFailures != 5 {
		t.Fatalf("status = %+v, want open after 5 failures", st)
	}
	if got := h.metrics.Loop("a", "poll").Breaker; got != BreakerOpen {
		t.Fatalf("metric breaker = %v", got)
	}

	// Open: a probe, once per back-off period (60 s here), that closes the
	// breaker when it succeeds.
	clk.Advance(59 * sec)
	settle()
	if n.Load() != 5 {
		t.Fatal("probed before the back-off period elapsed")
	}
	clk.Advance(sec)
	st = h.waitCompletions("a", "poll", 6)
	if st.Breaker != BreakerClosed || st.ConsecutiveFailures != 0 {
		t.Fatalf("status = %+v, want closed", st)
	}
	if got := h.metrics.Loop("a", "poll").Breaker; got != BreakerClosed {
		t.Fatalf("metric breaker = %v", got)
	}
}

func TestOverlapGuardSkipsTicks(t *testing.T) {
	clk := clock.NewFake(t0)
	release := make(chan struct{})
	var runs atomic.Int32
	factory := func(Target) []Loop {
		return []Loop{{Name: "slow", Interval: 10 * sec, Timeout: time.Hour, Run: func(ctx context.Context) error {
			if runs.Add(1) == 1 {
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			return nil
		}}}
	}
	h := newHarness(t, clk, []Target{enabled("a")}, factory)
	h.waitStarts("a", "slow", 1)

	clk.Advance(10 * sec)
	h.waitLoop("a", "slow", func(s LoopStatus) bool { return s.Skips >= 1 })
	clk.Advance(10 * sec)
	st := h.waitLoop("a", "slow", func(s LoopStatus) bool { return s.Skips >= 2 })
	if st.Starts != 1 || runs.Load() != 1 {
		t.Fatalf("overlapping run started: %+v", st)
	}
	if got := h.metrics.Loop("a", "slow").Skipped; got != 2 {
		t.Fatalf("skipped metric = %d, want 2", got)
	}

	close(release)
	h.waitCompletions("a", "slow", 1)
	// Skipped ticks are not caught up: the next run is one interval after the
	// last skipped tick.
	clk.Advance(10 * sec)
	st = h.waitCompletions("a", "slow", 2)
	if st.Starts != 2 || st.Skips != 2 {
		t.Fatalf("status = %+v", st)
	}
}

func TestRunTimeoutCancelsContext(t *testing.T) {
	clk := clock.NewFake(t0)
	started := make(chan struct{}, 1)
	var cause atomic.Value
	factory := func(Target) []Loop {
		return []Loop{{Name: "rest", Class: ClassREST, Interval: 10 * sec, Timeout: 5 * sec, Run: func(ctx context.Context) error {
			started <- struct{}{}
			<-ctx.Done()
			cause.Store(context.Cause(ctx))
			return fmt.Errorf("fetch: %w", ctx.Err())
		}}}
	}
	h := newHarness(t, clk, []Target{enabled("a")}, factory)
	<-started
	h.waitStarts("a", "rest", 1)

	clk.Advance(4999 * time.Millisecond)
	settle()
	if st, _ := h.status("a", "rest"); st.Completions != 0 {
		t.Fatal("run cancelled before its timeout")
	}
	clk.Advance(time.Millisecond)
	st := h.waitCompletions("a", "rest", 1)

	if c, _ := cause.Load().(error); !errors.Is(c, ErrRunTimeout) {
		t.Fatalf("context cause = %v, want ErrRunTimeout", c)
	}
	if !strings.Contains(st.LastError, "timed out") {
		t.Fatalf("LastError = %q", st.LastError)
	}
	if m := h.metrics.Loop("a", "rest"); m.Errors != 1 || m.LastDuration != 5*sec {
		t.Fatalf("metrics = %+v", m)
	}
	// A timeout means the interface is down.
	ev := h.sink.all()
	if len(ev) != 1 || ev[0].State != StateDown || ev[0].Class != ClassREST || !ev[0].Since.Equal(t0.Add(5*sec)) {
		t.Fatalf("events = %+v", ev)
	}
}

func TestPanicInRunIsAFailure(t *testing.T) {
	clk := clock.NewFake(t0)
	var n atomic.Int32
	h := newHarness(t, clk, []Target{enabled("a")}, one("poll", 10*sec, func(context.Context) error {
		if n.Add(1) == 1 {
			panic("kaboom")
		}
		return nil
	}))
	st := h.waitCompletions("a", "poll", 1)
	if !strings.Contains(st.LastError, "kaboom") || st.ConsecutiveFailures != 1 {
		t.Fatalf("status = %+v", st)
	}
	clk.Advance(10 * sec)
	st = h.waitCompletions("a", "poll", 2)
	if st.ConsecutiveFailures != 0 {
		t.Fatalf("status = %+v", st)
	}
}

func TestReachabilityTransitionsPublishedOncePerChange(t *testing.T) {
	clk := clock.NewFake(t0)
	steps := []error{
		nil, // up
		nil, // no change
		fmt.Errorf("get: %w", vdcm.ErrUnreachable), // down
		fmt.Errorf("get: %w", vdcm.ErrUnreachable), // no change
		errors.New("unclassified"),                 // no information: no change
		fmt.Errorf("get: %w", vdcm.ErrTLS),         // tls_error
		fmt.Errorf("get: %w", vdcm.ErrAuth),        // auth_failed
		fmt.Errorf("get: %w", vdcm.ErrDecode),      // device answered: up
		fmt.Errorf("get: %w", vdcm.ErrForbidden),
		nil,
	}
	var n atomic.Int32
	factory := func(Target) []Loop {
		return []Loop{{Name: "live", Class: ClassREST, Interval: 10 * sec, Run: func(context.Context) error {
			i := int(n.Add(1)) - 1
			return steps[i]
		}}}
	}
	h := newHarness(t, clk, []Target{enabled("a")}, factory)

	at := []time.Duration{0}
	h.waitCompletions("a", "live", 1)
	var elapsed time.Duration
	for i := 2; i <= len(steps); i++ {
		clk.Advance(60 * sec) // longer than any back-off here
		elapsed += 60 * sec
		at = append(at, elapsed)
		h.waitCompletions("a", "live", uint64(i))
	}
	want := []sinkEvent{
		{"a", ClassREST, StateUp, t0.Add(at[0])},
		{"a", ClassREST, StateDown, t0.Add(at[2])},
		{"a", ClassREST, StateTLSError, t0.Add(at[5])},
		{"a", ClassREST, StateAuthFailed, t0.Add(at[6])},
		{"a", ClassREST, StateUp, t0.Add(at[7])},
		{"a", ClassREST, StateAuthFailed, t0.Add(at[8])},
		{"a", ClassREST, StateUp, t0.Add(at[9])},
	}
	got := h.sink.all()
	if len(got) != len(want) {
		t.Fatalf("events = %+v\nwant %+v", got, want)
	}
	for i := range want {
		if got[i].Target != want[i].Target || got[i].Class != want[i].Class || got[i].State != want[i].State || !got[i].Since.Equal(want[i].Since) {
			t.Errorf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	snap := h.sup.Reachability("a")
	if s := snap[ClassREST]; s.State != StateUp || !s.Since.Equal(t0.Add(at[9])) {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestReachabilityWorstLoopWinsPerClass(t *testing.T) {
	clk := clock.NewFake(t0)
	var authFails atomic.Bool
	factory := func(Target) []Loop {
		return []Loop{
			{Name: "live", Class: ClassREST, Interval: 10 * sec, Run: func(context.Context) error { return nil }},
			{Name: "alarms", Class: ClassREST, Interval: 10 * sec, Run: func(context.Context) error {
				if authFails.Load() {
					return vdcm.ErrAuth
				}
				return nil
			}},
			{Name: "scrape", Class: ClassSvcMetrics, Interval: 10 * sec, Run: func(context.Context) error { return nil }},
			{Name: "inventory", Interval: 10 * sec, Run: func(context.Context) error { return vdcm.ErrUnreachable }},
		}
	}
	h := newHarness(t, clk, []Target{enabled("a")}, factory)
	for _, l := range []string{"live", "alarms", "scrape", "inventory"} {
		h.waitCompletions("a", l, 1)
	}
	if ev := h.sink.all(); len(ev) != 2 {
		t.Fatalf("events = %+v, want one up per class and nothing for the class-less loop", ev)
	}
	authFails.Store(true)
	clk.Advance(10 * sec)
	h.waitCompletions("a", "alarms", 2)
	h.waitCompletions("a", "live", 2)
	snap := h.sup.Reachability("a")
	if snap[ClassREST].State != StateAuthFailed || snap[ClassSvcMetrics].State != StateUp {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(h.sink.all()) != 3 {
		t.Fatalf("events = %+v", h.sink.all())
	}
}

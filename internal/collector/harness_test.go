package collector

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

const sec = time.Second

var t0 = time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)

// fakeRegistry is a mutable Registry.
type fakeRegistry struct {
	mu      sync.Mutex
	targets []Target
	err     error
	lists   int
	ch      chan struct{}
}

func newFakeRegistry(ts ...Target) *fakeRegistry {
	return &fakeRegistry{targets: ts, ch: make(chan struct{}, 1)}
}

func (r *fakeRegistry) List(context.Context) ([]Target, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lists++
	if r.err != nil {
		return nil, r.err
	}
	return append([]Target(nil), r.targets...), nil
}

func (r *fakeRegistry) Changes() <-chan struct{} { return r.ch }

// set replaces the targets and signals a change.
func (r *fakeRegistry) set(ts ...Target) {
	r.mu.Lock()
	r.targets = ts
	r.mu.Unlock()
	r.notify()
}

func (r *fakeRegistry) notify() {
	select {
	case r.ch <- struct{}{}:
	default:
	}
}

// fakeLeaser owns every target except the ones in lost.
type fakeLeaser struct {
	mu   sync.Mutex
	lost map[string]bool
	ch   chan struct{}
}

func newFakeLeaser() *fakeLeaser {
	return &fakeLeaser{lost: map[string]bool{}, ch: make(chan struct{}, 1)}
}

func (l *fakeLeaser) Owns(_ context.Context, id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.lost[id]
}

func (l *fakeLeaser) Changes() <-chan struct{} { return l.ch }

func (l *fakeLeaser) setOwned(id string, owned bool) {
	l.mu.Lock()
	l.lost[id] = !owned
	l.mu.Unlock()
	select {
	case l.ch <- struct{}{}:
	default:
	}
}

type sinkEvent struct {
	Target, Class string
	State         State
	Since         time.Time
}

type recSink struct {
	mu     sync.Mutex
	events []sinkEvent
}

func (s *recSink) ReachabilityChanged(id, class string, st State, since time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, sinkEvent{id, class, st, since})
}

func (s *recSink) all() []sinkEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sinkEvent(nil), s.events...)
}

// fnRand adapts a function to RandSource.
type fnRand func(n int64) int64

func (f fnRand) Int64N(n int64) int64 { return f(n) }

// zeroJitter starts every loop immediately.
var zeroJitter = fnRand(func(int64) int64 { return 0 })

// callLog records the fake-clock time of every run of a loop.
type callLog struct {
	mu    sync.Mutex
	times []time.Time
}

func (c *callLog) add(t time.Time) {
	c.mu.Lock()
	c.times = append(c.times, t)
	c.mu.Unlock()
}

func (c *callLog) all() []time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Time(nil), c.times...)
}

func (c *callLog) count() int { return len(c.all()) }

// harness runs a Supervisor against a fake clock.
type harness struct {
	t       *testing.T
	clk     *clock.Fake
	reg     *fakeRegistry
	leaser  *fakeLeaser
	sink    *recSink
	metrics *MemoryMetrics
	sup     *Supervisor
	done    chan error
	cancel  context.CancelFunc
	once    sync.Once
}

// newHarness starts a supervisor and waits for its first registry sync.
func newHarness(t *testing.T, clk *clock.Fake, targets []Target, factory LoopFactory, mod ...func(*Config)) *harness {
	t.Helper()
	h := &harness{
		t: t, clk: clk,
		reg:     newFakeRegistry(targets...),
		leaser:  newFakeLeaser(),
		sink:    &recSink{},
		metrics: NewMemoryMetrics(),
		done:    make(chan error, 1),
	}
	cfg := Config{
		Registry: h.reg, Leaser: h.leaser, Factory: factory, Clock: clk,
		Sink: h.sink, Metrics: h.metrics, Rand: zeroJitter,
		ResyncInterval: -1,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	for _, m := range mod {
		m(&cfg)
	}
	sup, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h.sup = sup
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() { h.done <- sup.Run(ctx) }()
	t.Cleanup(h.stop)
	h.waitFor("first sync", func() bool { return sup.Syncs() >= 1 })
	return h
}

// stop cancels the supervisor and asserts it returns promptly.
func (h *harness) stop() {
	h.t.Helper()
	h.once.Do(func() {
		h.cancel()
		select {
		case err := <-h.done:
			if err != nil {
				h.t.Errorf("Run returned %v", err)
			}
		case <-time.After(5 * time.Second):
			h.t.Fatal("supervisor did not shut down")
		}
	})
}

func (h *harness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func (h *harness) status(target, loop string) (LoopStatus, bool) {
	for _, s := range h.sup.Status() {
		if s.TargetID == target && s.Loop == loop {
			return s, true
		}
	}
	return LoopStatus{}, false
}

// waitLoop waits until pred holds for the loop's status.
func (h *harness) waitLoop(target, loop string, pred func(LoopStatus) bool) LoopStatus {
	h.t.Helper()
	var last LoopStatus
	h.waitFor(target+"/"+loop, func() bool {
		s, ok := h.status(target, loop)
		last = s
		return ok && pred(s)
	})
	return last
}

func (h *harness) waitStarts(target, loop string, n uint64) LoopStatus {
	h.t.Helper()
	return h.waitLoop(target, loop, func(s LoopStatus) bool { return s.Starts >= n })
}

func (h *harness) waitCompletions(target, loop string, n uint64) LoopStatus {
	h.t.Helper()
	return h.waitLoop(target, loop, func(s LoopStatus) bool { return s.Completions >= n })
}

func (h *harness) waitScheduled(target, loop string) {
	h.t.Helper()
	h.waitLoop(target, loop, func(s LoopStatus) bool { return s.Scheduled })
}

func (h *harness) waitTargets(want ...string) {
	h.t.Helper()
	h.waitFor("targets", func() bool {
		got := h.sup.Targets()
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	})
}

// settle gives the scheduler a moment so that a "did not happen" assertion
// has a chance to catch an unwanted event. It never makes a passing test fail.
func settle() { time.Sleep(10 * time.Millisecond) }

func one(name string, interval time.Duration, run func(ctx context.Context) error) LoopFactory {
	return func(Target) []Loop {
		return []Loop{{Name: name, Interval: interval, Run: run}}
	}
}

func enabled(id string) Target { return Target{ID: id, Name: id, Enabled: true} }

var errBoom = errors.New("boom")

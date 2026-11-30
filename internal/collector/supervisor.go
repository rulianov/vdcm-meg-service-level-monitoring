package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// Defaults for Config.
const (
	DefaultMaxBackoff       = 60 * time.Second
	DefaultBreakerThreshold = 5
	DefaultResyncInterval   = time.Minute
	DefaultRetryDelay       = 5 * time.Second
)

// RandSource is the jitter source. *rand.Rand from math/rand/v2 satisfies it.
// The supervisor serialises access, so implementations need not be safe for
// concurrent use.
type RandSource interface {
	Int64N(n int64) int64
}

// Config configures a Supervisor. Registry and Factory are required.
type Config struct {
	Registry Registry
	Factory  LoopFactory
	// Leaser defaults to SingleReplica.
	Leaser Leaser
	// Clock defaults to clock.Real. All timing goes through it.
	Clock clock.Clock
	// Sink receives reachability changes (optional).
	Sink StateSink
	// Metrics defaults to NopMetrics.
	Metrics Metrics
	// Logger defaults to slog.Default().
	Logger *slog.Logger
	// Rand drives start jitter; defaults to a time-seeded PCG.
	Rand RandSource
	// MaxBackoff caps the failure back-off (default 60 s). A loop whose
	// Interval exceeds it backs off no faster than its own Interval.
	MaxBackoff time.Duration
	// BreakerThreshold is the number of consecutive failures that opens the
	// breaker (default 5).
	BreakerThreshold int
	// ResyncInterval re-lists the registry even without a change signal, as a
	// safety net (default 1 min; negative disables).
	ResyncInterval time.Duration
	// RetryDelay is the wait before re-listing after a registry error
	// (default 5 s).
	RetryDelay time.Duration
}

// Supervisor runs the loops of every enabled, owned target.
type Supervisor struct {
	cfg     Config
	log     *slog.Logger
	tracker *tracker

	rngMu sync.Mutex
	rng   RandSource

	started atomic.Bool
	wg      sync.WaitGroup // every goroutine the supervisor starts

	mu     sync.Mutex // guards active
	active map[string]*activeTarget
	synced uint64 // completed reconcile passes, guarded by mu
}

// activeTarget is a started target: its definition, cancel func and runners.
type activeTarget struct {
	target  Target
	cancel  context.CancelFunc
	runners []*runner
}

// New validates cfg, applies defaults and returns a Supervisor.
func New(cfg Config) (*Supervisor, error) {
	if cfg.Registry == nil {
		return nil, errors.New("collector: Config.Registry is required")
	}
	if cfg.Factory == nil {
		return nil, errors.New("collector: Config.Factory is required")
	}
	if cfg.Leaser == nil {
		cfg.Leaser = SingleReplica{}
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.Real{}
	}
	if cfg.Metrics == nil {
		cfg.Metrics = NopMetrics{}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = DefaultMaxBackoff
	}
	if cfg.BreakerThreshold <= 0 {
		cfg.BreakerThreshold = DefaultBreakerThreshold
	}
	if cfg.ResyncInterval == 0 {
		cfg.ResyncInterval = DefaultResyncInterval
	}
	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = DefaultRetryDelay
	}
	rng := cfg.Rand
	if rng == nil {
		seed := uint64(cfg.Clock.Now().UnixNano())
		rng = rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	}
	log := cfg.Logger.With("component", "collector")
	return &Supervisor{
		cfg:     cfg,
		log:     log,
		rng:     rng,
		tracker: newTracker(cfg.Clock, cfg.Sink),
		active:  make(map[string]*activeTarget),
	}, nil
}

// jitter returns a random duration in [0, interval).
func (s *Supervisor) jitter(interval time.Duration) time.Duration {
	if interval <= 0 {
		return 0
	}
	s.rngMu.Lock()
	defer s.rngMu.Unlock()
	return time.Duration(s.rng.Int64N(int64(interval)))
}

// Run supervises until ctx is cancelled, then stops every loop and returns
// once all goroutines have exited. It may be called once.
func (s *Supervisor) Run(ctx context.Context) error {
	if !s.started.CompareAndSwap(false, true) {
		return errors.New("collector: Supervisor.Run already called")
	}
	defer func() {
		s.stopAll()
		s.wg.Wait()
	}()

	regCh := s.cfg.Registry.Changes()
	leaseCh := s.cfg.Leaser.Changes()
	var resync, retry <-chan time.Time
	arm := func() {
		if s.cfg.ResyncInterval > 0 {
			resync = s.cfg.Clock.After(s.cfg.ResyncInterval)
		}
	}
	arm()

	for {
		if err := s.reconcile(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("registry sync failed", "err", err)
			retry = s.cfg.Clock.After(s.cfg.RetryDelay)
		} else {
			retry = nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-regCh:
		case <-leaseCh:
		case <-retry:
		case <-resync:
			arm()
		}
	}
}

// reconcile brings the running set in line with registry and ownership.
func (s *Supervisor) reconcile(ctx context.Context) error {
	defer func() {
		s.mu.Lock()
		s.synced++
		s.mu.Unlock()
	}()
	targets, err := s.cfg.Registry.List(ctx)
	if err != nil {
		return fmt.Errorf("list registry: %w", err)
	}
	desired := make(map[string]Target, len(targets))
	for _, t := range targets {
		if t.ID == "" || !t.Enabled {
			continue
		}
		if !s.cfg.Leaser.Owns(ctx, t.ID) {
			continue
		}
		desired[t.ID] = t
	}

	s.mu.Lock()
	current := make(map[string]*activeTarget, len(s.active))
	for id, a := range s.active {
		current[id] = a
	}
	s.mu.Unlock()

	for id, a := range current {
		d, ok := desired[id]
		switch {
		case !ok:
			s.stop(id, a, true)
			s.log.Info("target stopped", "vdcm_id", id)
		case d != a.target:
			s.stop(id, a, false)
			s.start(ctx, d)
			s.log.Info("target restarted", "vdcm_id", id)
		}
	}
	for _, id := range sortedKeys(desired) {
		if _, ok := current[id]; !ok {
			s.start(ctx, desired[id])
			s.log.Info("target started", "vdcm_id", id)
		}
	}
	return nil
}

func (s *Supervisor) start(ctx context.Context, t Target) {
	tctx, cancel := context.WithCancel(ctx)
	a := &activeTarget{target: t, cancel: cancel}
	names := make(map[string]bool)
	for _, l := range s.cfg.Factory(t) {
		if err := validateLoop(l); err != nil {
			s.log.Error("invalid loop ignored", "vdcm_id", t.ID, "loop", l.Name, "err", err)
			continue
		}
		if names[l.Name] {
			s.log.Error("duplicate loop name ignored", "vdcm_id", t.ID, "loop", l.Name)
			continue
		}
		names[l.Name] = true
		r := newRunner(s, t, l)
		a.runners = append(a.runners, r)
	}
	s.tracker.retain(t.ID, names)
	s.mu.Lock()
	s.active[t.ID] = a
	s.mu.Unlock()
	for _, r := range a.runners {
		s.wg.Add(1)
		go r.run(tctx)
	}
}

// stop cancels a target's loops without waiting for them (a run that ignores
// its context must not stall the supervisor); Run waits for them on shutdown.
func (s *Supervisor) stop(id string, a *activeTarget, forget bool) {
	a.cancel()
	s.mu.Lock()
	delete(s.active, id)
	s.mu.Unlock()
	if forget {
		// After cancel: late results of the old runners are dropped by the
		// tracker, so nothing re-creates the entry.
		s.tracker.clear(id)
	}
}

func (s *Supervisor) stopAll() {
	s.mu.Lock()
	all := s.active
	s.active = make(map[string]*activeTarget)
	s.mu.Unlock()
	for _, a := range all {
		a.cancel()
	}
}

func validateLoop(l Loop) error {
	switch {
	case l.Name == "":
		return errors.New("empty loop name")
	case l.Interval <= 0:
		return fmt.Errorf("non-positive interval %s", l.Interval)
	case l.Run == nil:
		return errors.New("nil Run")
	}
	return nil
}

// Status returns the state of every running loop, ordered by target and loop
// name.
func (s *Supervisor) Status() []LoopStatus {
	s.mu.Lock()
	var rs []*runner
	for _, a := range s.active {
		rs = append(rs, a.runners...)
	}
	s.mu.Unlock()
	out := make([]LoopStatus, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.status())
	}
	slices.SortFunc(out, func(a, b LoopStatus) int {
		if a.TargetID != b.TargetID {
			if a.TargetID < b.TargetID {
				return -1
			}
			return 1
		}
		if a.Loop < b.Loop {
			return -1
		}
		if a.Loop > b.Loop {
			return 1
		}
		return 0
	})
	return out
}

// Targets returns the IDs of the targets whose loops are running, sorted.
func (s *Supervisor) Targets() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sortedKeys(s.active)
}

// Reachability returns the published reachability per interface class of a
// target (empty when nothing has been observed).
func (s *Supervisor) Reachability(targetID string) map[string]ClassStatus {
	return s.tracker.snapshot(targetID)
}

// Syncs returns the number of completed registry reconcile passes.
func (s *Supervisor) Syncs() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.synced
}

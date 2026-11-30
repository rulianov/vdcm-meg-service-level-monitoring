package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// LoopStatus is a point-in-time view of one running loop.
type LoopStatus struct {
	TargetID string
	Loop     string
	Class    string
	// Scheduled is true once the first (jittered) start has been armed.
	Scheduled bool
	// Starts counts runs launched, Completions runs whose result has been
	// processed, Skips ticks dropped by the overlap guard.
	Starts      uint64
	Completions uint64
	Skips       uint64
	// ConsecutiveFailures is the current failure streak.
	ConsecutiveFailures int
	Breaker             BreakerState
	LastError           string
	LastRunEnd          time.Time
}

// runner drives one (target, loop) pair on its own goroutine.
type runner struct {
	s        *Supervisor
	target   Target
	loop     Loop
	timeout  time.Duration
	maxDelay time.Duration
	log      *slog.Logger

	mu sync.Mutex
	st LoopStatus
}

type runResult struct {
	err     error
	dur     time.Duration
	end     time.Time
	dropped bool // the runner's context was cancelled; nothing to report
}

func newRunner(s *Supervisor, t Target, l Loop) *runner {
	timeout := l.Timeout
	if timeout <= 0 {
		timeout = l.Interval
	}
	maxDelay := max(s.cfg.MaxBackoff, l.Interval)
	return &runner{
		s: s, target: t, loop: l, timeout: timeout, maxDelay: maxDelay,
		log: s.log.With("vdcm_id", t.ID, "loop", l.Name),
		st:  LoopStatus{TargetID: t.ID, Loop: l.Name, Class: l.Class},
	}
}

func (r *runner) update(f func(st *LoopStatus)) {
	r.mu.Lock()
	f(&r.st)
	r.mu.Unlock()
}

func (r *runner) status() LoopStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st
}

// backoff returns the delay before the next attempt after n consecutive
// failures: Interval, 2x, 4x, ... capped at max(MaxBackoff, Interval).
func backoff(interval, limit time.Duration, n int) time.Duration {
	d := interval
	for i := 1; i < n && d < limit; i++ {
		d *= 2
	}
	return min(d, limit)
}

// run is the scheduler goroutine of the loop. It owns the timer and the
// failure streak; runs execute on separate goroutines so that a stuck run
// never blocks the scheduler (overlap guard) or other loops.
func (r *runner) run(ctx context.Context) {
	defer r.s.wg.Done()
	clk := r.s.cfg.Clock
	results := make(chan runResult, 1) // at most one run is ever in flight

	timer := clk.After(r.s.jitter(r.loop.Interval))
	r.update(func(st *LoopStatus) { st.Scheduled = true })

	var (
		running  bool
		runStart time.Time
		failures int
		breaker  BreakerState
	)
	for {
		select {
		case <-ctx.Done():
			return

		case <-timer:
			if running {
				timer = clk.After(r.loop.Interval)
				r.s.cfg.Metrics.RunSkipped(r.target.ID, r.loop.Name)
				r.update(func(st *LoopStatus) { st.Skips++ })
				r.log.Debug("run skipped: previous run still executing")
				continue
			}
			running = true
			runStart = clk.Now()
			timer = clk.After(r.loop.Interval)
			timeoutCh := clk.After(r.timeout)
			r.s.wg.Add(1)
			go r.execute(ctx, timeoutCh, runStart, results)
			r.update(func(st *LoopStatus) { st.Starts++ })

		case res := <-results:
			running = false
			if res.dropped || ctx.Err() != nil {
				continue
			}
			r.s.cfg.Metrics.RunObserved(r.target.ID, r.loop.Name, res.dur, res.err)
			if r.loop.Class != "" {
				r.s.tracker.record(ctx, r.target.ID, r.loop.Class, r.loop.Name, res.err, res.end)
			}
			prev := breaker
			if res.err == nil {
				failures = 0
				breaker = BreakerClosed
			} else {
				failures++
				if failures >= r.s.cfg.BreakerThreshold {
					breaker = BreakerOpen
				}
				// Replace the interval timer: the next attempt is one
				// back-off period after this failure.
				timer = clk.After(backoff(r.loop.Interval, r.maxDelay, failures))
				r.log.Warn("loop run failed", "consecutive", failures, "breaker", breaker.String(), "err", res.err)
			}
			if breaker != prev {
				r.s.cfg.Metrics.BreakerChanged(r.target.ID, r.loop.Name, breaker)
				r.log.Info("circuit breaker changed", "state", breaker.String())
			}
			r.update(func(st *LoopStatus) {
				st.Completions++
				st.ConsecutiveFailures = failures
				st.Breaker = breaker
				st.LastRunEnd = res.end
				st.LastError = ""
				if res.err != nil {
					st.LastError = res.err.Error()
				}
			})
		}
	}
}

// execute performs one run with its timeout and reports the result. The
// timeout channel is created by the scheduler before the goroutine starts so
// that the deadline is armed by the time the run is observable.
func (r *runner) execute(ctx context.Context, timeoutCh <-chan time.Time, start time.Time, results chan<- runResult) {
	defer r.s.wg.Done()
	clk := r.s.cfg.Clock

	rctx, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	r.s.wg.Add(1)
	go func() {
		defer r.s.wg.Done()
		select {
		case <-timeoutCh:
			cancel(ErrRunTimeout)
		case <-done:
		}
	}()

	err := r.safeRun(rctx)
	timedOut := errors.Is(context.Cause(rctx), ErrRunTimeout)
	close(done)
	cancel(nil)

	end := clk.Now()
	res := runResult{err: err, dur: end.Sub(start), end: end, dropped: ctx.Err() != nil}
	if err != nil && timedOut {
		res.err = fmt.Errorf("%w after %s: %w", ErrRunTimeout, r.timeout, err)
	}
	results <- res
}

func (r *runner) safeRun(ctx context.Context) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%w: %v", ErrRunPanic, p)
		}
	}()
	return r.loop.Run(ctx)
}

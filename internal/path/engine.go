package path

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// DefaultInterval is how often the engine recomputes every path. Health and
// redundancy state change between discoveries, so a timer is the base; the
// trigger below only makes it sooner after a discovery.
const DefaultInterval = 30 * time.Second

// DefaultSettle is how long the engine waits after a trigger before it
// computes, so that the correlation engine (which is triggered by the same
// discovery and settles for half a second) has written its links and
// services first. Changes the correlation makes on its own, for example after
// a rule edit, are picked up by the timer.
const DefaultSettle = 2 * time.Second

// Engine is the loop of the engine role that keeps the stored paths current.
type Engine struct {
	Store  *Store
	Log    *slog.Logger
	Settle time.Duration
	// Observe, if set, is told how long every run took and whether it failed
	// (system health page, internal/selfmon).
	Observe func(d time.Duration, err error)

	once    sync.Once
	trigger chan struct{}
}

func (e *Engine) init() { e.once.Do(func() { e.trigger = make(chan struct{}, 1) }) }

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

// Trigger asks for a computation soon. It never blocks; requests that arrive
// while one is pending are merged.
func (e *Engine) Trigger() {
	e.init()
	select {
	case e.trigger <- struct{}{}:
	default:
	}
}

// Run computes every path now, then every interval and after each trigger,
// until ctx is cancelled.
func (e *Engine) Run(ctx context.Context, interval time.Duration) {
	e.init()
	if interval <= 0 {
		interval = DefaultInterval
	}
	settle := e.Settle
	if settle <= 0 {
		settle = DefaultSettle
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		started := time.Now()
		res, err := e.Store.Refresh(ctx, nil)
		if e.Observe != nil && ctx.Err() == nil {
			e.Observe(time.Since(started), err)
		}
		switch {
		case err != nil && ctx.Err() == nil:
			e.log().Warn("computing service paths", "error", err.Error())
		case res.Created > 0:
			e.log().Info("service paths updated", "services", res.Services, "new_versions", res.Created)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-e.trigger:
			select {
			case <-ctx.Done():
				return
			case <-time.After(settle):
			}
		}
	}
}

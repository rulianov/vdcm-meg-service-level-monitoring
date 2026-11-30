package splice

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
)

// Loop names and timing.
const (
	LoopDiscover = "splice_discover"
	LoopPoll     = "splice_poll"
	// discoverCheck is the period of the splice_discover loop. The loop is jittered by the supervisor and does its
	// work (one Processing read per output service) only when DiscoverEvery has passed since the last round of that
	// device; the other ticks do no I/O. The short period makes the first round start within a minute after the
	// setting is switched on or the service restarted, instead of up to an hour later.
	discoverCheck = time.Minute
)

// Loops registers the two collector loops of the splice monitor. The wiring (cmd, WP9) fills the exported fields and
// adds Factory() to the loop factories when RedundancyModel.SpliceMonitor is true. Enabled is also checked on every
// tick, so switching the setting off stops the requests without a restart.
type Loops struct {
	// Q is the database (a pool).
	Q Queryer
	// Reader returns the adapter client of a vDCM. Required.
	Reader ReaderSource
	// Enabled reports the current value of RedundancyModel.SpliceMonitor. nil means disabled: with the setting false no
	// call is sent to any device.
	Enabled func() bool
	// PerTick is the most DpiStatus reads of one device per PollInterval; default DefaultPerTick (20).
	PerTick int
	// OnChange, if set, is called after every state change that is written as an event.
	OnChange func(Change)
	Clock    clock.Clock
	Log      *slog.Logger

	once sync.Once
	disc *Discoverer
	poll *Poller
}

func (l *Loops) init() {
	l.once.Do(func() {
		l.disc = &Discoverer{Q: l.Q, Reader: l.Reader, Clock: l.Clock, Log: l.Log}
		l.poll = &Poller{Q: l.Q, Reader: l.Reader, PerTick: l.PerTick, OnChange: l.OnChange, Clock: l.Clock, Log: l.Log}
	})
}

func (l *Loops) enabled() bool { return l.Enabled != nil && l.Enabled() }

// Discoverer and Poller expose the two workers (tests and tools).
func (l *Loops) Discoverer() *Discoverer { l.init(); return l.disc }

// Poller returns the poll worker.
func (l *Loops) Poller() *Poller { l.init(); return l.poll }

// Factory returns the loops of one vDCM. Neither has an interface class: a device that refuses these endpoints must
// not change the REST reachability the liveness loop reports.
func (l *Loops) Factory() collector.LoopFactory {
	l.init()
	return func(t collector.Target) []collector.Loop {
		return []collector.Loop{
			{
				Name: LoopDiscover, Interval: discoverCheck, Timeout: 5 * time.Minute,
				Run: func(ctx context.Context) error {
					if !l.enabled() {
						return nil
					}
					return l.disc.Tick(ctx, t.ID)
				},
			},
			{
				Name: LoopPoll, Interval: PollInterval, Timeout: 25 * time.Second,
				Run: func(ctx context.Context) error {
					if !l.enabled() {
						return nil
					}
					_, err := l.poll.Tick(ctx, t.ID)
					return err
				},
			},
		}
	}
}

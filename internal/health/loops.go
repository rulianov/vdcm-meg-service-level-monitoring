package health

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
)

// Intervals of the loops (docs/ARCHITECTURE.md §5.2).
const (
	StatusInterval = 30 * time.Second
	// SlowEvery is how often licence and time sync are read; the loop ticks
	// more often and checks the age, so a new vDCM is read at once and a
	// restart does not move the schedule.
	SlowEvery     = time.Hour
	slowCheck     = time.Minute
	AlarmInterval = 10 * time.Second
)

// Reader is the part of the adapter client the loops use. *vdcm.Client
// satisfies it.
type Reader interface {
	NodeStatus(ctx context.Context) (vdcm.NodeStatus, error)
	AppStatus(ctx context.Context) (vdcm.AppStatus, error)
	SlowFacts(ctx context.Context) (vdcm.SlowFacts, error)
	GetJSON(ctx context.Context, path string, v any) error
}

// ReaderSource returns the reader of a registered vDCM.
type ReaderSource func(ctx context.Context, vdcmID string) (Reader, error)

// Loops registers the collector loops of the vDCM health: the device status
// poll, the hourly licence and time-sync read, and the evaluation of the
// monitor alarms.
type Loops struct {
	Recorder *Recorder
	Reader   ReaderSource
	// Alarms writes the alarms; nil leaves them out (tests of the rest).
	Alarms *alarm.Monitor
	// Thresholds default to DefaultThresholds.
	Thresholds *Thresholds
	// Processing, if set, polls the status of processing services and packagers.
	Processing *ProcessingPoller
	Clock      clock.Clock
	Log        *slog.Logger
}

func (l *Loops) clock() clock.Clock {
	if l.Clock != nil {
		return l.Clock
	}
	return clock.Real{}
}

func (l *Loops) log() *slog.Logger {
	if l.Log != nil {
		return l.Log
	}
	return slog.Default()
}

func (l *Loops) thresholds() Thresholds {
	if l.Thresholds != nil {
		return *l.Thresholds
	}
	return DefaultThresholds()
}

// fatal reports whether an error from the device means that the poll cannot
// go on (as opposed to one endpoint that this device or account does not
// serve).
func fatal(err error) bool {
	return errors.Is(err, vdcm.ErrUnreachable) || errors.Is(err, vdcm.ErrAuth) || errors.Is(err, vdcm.ErrTLS) ||
		errors.Is(err, vdcm.ErrBusy)
}

// Factory returns the loops of one vDCM. None of them has an interface
// class: a device that refuses one of these endpoints must not change the
// reachability the liveness loop reports.
func (l *Loops) Factory() collector.LoopFactory {
	return func(t collector.Target) []collector.Loop {
		loops := []collector.Loop{
			{
				Name: "health_status", Interval: StatusInterval, Timeout: 20 * time.Second,
				Run: func(ctx context.Context) error { return l.pollStatus(ctx, t.ID) },
			},
			{
				Name: "health_slow", Interval: slowCheck, Timeout: 30 * time.Second,
				Run: func(ctx context.Context) error { return l.pollSlow(ctx, t.ID) },
			},
		}
		if l.Alarms != nil {
			loops = append(loops, collector.Loop{
				Name: "health_alarms", Interval: AlarmInterval, Timeout: 8 * time.Second,
				Run: func(ctx context.Context) error {
					l.evaluate(ctx, t.ID)
					return nil
				},
			})
		}
		if l.Processing != nil {
			loops = append(loops, l.Processing.Loop(t.ID, func(ctx context.Context, id string) (StatusGetter, error) {
				return l.reader(ctx, id)
			}))
		}
		return loops
	}
}

func (l *Loops) reader(ctx context.Context, id string) (Reader, error) {
	if l.Reader == nil {
		return nil, errors.New("health: no device reader configured")
	}
	return l.Reader(ctx, id)
}

// pollStatus reads Node/Status and the application status.
func (l *Loops) pollStatus(ctx context.Context, id string) error {
	r, err := l.reader(ctx, id)
	if err != nil {
		return err
	}
	var node *vdcm.NodeStatus
	var warnings []string
	if n, err := r.NodeStatus(ctx); err != nil {
		if fatal(err) || ctx.Err() != nil {
			return err
		}
		warnings = append(warnings, "Node/Status: "+err.Error())
	} else {
		node = &n
	}
	var app *vdcm.AppStatus
	if a, err := r.AppStatus(ctx); err != nil {
		if fatal(err) || ctx.Err() != nil {
			return err
		}
		warnings = append(warnings, "application status: "+err.Error())
	} else {
		app = &a
	}
	if node == nil && app == nil {
		return nil // nothing readable: keep what was stored
	}
	v := AppFromAdapter(l.clock().Now(), node, app)
	v.Warnings = append(v.Warnings, warnings...)
	l.Recorder.SetStatus(ctx, id, v)
	return nil
}

// pollSlow reads the licence and the time sync when they are due.
func (l *Loops) pollSlow(ctx context.Context, id string) error {
	if !l.Recorder.SlowDue(ctx, id, SlowEvery) {
		return nil
	}
	r, err := l.reader(ctx, id)
	if err != nil {
		return err
	}
	sf, err := r.SlowFacts(ctx)
	if err != nil {
		return err
	}
	l.Recorder.SetSlow(ctx, id, SlowFromAdapter(l.clock().Now(), sf))
	l.Recorder.Prune(ctx, id)
	return nil
}

// evaluate raises and clears the host alarms of a vDCM.
func (l *Loops) evaluate(ctx context.Context, id string) {
	in := l.Recorder.Input(ctx, id)
	desired, keep := Conditions(in, l.thresholds())
	_, err := l.Alarms.Reconcile(ctx, id, alarm.Scope{Prefix: alarm.HostPrefix, Source: "rule", Keep: keep}, desired)
	if err != nil && ctx.Err() == nil {
		// A database problem is not a vDCM problem: log it and go on.
		l.log().Warn("evaluating host alarms", "vdcm", id, "error", err.Error())
	}
}

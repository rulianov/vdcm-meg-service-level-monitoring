package auditcfg

import (
	"context"
	"errors"
	"time"

	"vdcm-monitor/internal/collector"
)

// The audit runs every AuditInterval per vDCM. The loop itself ticks every
// CheckInterval and looks at when the vDCM was last audited, so that a new
// vDCM is audited within a minute, a restart does not move the schedule, and a
// failed attempt is retried after RetryInterval instead of an hour.
const (
	CheckInterval = time.Minute
	AuditInterval = time.Hour
	RetryInterval = 5 * time.Minute
)

// Factory returns the collector loops of one vDCM (register it with
// monitor.Compose next to the other factories).
func (s *Service) Factory() collector.LoopFactory {
	return func(t collector.Target) []collector.Loop {
		return []collector.Loop{{
			Name: "alarm_audit",
			// No interface class: a device that refuses the settings must not
			// change the REST reachability that the liveness loop reports.
			Class:    "",
			Interval: CheckInterval,
			Timeout:  2 * time.Minute,
			Run: func(ctx context.Context) error {
				due, err := s.due(ctx, t.ID)
				if err != nil || !due {
					return err
				}
				_, err = s.Run(ctx, t.ID, TriggerLoop)
				if errors.Is(err, ErrBusy) {
					return nil // an on-demand run is doing the work
				}
				return err
			},
		}}
	}
}

func (s *Service) due(ctx context.Context, id string) (bool, error) {
	at, status, ok, err := s.Store.LastAttempt(ctx, id)
	if err != nil {
		return false, err
	}
	if !ok {
		return true, nil
	}
	wait := AuditInterval
	if status == RunError {
		wait = RetryInterval
	}
	return !s.now().Before(at.Add(wait)), nil
}

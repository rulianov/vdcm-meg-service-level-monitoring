package monitor

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/collector"
)

// ReachabilitySink records reachability changes on the vDCM row. The vDCM's
// health is not decided here: the health updater derives it from these states
// together with the open alarms (internal/service/health.go), so that every
// change leaves a state interval.
type ReachabilitySink struct {
	Pool *pgxpool.Pool
	Log  *slog.Logger
}

var _ collector.StateSink = (*ReachabilitySink)(nil)

func column(class string) string {
	switch class {
	case collector.ClassREST:
		return "rest_state"
	case collector.ClassSvcMetrics:
		return "svc_metrics_state"
	case collector.ClassHostMetrics:
		return "host_metrics_state"
	}
	return ""
}

// ReachabilityChanged implements collector.StateSink. The supervisor calls it
// while holding a lock, so it must not block: the write runs in its own
// goroutine with a timeout.
func (s *ReachabilitySink) ReachabilityChanged(targetID, class string, state collector.State, since time.Time) {
	col := column(class)
	if col == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		q := `UPDATE vdcm SET ` + col + ` = $2, reachability_since = $3 WHERE id = $1::uuid`
		if _, err := s.Pool.Exec(ctx, q, targetID, string(state), since); err != nil && s.Log != nil {
			s.Log.Warn("recording reachability", "vdcm", targetID, "class", class, "error", err.Error())
		}
	}()
}

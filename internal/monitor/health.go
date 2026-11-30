package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/health"
	"vdcm-monitor/internal/platform/clock"
)

// NewHealth wires the vDCM host and application health (docs/TASKS.md M3-03,
// M3-07): the recorder that builds the summary from the host scrapes (set it
// as ScrapeSink.Also), and the loops that poll the device status, read the
// licence and evaluate the host alarms (register Loops.Factory with Compose).
// Reads use the shared client of the pool, with the vDCM's read credential.
func NewHealth(pool *pgxpool.Pool, clients *ClientPool, alarms *alarm.Monitor, log *slog.Logger) (*health.Recorder, *health.Loops) {
	store := &health.Store{Pool: pool}
	rec := &health.Recorder{Store: store, Clock: clock.Real{}, Log: log}
	reader := func(ctx context.Context, id string) (health.Reader, error) {
		c, err := clients.Client(ctx, id)
		if errors.Is(err, ErrNoCredential) {
			return nil, fmt.Errorf("%w: %v", vdcm.ErrAuth, err)
		}
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	return rec, &health.Loops{Recorder: rec, Reader: reader, Alarms: alarms, Clock: clock.Real{}, Log: log,
		Processing: &health.ProcessingPoller{List: store.ProcessingEntities, Recorder: rec, Clock: clock.Real{}}}
}

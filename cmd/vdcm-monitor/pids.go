package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/monitor"
	"vdcm-monitor/internal/pids"
	"vdcm-monitor/internal/platform/clock"
)

// mountPids registers the PID list of an input or output and its per-PID bit rates, read from the device on demand
// (docs/DESIGN_PID_LIST.md). Like the thumbnails the service reads devices only through the adapter's read client
// (a pool of its own), never the writer; the adapter has no method that could write a PID list or reset a bit rate.
// Without a master key no read credential can be decrypted, so every request says so instead of the routes
// disappearing.
func mountPids(mux *http.ServeMux, pool *pgxpool.Pool, authSvc *auth.Service, settings *appsettings.Store, d apiDeps, log *slog.Logger) *pids.Service {
	clients := &monitor.ClientPool{Store: d.regStore, Keys: d.keys}
	svc := &pids.Service{
		Entities: pids.PGEntities{Pool: pool}, Alarms: pids.PGAlarms{Pool: pool}, Clock: clock.Real{}, Log: log,
		Settings: func(ctx context.Context) (appsettings.Pids, error) {
			v, _, err := settings.Pids(ctx)
			return v, err
		},
		Readers: func(ctx context.Context, vdcmID string) (pids.Reader, error) {
			if d.keys == nil {
				return nil, pids.ErrNoCredential
			}
			c, err := clients.Client(ctx, vdcmID)
			if errors.Is(err, monitor.ErrNoCredential) {
				return nil, pids.ErrNoCredential
			}
			if err != nil {
				return nil, err
			}
			return c, nil
		},
	}
	(&pids.Handlers{Service: svc, Auth: authSvc}).Register(mux)
	return svc
}

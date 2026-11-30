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
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/servicegroup"
	"vdcm-monitor/internal/thumb"
)

// mountThumbnails registers the live thumbnails of a service (M6-01). The service reads devices only
// through the adapter's read client (the same per-device sessions the collectors use are not shared:
// the api role keeps its own pool), never the writer. Without a master key no read credential can be
// decrypted, so every position says so instead of the routes disappearing. It returns the service so
// that the monitoring-readiness switch-on can drop what is remembered about a device (readiness.go).
func mountThumbnails(mux *http.ServeMux, pool *pgxpool.Pool, authSvc *auth.Service, ps *path.Store, settings *appsettings.Store, d apiDeps, log *slog.Logger) *thumb.Service {
	clients := &monitor.ClientPool{Store: d.regStore, Keys: d.keys}
	svc := &thumb.Service{
		Paths: ps, Facts: thumb.PGFacts{Pool: pool}, Clock: clock.Real{}, Log: log,
		Settings: func(ctx context.Context) (appsettings.Thumbnails, error) {
			v, _, err := settings.Thumbnails(ctx)
			return v, err
		},
		Readers: func(ctx context.Context, vdcmID string) (thumb.Reader, error) {
			if d.keys == nil {
				return nil, thumb.ErrNoCredential
			}
			c, err := clients.Client(ctx, vdcmID)
			if errors.Is(err, monitor.ErrNoCredential) {
				return nil, thumb.ErrNoCredential
			}
			if err != nil {
				return nil, err
			}
			return c, nil
		},
	}
	(&thumb.Handlers{Service: svc, Auth: authSvc, Groups: &servicegroup.Resolver{Q: pool}}).Register(mux)
	return svc
}

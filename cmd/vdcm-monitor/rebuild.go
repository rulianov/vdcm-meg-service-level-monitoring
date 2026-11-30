package main

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/rebuild"
	"vdcm-monitor/internal/service"
)

// mountRebuild registers the Admin rebuild of discovery, services and paths (docs/DESIGN_REBUILD_DISCOVERY.md). It uses the
// correlation engine and the path store of this process (the engine role's when it runs here) and a Syncer configured like the
// collector's; the devices are read again through this process's discovery, which only reads them, and only when the collector role
// runs here. A run lives in the server's context.
func mountRebuild(ctx context.Context, mux *http.ServeMux, pool *pgxpool.Pool, authSvc *auth.Service, eng *correlation.Engine, ps *path.Store,
	red *redWiring, d apiDeps, log *slog.Logger) {
	svc := &rebuild.Service{Pool: pool, Clock: clock.Real{}, Log: log, Engine: eng, Paths: ps,
		Syncer: red.Syncer(&service.Syncer{Pool: pool, Clock: clock.Real{}, Log: log}), Model: red.Model(),
		Record: authSvc.Audit, Base: ctx}
	if d.disc != nil {
		svc.Discover = func(ctx context.Context, vdcmID string) error {
			_, err := d.disc.Discover(ctx, vdcmID)
			return err
		}
	}
	(&rebuild.Handlers{Service: svc, Auth: authSvc}).Register(mux)
}

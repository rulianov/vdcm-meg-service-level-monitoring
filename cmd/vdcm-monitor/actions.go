package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/actions"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/servicegroup"
)

// mountActions registers the redundancy actions of a service (switch output,
// input or processing backup by hand). Executing needs a master key to decrypt
// the vDCM's privileged credential; without one the list is still served and
// every action says why it cannot run.
func mountActions(mux *http.ServeMux, pool *pgxpool.Pool, authSvc *auth.Service, ps *path.Store, d apiDeps, log *slog.Logger) {
	svc := &actions.Service{
		Paths: ps, Facts: actions.PGFacts{Pool: pool}, Devices: d.regStore,
		Audit: authSvc.Audit, Clock: clock.Real{}, Log: log,
		Refreshed: func(ctx context.Context, vdcmID, serviceID string) {
			// The stored path and the list of actions follow the switch within seconds, not at the next inventory (up to
			// five minutes) or the next 30 s tick of two loops:
			//  1. the redundancy state of the device is read and stored now (redundancy_leg.active, the flag the path
			//     builds the carrying leg from), whatever the period of the state loop says;
			//  2. what the path store holds for the service is dropped and the path is computed and stored (a new
			//     version when the carrying leg changed), and the engine is asked to do the same for every other service;
			//  3. the inventory is read again a moment later, which also sees what the state does not (names, edges).
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if d.redNow != nil {
				d.redNow(rctx, vdcmID)
			}
			if ps != nil {
				ps.Forget(serviceID)
				if _, err := ps.Refresh(rctx, []string{serviceID}); err != nil {
					log.Warn("computing the path after a redundancy action", "service", serviceID, "err", err)
				}
			}
			if d.pathTrig != nil {
				d.pathTrig()
			}
			if d.disc != nil { // the collector role runs elsewhere otherwise; the next inventory sees the switch
				d.disc.Trigger(vdcmID, 3*time.Second)
			}
			log.Info("redundancy action sent; state read, path refreshed, discovery requested", "vdcm", vdcmID, "service", serviceID)
		},
	}
	if d.keys != nil {
		svc.Writers = actions.PrivilegedWriters(d.regStore, d.keys)
	}
	(&actions.Handlers{Service: svc, Auth: authSvc, Groups: &servicegroup.Resolver{Q: pool}}).Register(mux)
}

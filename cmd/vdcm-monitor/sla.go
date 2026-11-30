package main

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/reports"
	"vdcm-monitor/internal/servicegroup"
	"vdcm-monitor/internal/sla"
	"vdcm-monitor/internal/timeline"
)

// slaCalculator is the availability calculator both the engine job and the
// API use. Maintenance windows are read through internal/maintenance.
func slaCalculator(pool *pgxpool.Pool) *sla.Calculator {
	return &sla.Calculator{Store: &sla.Store{Pool: pool}, Clock: clock.Real{},
		Maint: sla.PGMaintenance{Store: &maintenance.Store{Pool: pool}}}
}

// newSLAJob is the engine-role roll-up job (M5-06).
func newSLAJob(pool *pgxpool.Pool, log *slog.Logger) *sla.Job {
	return &sla.Job{Calc: slaCalculator(pool), Clock: clock.Real{}, Log: log}
}

// slaGuard is the part of auth.Service the history and report handlers use.
type slaGuard interface {
	timeline.Guard
	reports.Guard
}

// mountSLA registers the service timeline (M3-08) and the reports (M6-10).
func mountSLA(mux *http.ServeMux, pool *pgxpool.Pool, guard slaGuard) {
	calc := slaCalculator(pool)
	(&timeline.Handlers{Auth: guard, Builder: &timeline.Builder{Pool: pool, Store: calc.Store,
		Maint: &maintenance.Store{Pool: pool}, Clock: clock.Real{}, Groups: &servicegroup.Resolver{Q: pool}}}).Register(mux)
	(&reports.Handlers{Auth: guard, Clock: clock.Real{},
		Reporter: &reports.Reporter{Calc: calc, Store: calc.Store, Pool: pool}}).Register(mux)
}

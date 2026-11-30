package main

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/notify"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/service"
)

// notifyGuard is the SSRF guard of the notification channels. Like the vDCM
// target check it lets loopback through only when asked to (the simulator and
// development setups set allow_loopback_targets); private ranges are open
// unless notify_block_private is set.
func notifyGuard(cfg config.Config) notify.Guard {
	return notify.Guard{
		AllowLoopback: cfg.NotifyAllowLoopback || cfg.AllowLoopbackTargets,
		BlockPrivate:  cfg.NotifyBlockPrivate,
		AllowHosts:    cfg.NotifyAllowHosts,
	}
}

// newNotifier builds the notifier of the notifier role (M6-03).
func newNotifier(pool *pgxpool.Pool, keys *crypto.Keyring, cfg config.Config, log *slog.Logger) *notify.Notifier {
	return &notify.Notifier{
		Store: notify.NewPGStore(pool), Clock: clock.Real{}, Log: log, Keys: keys,
		Factory: notify.Factory{Guard: notifyGuard(cfg)}, BaseURL: cfg.PublicBaseURL,
	}
}

// mountNotify registers the notification, maintenance window and silence API.
// Without a master key channels cannot hold secrets, so saving one that needs
// a secret fails with a clear message; everything else works.
func mountNotify(mux *http.ServeMux, pool *pgxpool.Pool, auth notify.Authorizer, keys *crypto.Keyring, cfg config.Config) {
	guard := notifyGuard(cfg)
	(&notify.Handlers{
		Config: &notify.ConfigStore{Pool: pool}, Windows: &maintenance.Store{Pool: pool},
		Labels: notify.PGLabels{Pool: pool}, Timeline: notify.PGTimeline{Pool: pool},
		Auth: auth, Keys: keys, Guard: guard, BaseURL: cfg.PublicBaseURL, Clock: clock.Real{},
		Dispatch: &notify.Dispatcher{Keys: keys, Factory: notify.Factory{Guard: guard}},
	}).Register(mux)
}

// wireMaintenance makes the health updater report MAINTENANCE for the services
// that an active maintenance window covers. The updater is nil unless the
// engine role runs in this process.
func wireMaintenance(h *service.HealthUpdater, pool *pgxpool.Pool) {
	if h != nil {
		h.Maintenance = (&maintenance.Store{Pool: pool}).CoveredServices
	}
}

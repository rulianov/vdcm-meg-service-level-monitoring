package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/live"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/config"
)

// newLiveHub builds the WebSocket hub of this process. Behind a reverse proxy
// that rewrites Host, the address users reach the UI at (public_base_url) is
// accepted as an Origin too; any other cross-site Origin is refused.
func newLiveHub(cfg config.Config) *live.Hub {
	var origins []string
	if u, err := url.Parse(cfg.PublicBaseURL); err == nil && u.Host != "" {
		origins = append(origins, u.Host)
	}
	return live.NewHub(live.Config{OriginPatterns: origins}, clock.Real{})
}

// mountLive registers GET /api/v1/ws (internal/live). It authenticates inside
// the handler because a handshake checks Origin before the session.
func mountLive(ctx context.Context, mux *http.ServeMux, hub *live.Hub, authSvc *auth.Service, log *slog.Logger) {
	(&live.Handler{Hub: hub, Auth: authSvc, Log: log, Ctx: ctx}).Register(mux)
}

// startLive runs the two halves of the live channel: the bridge that fills the
// hub of this process from the outbox, and the feed that, in one api replica at
// a time, writes the outbox from the tables the engine and collectors update.
func startLive(ctx context.Context, pool *pgxpool.Pool, hub *live.Hub, log *slog.Logger) {
	go (&live.Bridge{Pool: pool, Hub: hub, Log: log}).Run(ctx)
	go (&live.Feed{Pool: pool, Log: log}).Run(ctx)
}

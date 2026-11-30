package main

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/mask"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/retention"
)

// maskRetention is what a process runs of alarm masks, data retention and
// purge: the mask cache the collectors consult, the mask API, the daily
// retention job of the engine role and the admin endpoints for retention and
// purge.
type maskRetention struct {
	cache     *mask.Cache
	masks     *mask.Service
	job       *retention.Job
	purge     *retention.PurgeService
	tsdbURL   string
	extraURLs []string
}

func newMaskRetention(pool *pgxpool.Pool, cfg config.Config, log *slog.Logger) *maskRetention {
	cache := &mask.Cache{Pool: pool, Clock: clock.Real{}, Log: log}
	return &maskRetention{
		cache: cache,
		masks: &mask.Service{Pool: pool, Clock: clock.Real{}, Log: log, Cache: cache},
		job:   &retention.Job{Pool: pool, Clock: clock.Real{}, Log: log},
		purge: &retention.PurgeService{Pool: pool, Clock: clock.Real{}, Log: log, TSDBURL: cfg.TSDBURL, ExtraURLs: cfg.TSDBExtraURLs,
			Pause: 100 * time.Millisecond},
		tsdbURL: cfg.TSDBURL,
	}
}

// mount registers /api/v1/alarm-masks and /api/v1/admin/{retention,purge}.
func (m *maskRetention) mount(mux *http.ServeMux, auth interface {
	mask.Authorizer
	retention.Authorizer
}) {
	(&mask.Handlers{Service: m.masks, Auth: auth}).Register(mux)
	(&retention.Handlers{Auth: auth, Settings: &retention.SettingsStore{Pool: m.job.Pool}, Job: m.job, Purge: m.purge,
		TSDBURL: m.tsdbURL, Clock: clock.Real{}}).Register(mux)
}

// runCollector keeps the mask cache the collectors consult fresh until ctx ends.
func (m *maskRetention) runCollector(ctx context.Context) { m.cache.Run(ctx) }

// runEngine runs the daily retention job and the sweeper that closes open
// alarms a mask covers, until ctx ends.
func (m *maskRetention) runEngine(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); m.job.Run(ctx) }()
	go func() { defer wg.Done(); m.masks.RunSweeper(ctx, 30*time.Second) }()
	wg.Wait()
}

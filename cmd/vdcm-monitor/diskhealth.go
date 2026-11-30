package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/diskhealth"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/retention"
	"vdcm-monitor/internal/selfmon"
	"vdcm-monitor/internal/tsdb"
)

// newDiskHealth wires the disk space health (internal/diskhealth): the measurement of the data directories named by
// VDCM_MON_DISK_PATHS and of VictoriaMetrics, the alarms, the history in the metrics store and the preventive cleanup.
// The sampling loop is started by the engine role (see serve); the API role only reads. pool may be nil (the route
// table test): everything then reads as "no database".
func newDiskHealth(pool *pgxpool.Pool, cfg config.Config, log *slog.Logger, job *retention.Job, sm *selfMonitor, engine bool) *diskhealth.Service {
	paths, err := diskhealth.PathsFromEnv(os.Getenv("VDCM_MON_DISK_PATHS"))
	if err != nil {
		log.Warn("ignoring the disk paths", "error", err.Error())
		paths = map[string]string{}
	}
	shared, err := diskhealth.SharedFromEnv(os.Getenv("VDCM_MON_DISK_SHARED"))
	if err != nil {
		log.Warn("ignoring the shared disks", "error", err.Error())
		shared = map[string]string{}
	}
	var hist diskhealth.HistoryReader
	if cfg.TSDBURL != "" {
		hist = &tsdb.Client{BaseURL: cfg.TSDBURL}
	}
	m := &diskhealth.Measurer{Paths: paths, Shared: shared, TSDBURL: cfg.TSDBURL, History: hist}
	svc := &diskhealth.Service{Measurer: m, Settings: &diskhealth.SettingsStore{}, History: hist, Clock: clock.Real{}, Log: log}
	if pool != nil {
		m.PG = pool
		svc.Pool = pool
		svc.Settings = &diskhealth.SettingsStore{Pool: pool}
		audit := auth.NewService(auth.NewPGStore(pool), clock.Real{}, auth.Config{}, log)
		svc.Cleaner = &diskhealth.Cleaner{Pool: pool, Retention: job, Audit: audit.Audit, Clock: clock.Real{}, Log: log}
		if engine {
			svc.Alarms = &alarm.Monitor{Pool: pool, Clock: clock.Real{}, Log: log}
		}
	}
	if engine && cfg.TSDBURL != "" {
		// The history of the gauges goes to the metrics store through a writer of its own, so that its queue is
		// independent of the device series; the alarm engine never waits for it.
		tw := tsdb.NewWriter(tsdb.WriterConfig(cfg, log))
		svc.Sink = tw
		svc.StartWriter = tw.Start
		svc.CloseWriter = tw.Close
	}
	if sm != nil {
		sm.svc.Extra = func(ctx context.Context) []selfmon.Issue {
			var out []selfmon.Issue
			for _, i := range svc.Issues(ctx) {
				out = append(out, selfmon.Issue{Code: i.Code, Severity: i.Severity, Message: i.Message})
			}
			return out
		}
		if engine {
			sm.rec.Register(selfmon.LoopSpec{Name: "disk_space", Kind: selfmon.KindEngine, Interval: diskhealth.SampleInterval, Critical: false})
			svc.Observe = sm.observer("disk_space")
		}
	}
	return svc
}

// runDiskHealth runs the sampling loop and its writer until ctx ends.
func runDiskHealth(ctx context.Context, svc *diskhealth.Service) {
	if svc.StartWriter != nil {
		svc.StartWriter(ctx)
		defer svc.CloseWriter()
	}
	svc.Run(ctx)
}

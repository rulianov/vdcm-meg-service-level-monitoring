package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/auditcfg"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/readiness"
	"vdcm-monitor/internal/registry"
)

// NewAuditService wires the alarm-settings audit (docs/TASKS.md M6-08): it
// reads with the vDCM's read credential through a client pool of its own, writes
// (remediation only) with the privileged credential, stores results in
// PostgreSQL and raises the drift alarm through alarm.Monitor. Its Factory is
// the hourly loop for the collector; its handlers are mounted by the API role.
func NewAuditService(pool *pgxpool.Pool, st registry.Store, keys *crypto.Keyring, log *slog.Logger) *auditcfg.Service {
	clients := &ClientPool{Store: st, Keys: keys}
	svc := &auditcfg.Service{
		Store:    auditcfg.NewPGStore(pool),
		Registry: st,
		Reader: func(ctx context.Context, id string) (auditcfg.SettingsReader, error) {
			c, err := clients.Client(ctx, id)
			if errors.Is(err, ErrNoCredential) {
				return nil, fmt.Errorf("%w: %v", vdcm.ErrAuth, err)
			}
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		Writer: auditcfg.PrivilegedWriters(st, keys),
		Drift:  &auditcfg.MonitorDrift{Alarms: &alarm.Monitor{Pool: pool, Clock: clock.Real{}, Log: log}},
		Clock:  clock.Real{},
		Log:    log,
	}
	// Each audit also reads RestConfig, so that the stored "metrics exposure" fact of the
	// monitoring-readiness panel is as fresh as the alarm audit (one more GET per vDCM and hour).
	svc.AfterRun = NewMetricsProbe(pool, st, keys, log).AfterAudit
	return svc
}

// NewMetricsProbe reads RestConfig.ApiMetricsMode with the read credential of a vDCM and stores it
// (internal/readiness).
func NewMetricsProbe(pool *pgxpool.Pool, st registry.Store, keys *crypto.Keyring, log *slog.Logger) *readiness.MetricsProbe {
	clients := &ClientPool{Store: st, Keys: keys}
	return &readiness.MetricsProbe{
		Store: readiness.PGStore{Pool: pool}, Clock: clock.Real{}, Log: log,
		Reader: func(ctx context.Context, id string) (readiness.ConfigReader, error) {
			c, err := clients.Client(ctx, id)
			if errors.Is(err, ErrNoCredential) {
				return nil, fmt.Errorf("%w: %v", vdcm.ErrAuth, err)
			}
			if err != nil {
				return nil, err
			}
			return c, nil
		},
	}
}

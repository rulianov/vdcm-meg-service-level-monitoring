package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/selfmon"
	"vdcm-monitor/internal/store"
)

// selfMonitor wires the monitor's observation of itself (internal/selfmon).
// The pieces that exist only when a role runs are attached by serve as it
// builds them.
type selfMonitor struct {
	rec *selfmon.Recorder
	svc *selfmon.Service
}

func newSelfMonitor(cfg config.Config) *selfMonitor {
	rec := selfmon.NewRecorder(clock.Real{})
	roles := make([]string, 0, len(cfg.Roles))
	for _, r := range cfg.Roles {
		roles = append(roles, string(r))
	}
	svc := &selfmon.Service{
		Clock: clock.Real{}, Recorder: rec, Version: version, Started: time.Now(), Roles: roles,
		AllRoles: []string{string(config.RoleAPI), string(config.RoleCollector), string(config.RoleEngine), string(config.RoleNotifier)},
		BuildTag: os.Getenv("VDCM_MON_BUILD_TAG"),
	}
	if cfg.TSDBURL != "" {
		svc.TSDB = func(ctx context.Context) (time.Duration, error) {
			started := time.Now()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.TSDBURL+"/health", nil)
			if err != nil {
				return 0, err
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				return time.Since(started), err
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return time.Since(started), fmt.Errorf("the metrics store answered %d", res.StatusCode)
			}
			return time.Since(started), nil
		}
	}
	return &selfMonitor{rec: rec, svc: svc}
}

// engineLoops declares the loops of the engine role, with the intervals they
// are started with in serve.
func (m *selfMonitor) engineLoops(interval map[string]time.Duration) {
	for name, d := range interval {
		m.rec.Register(selfmon.LoopSpec{Name: name, Kind: selfmon.KindEngine, Interval: d, Critical: true})
	}
}

// observer returns the callback an engine loop reports its runs to.
func (m *selfMonitor) observer(name string) func(time.Duration, error) {
	return func(d time.Duration, err error) { m.rec.Observe(name, d, err) }
}

// attachDB connects the sources that read PostgreSQL.
func (m *selfMonitor) attachDB(pool *pgxpool.Pool, dsn string) {
	m.svc.Database = func(ctx context.Context) (time.Duration, error) {
		started := time.Now()
		err := pool.Ping(ctx)
		return time.Since(started), err
	}
	// store.Current opens its own connection, so the schema version is read at most once a minute.
	var mu sync.Mutex
	var at time.Time
	var ver int64
	var pending bool
	m.svc.Schema = func(ctx context.Context) (int64, bool, error) {
		mu.Lock()
		defer mu.Unlock()
		if !at.IsZero() && time.Since(at) < time.Minute {
			return ver, pending, nil
		}
		v, p, err := store.Current(ctx, dsn)
		if err != nil {
			return 0, false, err
		}
		ver, pending, at = v, p, time.Now()
		return v, p, nil
	}
	m.svc.Names = func(ctx context.Context) (map[string]string, error) {
		rows, err := pool.Query(ctx, `SELECT id::text, name FROM vdcm WHERE removed_at IS NULL`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				return nil, err
			}
			out[id] = name
		}
		return out, rows.Err()
	}
	m.svc.OpenAlarms = func(ctx context.Context) (selfmon.Alarms, error) {
		rows, err := pool.Query(ctx, `SELECT severity, count(*) FROM alarm WHERE state <> 'cleared' GROUP BY severity`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := selfmon.Alarms{}
		for rows.Next() {
			var sev string
			var n int
			if err := rows.Scan(&sev, &n); err != nil {
				return nil, err
			}
			out[sev] = n
		}
		return out, rows.Err()
	}
	// The notification queue belongs to another feature and may not exist in
	// every deployment: any failure reads as "not available".
	m.svc.Notifications = func(ctx context.Context) (selfmon.QueueStats, error) {
		var q selfmon.QueueStats
		var oldest *time.Time
		err := pool.QueryRow(ctx, `SELECT count(*), min(next_attempt_at) FROM notification_delivery
			WHERE status IN ('queued','sending','failed')`).Scan(&q.Depth, &oldest)
		if err != nil {
			return q, errors.Join(selfmon.ErrUnavailable, err)
		}
		if oldest != nil && time.Since(*oldest) > 0 {
			q.OldestAgeSeconds = time.Since(*oldest).Seconds()
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM notification_delivery
			WHERE status = 'dead' AND created_at > now() - interval '24 hours'`).Scan(&q.DeadLast24h); err != nil {
			return q, errors.Join(selfmon.ErrUnavailable, err)
		}
		return q, nil
	}
}

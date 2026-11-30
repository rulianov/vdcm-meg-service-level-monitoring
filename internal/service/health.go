package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/clock"
)

// Health states (docs/UI_DESIGN.md §3.2).
const (
	HealthOK      = "OK"
	HealthWarning = "WARNING"
	HealthAlarm   = "ALARM"
	HealthUnknown = "UNKNOWN"
	// HealthMaintenance is set while an active maintenance window covers the
	// service (internal/maintenance): alarms are still recorded, nobody is
	// notified, and the time is left out of availability.
	HealthMaintenance = "MAINTENANCE"
)

// serviceAffectingCategories are the alarm categories that put a service in
// ALARM when they are major or critical (docs/ARCHITECTURE.md §8.2). Quality,
// redundancy, CA and licence alarms only warn.
const serviceAffectingCategories = `('loss','etr290_p1','av','equipment','packager','timing')`

// AlarmHealth is the health one open alarm gives the entity it is bound to:
// ALARM for a major or critical alarm of a service-affecting category,
// WARNING for any other alarm that is not informational, OK otherwise. It is
// the per-alarm form of servicesSQL, so that views of a service (the path,
// docs/ARCHITECTURE.md §5.5) do not grow a second health model.
func AlarmHealth(category, severity string) string {
	switch {
	case (severity == "critical" || severity == "major") && IsServiceAffecting(category):
		return HealthAlarm
	case severity != "info":
		return HealthWarning
	}
	return HealthOK
}

// IsServiceAffecting reports whether alarms of the category can put a service
// in ALARM (the list in serviceAffectingCategories).
func IsServiceAffecting(category string) bool {
	switch category {
	case "loss", "etr290_p1", "av", "equipment", "packager", "timing":
		return true
	}
	return false
}

// HealthUpdater derives the health of services and vDCMs from open alarms and
// reachability, and records every change as a state interval. It is the first
// version of docs/ARCHITECTURE.md §8.5: impact, protection and root-cause
// roll-up refine it later.
type HealthUpdater struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
	// AfterRefresh, if set, is called after every refresh that committed. The
	// SLA job uses it to record that the monitor is computing health
	// (internal/sla coverage); its error is logged, never returned.
	AfterRefresh func(ctx context.Context) error
	// Observe, if set, is told how long every periodic refresh took and
	// whether it failed (system health page, internal/selfmon).
	Observe func(d time.Duration, err error)
	// Maintenance, if set, returns the services (ID to window ID) that an
	// active maintenance window covers at the given time. They are
	// MAINTENANCE whatever their alarms say; docs/ARCHITECTURE.md §8.5 lists it
	// first. A failing lookup fails the refresh, so that a database hiccup does
	// not flip every serviced service back to ALARM.
	Maintenance func(ctx context.Context, now time.Time) (map[string]string, error)
}

// HealthResult counts the changes of one refresh.
type HealthResult struct {
	ServicesChanged, VDCMsChanged int
}

// alarmedCond and warnedCond are what one open alarm gives the service it counts for, before the member's role and
// the alarm's impact are looked at. A member's alarm adds those two checks; a derived one (an alarm of the active
// backup chain, DerivedImpactSQL) has impact 'service' and no receiver role by construction.
const (
	alarmedCond = `a.category IN ` + serviceAffectingCategories + ` AND a.severity IN ('critical','major')
                 AND (a.state <> 'flapping' OR a.severity = 'critical')`
	warnedCond = `a.severity <> 'info'`
)

var servicesSQL = `
WITH live_alarm AS MATERIALIZED (
  -- The alarms that count, read once: open, flapping and clearing (still held). Everything below that looks at an
  -- alarm or its alarm_impact rows starts from this set, so the cost follows the live alarms and not the alarm history
  -- (audit P-1: a join on the whole alarm and alarm_impact tables read every row of both on each refresh).
  SELECT a.id, a.entity_id, a.vdcm_id, a.category, a.severity, a.state
  FROM alarm a
  WHERE a.state IN ('open','flapping','clearing')
), live_impact AS MATERIALIZED (
  -- Their alarm_impact rows, through the primary key (alarm_id, service_id).
  SELECT i.alarm_id, i.service_id, i.impact
  FROM alarm_impact i
  WHERE i.alarm_id IN (SELECT la.id FROM live_alarm la)
), alarms AS (
  -- Only alarms that count: open, flapping and clearing (still held). A
  -- soaking alarm has not been confirmed yet. A flapping alarm warns, and only
  -- a critical service-affecting one alarms, so that a toggling quality or
  -- major alarm does not make the service flip between OK and ALARM. The
  -- impact computed by the alarm engine (alarm_impact) caps an alarm that
  -- sits on a standby leg to a warning, or drops it for the service; without
  -- a row (the engine has not looked yet) the alarm counts in full, except on a receive-only input
  -- (role 'receiver'), which can warn the service but never alarm it, with or without a row.
  -- The second branch is the alarms of the backup service's chain while the service is on air with it: alarm_impact
  -- rows with impact 'service' of an entity that is not a member of the service (service.DerivedImpactSQL). They
  -- count like a member's alarm; without the row nothing changes. The final bool_or counts nothing twice.
  SELECT service_id, bool_or(alarmed) AS alarmed, bool_or(warned) AS warned
  FROM (
    SELECT m.service_id,
           bool_or(` + alarmedCond + `
                   AND m.role <> '` + RoleReceiver + `'
                   AND coalesce(i.impact, 'service') = 'service') AS alarmed,
           bool_or(` + warnedCond + ` AND coalesce(i.impact, 'service') <> 'none') AS warned
    FROM service_member m
    JOIN live_alarm a ON a.entity_id = m.entity_id
    LEFT JOIN live_impact i ON i.alarm_id = a.id AND i.service_id = m.service_id
    GROUP BY m.service_id
    UNION ALL
    SELECT d.service_uuid,
           bool_or(` + alarmedCond + `),
           bool_or(` + warnedCond + `)
    FROM (` + DerivedImpactOver("live_alarm", "live_impact") + `) d
    JOIN live_alarm a ON a.id = d.alarm_uuid
    GROUP BY d.service_uuid
  ) u
  GROUP BY service_id
), reach AS (
  -- A service is only as known as the devices on its path. REST alone is not
  -- needed: the status gauges come over the service metrics, so a device whose
  -- REST interface is down but whose metrics answer (a partial outage) keeps
  -- the states of its services. A receive-only input (role 'receiver') is not on the path: a receiver
  -- that cannot be reached does not make the service unknown.
  SELECT m.service_id, bool_and(v.rest_state = 'up' OR v.svc_metrics_state = 'up') AS up
  FROM service_member m
  JOIN entity e ON e.id = m.entity_id
  JOIN vdcm v ON v.id = e.vdcm_id
  WHERE m.role <> '` + RoleReceiver + `'
  GROUP BY m.service_id
)
SELECT s.id::text, s.health,
  CASE WHEN NOT coalesce(r.up, false) THEN 'UNKNOWN'
       WHEN coalesce(a.alarmed, false) THEN 'ALARM'
       WHEN coalesce(a.warned, false) THEN 'WARNING'
       WHEN s.protected THEN 'WARNING' -- running on the backup leg: at least a warning
       ELSE 'OK' END AS desired
FROM service s
LEFT JOIN reach r ON r.service_id = s.id
LEFT JOIN alarms a ON a.service_id = s.id
WHERE s.retired_at IS NULL`

// vdcmsSQL: a vDCM that answers on neither REST nor the service metrics is in
// ALARM, one that was never reached is UNKNOWN. A vDCM that answers on one of
// them but has another interface failing (REST down with metrics up, REST up
// with a metrics endpoint down, credentials or certificate rejected) is
// WARNING, as is one with an open vDCM-level alarm. A vDCM whose application
// reports it is not ready (the monitor alarm vdcm_not_ready) is in ALARM.
const vdcmsSQL = `
SELECT v.id::text, v.health,
  CASE WHEN v.rest_state = 'unknown' AND v.svc_metrics_state = 'unknown' THEN 'UNKNOWN'
       WHEN v.rest_state <> 'up' AND v.svc_metrics_state <> 'up' THEN 'ALARM'
       WHEN EXISTS (SELECT 1 FROM alarm a WHERE a.vdcm_id = v.id AND a.origin = 'monitor' AND a.category = 'equipment'
                    AND a.severity IN ('critical','major') AND a.state IN ('open','flapping','clearing')) THEN 'ALARM'
       WHEN v.rest_state IN ('down','auth_failed','tls_error') OR v.svc_metrics_state IN ('down','auth_failed','tls_error')
            OR v.host_metrics_state IN ('down','auth_failed','tls_error') THEN 'WARNING'
       WHEN EXISTS (SELECT 1 FROM alarm a WHERE a.vdcm_id = v.id AND a.entity_id IS NULL AND a.state IN ('open','flapping','clearing')
                    AND a.severity <> 'info') THEN 'WARNING'
       ELSE 'OK' END AS desired
FROM vdcm v
WHERE v.removed_at IS NULL AND v.enabled`

type change struct{ id, from, to string }

func (u *HealthUpdater) changes(ctx context.Context, tx pgx.Tx, q string) ([]change, error) {
	return u.changesWith(ctx, tx, q, nil)
}

// changesWith is changes with the services in cover forced to MAINTENANCE.
func (u *HealthUpdater) changesWith(ctx context.Context, tx pgx.Tx, q string, cover map[string]string) ([]change, error) {
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []change
	for rows.Next() {
		var c change
		if err := rows.Scan(&c.id, &c.from, &c.to); err != nil {
			return nil, err
		}
		if _, inWindow := cover[c.id]; inWindow {
			c.to = HealthMaintenance
		}
		if c.from != c.to {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// Refresh recomputes health and writes only what changed.
func (u *HealthUpdater) Refresh(ctx context.Context) (HealthResult, error) {
	var res HealthResult
	now := u.Clock.Now()
	tx, err := u.Pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var covered map[string]string
	if u.Maintenance != nil {
		if covered, err = u.Maintenance(ctx, now); err != nil {
			return res, fmt.Errorf("maintenance windows: %w", err)
		}
	}
	for _, spec := range []struct {
		kind, query, table string
		count              *int
	}{
		{"service", servicesSQL, "service", &res.ServicesChanged},
		{"vdcm", vdcmsSQL, "vdcm", &res.VDCMsChanged},
	} {
		var cover map[string]string
		if spec.kind == "service" {
			cover = covered
		}
		cs, err := u.changesWith(ctx, tx, spec.query, cover)
		if err != nil {
			return res, fmt.Errorf("compute %s health: %w", spec.kind, err)
		}
		if len(cs) == 0 {
			continue
		}
		if err := recordPrior(ctx, tx, spec.kind, cs, now); err != nil && u.Log != nil {
			u.Log.Warn("recording the previous health state", "kind", spec.kind, "error", err.Error())
		}
		b := &pgx.Batch{}
		for _, c := range cs {
			if spec.kind == "service" {
				b.Queue(`UPDATE service SET health=$2, health_since=$3 WHERE id = $1::uuid`, c.id, c.to, now)
			} else {
				b.Queue(`UPDATE vdcm SET health=$2 WHERE id = $1::uuid`, c.id, c.to)
			}
			b.Queue(`UPDATE state_interval SET to_at=$3 WHERE subject_type=$1 AND subject_id=$2::uuid AND to_at IS NULL`, spec.kind, c.id, now)
			b.Queue(`INSERT INTO state_interval (subject_type, subject_id, state, from_at) VALUES ($1,$2::uuid,$3,$4)
				ON CONFLICT DO NOTHING`, spec.kind, c.id, c.to, now)
		}
		if err := tx.SendBatch(ctx, b).Close(); err != nil {
			return res, fmt.Errorf("write %s health: %w", spec.kind, err)
		}
		if err := recordTransitions(ctx, tx, spec.kind, cs, now); err != nil && u.Log != nil {
			u.Log.Warn("recording the cause of a health change", "kind", spec.kind, "error", err.Error())
		}
		*spec.count = len(cs)
	}
	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	if u.AfterRefresh != nil {
		if err := u.AfterRefresh(ctx); err != nil && ctx.Err() == nil && u.Log != nil {
			u.Log.Warn("after health refresh", "error", err.Error())
		}
	}
	return res, nil
}

// Run refreshes every interval until ctx is cancelled.
func (u *HealthUpdater) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		started := time.Now()
		res, err := u.Refresh(ctx)
		if u.Observe != nil && ctx.Err() == nil {
			u.Observe(time.Since(started), err)
		}
		if err != nil && ctx.Err() == nil {
			if u.Log != nil {
				u.Log.Warn("refreshing health", "error", err.Error())
			}
		} else if u.Log != nil && (res.ServicesChanged+res.VDCMsChanged) > 0 {
			u.Log.Info("health changed", "services", res.ServicesChanged, "vdcms", res.VDCMsChanged)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

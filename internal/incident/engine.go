package incident

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
)

// DefaultInterval is how often the engine runs.
const DefaultInterval = 3 * time.Second

// protectedEvery is how often the protected flag of the services is refreshed
// from the stored paths (it only changes when a path does).
const protectedEvery = 15 * time.Second

// Engine advances the alarm state machine, works out impact, roles and
// incidents and keeps the protected flag of the services. It is the alarm
// engine of docs/ARCHITECTURE.md §8: one pass reads the alarms that count and
// writes only what changed.
type Engine struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
	// Lifecycle, if set, is ticked at the start of every pass: soaking alarms
	// open, held clears complete, flapping ends.
	Lifecycle *alarm.Lifecycle
	// Window and ConnectivityThreshold default to DefaultWindow and
	// DefaultConnectivityThreshold.
	Window                time.Duration
	ConnectivityThreshold int
	// OnChange, if set, is called after a pass that changed alarms or
	// incidents (the path engine uses it to redraw root-cause markers).
	OnChange func()
	// Protection tells which rule sets service.protected; nil means the default (failover).
	Protection *appsettings.ProtectionCache
	// Model reports the redundancy model (appsettings.ModelLegacy, ModelShadow, ModelGroups), read on every cycle; nil
	// or anything but "groups" is the legacy model, in which nothing of the redundancy rebuild is reached
	// (appsettings.RedundancyModelCache.Model fits). In "groups" the impact of an alarm on a leg endpoint comes from the
	// redundancy groups, service.protected also counts the groups, the derived impacts of the backup relations cover all
	// relation kinds and incident_path_state is written (groups.go).
	Model func(ctx context.Context) string
	// Facts reads the live facts of the redundancy groups (the type of path.Store.Facts; the wiring sets both to
	// redundancy.LoadGroupFacts). Required in model groups: without it the groups cannot be evaluated, a warning is
	// logged and every entity keeps today's rule.
	Facts FactsFunc
	// PathCurrent returns the current path of a service (path.Store.Current); the incident snapshots of the path state
	// are taken from it. nil: no snapshots.
	PathCurrent PathCurrentFunc

	lastProtected time.Time
	// lastGroupWarn rate-limits the warning of a group evaluation that failed (groups.go).
	lastGroupWarn time.Time
	// backupSeen is when each backup relation was last active: the hold-down of backup.go.
	backupSeen map[relKey]time.Time
}

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

// Cycle runs one pass.
func (e *Engine) Cycle(ctx context.Context) (Stats, error) {
	var st Stats
	if e.Lifecycle != nil {
		if _, err := e.Lifecycle.Tick(ctx); err != nil {
			return st, fmt.Errorf("advance alarms: %w", err)
		}
	}
	now := e.Clock.Now()
	tx, err := e.Pool.Begin(ctx)
	if err != nil {
		return st, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	snap, err := e.snapshot(ctx, tx, now)
	if err != nil {
		return st, err
	}
	res := Compute(snap.in)
	st, err = e.apply(ctx, tx, snap, res, now)
	if err != nil {
		return st, err
	}
	if err := tx.Commit(ctx); err != nil {
		return st, err
	}
	if len(snap.jobs) > 0 {
		e.writePathStates(ctx, snap.jobs) // best effort: a failure never blocks an incident
	}
	if now.Sub(e.lastProtected) >= protectedEvery {
		e.lastProtected = now
		if err := e.refreshProtected(ctx); err != nil {
			e.log().Warn("refreshing the protected flag", "error", err.Error())
		}
	}
	if st.Changed() && e.OnChange != nil {
		e.OnChange()
	}
	return st, nil
}

// refreshProtected sets service.protected from the stored paths under the protection mode (setting
// "protection", read through the cache at every run, so a change applies within one refresh). The rule is
// path.ProtectionReasons written as a jsonpath (path.ProtectedJSONPath); a test keeps the two equal.
func (e *Engine) refreshProtected(ctx context.Context) error {
	if e.groupsMode(ctx) {
		return e.refreshProtectedGroups(ctx, e.Protection.Mode(ctx))
	}
	jp := path.ProtectedJSONPath(e.Protection.Mode(ctx))
	if jp == "" {
		// Mode "off": the path never protects a service.
		_, err := e.Pool.Exec(ctx, `UPDATE service SET protected = false WHERE protected AND retired_at IS NULL`)
		return err
	}
	_, err := e.Pool.Exec(ctx, `
		UPDATE service s SET protected = x.prot
		FROM (
		  SELECT s2.id, coalesce(jsonb_path_exists(p.graph, $1::jsonpath), false) AS prot
		  FROM service s2
		  LEFT JOIN LATERAL (SELECT graph FROM service_path WHERE service_id = s2.id ORDER BY version DESC LIMIT 1) p ON true
		  WHERE s2.retired_at IS NULL
		) x
		WHERE s.id = x.id AND s.protected IS DISTINCT FROM x.prot`, jp)
	return err
}

// Run runs a pass every interval until ctx is cancelled.
func (e *Engine) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if st, err := e.Cycle(ctx); err != nil {
			if ctx.Err() == nil {
				e.log().Warn("alarm engine", "error", err.Error())
			}
		} else if st.Changed() {
			e.log().Info("incidents updated", "opened", st.Opened, "escalated", st.Escalated, "resolved", st.Resolved, "alarms", st.AlarmsChanged)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

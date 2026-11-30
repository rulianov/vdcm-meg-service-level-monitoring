// Package pathcheck raises the monitor alarm path_inconsistent for a service whose stored path carries findings of the path
// check (internal/path/check.go, docs/DESIGN_PATH_PAIR_ROBUST.md section 9): a link that the evidence cannot carry was left out
// of the drawing, a pair of devices is split over two stages. The correlation and the path builder are meant to make every
// finding impossible; this alarm is how the operator learns that one happened anyway (a rule that regressed, an operator's pin
// that contradicts the evidence is not a finding: a pin is a statement).
//
// The findings link_cycle, link_into_origin and link_label_loop are shown on the Path tab only and raise no alarm.
//
// The alarm is a monitor-origin alarm of category redundancy that goes through alarm.Monitor, so debounce, masks, silences and
// notifications apply as for every other monitor alarm. It clears when the next path of the service is clean. The findings are read
// from the stored latest path of every live service (no migration, no new table).
package pathcheck

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
)

// Alarm name and identity prefix. The prefix must not start with another prefix of alarm.Monitor scopes (status|, mon|, host|,
// audit|, red|).
const (
	AlarmName = "path_inconsistent"
	Prefix    = "pcheck|"
)

// DefaultInterval is how often the stored paths are read.
const DefaultInterval = 60 * time.Second

// Finding is one diagnostic of one service.
type Finding struct {
	ServiceID, ServiceName string
	VDCMID                 string
	Diagnostic             path.Diagnostic
}

// Key is the identity below the prefix: the service and the diagnostic, so that one alarm lives as long as the same finding does.
func (f Finding) Key() string {
	sum := sha256.Sum256([]byte(f.Diagnostic.Detail))
	return f.ServiceID + "|" + f.Diagnostic.Code + "|" + hex.EncodeToString(sum[:4])
}

// Condition turns the finding into a condition for alarm.Monitor.
func (f Finding) Condition() alarm.Condition {
	return alarm.Condition{
		Key: f.Key(), Name: AlarmName, Severity: alarm.SevWarning, Category: alarm.CatRedundancy,
		Subject: fmt.Sprintf("The path of %s is not consistent: %s", f.ServiceName, f.Diagnostic.Detail),
		Detail:  map[string]any{"serviceId": f.ServiceID, "service": f.ServiceName, "code": f.Diagnostic.Code, "detail": f.Diagnostic.Detail, "devices": f.Diagnostic.Devices},
	}
}

// Engine keeps the alarms current.
type Engine struct {
	Pool   *pgxpool.Pool
	Alarms *alarm.Monitor
	Clock  clock.Clock
	Log    *slog.Logger
	// Observe, if set, is told how long every run took and whether it failed.
	Observe func(d time.Duration, err error)

	pending map[string]bool
}

// Result counts what one cycle did.
type Result struct {
	Findings        int
	Raised, Cleared int
}

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

// Run evaluates every interval until ctx is cancelled.
func (e *Engine) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		started := time.Now()
		res, err := e.Cycle(ctx)
		if e.Observe != nil && ctx.Err() == nil {
			e.Observe(time.Since(started), err)
		}
		switch {
		case err != nil && ctx.Err() == nil:
			e.log().Warn("evaluating path checks", "error", err.Error())
		case res.Raised+res.Cleared > 0:
			e.log().Info("path check alarms updated", "findings", res.Findings, "raised", res.Raised, "cleared", res.Cleared)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Cycle reads the findings of the stored paths and reconciles the alarms of every device concerned, and of every device that has a
// live alarm of ours (so that it clears).
func (e *Engine) Cycle(ctx context.Context) (Result, error) {
	var res Result
	findings, err := e.Findings(ctx)
	if err != nil {
		return res, err // an unreadable database says nothing about paths
	}
	res.Findings = len(findings)
	byVDCM := map[string][]Finding{}
	for _, f := range findings {
		byVDCM[f.VDCMID] = append(byVDCM[f.VDCMID], f)
	}
	live, err := e.liveVDCMs(ctx)
	if err != nil {
		return res, err
	}
	for _, v := range live {
		if _, ok := byVDCM[v]; !ok {
			byVDCM[v] = nil
		}
	}
	for v := range e.pending { // a device that had a finding last time is reconciled again, so that the debounce restarts
		if _, ok := byVDCM[v]; !ok {
			byVDCM[v] = nil
		}
	}
	e.pending = map[string]bool{}
	ids := make([]string, 0, len(byVDCM))
	for v, fs := range byVDCM {
		ids = append(ids, v)
		if len(fs) > 0 {
			e.pending[v] = true
		}
	}
	sort.Strings(ids)
	var firstErr error
	for _, v := range ids {
		var conds []alarm.Condition
		for _, f := range byVDCM[v] {
			conds = append(conds, f.Condition())
		}
		r, err := e.Alarms.Reconcile(ctx, v, alarm.Scope{Prefix: Prefix, Source: "rule"}, conds)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("vdcm %s: %w", v, err)
			}
			continue
		}
		res.Raised += r.Raised
		res.Cleared += r.Cleared
	}
	return res, firstErr
}

// Findings reads the diagnostics of the latest stored path of every live service.
func (e *Engine) Findings(ctx context.Context) ([]Finding, error) {
	rows, err := e.Pool.Query(ctx, `SELECT s.id::text, s.name, p.graph->'diagnostics'
		FROM service s JOIN LATERAL (SELECT graph FROM service_path WHERE service_id = s.id ORDER BY version DESC LIMIT 1) p ON true
		WHERE s.retired_at IS NULL AND p.graph ? 'diagnostics' ORDER BY s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Finding
	for rows.Next() {
		var id, name string
		var raw []byte
		if err := rows.Scan(&id, &name, &raw); err != nil {
			return nil, err
		}
		var ds []path.Diagnostic
		if err := json.Unmarshal(raw, &ds); err != nil {
			continue
		}
		for _, d := range ds {
			if len(d.Devices) == 0 {
				continue // no device to hang the alarm on
			}
			switch d.Code {
			case path.DiagLinkCycle, path.DiagLinkIntoOrigin, path.DiagLinkLabelLoop:
				continue // shown on the Path tab only: link_cycle until it is proven quiet on legitimate bidirectional topologies (REVIEW S6); the other two are links the check already left out of the drawing
			}
			out = append(out, Finding{ServiceID: id, ServiceName: name, VDCMID: d.Devices[0], Diagnostic: d})
		}
	}
	return out, rows.Err()
}

func (e *Engine) liveVDCMs(ctx context.Context) ([]string, error) {
	rows, err := e.Pool.Query(ctx, `SELECT DISTINCT vdcm_id::text FROM alarm WHERE origin='monitor' AND state<>'cleared' AND starts_with(identity_key, $1)`, Prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

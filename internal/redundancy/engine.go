package redundancy

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/service"
)

// DefaultInterval is how often the engine evaluates. The stored paths change
// at most every path-engine run (30 s); alarm.Monitor wants two evaluations in
// a row to raise or clear, so an alarm follows a change within about 30 s.
const DefaultInterval = 15 * time.Second

// flagsMaxAge is how old an entity's status gauges may be to count. The scrape
// confirms them every full snapshot; older ones say nothing about now.
const flagsMaxAge = 5 * time.Minute

// redundancyTypeIDs are the device alarms that say redundancy is lost: Service
// Redundancy Loss, TS Redundancy Loss, Redundancy Lost Warning and Error
// (docs/ARCHITECTURE.md §8.2). "Service in Backup" (74, 77) is not among them:
// it says the service runs on its backup.
var redundancyTypeIDs = map[int]bool{117: true, 135: true, 971: true, 972: true}

// vdcmFaultNames are the monitor alarms of a vDCM as a whole that make a standby
// device unfit to take over.
const vdcmFaultNames = `('vdcm_unreachable','vdcm_not_ready','node_operational_failure','app_operational_failure')`

// Engine keeps the redundancy alarms current.
type Engine struct {
	Pool   *pgxpool.Pool
	Alarms *alarm.Monitor
	Clock  clock.Clock
	Log    *slog.Logger
	// Observe, if set, is told how long every run took and whether it failed.
	Observe func(d time.Duration, err error)
	// Protection tells which rule decides running_on_backup (setting "protection"); nil means the
	// default (failover). It is read at every cycle.
	Protection *appsettings.ProtectionCache
	// Model tells which redundancy model runs (setting "redundancy_model": appsettings.ModelLegacy, ModelShadow or
	// ModelGroups); it is read at every cycle. nil means legacy: the evaluation below is then exactly the one that
	// existed before the group model, and none of the group code runs. The wiring passes
	// (*appsettings.RedundancyModelCache).Model.
	Model func(ctx context.Context) string
	// Splice returns the splice channels of the given services by service id. nil means the stored channels
	// (splice.LoadForServices on Pool, which is empty while the splice monitor is off); the field is a hook for tests
	// and for another source. The group model flags a backup transition that happens during a splice.
	Splice func(ctx context.Context, serviceIDs []string) (map[string][]redgroup.SpliceState, error)

	// pending are the vDCMs that had a finding last time. They are reconciled
	// again even when nothing is found now, so that alarm.Monitor's count of
	// consecutive evaluations restarts: a standby that toggles at every
	// evaluation must not add up to a raise.
	pending map[string]bool

	mem        memory // the group model's memory between cycles (memory.go)
	lastShadow string // the hash of the last shadow records written, so that an unchanged comparison writes nothing
}

// Result counts what one cycle did.
type Result struct {
	Findings                 int
	Raised, Cleared, Updated int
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
			e.log().Warn("evaluating redundancy alarms", "error", err.Error())
		case res.Raised+res.Cleared > 0:
			e.log().Info("redundancy alarms updated", "findings", res.Findings, "raised", res.Raised, "cleared", res.Cleared)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Cycle runs one evaluation. A failure to read the paths or the facts changes
// no alarm: an unreadable database says nothing about redundancy.
//
// In the legacy model (and when Model is nil) the stored paths are evaluated as they always were. In the shadow model
// that evaluation is the one that raises alarms and the group model runs next to it, only recording the difference. In
// the groups model the group model raises the alarms.
func (e *Engine) Cycle(ctx context.Context) (Result, error) {
	switch e.model(ctx) {
	case appsettings.ModelGroups:
		return e.cycleGroups(ctx)
	case appsettings.ModelShadow:
		return e.cycleShadow(ctx)
	}
	res, _, err := e.cycleLegacy(ctx)
	return res, err
}

// model is the redundancy model in force; anything but shadow and groups is legacy.
func (e *Engine) model(ctx context.Context) string {
	if e.Model == nil {
		return appsettings.ModelLegacy
	}
	switch m := e.Model(ctx); m {
	case appsettings.ModelShadow, appsettings.ModelGroups:
		return m
	}
	return appsettings.ModelLegacy
}

// cycleLegacy is the evaluation of the legacy model. It also returns the findings, for the shadow comparison.
func (e *Engine) cycleLegacy(ctx context.Context) (Result, []Finding, error) {
	var res Result
	svcs, err := e.loadServices(ctx)
	if err != nil {
		return res, nil, fmt.Errorf("load service paths: %w", err)
	}
	facts, err := e.loadFacts(ctx, svcs)
	if err != nil {
		return res, nil, fmt.Errorf("load facts: %w", err)
	}
	facts.Protection = e.Protection.Mode(ctx)
	findings := Evaluate(svcs, facts)
	res, err = e.reconcile(ctx, findings)
	return res, findings, err
}

// reconcile makes the live redundancy alarms match the findings.
func (e *Engine) reconcile(ctx context.Context, findings []Finding) (Result, error) {
	var res Result
	res.Findings = len(findings)

	byVDCM := map[string][]Finding{}
	for _, f := range findings {
		byVDCM[f.VDCMID] = append(byVDCM[f.VDCMID], f)
	}
	// Every vDCM that has a live redundancy alarm is reconciled too, so that
	// the alarm clears when no finding is left for it.
	live, err := e.liveVDCMs(ctx)
	if err != nil {
		return res, fmt.Errorf("find live alarms: %w", err)
	}
	for _, v := range live {
		if _, ok := byVDCM[v]; !ok {
			byVDCM[v] = nil
		}
	}
	for v := range e.pending {
		if _, ok := byVDCM[v]; !ok {
			byVDCM[v] = nil
		}
	}
	e.pending = map[string]bool{}
	for v, fs := range byVDCM {
		if len(fs) > 0 {
			e.pending[v] = true
		}
	}
	ids := make([]string, 0, len(byVDCM))
	for v := range byVDCM {
		ids = append(ids, v)
	}
	sort.Strings(ids)

	var firstErr error
	for _, v := range ids {
		fs := byVDCM[v]
		conds := make([]alarm.Condition, 0, len(fs))
		for _, f := range fs {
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
		n, err := e.refreshText(ctx, v, fs)
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("vdcm %s: %w", v, err)
		}
		res.Updated += n
	}
	return res, firstErr
}

// refreshText brings the subject and detail of the live alarms up to date:
// alarm.Monitor leaves a live alarm as it is, but the services it lists and the
// reasons it gives change while the alarm stays open.
func (e *Engine) refreshText(ctx context.Context, vdcmID string, fs []Finding) (int, error) {
	n := 0
	now := e.Alarms.Clock.Now()
	for _, f := range fs {
		body, err := json.Marshal(f.Detail)
		if err != nil {
			continue
		}
		tag, err := e.Pool.Exec(ctx, `UPDATE alarm SET subject=$3, detail=$4::jsonb, updated_at=$5
			WHERE vdcm_id::text=$1 AND origin='monitor' AND identity_key=$2 AND state<>'cleared' AND (subject<>$3 OR detail<>$4::jsonb)`,
			vdcmID, Prefix+f.Key, f.Subject, string(body), now)
		if err != nil {
			return n, err
		}
		n += int(tag.RowsAffected())
	}
	return n, nil
}

func (e *Engine) liveVDCMs(ctx context.Context) ([]string, error) {
	rows, err := e.Pool.Query(ctx, `SELECT DISTINCT vdcm_id::text FROM alarm
		WHERE origin='monitor' AND state<>'cleared' AND starts_with(identity_key, $1)`, Prefix)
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

// redundantPath selects the stored paths that have a redundancy point: a stage
// that is an HA pair or pool, has more than one hop, or has a backup or
// alternate input. A service without any needs no evaluation, and its alarms,
// if it had any, clear.
const redundantPath = `$.stages[*] ? (@.redundancy != "none" || @.hops.size() > 1 || exists(@.hops[*].inputs[*] ? (@.role == "backup" || @.role == "alternate")))`

func (e *Engine) loadServices(ctx context.Context) ([]Service, error) {
	rows, err := e.Pool.Query(ctx, `SELECT s.id::text, s.name, p.graph
		FROM service s
		JOIN LATERAL (SELECT graph FROM service_path WHERE service_id = s.id ORDER BY version DESC LIMIT 1) p ON true
		WHERE s.retired_at IS NULL AND jsonb_path_exists(p.graph, $1::jsonpath)
		ORDER BY s.id`, redundantPath)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Service
	for rows.Next() {
		var s Service
		var raw []byte
		if err := rows.Scan(&s.ID, &s.Name, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &s.Graph); err != nil {
			e.log().Warn("unreadable service path", "service", s.ID, "error", err.Error())
			continue
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// loadFacts reads what is wrong with the entities and vDCMs of the paths:
// open alarms (ours excluded, so that a lost standby does not keep itself
// lost), vDCM-level faults and the latest status gauges.
func (e *Engine) loadFacts(ctx context.Context, svcs []Service) (Facts, error) {
	f := Facts{Alarms: map[string][]string{}, VDCMAlarms: map[string][]string{}, Flags: map[string]map[string]float64{}}
	ents, vdcms := Candidates(svcs)
	if len(ents) == 0 {
		return f, nil
	}
	rows, err := e.Pool.Query(ctx, `SELECT entity_id::text, name, category, severity, coalesce(type_id, 0) FROM alarm
		WHERE entity_id = ANY($1::text[]::uuid[]) AND state IN ('open','flapping','clearing') AND severity <> 'info'
		  AND NOT (origin = 'monitor' AND starts_with(identity_key, $2))`, ents, Prefix)
	if err != nil {
		return f, err
	}
	for rows.Next() {
		var ent, name, cat, sev string
		var typeID int
		if err := rows.Scan(&ent, &name, &cat, &sev, &typeID); err != nil {
			rows.Close()
			return f, err
		}
		if service.IsServiceAffecting(cat) || cat == string(alarm.CatRedundancy) && redundancyTypeIDs[typeID] {
			f.Alarms[ent] = append(f.Alarms[ent], fmt.Sprintf("alarm %s (%s)", name, sev))
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return f, err
	}

	rows, err = e.Pool.Query(ctx, `SELECT vdcm_id::text, name, severity FROM alarm
		WHERE vdcm_id = ANY($1::text[]::uuid[]) AND entity_id IS NULL AND state IN ('open','flapping','clearing') AND severity <> 'info'
		  AND ((origin = 'monitor' AND name IN `+vdcmFaultNames+`) OR (origin = 'vdcm' AND type_id = ANY($2)))`,
		vdcms, []int32{84, 117, 135, 971, 972})
	if err != nil {
		return f, err
	}
	for rows.Next() {
		var v, name, sev string
		if err := rows.Scan(&v, &name, &sev); err != nil {
			rows.Close()
			return f, err
		}
		f.VDCMAlarms[v] = append(f.VDCMAlarms[v], fmt.Sprintf("alarm %s (%s)", name, sev))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return f, err
	}

	rows, err = e.Pool.Query(ctx, `SELECT entity_id::text, flags FROM entity_status
		WHERE entity_id = ANY($1::text[]::uuid[]) AND observed_at > $2`, ents, e.Clock.Now().Add(-flagsMaxAge))
	if err != nil {
		return f, err
	}
	defer rows.Close()
	for rows.Next() {
		var ent string
		var raw []byte
		if err := rows.Scan(&ent, &raw); err != nil {
			return f, err
		}
		var fl map[string]float64
		if json.Unmarshal(raw, &fl) == nil {
			f.Flags[ent] = fl
		}
	}
	return f, rows.Err()
}

package alarm

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/mask"
	"vdcm-monitor/internal/platform/clock"
)

// Prefixes of the identity keys of the alarms the monitor raises itself
// (origin 'monitor'). The device-alarm ingestion only ever touches origin
// 'vdcm', and each Scope below only touches its own prefix, so the three
// kinds of alarm cannot clear one another.
const (
	// StatusPrefix is for alarms derived from the status gauges (ts_loss, ...).
	StatusPrefix = "status|"
	// MonitorPrefix is for the monitor's own findings about a vDCM
	// (vdcm_unreachable, metrics_stale, ...).
	MonitorPrefix = "mon|"
	// HostPrefix is for alarms derived from the host and application health of
	// a vDCM (bond_degraded, disk_full, process_restart, licence_expiring, ...;
	// internal/health). It must not start with another prefix, because the
	// scopes find their alarms by prefix.
	HostPrefix = "host|"
	// SystemPrefix is for alarms about the monitor's own resources (disk_space_low,
	// disk_space_critical, disk_unknown; internal/diskhealth), raised on the reserved
	// system vDCM row.
	SystemPrefix = "sys|"
)

// RaiseObservations is the number of consecutive evaluations a condition must
// hold before its alarm is raised. Together with MissedPollsToClear for the
// clear it keeps a one-scrape blip from raising or clearing anything.
const RaiseObservations = 2

// Condition is something wrong with a vDCM as observed now. The monitor turns
// conditions into alarms and keeps them while they hold.
type Condition struct {
	// Key is the identity of the alarm below the scope prefix.
	Key      string
	Name     string // the alarm name: ts_loss, vdcm_unreachable, ...
	Severity Severity
	Category Category
	// EntityID binds the alarm to an entity; empty binds it to the vDCM.
	EntityID string
	Subject  string
	Detail   map[string]any
	// RefreshDetail makes Reconcile rewrite the detail of an alarm that is already live when the detail now differs. Without it
	// the detail stays what it was when the alarm was raised, which is right for a detail that records the moment of the
	// raise and wrong for one that lists the current causes (discovery_partial: its list of failed calls).
	RefreshDetail bool
	// MergeLoss folds the condition into a device alarm of category loss that
	// is open on the same entity (docs/ARCHITECTURE.md §8.2): there is then
	// one alarm, the device's, which records that the monitor saw it too.
	MergeLoss bool
}

// Scope is the set of alarms one Reconcile call owns.
type Scope struct {
	// Prefix is StatusPrefix or MonitorPrefix. Live alarms of the vDCM below
	// it that no condition holds for are cleared.
	Prefix string
	// Source is the alarm_event source of the raises and clears.
	Source string
	// Keep lists key prefixes (below Prefix) whose alarms are left alone this
	// time because the caller cannot tell yet whether they still hold, for
	// example right after a restart.
	Keep []string
}

// MonitorResult counts what one Reconcile changed.
type MonitorResult struct {
	Raised, Cleared, Merged, Updated int
}

// Monitor writes the alarms the monitor raises itself.
type Monitor struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
	// Masker, if set, removes the conditions an active mask covers before
	// they are evaluated (internal/mask): such alarms are never raised and
	// live ones that are no longer wanted clear as usual.
	Masker mask.Masker

	mu   sync.Mutex
	seen map[string]map[string]int // vdcm|prefix -> condition key -> consecutive evaluations
	idle map[string]bool           // vdcm|prefix -> nothing was live or wanted last time
}

type liveAlarm struct {
	id, key, severity, entity string
	detail                    string // the stored detail as JSON text
	missed                    int
}

// sameDetail reports whether the stored detail (JSON text) equals the detail of a condition, whatever the key order. A
// missing detail, null and {} are all "no detail".
func sameDetail(stored string, want map[string]any) bool {
	norm := func(text string) (any, bool) {
		var v any
		if json.Unmarshal([]byte(text), &v) != nil {
			return nil, false
		}
		if m, ok := v.(map[string]any); ok && len(m) == 0 {
			return nil, true
		}
		return v, true
	}
	a, okA := norm(stored)
	b, okB := norm(mustJSON(want))
	return okA && okB && reflect.DeepEqual(a, b)
}

func (m *Monitor) log() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}

// observe counts one more evaluation for every wanted condition and forgets
// the ones that no longer hold. It returns the counts.
func (m *Monitor) observe(scopeKey string, wanted []Condition) (counts map[string]int, idle bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen == nil {
		m.seen, m.idle = map[string]map[string]int{}, map[string]bool{}
	}
	prev := m.seen[scopeKey]
	counts = make(map[string]int, len(wanted))
	for _, c := range wanted {
		counts[c.Key] = prev[c.Key] + 1
	}
	m.seen[scopeKey] = counts
	return counts, m.idle[scopeKey]
}

func (m *Monitor) setIdle(scopeKey string, idle bool) {
	m.mu.Lock()
	m.idle[scopeKey] = idle
	m.mu.Unlock()
}

// Reconcile makes the live alarms of a scope match the conditions that hold
// now. A condition that holds for RaiseObservations evaluations in a row is
// raised; a live alarm whose condition is absent for MissedPollsToClear
// evaluations in a row is cleared. Call it once per evaluation, after a
// complete observation: a scrape that failed says nothing about the gauges.
func (m *Monitor) Reconcile(ctx context.Context, vdcmID string, sc Scope, wanted []Condition) (MonitorResult, error) {
	var res MonitorResult
	wanted = m.unmasked(vdcmID, wanted)
	scopeKey := vdcmID + "|" + sc.Prefix
	counts, idle := m.observe(scopeKey, wanted)
	if len(wanted) == 0 && idle {
		return res, nil // nothing was live last time and nothing is wanted: no query
	}

	live, err := m.loadLive(ctx, vdcmID, sc.Prefix)
	if err != nil {
		return res, err
	}
	devAlarms, err := m.deviceLossAlarms(ctx, vdcmID, wanted)
	if err != nil {
		return res, err
	}
	held, err := loadDismissals(ctx, m.Pool, vdcmID, "monitor", sc.Prefix) // deleted by an operator while active (dismissal.go)
	if err != nil {
		return res, err
	}

	now := m.Clock.Now()
	b := &pgx.Batch{}
	handled := map[string]bool{}
	var present []string // live alarms whose condition still holds

	for _, c := range wanted {
		id := sc.Prefix + c.Key
		l, isLive := live[id]
		if dev, ok := devAlarms[c.EntityID]; ok && c.MergeLoss && c.EntityID != "" {
			handled[id] = true
			if !dev.noted {
				b.Queue(`UPDATE alarm SET detail = detail || jsonb_build_object('statusDerived', $2::jsonb), updated_at=$3
					WHERE id = $1::uuid AND NOT (detail ? 'statusDerived')`, dev.id, mustJSON(map[string]any{"name": c.Name, "since": now}), now)
			}
			if isLive {
				queueClose(b, l.id, now, sc.Source, map[string]any{"mergedInto": dev.id})
				res.Merged++
			}
			continue
		}
		if isLive {
			handled[id] = true
			if l.missed != 0 {
				present = append(present, l.id)
			}
			if l.severity != string(c.Severity) {
				b.Queue(`UPDATE alarm SET severity=$2, updated_at=$3 WHERE id = $1::uuid`, l.id, string(c.Severity), now)
				queueEvent(b, l.id, "severity_changed", sc.Source, now, map[string]any{"severity": c.Severity})
				res.Updated++
			}
			if c.RefreshDetail && !sameDetail(l.detail, c.Detail) { // an unchanged detail writes nothing
				b.Queue(`UPDATE alarm SET detail=$2::jsonb, updated_at=$3 WHERE id = $1::uuid`, l.id, mustJSON(c.Detail), now)
				res.Updated++
			}
			if l.entity == "" && c.EntityID != "" { // the entity was discovered after the alarm was raised
				b.Queue(`UPDATE alarm SET entity_id=$2::uuid, updated_at=$3 WHERE id = $1::uuid`, l.id, c.EntityID, now)
				queueEvent(b, l.id, "bound", sc.Source, now, map[string]any{"entity": c.EntityID})
				res.Updated++
			}
			continue
		}
		if counts[c.Key] < RaiseObservations {
			continue
		}
		if _, dismissed := held[id]; dismissed {
			continue // an operator deleted this alarm while the condition held: not raised again until it ends
		}
		detail := mustJSON(c.Detail)
		b.Queue(`WITH a AS (
			INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, subject, detail, opened_at, state)
			VALUES ($1::uuid,'monitor',$2,$3,$4,$5,$6::uuid,$7,$8::jsonb,$9,'open')
			ON CONFLICT (vdcm_id, origin, identity_key) WHERE state <> 'cleared' DO NOTHING RETURNING id)
			INSERT INTO alarm_event (alarm_id, at, kind, source, payload) SELECT id, $9, 'raised', $10, $8::jsonb FROM a`,
			vdcmID, id, c.Name, string(c.Severity), string(c.Category), nullIfEmpty(c.EntityID), c.Subject, detail, now, sc.Source)
		res.Raised++
	}

	wantedIDs := make(map[string]bool, len(wanted))
	for _, c := range wanted {
		wantedIDs[sc.Prefix+c.Key] = true
	}
	for key := range held {
		if keeps(sc.Keep, strings.TrimPrefix(key, sc.Prefix)) {
			wantedIDs[key] = true // the caller cannot tell yet whether it still holds: neither count nor release
		}
	}
	stillHeld := queueSettle(b, vdcmID, "monitor", held, wantedIDs)

	var missing []string
	for id, l := range live {
		if handled[id] || keeps(sc.Keep, strings.TrimPrefix(id, sc.Prefix)) {
			continue
		}
		if l.missed+1 >= MissedPollsToClear {
			queueClose(b, l.id, now, sc.Source, map[string]any{})
			res.Cleared++
			continue
		}
		missing = append(missing, l.id)
	}
	if len(missing) > 0 {
		b.Queue(`UPDATE alarm SET missed_polls = missed_polls + 1 WHERE id = ANY($1::uuid[]) AND state <> 'cleared'`, missing)
	}
	if len(present) > 0 {
		b.Queue(`UPDATE alarm SET missed_polls = 0 WHERE id = ANY($1::uuid[]) AND missed_polls <> 0`, present)
	}

	m.setIdle(scopeKey, len(wanted) == 0 && len(live) == 0 && stillHeld == 0)
	if b.Len() == 0 {
		return res, nil
	}
	if err := m.Pool.SendBatch(ctx, b).Close(); err != nil {
		return MonitorResult{}, fmt.Errorf("write monitor alarms: %w", err)
	}
	return res, nil
}

func keeps(prefixes []string, key string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

func (m *Monitor) loadLive(ctx context.Context, vdcmID, prefix string) (map[string]liveAlarm, error) {
	rows, err := m.Pool.Query(ctx, `SELECT id::text, identity_key, severity, coalesce(entity_id::text,''), detail::text, missed_polls FROM alarm
		WHERE vdcm_id = $1::uuid AND origin='monitor' AND state<>'cleared' AND starts_with(identity_key, $2)`, vdcmID, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	live := map[string]liveAlarm{}
	for rows.Next() {
		var l liveAlarm
		if err := rows.Scan(&l.id, &l.key, &l.severity, &l.entity, &l.detail, &l.missed); err != nil {
			return nil, err
		}
		live[l.key] = l
	}
	return live, rows.Err()
}

type deviceAlarm struct {
	id    string
	noted bool // already records that the monitor saw the loss too
}

// deviceLossAlarms returns the open device alarms of category loss on the
// entities of the conditions that ask to be merged, by entity.
func (m *Monitor) deviceLossAlarms(ctx context.Context, vdcmID string, wanted []Condition) (map[string]deviceAlarm, error) {
	var ents []string
	for _, c := range wanted {
		if c.MergeLoss && c.EntityID != "" {
			ents = append(ents, c.EntityID)
		}
	}
	out := map[string]deviceAlarm{}
	if len(ents) == 0 {
		return out, nil
	}
	rows, err := m.Pool.Query(ctx, `SELECT entity_id::text, id::text, detail ? 'statusDerived' FROM alarm
		WHERE vdcm_id = $1::uuid AND origin='vdcm' AND category='loss' AND state IN ('open','flapping','clearing') AND entity_id = ANY($2::uuid[])
		ORDER BY opened_at DESC`, vdcmID, ents)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ent string
		var d deviceAlarm
		if err := rows.Scan(&ent, &d.id, &d.noted); err != nil {
			return nil, err
		}
		if _, dup := out[ent]; !dup {
			out[ent] = d
		}
	}
	return out, rows.Err()
}

// mergeStatusInto closes the status-derived alarms that sit on the same
// entity as the device loss alarms just raised, and records on the device
// alarm that the monitor saw the loss as well. It runs inside the ingestion
// transaction, so a device alarm arriving after the gauge was noticed never
// leaves two open alarms for one loss.
func mergeStatusInto(ctx context.Context, tx pgx.Tx, vdcmID string, devIDs []string, now time.Time) (int, error) {
	if len(devIDs) == 0 {
		return 0, nil
	}
	rows, err := tx.Query(ctx, `SELECT s.id::text, d.id::text, s.name, s.opened_at FROM alarm s
		JOIN alarm d ON d.entity_id = s.entity_id AND d.vdcm_id = s.vdcm_id
		WHERE s.vdcm_id = $1::uuid AND s.origin='monitor' AND starts_with(s.identity_key, $2) AND s.state<>'cleared'
		  AND d.origin='vdcm' AND d.category='loss' AND d.state IN ('open','flapping','clearing') AND d.id = ANY($3::uuid[])`,
		vdcmID, StatusPrefix, devIDs)
	if err != nil {
		return 0, err
	}
	type pair struct {
		status, dev, name string
		opened            time.Time
	}
	var ps []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.status, &p.dev, &p.name, &p.opened); err != nil {
			rows.Close()
			return 0, err
		}
		ps = append(ps, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(ps) == 0 {
		return 0, err
	}
	b := &pgx.Batch{}
	for _, p := range ps {
		queueClose(b, p.status, now, "status", map[string]any{"mergedInto": p.dev})
		b.Queue(`UPDATE alarm SET detail = detail || jsonb_build_object('statusDerived', $2::jsonb), updated_at=$3
			WHERE id = $1::uuid AND NOT (detail ? 'statusDerived')`, p.dev, mustJSON(map[string]any{"name": p.name, "since": p.opened}), now)
	}
	return len(ps), tx.SendBatch(ctx, b).Close()
}

// queueClose clears a monitor alarm and records the clear event. The merge
// note, if any, is added to the alarm's detail.
func queueClose(b *pgx.Batch, id string, at time.Time, source string, note map[string]any) {
	b.Queue(`WITH c AS (UPDATE alarm SET state='cleared', cleared_at=$2, updated_at=$2, detail = detail || $4::jsonb
		WHERE id = $1::uuid AND state<>'cleared' RETURNING id)
		INSERT INTO alarm_event (alarm_id, at, kind, source, payload) SELECT id, $2, 'cleared', $3, $4::jsonb FROM c`,
		id, at, source, mustJSON(note))
}

func queueEvent(b *pgx.Batch, alarmID, kind, source string, at time.Time, payload map[string]any) {
	b.Queue(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,$3,$4,$5::jsonb)`,
		alarmID, at, kind, source, mustJSON(payload))
}

func mustJSON(v any) string {
	if v == nil {
		return "{}"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

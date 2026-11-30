package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned for a vDCM that does not exist (or was removed).
var ErrNotFound = errors.New("health: no such device")

// EventRetention is how long process and reboot events are kept.
const EventRetention = 90 * 24 * time.Hour

// Store reads and writes the tables of migration 00013.
type Store struct{ Pool *pgxpool.Pool }

// Stored is the persisted state of one vDCM.
type Stored struct {
	Host      *Snapshot
	HostAt    *time.Time
	Tracker   []byte
	App       *AppView
	AppAt     *time.Time
	Slow      *SlowView
	SlowAt    *time.Time
	Reachable Reachability
}

// Reachability is the reachability columns of the vDCM row.
type Reachability struct {
	Health       string
	REST         string
	SvcMetrics   string
	HostMetrics  string
	Since        *time.Time
	SkewMs       *int64
	SkewCheckAt  *time.Time
	Name         string
	NodeActive   *bool
	TimeZoneSecs *int
}

func (s *Store) vdcmExists(ctx context.Context, id string) error {
	var one int
	err := s.Pool.QueryRow(ctx, `SELECT 1 FROM vdcm WHERE id = $1::uuid AND removed_at IS NULL`, id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Load returns the persisted state of a vDCM (empty fields when nothing was
// stored yet), or ErrNotFound.
func (s *Store) Load(ctx context.Context, id string) (*Stored, error) {
	var out Stored
	err := s.Pool.QueryRow(ctx, `SELECT v.name, v.health, v.rest_state, v.svc_metrics_state, v.host_metrics_state,
			v.reachability_since, v.clock_skew_ms, v.clock_checked_at, v.node_active, v.tz_offset_s
		FROM vdcm v WHERE v.id = $1::uuid AND v.removed_at IS NULL`, id).Scan(
		&out.Reachable.Name, &out.Reachable.Health, &out.Reachable.REST, &out.Reachable.SvcMetrics, &out.Reachable.HostMetrics,
		&out.Reachable.Since, &out.Reachable.SkewMs, &out.Reachable.SkewCheckAt, &out.Reachable.NodeActive, &out.Reachable.TimeZoneSecs)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var host, app, slow []byte
	err = s.Pool.QueryRow(ctx, `SELECT host, host_at, tracker, app, app_at, licence, licence_at
		FROM vdcm_health_state WHERE vdcm_id = $1::uuid`, id).Scan(&host, &out.HostAt, &out.Tracker, &app, &out.AppAt, &slow, &out.SlowAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	// A column this version cannot read is treated as not stored: the next
	// scrape rewrites it.
	if len(host) > 0 {
		var snap Snapshot
		if json.Unmarshal(host, &snap) == nil {
			out.Host = &snap
		}
	}
	if len(app) > 0 {
		var a AppView
		if json.Unmarshal(app, &a) == nil {
			out.App = &a
		}
	}
	if len(slow) > 0 {
		var sv SlowView
		if json.Unmarshal(slow, &sv) == nil {
			out.Slow = &sv
		}
	}
	return &out, nil
}

// LoadTracker returns the stored tracker memory of a vDCM; nil when none.
func (s *Store) LoadTracker(ctx context.Context, id string) ([]byte, error) {
	var raw []byte
	err := s.Pool.QueryRow(ctx, `SELECT tracker FROM vdcm_health_state WHERE vdcm_id = $1::uuid`, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return raw, err
}

// SaveHost stores the host summary and the tracker memory. A vDCM that was
// deleted in the meantime is ignored (the foreign key refuses the row).
func (s *Store) SaveHost(ctx context.Context, id string, snap *Snapshot, tracker []byte, at time.Time) error {
	body, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO vdcm_health_state (vdcm_id, host, host_at, tracker)
		SELECT v.id, $2::jsonb, $3, $4::jsonb FROM vdcm v WHERE v.id = $1::uuid
		ON CONFLICT (vdcm_id) DO UPDATE SET host=EXCLUDED.host, host_at=EXCLUDED.host_at, tracker=EXCLUDED.tracker`,
		id, string(body), at, nullJSON(tracker))
	return err
}

// SaveApp stores the application status.
func (s *Store) SaveApp(ctx context.Context, id string, app *AppView, at time.Time) error {
	body, err := json.Marshal(app)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO vdcm_health_state (vdcm_id, app, app_at)
		SELECT v.id, $2::jsonb, $3 FROM vdcm v WHERE v.id = $1::uuid
		ON CONFLICT (vdcm_id) DO UPDATE SET app=EXCLUDED.app, app_at=EXCLUDED.app_at`, id, string(body), at)
	return err
}

// SaveSlow stores the licence and time-sync facts.
func (s *Store) SaveSlow(ctx context.Context, id string, sv *SlowView, at time.Time) error {
	body, err := json.Marshal(sv)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO vdcm_health_state (vdcm_id, licence, licence_at)
		SELECT v.id, $2::jsonb, $3 FROM vdcm v WHERE v.id = $1::uuid
		ON CONFLICT (vdcm_id) DO UPDATE SET licence=EXCLUDED.licence, licence_at=EXCLUDED.licence_at`, id, string(body), at)
	return err
}

func nullJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

// InsertEvents records events of a vDCM.
func (s *Store) InsertEvents(ctx context.Context, id string, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, e := range events {
		detail, err := json.Marshal(e.Detail)
		if err != nil || e.Detail == nil {
			detail = []byte("{}")
		}
		b.Queue(`INSERT INTO vdcm_health_event (vdcm_id, at, kind, subject, detail)
			SELECT v.id, $2, $3, $4, $5::jsonb FROM vdcm v WHERE v.id = $1::uuid`, id, e.At, e.Kind, e.Subject, string(detail))
	}
	return s.Pool.SendBatch(ctx, b).Close()
}

// Prune deletes the events of a vDCM that are older than EventRetention.
func (s *Store) Prune(ctx context.Context, id string, now time.Time) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM vdcm_health_event WHERE vdcm_id = $1::uuid AND at < $2`, id, now.Add(-EventRetention))
	return tag.RowsAffected(), err
}

// PackagerEntities maps the names of the packagers of a vDCM to their entity.
func (s *Store) PackagerEntities(ctx context.Context, id string) (map[string]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT name, id::text FROM entity
		WHERE vdcm_id = $1::uuid AND kind='packager' AND removed_at IS NULL`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, eid string
		if err := rows.Scan(&name, &eid); err != nil {
			return nil, err
		}
		out[name] = eid
	}
	return out, rows.Err()
}

// RestartStats are the restart counts of one process.
type RestartStats struct {
	Last  time.Time
	H24   int
	D7    int
	Total int
}

// Restarts counts the process_restart events per process.
func (s *Store) Restarts(ctx context.Context, id string, now time.Time) (map[string]RestartStats, error) {
	rows, err := s.Pool.Query(ctx, `SELECT subject, max(at),
			count(*) FILTER (WHERE at > $2), count(*) FILTER (WHERE at > $3), count(*)
		FROM vdcm_health_event WHERE vdcm_id = $1::uuid AND kind='process_restart' GROUP BY subject`,
		id, now.Add(-24*time.Hour), now.Add(-7*24*time.Hour))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]RestartStats{}
	for rows.Next() {
		var name string
		var st RestartStats
		if err := rows.Scan(&name, &st.Last, &st.H24, &st.D7, &st.Total); err != nil {
			return nil, err
		}
		out[name] = st
	}
	return out, rows.Err()
}

// RecentEvents returns the newest events of a vDCM, newest first.
func (s *Store) RecentEvents(ctx context.Context, id string, limit int) ([]Event, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, at, kind, subject, detail FROM vdcm_health_event
		WHERE vdcm_id = $1::uuid ORDER BY at DESC, id DESC LIMIT $2`, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		var detail []byte
		if err := rows.Scan(&e.ID, &e.At, &e.Kind, &e.Subject, &detail); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(detail, &e.Detail)
		out = append(out, e)
	}
	return out, rows.Err()
}

// LastReboot returns the newest reboot event; nil when none was seen.
func (s *Store) LastReboot(ctx context.Context, id string) (*Event, error) {
	rows, err := s.RecentKind(ctx, id, EventReboot, 1)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// RecentKind returns the newest events of one kind.
func (s *Store) RecentKind(ctx context.Context, id, kind string, limit int) ([]Event, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, at, kind, subject, detail FROM vdcm_health_event
		WHERE vdcm_id = $1::uuid AND kind=$2 ORDER BY at DESC, id DESC LIMIT $3`, id, kind, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var detail []byte
		if err := rows.Scan(&e.ID, &e.At, &e.Kind, &e.Subject, &detail); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(detail, &e.Detail)
		out = append(out, e)
	}
	return out, rows.Err()
}

// alarmReasonRow is an open alarm that bears on the health of the vDCM.
type alarmReasonRow struct {
	id, name, severity, category, origin, subject string
	opened                                        time.Time
}

// ReasonAlarms returns the open alarms that decide the health of a vDCM the
// way internal/service/health.go does: monitor alarms of category equipment
// at major or critical put it in ALARM, any other open alarm that belongs to
// the vDCM itself (bound to no entity) and is not informational makes it a
// WARNING.
func (s *Store) ReasonAlarms(ctx context.Context, id string) ([]Reason, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, name, severity, category, origin, subject, opened_at FROM alarm
		WHERE vdcm_id = $1::uuid AND state IN ('open','flapping','clearing') AND severity <> 'info'
		  AND (entity_id IS NULL OR (origin='monitor' AND category='equipment' AND severity IN ('critical','major')))
		ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'major' THEN 1 WHEN 'minor' THEN 2 ELSE 3 END, opened_at`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reason
	for rows.Next() {
		var r alarmReasonRow
		if err := rows.Scan(&r.id, &r.name, &r.severity, &r.category, &r.origin, &r.subject, &r.opened); err != nil {
			return nil, err
		}
		level := "WARNING"
		if r.origin == "monitor" && r.category == "equipment" && (r.severity == "critical" || r.severity == "major") {
			level = "ALARM"
		}
		text := r.name
		if r.subject != "" {
			text += ": " + r.subject
		}
		opened := r.opened
		out = append(out, Reason{Level: level, Kind: "alarm", Text: text, AlarmID: r.id, Severity: r.severity, Since: &opened})
	}
	return out, rows.Err()
}

// Reasons explains the health state of a vDCM from its reachability columns
// and its open alarms; it mirrors vdcmsSQL in internal/service/health.go, so
// every reason listed is one the updater counts. An empty list for a state
// other than OK means the state has not been recomputed yet.
func Reasons(r Reachability, alarms []Reason) []Reason {
	var out []Reason
	since := r.Since
	if r.REST == "unknown" && r.SvcMetrics == "unknown" {
		out = append(out, Reason{Level: "UNKNOWN", Kind: "reachability", Text: "The device has not been reached yet.", Since: since})
	} else if r.REST != "up" && r.SvcMetrics != "up" {
		out = append(out, Reason{Level: "ALARM", Kind: "reachability",
			Text: fmt.Sprintf("Neither the REST interface (%s) nor the service metrics (%s) answer.", describeState(r.REST), describeState(r.SvcMetrics)), Since: since})
	}
	for _, a := range alarms {
		if a.Level == "ALARM" {
			out = append(out, a)
		}
	}
	for _, c := range []struct{ name, state string }{
		{"REST interface", r.REST}, {"Service metrics (:9123)", r.SvcMetrics}, {"Host metrics (:9103)", r.HostMetrics},
	} {
		switch c.state {
		case "down", "auth_failed", "tls_error":
			// Already part of the ALARM reason when both main interfaces are out.
			if r.REST != "up" && r.SvcMetrics != "up" && c.name != "Host metrics (:9103)" {
				continue
			}
			out = append(out, Reason{Level: "WARNING", Kind: "reachability", Text: c.name + ": " + describeState(c.state) + ".", Since: since})
		}
	}
	for _, a := range alarms {
		if a.Level == "WARNING" {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return levelRank(out[i].Level) < levelRank(out[j].Level) })
	return out
}

func levelRank(l string) int {
	switch l {
	case "ALARM":
		return 0
	case "WARNING":
		return 1
	}
	return 2
}

func describeState(s string) string {
	switch s {
	case "down":
		return "not answering"
	case "auth_failed":
		return "credentials rejected"
	case "tls_error":
		return "certificate does not match"
	case "up":
		return "answering"
	}
	return "not checked yet"
}

// ProcessingEntities lists the processing services and packagers of a vDCM
// (the resources that have a Status), in a stable order.
func (s *Store) ProcessingEntities(ctx context.Context, id string) ([]ProcEntity, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, native_id, kind, coalesce(attrs->>'family',''), name FROM entity
		WHERE vdcm_id = $1::uuid AND removed_at IS NULL AND kind IN ('processing_service','packager') ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProcEntity
	for rows.Next() {
		var e ProcEntity
		if err := rows.Scan(&e.ID, &e.NativeID, &e.Kind, &e.Family, &e.Name); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

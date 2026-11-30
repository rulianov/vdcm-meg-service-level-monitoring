package live

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/service"
)

// Feed turns what the engine and the collectors write into outbox events.
//
// Why it derives events instead of the writers publishing them: docs/TASKS.md
// M2-07 describes writers inserting into the outbox in their own transaction,
// but no writer does (the outbox table had no producer), and the writers are
// spread over a dozen packages and several processes. Rather than touch every
// write site, one api replica at a time (an advisory lock elects it) watches
// the tables that carry their own change marker and appends an event per
// change. The cost is a latency of about one poll interval and events that say
// "this changed" without the writer's intent; the benefit is that nothing a
// writer does can be forgotten, whichever process wrote it.
//
//   - alarm.*             alarm_event rows (the state machine writes one per transition), by id
//   - service.*           service.health_since / created_at / retired_at
//   - vdcm.health_changed a snapshot of vdcm.health (the column has no timestamp)
//   - incident.*          incident.updated_at
//   - path.updated        service_path.computed_at
//
// Row timestamps are written by whichever host ran the writer, so each source
// keeps its own high-water mark (the newest timestamp it has seen, never the
// local clock) and re-reads an overlap before it, skipping what it already
// announced. Starting up announces nothing: the first pass only records what is
// there.
type Feed struct {
	Pool      *pgxpool.Pool
	Log       *slog.Logger
	Interval  time.Duration // poll interval of the fast sources (default 1 s)
	Retention time.Duration // outbox rows older than this are deleted (default 10 min)
}

const (
	notifyChannel = "vdcm_live"
	// lockKey is the advisory lock that elects the feed ("vdcmlive").
	lockKey      int64 = 0x7664636d6c697665
	overlap            = 10 * time.Second
	alarmIDRange       = 2000 // how far behind the newest id a late commit is still noticed
	maxPerPass         = 1000
)

func (f *Feed) interval() time.Duration {
	if f.Interval > 0 {
		return f.Interval
	}
	return time.Second
}

func (f *Feed) retention() time.Duration {
	if f.Retention > 0 {
		return f.Retention
	}
	return 10 * time.Minute
}

// Run competes for the lock and, while it holds it, publishes. It returns when ctx ends.
func (f *Feed) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := f.lead(ctx); err != nil && ctx.Err() == nil && f.Log != nil {
			f.Log.Warn("live feed stopped", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// lead returns when this process does not get the lock (nil), loses its
// connection, or ctx ends.
func (f *Feed) lead(ctx context.Context) error {
	pc, err := f.Pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// The session-level lock lives as long as this connection, so it is taken
	// out of the pool: closing it releases the lock.
	conn := pc.Hijack()
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = conn.Close(cctx)
	}()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&got); err != nil {
		return err
	}
	if !got {
		select { // another replica leads; look again later
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
		}
		return nil
	}
	if f.Log != nil {
		f.Log.Info("live feed: this process publishes events")
	}
	d := newDetector()
	// Whatever changed while nobody was publishing (another replica's restart, a failover) was not
	// announced: tell the clients to refetch.
	if err := Append(ctx, f.Pool, []Event{{Type: TypeFeedResync}}); err != nil && f.Log != nil && ctx.Err() == nil {
		f.Log.Warn("announcing the feed start", "error", err.Error())
	}
	tick := time.NewTicker(f.interval())
	defer tick.Stop()
	var lastTrim time.Time
	for n := 0; ; n++ {
		if err := f.pass(ctx, d, n); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if f.Log != nil {
				f.Log.Warn("live feed pass failed", "error", err.Error())
			}
		}
		if n%10 == 9 { // is the connection that holds the lock still alive?
			if err := conn.Ping(ctx); err != nil {
				return fmt.Errorf("lock connection: %w", err)
			}
		}
		if time.Since(lastTrim) > time.Minute {
			lastTrim = time.Now()
			if _, err := f.Pool.Exec(ctx, `DELETE FROM outbox WHERE created_at < now() - make_interval(secs => $1)`, f.retention().Seconds()); err != nil && f.Log != nil && ctx.Err() == nil {
				f.Log.Warn("trimming the outbox", "error", err.Error())
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// pass runs every source that is due and appends what they found.
func (f *Feed) pass(ctx context.Context, d *detector, n int) error {
	evs, err := d.poll(ctx, f.Pool, n)
	if len(evs) > 0 {
		if perr := Append(ctx, f.Pool, evs); perr != nil {
			return perr
		}
	}
	return err
}

// Append writes events to the outbox in one transaction and wakes the bridges.
func Append(ctx context.Context, pool *pgxpool.Pool, evs []Event) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	b := &pgx.Batch{}
	for i := range evs {
		e := &evs[i]
		if e.At.IsZero() {
			e.At = time.Now()
		}
		payload, err := json.Marshal(e)
		if err != nil {
			return err
		}
		b.Queue(`INSERT INTO outbox (topic, key, payload) VALUES ($1, $2, $3::jsonb)`, e.Topic(), e.Type, payload)
	}
	b.Queue(`SELECT pg_notify($1, '')`, notifyChannel)
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Querier is what the sources read through (a pool, or a transaction in tests).
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// detector holds the high-water marks of the sources.
type detector struct {
	alarms    alarmSource
	services  stampSource
	incidents stampSource
	paths     stampSource
	vdcms     map[string]vdcmState // nil until the first snapshot
}

func newDetector() *detector {
	return &detector{services: stampSource{seen: map[string]time.Time{}}, incidents: stampSource{seen: map[string]time.Time{}},
		paths: stampSource{seen: map[string]time.Time{}}, alarms: alarmSource{seen: map[int64]struct{}{}}}
}

// poll runs the sources that are due on pass n (paths every fifth pass) and
// returns what they found. A failing source does not hide the others; the
// first error is returned with the events of the rest.
func (d *detector) poll(ctx context.Context, q Querier, n int) ([]Event, error) {
	var out []Event
	var first error
	keep := func(evs []Event, err error) {
		out = append(out, evs...)
		if err != nil && first == nil {
			first = err
		}
	}
	keep(d.alarms.poll(ctx, q))
	keep(d.pollServices(ctx, q))
	keep(d.pollVDCMs(ctx, q))
	if n%2 == 0 {
		keep(d.pollIncidents(ctx, q))
	}
	if n%5 == 0 {
		keep(d.pollPaths(ctx, q))
	}
	return out, first
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// stampSource is a high-water mark over a timestamp column plus the rows
// already announced inside the overlap.
type stampSource struct {
	primed bool
	quiet  bool // the first pass only records what is already there
	mark   time.Time
	seen   map[string]time.Time // key -> the timestamp it was announced at
}

// from is where to start reading.
func (s *stampSource) from() time.Time { return s.mark.Add(-overlap) }

// fresh records the row and reports whether it was not announced yet. The
// key must include the version of the row (its timestamp) so that a later
// change of the same row is fresh again.
func (s *stampSource) fresh(key string, ts time.Time) bool {
	if ts.After(s.mark) {
		s.mark = ts
	}
	if _, ok := s.seen[key]; ok {
		return false
	}
	s.seen[key] = ts
	return true
}

func (s *stampSource) prune() {
	cut := s.mark.Add(-2 * overlap)
	for k, ts := range s.seen {
		if ts.Before(cut) {
			delete(s.seen, k)
		}
	}
}

// prime sets the mark from the table's newest timestamp; what is in the table
// at start is not news.
func (s *stampSource) prime(ctx context.Context, q Querier, sql string) error {
	var ts *time.Time
	if err := q.QueryRow(ctx, sql).Scan(&ts); err != nil {
		return err
	}
	if ts != nil {
		s.mark = *ts
	}
	s.primed, s.quiet = true, true
	return nil
}

// settle drops the events of the first pass: the rows inside the overlap are
// recorded as announced, but they are not news.
func (s *stampSource) settle(evs []Event) []Event {
	if s.quiet {
		s.quiet = false
		return nil
	}
	return evs
}

// ---- alarms ----

type alarmSource struct {
	primed bool
	cursor int64
	seen   map[int64]struct{}
}

// alarmDetailSQL reads the alarm and the services it affects for the alarm_event ids in $1: the members of its entity
// and the services derived for it while a backup service is on air (service.DerivedImpactSQL). The derived rows are
// found through alarm_uuid, the primary key of alarm_impact (audit P-1).
const alarmDetailSQL = `
		SELECT ae.id, ae.alarm_id::text, ae.kind, a.vdcm_id::text, a.name, a.severity, a.state, a.category,
		       coalesce(a.entity_id::text, ''),
		       coalesce((SELECT array_agg(DISTINCT x.service_id) FROM (
		           SELECT sm.service_id::text AS service_id FROM service_member sm WHERE sm.entity_id = a.entity_id
		           UNION
		           SELECT d.service_id FROM (` + service.DerivedImpactSQL + `) d WHERE d.alarm_uuid = a.id) x), '{}'::text[])
		FROM alarm_event ae JOIN alarm a ON a.id = ae.alarm_id
		WHERE ae.id = ANY($1) ORDER BY ae.id`

func (s *alarmSource) poll(ctx context.Context, q Querier) ([]Event, error) {
	if !s.primed {
		if err := q.QueryRow(ctx, `SELECT coalesce(max(id), 0) FROM alarm_event`).Scan(&s.cursor); err != nil {
			return nil, err
		}
		// Ids behind the cursor are re-read for late commits: record them as announced.
		rows, err := q.Query(ctx, `SELECT id FROM alarm_event WHERE id > $1`, s.cursor-alarmIDRange)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			s.seen[id] = struct{}{}
		}
		s.primed = true
		return nil, rows.Err()
	}
	rows, err := q.Query(ctx, `SELECT id FROM alarm_event WHERE id > $1 ORDER BY id LIMIT $2`, s.cursor-alarmIDRange, maxPerPass+alarmIDRange)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		if _, ok := s.seen[id]; !ok {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) > maxPerPass {
		ids = ids[:maxPerPass]
	}
	if len(ids) == 0 {
		return nil, nil
	}
	detail, err := q.Query(ctx, alarmDetailSQL, ids)
	if err != nil {
		return nil, err
	}
	defer detail.Close()
	type alarmView struct {
		ev   Event
		data map[string]any
		open bool // a raise was among the changes
	}
	byAlarm := map[string]*alarmView{}
	var order []string
	for detail.Next() {
		var id int64 // the alarm_event id; only the alarm's own state is used
		var alarmID, kind, vdcm, name, sev, state, cat, entity string
		var services []string
		if err := detail.Scan(&id, &alarmID, &kind, &vdcm, &name, &sev, &state, &cat, &entity, &services); err != nil {
			return nil, err
		}
		v := byAlarm[alarmID]
		if v == nil {
			v = &alarmView{}
			byAlarm[alarmID] = v
			order = append(order, alarmID)
		}
		if len(services) > 50 {
			services = services[:50]
		}
		v.open = v.open || kind == "raised" || kind == "soaking"
		v.data = map[string]any{"id": alarmID, "vdcmId": vdcm, "name": name, "severity": sev, "state": state, "category": cat, "kind": kind}
		if entity != "" {
			v.data["entityId"] = entity
		}
		typ := TypeAlarmUpdated
		if state == "cleared" {
			typ = TypeAlarmCleared
		} else if v.open {
			typ = TypeAlarmOpened
		}
		v.ev = Event{Type: typ, VDCMID: vdcm, ServiceIDs: services}
	}
	if err := detail.Err(); err != nil {
		return nil, err
	}
	// Every id read is done, also those whose alarm no longer exists.
	for _, id := range ids {
		s.seen[id] = struct{}{}
		if id > s.cursor {
			s.cursor = id
		}
	}
	// Forget ids the next read can no longer return.
	for id := range s.seen {
		if id <= s.cursor-alarmIDRange {
			delete(s.seen, id)
		}
	}
	out := make([]Event, 0, len(order))
	for _, id := range order {
		v := byAlarm[id]
		v.ev.Data = mustJSON(v.data)
		out = append(out, v.ev)
	}
	return out, nil
}

// ---- services ----

func (d *detector) pollServices(ctx context.Context, q Querier) ([]Event, error) {
	s := &d.services
	const stamp = `greatest(s.health_since, s.created_at, coalesce(s.retired_at, '-infinity'))`
	if !s.primed {
		if err := s.prime(ctx, q, `SELECT max(`+stamp+`) FROM service s`); err != nil {
			return nil, err
		}
	}
	rows, err := q.Query(ctx, `SELECT s.id::text, s.name, s.health, s.health_since, s.created_at, s.retired_at, s.protected
		FROM service s WHERE `+stamp+` >= $1 ORDER BY `+stamp+` LIMIT $2`, s.from(), maxPerPass)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var id, name, health string
		var since, created time.Time
		var retired *time.Time
		var protected bool
		if err := rows.Scan(&id, &name, &health, &since, &created, &retired, &protected); err != nil {
			return nil, err
		}
		ts := since
		if created.After(ts) {
			ts = created
		}
		typ, key := TypeServiceHealthChanged, "h"
		switch {
		case retired != nil:
			typ, key = TypeServiceRetired, "r"
			if retired.After(ts) {
				ts = *retired
			}
		case !since.After(created): // health_since still holds its value from the insert
			typ, key = TypeServiceAdded, "a"
		}
		if !s.fresh(id+key+ts.UTC().Format(time.RFC3339Nano), ts) {
			continue
		}
		out = append(out, Event{Type: typ, ServiceIDs: []string{id},
			Data: mustJSON(map[string]any{"id": id, "name": name, "health": health, "healthSince": since.UTC(), "protected": protected})})
	}
	s.prune()
	return s.settle(out), rows.Err()
}

// ---- vDCMs ----

type vdcmState struct{ name, health string }

func (d *detector) pollVDCMs(ctx context.Context, q Querier) ([]Event, error) {
	rows, err := q.Query(ctx, `SELECT id::text, name, health FROM vdcm WHERE removed_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := map[string]vdcmState{}
	for rows.Next() {
		var id string
		var st vdcmState
		if err := rows.Scan(&id, &st.name, &st.health); err != nil {
			return nil, err
		}
		now[id] = st
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	prev := d.vdcms
	d.vdcms = now
	if prev == nil {
		return nil, nil
	}
	var out []Event
	emit := func(id string, st vdcmState, before string) {
		out = append(out, Event{Type: TypeVDCMHealthChanged, VDCMID: id,
			Data: mustJSON(map[string]any{"id": id, "name": st.name, "health": st.health, "previous": before})})
	}
	for id, st := range now {
		if old, ok := prev[id]; !ok || old.health != st.health {
			emit(id, st, prev[id].health)
		}
	}
	for id, old := range prev { // removed: health is empty
		if _, ok := now[id]; !ok {
			emit(id, vdcmState{name: old.name}, old.health)
		}
	}
	return out, nil
}

// ---- incidents ----

func (d *detector) pollIncidents(ctx context.Context, q Querier) ([]Event, error) {
	s := &d.incidents
	if !s.primed {
		if err := s.prime(ctx, q, `SELECT max(updated_at) FROM incident`); err != nil {
			return nil, err
		}
	}
	rows, err := q.Query(ctx, `SELECT i.id::text, i.title, i.severity, i.state, i.opened_at, i.updated_at,
		coalesce((SELECT array_agg(x.service_id::text) FROM (SELECT service_id FROM incident_service WHERE incident_id = i.id AND until IS NULL LIMIT 50) x), '{}'::text[])
		FROM incident i WHERE i.updated_at >= $1 ORDER BY i.updated_at LIMIT $2`, s.from(), maxPerPass)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var id, title, sev, state string
		var opened, updated time.Time
		var services []string
		if err := rows.Scan(&id, &title, &sev, &state, &opened, &updated, &services); err != nil {
			return nil, err
		}
		_, known := s.seen[id+"|known"]
		if !s.fresh(id+updated.UTC().Format(time.RFC3339Nano), updated) {
			continue
		}
		typ := TypeIncidentUpdated
		switch {
		case state == "resolved":
			typ = TypeIncidentResolved
		case !known && updated.Sub(opened) <= overlap:
			typ = TypeIncidentOpened
		}
		s.seen[id+"|known"] = updated
		out = append(out, Event{Type: typ, ServiceIDs: services,
			Data: mustJSON(map[string]any{"id": id, "title": title, "severity": sev, "state": state})})
	}
	s.prune()
	return s.settle(out), rows.Err()
}

// ---- paths ----

func (d *detector) pollPaths(ctx context.Context, q Querier) ([]Event, error) {
	s := &d.paths
	if !s.primed {
		if err := s.prime(ctx, q, `SELECT max(computed_at) FROM service_path`); err != nil {
			return nil, err
		}
	}
	rows, err := q.Query(ctx, `SELECT service_id::text, version, computed_at FROM service_path
		WHERE computed_at >= $1 ORDER BY computed_at LIMIT $2`, s.from(), maxPerPass)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var id string
		var version int
		var at time.Time
		if err := rows.Scan(&id, &version, &at); err != nil {
			return nil, err
		}
		if !s.fresh(fmt.Sprintf("%s#%d", id, version), at) {
			continue
		}
		out = append(out, Event{Type: TypePathUpdated, ServiceIDs: []string{id},
			Data: mustJSON(map[string]any{"serviceId": id, "version": version})})
	}
	s.prune()
	return s.settle(out), rows.Err()
}

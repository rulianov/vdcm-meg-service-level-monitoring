package sla

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/platform/clock"
)

// Job is the engine-role part of the SLA roll-up (docs/ARCHITECTURE.md §5.13):
//
//   - Beat records that the monitor is computing health (coverage),
//   - Rollup writes the daily figures of every service and vDCM to kpi_daily
//     and kpi_vdcm_daily, recomputing the last few days every time so that
//     late data and changed maintenance windows are picked up, and healing a
//     gap if the job was down for longer,
//   - housekeeping keeps the partitions of the history tables ahead of time
//     and gives every subject an open state interval.
//
// Only daily roll-ups are kept. An hourly table was not built: partial days
// are computed exactly from the state history, which is cheap, and the
// roll-ups exist for periods after the history has been purged.
type Job struct {
	Calc  *Calculator
	Clock clock.Clock
	Log   *slog.Logger

	// BeatEvery bounds how often Beat writes (default 30 s). Tolerance is the
	// longest silence still counted as monitored (default 3 min): a restart
	// of the monitor is not a gap, a stop of several minutes is.
	BeatEvery, Tolerance time.Duration
	// RollupEvery is how often Rollup runs (default 10 min); RecentDays how
	// many days back it recomputes each time (default 3).
	RollupEvery time.Duration
	RecentDays  int

	mu       sync.Mutex
	lastBeat time.Time
}

func (j *Job) now() time.Time { return j.Clock.Now().UTC().Truncate(time.Second) }

func (j *Job) beatEvery() time.Duration {
	if j.BeatEvery > 0 {
		return j.BeatEvery
	}
	return 30 * time.Second
}

func (j *Job) tolerance() time.Duration {
	if j.Tolerance > 0 {
		return j.Tolerance
	}
	return 3 * time.Minute
}

// Beat extends the current coverage span to now, or starts a new one when the
// last heartbeat is older than the tolerance. It is called after every
// successful health refresh and writes at most once per BeatEvery.
func (j *Job) Beat(ctx context.Context) error {
	now := j.now()
	j.mu.Lock()
	if !j.lastBeat.IsZero() && now.Sub(j.lastBeat) < j.beatEvery() {
		j.mu.Unlock()
		return nil
	}
	j.mu.Unlock()
	tx, err := j.Calc.Store.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var id int64
	var to time.Time
	err = tx.QueryRow(ctx, `SELECT id, to_at FROM sla_coverage ORDER BY to_at DESC, id DESC LIMIT 1 FOR UPDATE`).Scan(&id, &to)
	switch {
	case err == nil && now.Sub(to) <= j.tolerance():
		_, err = tx.Exec(ctx, `UPDATE sla_coverage SET to_at = greatest(to_at, $2) WHERE id=$1`, id, now)
	case err == nil || err == pgx.ErrNoRows:
		_, err = tx.Exec(ctx, `INSERT INTO sla_coverage (from_at, to_at) VALUES ($1,$1)`, now)
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	j.mu.Lock()
	j.lastBeat = now
	j.mu.Unlock()
	return nil
}

// Housekeeping makes sure the history tables can take today's rows and that
// every active service and vDCM has an open state interval, so that the
// first transition of a subject that never changed does not lose the state
// it had before.
func (j *Job) Housekeeping(ctx context.Context) error {
	pool := j.Calc.Store.Pool
	// Nobody else creates the monthly partitions after the baseline migration
	// did for its first months; this is idempotent.
	for _, t := range []string{"state_interval", "event", "alarm_event"} {
		if _, err := pool.Exec(ctx, `SELECT ensure_month_partitions($1::regclass, 2, 3)`, t); err != nil {
			return err
		}
	}
	// The previous state starts at the later of the time the state began and
	// the first coverage: nothing before that is ever read.
	if _, err := pool.Exec(ctx, `INSERT INTO state_interval (subject_type, subject_id, state, from_at)
		SELECT 'service', s.id, s.health, least(greatest(s.health_since, coalesce((SELECT min(from_at) FROM sla_coverage), $1)), $1)
		FROM service s
		WHERE s.retired_at IS NULL AND NOT EXISTS (SELECT 1 FROM state_interval i WHERE i.subject_type='service' AND i.subject_id=s.id)
		ON CONFLICT DO NOTHING`, j.now()); err != nil {
		return err
	}
	_, err := pool.Exec(ctx, `INSERT INTO state_interval (subject_type, subject_id, state, from_at)
		SELECT 'vdcm', v.id, v.health, $1
		FROM vdcm v
		WHERE v.removed_at IS NULL AND v.enabled AND NOT EXISTS (SELECT 1 FROM state_interval i WHERE i.subject_type='vdcm' AND i.subject_id=v.id)
		ON CONFLICT DO NOTHING`, j.now())
	return err
}

// Rollup recomputes the daily figures from the first day that needs it up to
// today and writes the rows that changed (or were last written before their
// day ended). It returns the number of rows written.
func (j *Job) Rollup(ctx context.Context) (int, error) {
	c := j.Calc
	origin, ok, err := c.Store.Origin(ctx)
	if err != nil || !ok {
		return 0, err
	}
	now := j.now()
	recent := j.RecentDays
	if recent <= 0 {
		recent = 3
	}
	from := dayStart(now).AddDate(0, 0, -recent)
	var last *time.Time
	if err := c.Store.Pool.QueryRow(ctx, `SELECT greatest((SELECT max(day) FROM kpi_daily), (SELECT max(day) FROM kpi_vdcm_daily))`).Scan(&last); err != nil {
		return 0, err
	}
	if last == nil {
		from = dayStart(origin)
	} else if l := dayStart(*last); l.Before(from) {
		from = l
	}
	if o := dayStart(origin); o.After(from) {
		from = o
	}
	var days []time.Time
	for d := from; !d.After(now); d = d.AddDate(0, 0, 1) {
		days = append(days, d)
	}
	written := 0
	for _, kind := range []string{KindService, KindVDCM} {
		subs, err := c.Store.Subjects(ctx, kind, false)
		if err != nil {
			return written, err
		}
		const batch = 100
		for i := 0; i < len(subs); i += batch {
			part := subs[i:min(i+batch, len(subs))]
			n, err := j.rollupBatch(ctx, kind, part, days, now)
			written += n
			if err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

func (j *Job) rollupBatch(ctx context.Context, kind string, subs []Subject, days []time.Time, now time.Time) (int, error) {
	c := j.Calc
	want := map[string][]time.Time{}
	for _, s := range subs {
		want[s.ID] = days
	}
	var meta Meta
	computed, err := c.exactDays(ctx, kind, subs, want, days[0], days[len(days)-1].AddDate(0, 0, 1), &meta)
	if err != nil {
		return 0, err
	}
	if meta.MaintenanceError != "" && j.Log != nil {
		j.Log.Warn("rolling up without maintenance windows", "error", meta.MaintenanceError)
	}
	existing, err := c.readRollups(ctx, kind, ids(subs), days[0], days[len(days)-1])
	if err != nil {
		return 0, err
	}
	b := &pgx.Batch{}
	for _, s := range subs {
		for _, d := range computed[s.ID] {
			if d.Monitored() == 0 && d.Unmonitored == 0 {
				continue
			}
			dayEnd := d.Date.AddDate(0, 0, 1)
			if old, ok := existing[rowKey{s.ID, d.Date}]; ok && sameRow(old, d) && (dayEnd.After(now) || !old.computedAt.Before(dayEnd)) {
				continue // identical, and for a complete day already written after it ended: no write
			}
			queueRow(b, kind, s.ID, d, now)
		}
	}
	if b.Len() == 0 {
		return 0, nil
	}
	n := b.Len()
	if err := c.Store.Pool.SendBatch(ctx, b).Close(); err != nil {
		return 0, err
	}
	return n, nil
}

func sameRow(old rollupRow, d Day) bool {
	return old.OK == d.OK && old.Warning == d.Warning && old.Alarm == d.Alarm && old.Unknown == d.Unknown &&
		old.Maintenance == d.Maintenance && old.Unmonitored == d.Unmonitored && old.Outages == d.Outages &&
		old.Longest == d.Longest && old.Restored == d.Restored && old.RestoredSeconds == d.RestoredSeconds &&
		old.failovers == d.Failovers
}

func queueRow(b *pgx.Batch, kind, id string, d Day, now time.Time) {
	var avail *float64
	if a, ok := d.Availability(Policy{}); ok {
		avail = &a
	}
	var mttr *int
	if m, ok := d.MTTR(); ok {
		v := int(m + 0.5)
		mttr = &v
	}
	if kind == KindService {
		b.Queue(`INSERT INTO kpi_daily (service_id, day, seconds_ok, seconds_warning, seconds_alarm, seconds_unknown, seconds_maintenance,
				seconds_unmonitored, availability, outages, longest_outage_s, mttr_s, failovers, restored_count, restored_s, computed_at)
			VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
			ON CONFLICT (service_id, day) DO UPDATE SET seconds_ok=EXCLUDED.seconds_ok, seconds_warning=EXCLUDED.seconds_warning,
				seconds_alarm=EXCLUDED.seconds_alarm, seconds_unknown=EXCLUDED.seconds_unknown, seconds_maintenance=EXCLUDED.seconds_maintenance,
				seconds_unmonitored=EXCLUDED.seconds_unmonitored, availability=EXCLUDED.availability, outages=EXCLUDED.outages,
				longest_outage_s=EXCLUDED.longest_outage_s, mttr_s=EXCLUDED.mttr_s, failovers=EXCLUDED.failovers,
				restored_count=EXCLUDED.restored_count, restored_s=EXCLUDED.restored_s, computed_at=EXCLUDED.computed_at`,
			id, d.Date, d.OK, d.Warning, d.Alarm, d.Unknown, d.Maintenance, d.Unmonitored, avail, d.Outages, d.Longest, mttr,
			d.Failovers, d.Restored, d.RestoredSeconds, now)
		return
	}
	b.Queue(`INSERT INTO kpi_vdcm_daily (vdcm_id, day, seconds_ok, seconds_warning, seconds_alarm, seconds_unknown, seconds_maintenance,
			seconds_unmonitored, availability, outages, longest_outage_s, mttr_s, restored_count, restored_s, computed_at)
		VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT (vdcm_id, day) DO UPDATE SET seconds_ok=EXCLUDED.seconds_ok, seconds_warning=EXCLUDED.seconds_warning,
			seconds_alarm=EXCLUDED.seconds_alarm, seconds_unknown=EXCLUDED.seconds_unknown, seconds_maintenance=EXCLUDED.seconds_maintenance,
			seconds_unmonitored=EXCLUDED.seconds_unmonitored, availability=EXCLUDED.availability, outages=EXCLUDED.outages,
			longest_outage_s=EXCLUDED.longest_outage_s, mttr_s=EXCLUDED.mttr_s,
			restored_count=EXCLUDED.restored_count, restored_s=EXCLUDED.restored_s, computed_at=EXCLUDED.computed_at`,
		id, d.Date, d.OK, d.Warning, d.Alarm, d.Unknown, d.Maintenance, d.Unmonitored, avail, d.Outages, d.Longest, mttr,
		d.Restored, d.RestoredSeconds, now)
}

// Run does the housekeeping and the roll-up at start and then every
// RollupEvery until ctx is cancelled. Beat is called by the health updater.
func (j *Job) Run(ctx context.Context) {
	every := j.RollupEvery
	if every <= 0 {
		every = 10 * time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := j.Housekeeping(ctx); err != nil && ctx.Err() == nil && j.Log != nil {
			j.Log.Warn("sla housekeeping", "error", err.Error())
		}
		if n, err := j.Rollup(ctx); err != nil && ctx.Err() == nil {
			if j.Log != nil {
				j.Log.Warn("sla roll-up", "error", err.Error())
			}
		} else if n > 0 && j.Log != nil {
			j.Log.Info("sla roll-up written", "rows", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

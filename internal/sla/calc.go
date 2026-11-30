package sla

import (
	"context"
	"errors"
	"sort"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// Day is one UTC day of a subject.
type Day struct {
	Date time.Time
	Summary
	Failovers int
	// Rolled: read from the roll-up table rather than computed from the
	// state history.
	Rolled bool
}

// Figures are the availability figures of one subject over a period.
type Figures struct {
	Summary
	Failovers int
	// PeriodSeconds is the part of the requested period that has happened.
	// Monitored()/PeriodSeconds says how much of it the history covers.
	PeriodSeconds int64
	// CollectingSince is when the history of this subject starts (the later
	// of the first coverage and its first recorded state); nil when there is
	// none yet.
	CollectingSince *time.Time
}

// HasData is true when at least one second of the period was monitored.
func (f Figures) HasData() bool { return f.Monitored() > 0 }

// Meta describes what a computation could and could not use.
type Meta struct {
	// Origin is when the monitor started recording coverage; nil before the
	// first heartbeat. Nothing earlier is ever reported.
	Origin *time.Time
	// MaintenanceError is set when maintenance windows could not be read; the
	// figures then do not exclude planned work.
	MaintenanceError string
	// FromRollup counts the subject-days that came from the roll-up tables.
	FromRollup int
}

// Calculator computes availability from the history tables. Periods up to
// ExactMax are computed from the state history. Longer ones use the daily
// roll-ups for the whole UTC days (computing a day from the history when its
// roll-up is missing or was written before the day ended) and the history for
// the partial days at both ends.
type Calculator struct {
	Store *Store
	Maint MaintenanceSource // optional
	Clock clock.Clock
	// Lookback is how far before a period the history is read to find where
	// an outage began; default 31 days.
	Lookback time.Duration
	// ExactMax is the longest period computed without roll-ups; default 8 days.
	ExactMax time.Duration
}

func (c *Calculator) lookback() time.Duration {
	if c.Lookback > 0 {
		return c.Lookback
	}
	return 31 * 24 * time.Hour
}

func (c *Calculator) exactMax() time.Duration {
	if c.ExactMax > 0 {
		return c.ExactMax
	}
	return 8 * 24 * time.Hour
}

func (c *Calculator) now() time.Time {
	if c.Clock != nil {
		return c.Clock.Now().UTC().Truncate(time.Second)
	}
	return time.Now().UTC().Truncate(time.Second)
}

func ids(subs []Subject) []string {
	out := make([]string, len(subs))
	for i, s := range subs {
		out[i] = s.ID
	}
	return out
}

func dayStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// window is what the history says about a set of subjects over a range.
type window struct {
	states map[string][]StateSpan
	cov    []Span
	mnt    map[string][]Span
}

func (c *Calculator) load(ctx context.Context, kind string, subs []Subject, w Span, meta *Meta) (*window, error) {
	st, err := c.Store.States(ctx, kind, ids(subs), w)
	if err != nil {
		return nil, err
	}
	cov, err := c.Store.Coverage(ctx, w)
	if err != nil {
		return nil, err
	}
	out := &window{states: st, cov: cov}
	if c.Maint != nil {
		m, err := c.Maint.Spans(ctx, kind, subs, w)
		if err != nil {
			// Planned work that cannot be read must not stop the report; it
			// is said so in the answer.
			if meta != nil {
				meta.MaintenanceError = "maintenance windows could not be read: availability does not exclude planned work"
			}
		} else {
			out.mnt = m
		}
	}
	return out, nil
}

func (w *window) summary(id string, period Span, asOf time.Time, lookback time.Duration) Summary {
	return Compute(period, asOf, lookback, w.states[id], w.cov, w.mnt[id])
}

// Origin returns the coverage origin, nil when there is none.
func (c *Calculator) origin(ctx context.Context, meta *Meta) (time.Time, bool, error) {
	o, ok, err := c.Store.Origin(ctx)
	if err != nil || !ok {
		return time.Time{}, false, err
	}
	o = o.Truncate(time.Second)
	meta.Origin = &o
	return o, true, nil
}

// Compute returns the figures of every subject for the period.
func (c *Calculator) Compute(ctx context.Context, kind string, subs []Subject, period Span) (map[string]*Figures, Meta, error) {
	var meta Meta
	asOf := c.now()
	period = Span{period.From.UTC().Truncate(time.Second), period.To.UTC().Truncate(time.Second)}
	end := period.To
	if asOf.Before(end) {
		end = asOf
	}
	out := make(map[string]*Figures, len(subs))
	for _, s := range subs {
		out[s.ID] = &Figures{}
		if end.After(period.From) {
			out[s.ID].PeriodSeconds = Span{period.From, end}.Seconds()
		}
	}
	origin, ok, err := c.origin(ctx, &meta)
	if err != nil || !ok {
		return out, meta, err
	}
	start := period.From
	if origin.After(start) {
		start = origin
	}
	if err := c.fillSince(ctx, kind, subs, origin, out); err != nil {
		return nil, meta, err
	}
	if !end.After(start) {
		return out, meta, nil
	}

	var exact []Span
	var days []time.Time
	if end.Sub(start) <= c.exactMax() {
		exact = []Span{{start, end}}
	} else {
		ds := dayStart(start)
		if ds.Before(start) {
			ds = ds.AddDate(0, 0, 1)
		}
		de := dayStart(end)
		if !de.After(ds) {
			exact = []Span{{start, end}}
		} else {
			if ds.After(start) {
				exact = append(exact, Span{start, ds})
			}
			if end.After(de) {
				exact = append(exact, Span{de, end})
			}
			for d := ds; d.Before(de); d = d.AddDate(0, 0, 1) {
				days = append(days, d)
			}
		}
	}

	for _, rng := range exact {
		w, err := c.load(ctx, kind, subs, Span{rng.From.Add(-c.lookback()), rng.To}, &meta)
		if err != nil {
			return nil, meta, err
		}
		var fo map[string]int
		if kind == KindService {
			if fo, err = c.failoverCounts(ctx, subs, rng); err != nil {
				return nil, meta, err
			}
		}
		for _, s := range subs {
			f := out[s.ID]
			f.Summary.Add(w.summary(s.ID, rng, asOf, c.lookback()))
			f.Failovers += fo[s.ID]
		}
	}
	if len(days) > 0 {
		perID, err := c.Days(ctx, kind, subs, days[0], days[len(days)-1], &meta)
		if err != nil {
			return nil, meta, err
		}
		for _, s := range subs {
			f := out[s.ID]
			for _, d := range perID[s.ID] {
				f.Summary.Add(d.Summary)
				f.Failovers += d.Failovers
			}
		}
	}
	return out, meta, nil
}

func (c *Calculator) fillSince(ctx context.Context, kind string, subs []Subject, origin time.Time, out map[string]*Figures) error {
	first, err := c.Store.FirstRecorded(ctx, kind, ids(subs))
	if err != nil {
		return err
	}
	for _, s := range subs {
		if t, ok := first[s.ID]; ok {
			t = t.UTC()
			if t.Before(origin) {
				t = origin
			}
			out[s.ID].CollectingSince = &t
		}
	}
	return nil
}

func (c *Calculator) failoverCounts(ctx context.Context, subs []Subject, rng Span) (map[string]int, error) {
	fs, err := c.Store.Failovers(ctx, ids(subs), rng)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, f := range fs {
		out[f.ServiceID]++
	}
	return out, nil
}

// Days returns the figures per UTC day from first to last (inclusive,
// midnights). Days before the origin or after now are left out. A complete
// day comes from the roll-up when its row was written after the day ended;
// otherwise it is computed from the history.
func (c *Calculator) Days(ctx context.Context, kind string, subs []Subject, first, last time.Time, meta *Meta) (map[string][]Day, error) {
	if meta == nil {
		meta = &Meta{}
	}
	asOf := c.now()
	origin, ok, err := c.origin(ctx, meta)
	out := map[string][]Day{}
	if err != nil || !ok {
		return out, err
	}
	first, last = dayStart(first), dayStart(last)
	if f := dayStart(origin); f.After(first) {
		first = f
	}
	if !asOf.After(first) || last.Before(first) {
		return out, nil
	}

	rows, err := c.readRollups(ctx, kind, ids(subs), first, last)
	if err != nil {
		return nil, err
	}
	// Which days must be computed from the history, per subject.
	missing := map[string][]time.Time{}
	var needIDs []Subject
	lo, hi := time.Time{}, time.Time{}
	for _, s := range subs {
		for d := first; !d.After(last) && d.Before(asOf); d = d.AddDate(0, 0, 1) {
			if r, ok := rows[rowKey{s.ID, d}]; ok && !r.computedAt.Before(d.AddDate(0, 0, 1)) {
				out[s.ID] = append(out[s.ID], Day{Date: d, Summary: r.Summary, Failovers: r.failovers, Rolled: true})
				meta.FromRollup++
				continue
			}
			if len(missing[s.ID]) == 0 {
				needIDs = append(needIDs, s)
			}
			missing[s.ID] = append(missing[s.ID], d)
			if lo.IsZero() || d.Before(lo) {
				lo = d
			}
			if end := d.AddDate(0, 0, 1); end.After(hi) {
				hi = end
			}
		}
	}
	if len(needIDs) > 0 {
		computed, err := c.exactDays(ctx, kind, needIDs, missing, lo, hi, meta)
		if err != nil {
			return nil, err
		}
		for id, ds := range computed {
			out[id] = append(out[id], ds...)
		}
	}
	for id := range out {
		sort.Slice(out[id], func(i, j int) bool { return out[id][i].Date.Before(out[id][j].Date) })
	}
	return out, nil
}

type rowKey struct {
	id  string
	day time.Time
}

type rollupRow struct {
	Summary
	failovers  int
	computedAt time.Time
}

// ErrUnknownKind is returned for a subject kind without a roll-up table.
var ErrUnknownKind = errors.New("unknown subject kind")

func (c *Calculator) readRollups(ctx context.Context, kind string, idList []string, first, last time.Time) (map[rowKey]rollupRow, error) {
	out := map[rowKey]rollupRow{}
	if len(idList) == 0 {
		return out, nil
	}
	var q string
	switch kind {
	case KindService:
		q = `SELECT service_id::text, day, seconds_ok, seconds_warning, seconds_alarm, seconds_unknown, seconds_maintenance, seconds_unmonitored,
			outages, longest_outage_s, restored_count, restored_s, failovers, computed_at
			FROM kpi_daily WHERE service_id = ANY($1::uuid[]) AND day >= $2 AND day <= $3`
	case KindVDCM:
		q = `SELECT vdcm_id::text, day, seconds_ok, seconds_warning, seconds_alarm, seconds_unknown, seconds_maintenance, seconds_unmonitored,
			outages, longest_outage_s, restored_count, restored_s, 0, computed_at
			FROM kpi_vdcm_daily WHERE vdcm_id = ANY($1::uuid[]) AND day >= $2 AND day <= $3`
	default:
		return nil, ErrUnknownKind
	}
	rows, err := c.Store.Pool.Query(ctx, q, idList, first, last)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var day time.Time
		var r rollupRow
		var ok, wn, al, un, mt, um, lg int64
		var outages, restored int
		if err := rows.Scan(&id, &day, &ok, &wn, &al, &un, &mt, &um, &outages, &lg, &restored, &r.RestoredSeconds, &r.failovers, &r.computedAt); err != nil {
			return nil, err
		}
		r.OK, r.Warning, r.Alarm, r.Unknown, r.Maintenance, r.Unmonitored = ok, wn, al, un, mt, um
		r.Outages, r.Longest, r.Restored = outages, lg, restored
		out[rowKey{id, dayStart(day)}] = r
	}
	return out, rows.Err()
}

// exactDays computes the listed days of each subject from the state history.
// lo and hi bound all of them; hi is cut at now.
func (c *Calculator) exactDays(ctx context.Context, kind string, subs []Subject, days map[string][]time.Time, lo, hi time.Time, meta *Meta) (map[string][]Day, error) {
	asOf := c.now()
	if hi.After(asOf) {
		hi = asOf
	}
	out := map[string][]Day{}
	w, err := c.load(ctx, kind, subs, Span{lo.Add(-c.lookback()), hi}, meta)
	if err != nil {
		return nil, err
	}
	var fo []Failover
	if kind == KindService {
		if fo, err = c.Store.Failovers(ctx, ids(subs), Span{lo, hi}); err != nil {
			return nil, err
		}
	}
	for _, s := range subs {
		for _, d := range days[s.ID] {
			p := Span{d, d.AddDate(0, 0, 1)}
			day := Day{Date: d, Summary: w.summary(s.ID, p, asOf, c.lookback())}
			for _, f := range fo {
				if f.ServiceID == s.ID && p.Contains(f.At) {
					day.Failovers++
				}
			}
			out[s.ID] = append(out[s.ID], day)
		}
	}
	return out, nil
}

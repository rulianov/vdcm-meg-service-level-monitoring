package monitor

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

// sinkTimeout bounds the database work of one sink call. The sink cannot
// report failure (scrape.Sink), so a slow or failing database costs a log line
// and a delayed scrape, never a stuck loop.
const sinkTimeout = 5 * time.Second

// indexTTL is how long the entity index of a vDCM is reused. Entities change
// with discovery (every 5 minutes at most); a stale index only delays the
// binding of a new entity.
const indexTTL = 30 * time.Second

// SampleSink receives the reduced series of every successful scrape. It is the
// seam for the VictoriaMetrics writer (tsdb.Writer, docs/TASKS.md M3-01): set
// ScrapeSink.Series to it and nothing else changes. Without one the series
// are dropped.
type SampleSink interface {
	Samples(vdcmID string, s []scrape.Sample)
}

// ScrapeSink persists what the platform needs from the scrapes now:
//
//   - the latest status gauges per entity, in entity_status, written when an
//     entity's flags change and confirmed on the periodic full snapshot;
//   - the device UTC offset (vdcm.tz_offset_s, through the same helper the
//     alarm loop uses) and clock skew (vdcm.clock_skew_ms) from the host
//     metrics;
//   - the raised loss gauges, from which Evaluate derives the status alarms.
//
// It implements scrape.Sink and is safe for concurrent use.
type ScrapeSink struct {
	Pool   *pgxpool.Pool
	Alarms *alarm.Monitor
	Clock  clock.Clock
	Log    *slog.Logger
	// Series is the seam for the time-series store; nil drops the series.
	Series SampleSink
	// Also, if set, receives every call as well: the vDCM health recorder
	// (internal/health) builds the host summary from the same scrapes.
	Also scrape.Sink

	mu     sync.Mutex
	states map[string]*sinkState
}

var _ scrape.Sink = (*ScrapeSink)(nil)

// gaugeFact is one status gauge as last observed.
type gaugeFact struct {
	typ, ts, serviceID string
	value              float64
}

// sinkState is what the sink remembers of one vDCM.
type sinkState struct {
	mu      sync.Mutex
	gauges  map[string]gaugeFact // by fact identity
	index   *alarm.EntityIndex
	indexAt time.Time
	// written is the flags last stored per entity (canonical JSON), loaded
	// from the table on first use so that a restart rewrites nothing.
	written map[string]string
	// unbound counts the gauges that matched no entity at the last write.
	unbound int
}

func (s *ScrapeSink) clock() clock.Clock {
	if s.Clock != nil {
		return s.Clock
	}
	return clock.Real{}
}

func (s *ScrapeSink) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *ScrapeSink) state(vdcmID string) *sinkState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.states == nil {
		s.states = map[string]*sinkState{}
	}
	st := s.states[vdcmID]
	if st == nil {
		st = &sinkState{gauges: map[string]gaugeFact{}}
		s.states[vdcmID] = st
	}
	return st
}

// Reset forgets a vDCM: called when its loops restart, because the Differ then
// starts over with a full snapshot.
func (s *ScrapeSink) Reset(vdcmID string) {
	s.mu.Lock()
	delete(s.states, vdcmID)
	s.mu.Unlock()
	if r, ok := s.Also.(interface{ Reset(vdcmID string) }); ok {
		r.Reset(vdcmID)
	}
}

// Samples implements scrape.Sink.
func (s *ScrapeSink) Samples(vdcmID string, samples []scrape.Sample) {
	if s.Series != nil {
		s.Series.Samples(vdcmID, samples)
	}
	if s.Also != nil {
		s.Also.Samples(vdcmID, samples)
	}
}

// Observations implements scrape.Sink.
func (s *ScrapeSink) Observations(vdcmID string, obs []scrape.Observation, full bool) {
	if s.Also != nil {
		s.Also.Observations(vdcmID, obs, full)
	}
	ctx, cancel := context.WithTimeout(context.Background(), sinkTimeout)
	defer cancel()
	st := s.state(vdcmID)
	st.mu.Lock()
	defer st.mu.Unlock()

	var gaugesChanged, service bool
	for _, o := range obs {
		switch f := o.Fact.(type) {
		case scrape.TSStatus:
			st.apply(o, gaugeFact{typ: f.Type, ts: f.TS, value: f.Value})
			gaugesChanged = true
		case scrape.ServiceStatus:
			st.apply(o, gaugeFact{typ: f.Type, ts: f.TS, serviceID: f.ServiceID, value: f.Value})
			gaugesChanged = true
		case scrape.HostTime:
			s.hostTime(ctx, vdcmID, f)
		}
		service = service || o.Source == scrape.SourceService
	}
	if (gaugesChanged || (full && service)) && s.Pool != nil {
		confirm := full && service
		ix, _, err := s.entityIndex(ctx, vdcmID, st, confirm)
		if err == nil {
			err = s.persist(ctx, vdcmID, st, ix, confirm)
		}
		if err != nil {
			s.log().Warn("storing entity status", "vdcm", vdcmID, "error", err.Error())
		}
	}
}

// apply records one gauge observation.
func (st *sinkState) apply(o scrape.Observation, g gaugeFact) {
	id := string(o.Kind()) + "\x00" + o.Key()
	if o.Change == scrape.ChangeRemoved {
		delete(st.gauges, id)
		return
	}
	st.gauges[id] = g
}

// hostTime stores the device's time zone and clock skew. The Differ delivers
// the fact when the zone or boot time changes and on every full snapshot, so
// this is a handful of writes per hour per vDCM, and the time-zone update
// writes nothing when the value is unchanged.
func (s *ScrapeSink) hostTime(ctx context.Context, vdcmID string, ht scrape.HostTime) {
	if s.Pool == nil {
		return
	}
	if ht.HasZone {
		if err := storeTimeZone(ctx, s.Pool, vdcmID, ht.ZoneOffset); err != nil {
			s.log().Warn("storing the device time zone", "vdcm", vdcmID, "error", err.Error())
		}
	}
	if !ht.NodeTime.IsZero() {
		if _, err := s.Pool.Exec(ctx, `UPDATE vdcm SET clock_skew_ms=$2, clock_checked_at=$3 WHERE id = $1::uuid`,
			vdcmID, int(ht.Skew.Milliseconds()), s.clock().Now()); err != nil {
			s.log().Warn("storing the device clock skew", "vdcm", vdcmID, "error", err.Error())
		}
	}
}

// entityIndex returns the cached index of a vDCM, reloading it when it is
// older than indexTTL or force is set; reloaded says whether it did. After a
// failed reload the old index (possibly nil) is returned with the error. The
// caller holds st.mu.
func (s *ScrapeSink) entityIndex(ctx context.Context, vdcmID string, st *sinkState, force bool) (ix *alarm.EntityIndex, reloaded bool, err error) {
	now := s.clock().Now()
	if st.index != nil && !force && now.Sub(st.indexAt) < indexTTL {
		return st.index, false, nil
	}
	ix, err = alarm.LoadEntityIndex(ctx, s.Pool, vdcmID)
	if err != nil {
		return st.index, false, err
	}
	st.index, st.indexAt = ix, now
	return ix, true, nil
}

// statusFlags groups the gauges by the entity they bind to. Gauges that match
// no entity are counted, not stored.
func statusFlags(ix *alarm.EntityIndex, gauges map[string]gaugeFact) (flags map[string]map[string]float64, unbound int) {
	flags = map[string]map[string]float64{}
	for _, g := range gauges {
		e, ok := ix.BindGauge(g.ts, g.serviceID, strings.HasPrefix(g.typ, "Output"))
		if !ok {
			unbound++
			continue
		}
		if flags[e.ID] == nil {
			flags[e.ID] = map[string]float64{}
		}
		flags[e.ID][g.typ] = g.value
	}
	return flags, unbound
}

// canonicalFlags renders flags as JSON with sorted keys, the form compared
// with what is stored.
func canonicalFlags(f map[string]float64) string {
	b, _ := json.Marshal(f) // map keys are sorted by encoding/json
	return string(b)
}

// persist writes the entities whose flags differ from what is stored, removes
// the rows of entities that no longer have any gauge, and, for a full service
// snapshot, confirms the rest by refreshing observed_at in one statement. The
// caller holds st.mu.
func (s *ScrapeSink) persist(ctx context.Context, vdcmID string, st *sinkState, ix *alarm.EntityIndex, confirm bool) error {
	if st.written == nil {
		w, err := s.loadWritten(ctx, vdcmID)
		if err != nil {
			return err
		}
		st.written = w
	}
	flags, unbound := statusFlags(ix, st.gauges)
	st.unbound = unbound
	now := s.clock().Now()

	b := &pgx.Batch{}
	next := map[string]string{}
	for ent, f := range flags {
		canon := canonicalFlags(f)
		next[ent] = canon
		if st.written[ent] == canon {
			continue
		}
		b.Queue(`INSERT INTO entity_status (entity_id, vdcm_id, flags, changed_at, observed_at) VALUES ($1::uuid,$2::uuid,$3::jsonb,$4,$4)
			ON CONFLICT (entity_id) DO UPDATE SET flags=EXCLUDED.flags, changed_at=EXCLUDED.changed_at, observed_at=EXCLUDED.observed_at`,
			ent, vdcmID, canon, now)
	}
	var gone []string
	for ent := range st.written {
		if _, ok := next[ent]; !ok {
			gone = append(gone, ent)
		}
	}
	if len(gone) > 0 {
		sort.Strings(gone)
		b.Queue(`DELETE FROM entity_status WHERE entity_id = ANY($1::uuid[])`, gone)
	}
	if confirm {
		b.Queue(`UPDATE entity_status SET observed_at=$2 WHERE vdcm_id = $1::uuid AND observed_at < $2`, vdcmID, now)
	}
	if b.Len() > 0 {
		if err := s.Pool.SendBatch(ctx, b).Close(); err != nil {
			return err
		}
	}
	st.written = next
	return nil
}

func (s *ScrapeSink) loadWritten(ctx context.Context, vdcmID string) (map[string]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT entity_id::text, flags FROM entity_status WHERE vdcm_id = $1::uuid`, vdcmID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var ent string
		var raw []byte
		if err := rows.Scan(&ent, &raw); err != nil {
			return nil, err
		}
		var f map[string]float64
		if json.Unmarshal(raw, &f) != nil {
			continue // unreadable: it will be rewritten
		}
		out[ent] = canonicalFlags(f)
	}
	return out, rows.Err()
}

// Evaluate derives the status alarms of a vDCM from the loss gauges as of its
// last service scrape and reconciles them with the alarm table: raised after
// alarm.RaiseObservations scrapes in a row, merged into a device loss alarm on
// the same entity, cleared after alarm.MissedPollsToClear scrapes without.
// Call it after every successful service scrape; a failed scrape says nothing
// about the gauges. Errors are logged.
func (s *ScrapeSink) Evaluate(ctx context.Context, vdcmID string) {
	st := s.state(vdcmID)
	st.mu.Lock()
	var gs []alarm.Gauge
	for _, g := range st.gauges {
		if alarm.IsLossGauge(g.typ) && g.value != 0 && !math.IsNaN(g.value) {
			gs = append(gs, alarm.Gauge{Type: g.typ, TS: g.ts, ServiceID: g.serviceID})
		}
	}
	var ix *alarm.EntityIndex
	if (len(gs) > 0 || st.unbound > 0) && s.Pool != nil {
		var reloaded bool
		var err error
		if ix, reloaded, err = s.entityIndex(ctx, vdcmID, st, false); err != nil {
			s.log().Warn("loading entities for status alarms", "vdcm", vdcmID, "error", err.Error())
		}
		// Gauges that found no entity when they were stored get another
		// chance once the index has been refreshed: the entity may have been
		// discovered since.
		if reloaded && st.unbound > 0 {
			if err := s.persist(ctx, vdcmID, st, ix, false); err != nil {
				s.log().Warn("storing entity status", "vdcm", vdcmID, "error", err.Error())
			}
		}
	}
	st.mu.Unlock()

	if s.Alarms == nil {
		return
	}
	conds := alarm.StatusConditions(ix, gs)
	res, err := s.Alarms.Reconcile(ctx, vdcmID, alarm.Scope{Prefix: alarm.StatusPrefix, Source: "status"}, conds)
	if err != nil {
		if ctx.Err() == nil {
			s.log().Warn("evaluating status alarms", "vdcm", vdcmID, "error", err.Error())
		}
		return
	}
	if res.Raised+res.Cleared+res.Merged > 0 {
		s.log().Info("status alarms updated", "vdcm", vdcmID, "raised", res.Raised, "cleared", res.Cleared, "merged", res.Merged)
	}
}

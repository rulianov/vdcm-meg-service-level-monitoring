package diskhealth

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
	"vdcm-monitor/internal/tsdb"
)

// SystemVDCMID is the reserved, soft-removed vDCM row that the monitor's own alarms hang on (migration 00026).
const SystemVDCMID = "00000000-0000-0000-0000-00000000d15c"

// HistoryReader reads the monitor's own gauges back from the metrics store; *tsdb.Client implements it.
type HistoryReader interface {
	Query(ctx context.Context, query string, at time.Time) ([]tsdb.Sample, error)
	QueryRange(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]tsdb.Series, error)
}

// SampleSink receives the gauges; *tsdb.Writer implements it.
type SampleSink interface {
	Samples(vdcmID string, samples []scrape.Sample)
}

// AlarmWriter is what the service needs of alarm.Monitor.
type AlarmWriter interface {
	Reconcile(ctx context.Context, vdcmID string, sc alarm.Scope, wanted []alarm.Condition) (alarm.MonitorResult, error)
}

// Service measures, evaluates and reports. The sampling loop (Run) belongs to the engine role; the API reads the
// latest sample and, in a process without the loop, measures on demand.
type Service struct {
	// Pool is read for the state of the disk alarms; nil in tests without a database.
	Pool     *pgxpool.Pool
	Measurer *Measurer
	Settings *SettingsStore
	Alarms   AlarmWriter
	Sink     SampleSink
	History  HistoryReader
	Cleaner  *Cleaner
	Clock    clock.Clock
	Log      *slog.Logger
	// StartWriter and CloseWriter start and stop the sink's background sender; both may be nil.
	StartWriter func(ctx context.Context)
	CloseWriter func()
	// Observe reports each sampling run (duration, error) to the self-monitoring.
	Observe func(time.Duration, error)

	mu       sync.Mutex // guards everything below
	eval     Evaluator
	set      Settings
	have     bool // a sample from the loop of this process exists
	snap     Snapshot
	verdict  Verdict
	onDemand time.Time
	ring     map[string][]Pt // series key -> last 24 h, one point per sample
	last     Level           // last logged overall level
	fc       fcCache
	cleaning bool
}

type fcCache struct {
	at    time.Time
	disks map[string]*Forecast
}

func (s *Service) clock() clock.Clock {
	if s.Clock != nil {
		return s.Clock
	}
	return clock.Real{}
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

const (
	ringWindow     = 24 * time.Hour
	onDemandMaxAge = 20 * time.Second
	// loopStale is how old the loop's sample may get before the API measures again itself.
	loopStale = 3 * SampleInterval
)

// Run samples every SampleInterval until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTimer(2 * time.Second) // soon after start-up, then regularly
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		started := time.Now()
		err := s.Tick(ctx)
		if s.Observe != nil {
			s.Observe(time.Since(started), err)
		}
		if err != nil && ctx.Err() == nil {
			s.log().Warn("disk sampling failed", "error", err.Error())
		}
		t.Reset(SampleInterval)
	}
}

func (s *Service) settings(ctx context.Context) Settings {
	set, _, err := s.Settings.Get(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if s.set.UnknownMinutes == 0 {
			s.set = DefaultSettings()
		}
		return s.set // keep the last good ones: a database problem must not change the thresholds
	}
	s.set = set
	return set
}

// Tick takes one sample and acts on it: stores it, writes the gauges, evaluates, raises or clears the alarms and, while
// the disk is critical, lets the cleaner take its next step.
func (s *Service) Tick(ctx context.Context) error {
	now := s.clock().Now()
	set := s.settings(ctx)
	snap := s.Measurer.Measure(ctx, now)

	s.mu.Lock()
	verdict := s.eval.Evaluate(now, snap, s.Measurer.Expected(), set)
	// The level of each disk is part of the sample that is stored and shown.
	for i := range snap.Disks {
		snap.Disks[i].Level = verdict.Levels[snap.Disks[i].ID].String()
	}
	if verdict.Worst != nil {
		w := *verdict.Worst
		for i := range snap.Disks {
			if snap.Disks[i].ID == w.ID {
				w = snap.Disks[i]
			}
		}
		verdict.Worst = &w
	}
	s.snap, s.verdict, s.have = snap, verdict, true
	s.push(snap)
	prev := s.last
	s.last = verdict.Level
	s.mu.Unlock()

	s.writeSamples(snap, verdict)
	if verdict.Level != prev {
		s.logLevel(verdict, snap)
	}

	var err error
	if s.Alarms != nil {
		_, err = s.Alarms.Reconcile(ctx, SystemVDCMID, alarm.Scope{Prefix: alarm.SystemPrefix, Source: "rule"}, Conditions(verdict, snap, set))
		if err != nil && ctx.Err() == nil {
			// The alarm row cannot be written (the database is down or full). The state is still in the health summary.
			s.log().Error("cannot record the disk space alarm", "level", verdict.Level.String(), "error", err.Error())
		}
	}
	s.maybeClean(ctx, verdict, snap, set)
	return err
}

func (s *Service) logLevel(v Verdict, snap Snapshot) {
	switch v.Level {
	case LevelOK:
		s.log().Info("disk space is back to normal")
	default:
		msg := "disk space is low"
		lvl := slog.LevelWarn
		if v.Level == LevelCritical {
			msg, lvl = "disk space is critical", slog.LevelError
		}
		subject := ""
		if v.Worst != nil {
			subject = Subject(*v.Worst)
		}
		s.log().Log(context.Background(), lvl, msg, "detail", subject)
	}
	_ = snap
}

// push adds the sample to the 24-hour ring.
func (s *Service) push(snap Snapshot) {
	if s.ring == nil {
		s.ring = map[string][]Pt{}
	}
	t := snap.At.Unix()
	add := func(key string, v float64) {
		pts := append(s.ring[key], Pt{T: t, V: v})
		cut := t - int64(ringWindow.Seconds())
		i := 0
		for i < len(pts) && pts[i].T < cut {
			i++
		}
		s.ring[key] = append([]Pt(nil), pts[i:]...)
	}
	for _, d := range snap.Disks {
		add("free|"+d.ID, float64(d.FreeBytes))
		for _, c := range d.Components {
			add("comp|"+d.ID+"|"+c.Component, float64(c.Bytes))
		}
	}
}

// writeSamples stores the gauges in the metrics store.
func (s *Service) writeSamples(snap Snapshot, v Verdict) {
	if s.Sink == nil {
		return
	}
	var out []scrape.Sample
	ts := snap.At.UnixMilli()
	for _, d := range snap.Disks {
		l := map[string]string{"disk": d.ID}
		out = append(out,
			scrape.Sample{Name: "vdcm_monitor_disk_total_bytes", Labels: l, Value: float64(d.TotalBytes), TimestampMs: ts},
			scrape.Sample{Name: "vdcm_monitor_disk_free_bytes", Labels: l, Value: float64(d.FreeBytes), TimestampMs: ts},
			scrape.Sample{Name: "vdcm_monitor_disk_level", Labels: l, Value: float64(v.Levels[d.ID]), TimestampMs: ts},
		)
		for _, c := range d.Components {
			out = append(out, scrape.Sample{Name: "vdcm_monitor_disk_component_bytes", Labels: map[string]string{"disk": d.ID, "component": c.Component},
				Value: float64(c.Bytes), TimestampMs: ts})
		}
	}
	s.Sink.Samples(SystemVDCMID, out)
}

// ---- reading ---------------------------------------------------------------------------

// Current returns the latest sample and the verdict. In a process whose loop runs it is the loop's last sample; in
// one without a loop (an API-only process) it measures on demand, at most every 20 seconds, and the level is the raw
// one: without the loop there is no soak, so the alarm state is read from the alarm table instead.
func (s *Service) Current(ctx context.Context) (Snapshot, Verdict, Settings, bool) {
	set := s.settings(ctx)
	now := s.clock().Now()
	s.mu.Lock()
	if s.have && now.Sub(s.snap.At) < loopStale {
		snap, v := s.snap, s.verdict
		s.mu.Unlock()
		return snap, v, set, true
	}
	if !s.onDemand.IsZero() && now.Sub(s.onDemand) < onDemandMaxAge && s.snap.At.After(time.Time{}) {
		snap, v := s.snap, s.verdict
		s.mu.Unlock()
		return snap, v, set, false
	}
	s.mu.Unlock()

	snap := s.Measurer.Measure(ctx, now)
	v := Verdict{Levels: map[string]Level{}}
	for i := range snap.Disks {
		l := rawLevel(snap.Disks[i], set.Thresholds)
		snap.Disks[i].Level = l.String()
		v.Levels[snap.Disks[i].ID] = l
		if l > v.Level || (l == v.Level && l > LevelOK && v.Worst != nil && snap.Disks[i].PercentFree < v.Worst.PercentFree) {
			d := snap.Disks[i]
			v.Level, v.Worst = l, &d
		}
	}
	s.mu.Lock()
	s.snap, s.verdict, s.onDemand = snap, v, now
	if !s.have {
		s.push(snap) // keeps a few points for the estimate in a process without the loop
	}
	s.mu.Unlock()
	return snap, v, set, false
}

// Issue is a problem the System health page and the banner list.
type Issue struct {
	Code     string
	Severity string // "critical" or "warning"
	Message  string
}

// Issues turns the current state into health issues. It reads the sample in memory only (no database), so it works
// when the database is the problem.
func (s *Service) Issues(ctx context.Context) []Issue {
	snap, v, set, _ := s.Current(ctx)
	var out []Issue
	if v.Worst != nil {
		switch v.Level {
		case LevelCritical:
			out = append(out, Issue{AlarmCritical, "critical", "The disk is almost full. " + Subject(*v.Worst) + ". The monitor can stop storing data soon."})
		case LevelLow:
			out = append(out, Issue{AlarmLow, "warning", "Disk space is running low. " + Subject(*v.Worst) + "."})
		}
	}
	if v.Unknown {
		out = append(out, Issue{AlarmUnknown, "warning", fmt.Sprintf("Disk space of %v cannot be measured. A full disk would go unnoticed.", v.UnknownVolumes)})
	}
	for _, u := range snap.Unmeasured {
		if !u.Configured && u.Volume == CompPostgres {
			out = append(out, Issue{"disk_postgres_unmeasured", "warning", "The disk of PostgreSQL is not monitored: mount its data directory read-only and set VDCM_MON_DISK_PATHS (see deploy/README.md)."})
		}
	}
	_ = set
	return out
}

// ---- forecast --------------------------------------------------------------------------

const forecastTTL = 2 * time.Minute

// forecasts returns the growth and the estimate of each disk. The history comes from the metrics store (24 hours and 7
// days); the ring of this process is the fallback for the 24-hour window.
func (s *Service) forecasts(ctx context.Context, snap Snapshot) map[string]*Forecast {
	now := s.clock().Now()
	s.mu.Lock()
	if s.fc.disks != nil && now.Sub(s.fc.at) < forecastTTL {
		out := s.fc.disks
		s.mu.Unlock()
		return out
	}
	ring := make(map[string][]Pt, len(s.ring))
	for k, v := range s.ring {
		ring[k] = v
	}
	s.mu.Unlock()

	out := map[string]*Forecast{}
	for _, d := range snap.Disks {
		var windows []Growth
		for _, w := range []struct {
			name string
			dur  time.Duration
		}{{"24 hours", 24 * time.Hour}, {"7 days", 7 * 24 * time.Hour}} {
			pts := s.rangePoints(ctx, fmt.Sprintf(`vdcm_monitor_disk_free_bytes{disk=%q}`, d.ID), now, w.dur)
			if len(pts) == 0 && w.dur == 24*time.Hour {
				pts = ring["free|"+d.ID]
			}
			if g, ok := FitGrowth(w.name, w.dur, pts, d.FreeBytes); ok {
				windows = append(windows, g)
			}
		}
		comps := map[string]float64{}
		for _, c := range d.Components {
			pts := s.rangePoints(ctx, fmt.Sprintf(`vdcm_monitor_disk_component_bytes{disk=%q,component=%q}`, d.ID, c.Component), now, 24*time.Hour)
			if len(pts) == 0 {
				pts = ring["comp|"+d.ID+"|"+c.Component]
			}
			if slope, ok := SlopePerDay(pts, 24*time.Hour); ok {
				comps[c.Component] = slope
			}
		}
		out[d.ID] = Estimate(windows, comps)
	}
	s.mu.Lock()
	s.fc = fcCache{at: now, disks: out}
	s.mu.Unlock()
	return out
}

func (s *Service) rangePoints(ctx context.Context, query string, now time.Time, window time.Duration) []Pt {
	if s.History == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	step := window / 96
	if step < time.Minute {
		step = time.Minute
	}
	series, err := s.History.QueryRange(ctx, query, now.Add(-window), now, step)
	if err != nil || len(series) == 0 {
		return nil
	}
	pts := make([]Pt, 0, len(series[0].Points))
	for _, p := range series[0].Points {
		pts = append(pts, Pt{T: p.T, V: p.V})
	}
	return pts
}

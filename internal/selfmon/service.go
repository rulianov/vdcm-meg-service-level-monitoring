package selfmon

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/tsdb"
)

// Report statuses and issue severities.
const (
	StatusOK       = "ok"
	StatusDegraded = "degraded"
	StatusCritical = "critical"

	SeverityCritical = "critical"
	SeverityWarning  = "warning"
)

// ErrUnavailable is returned by an optional source whose data does not exist in
// this deployment (for example the notification queue before that feature is
// installed). The report then says "not available" instead of failing.
var ErrUnavailable = errors.New("not available")

// Check probes a dependency and returns how long the probe took.
type Check func(ctx context.Context) (time.Duration, error)

// QueueStats describes the notification queue.
type QueueStats struct {
	Depth            int     `json:"depth"`
	OldestAgeSeconds float64 `json:"oldestAgeSeconds"`
	DeadLast24h      int     `json:"deadLast24h"`
}

// Alarms counts open alarms by severity.
type Alarms map[string]int

// Service builds Reports. Every source is optional; a nil one reads as "not
// configured" in the report.
type Service struct {
	Clock    clock.Clock
	Recorder *Recorder
	Version  string
	// BuildTag identifies the deployed image or build (empty: unknown).
	BuildTag string
	Roles    []string
	// AllRoles are the roles the binary knows, to list the ones this process does not run.
	AllRoles []string
	Started  time.Time

	Database Check
	// Schema returns the applied migration version and whether more are pending.
	Schema func(ctx context.Context) (version int64, pending bool, err error)
	// TSDB is nil when no metrics store is configured.
	TSDB       Check
	TSDBWriter func() []tsdb.Stats
	// Names maps vDCM ids to names.
	Names         func(ctx context.Context) (map[string]string, error)
	Notifications func(ctx context.Context) (QueueStats, error)
	OpenAlarms    func(ctx context.Context) (Alarms, error)
	// Extra returns further issues that other packages know about, for example the disk space (internal/diskhealth).
	// It must read memory only, so that it still answers when the database is the problem.
	Extra func(ctx context.Context) []Issue

	// CacheFor is how long a Report is reused (default 5 s, negative: never):
	// the banner of every open browser tab asks, and the checks touch the database.
	CacheFor time.Duration

	mu       sync.Mutex
	cached   *Report
	cachedAt time.Time

	dropMu      sync.Mutex
	lastDropped uint64
	lastDropAt  time.Time
}

// Issue is one reason the monitor is not fully healthy.
type Issue struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// DBReport is the database check.
type DBReport struct {
	OK                bool    `json:"ok"`
	LatencyMs         float64 `json:"latencyMs"`
	Error             string  `json:"error,omitempty"`
	SchemaVersion     *int64  `json:"schemaVersion"`
	MigrationsPending bool    `json:"migrationsPending"`
}

// TSDBReport is the metrics store check and the writer's counters.
type TSDBReport struct {
	Configured bool         `json:"configured"`
	OK         bool         `json:"ok"`
	LatencyMs  float64      `json:"latencyMs"`
	Error      string       `json:"error,omitempty"`
	Writer     *WriterStats `json:"writer"`
}

// WriterStats are the counters of the sample writer, summed over its targets.
type WriterStats struct {
	QueuedBytes         int64      `json:"queuedBytes"`
	QueuedChunks        int        `json:"queuedChunks"`
	SamplesQueued       uint64     `json:"samplesQueued"`
	SamplesSent         uint64     `json:"samplesSent"`
	SamplesDropped      uint64     `json:"samplesDropped"`
	SamplesRejected     uint64     `json:"samplesRejected"`
	Failures            uint64     `json:"failures"`
	ConsecutiveFailures int        `json:"consecutiveFailures"`
	LastSuccess         *time.Time `json:"lastSuccess"`
	LastError           string     `json:"lastError,omitempty"`
	Targets             int        `json:"targets"`
}

// NotificationReport is the notification queue, or "not available".
type NotificationReport struct {
	Available bool        `json:"available"`
	Queue     *QueueStats `json:"queue,omitempty"`
}

// Report is the monitor's view of itself.
type Report struct {
	Status         string             `json:"status"`
	CheckedAt      time.Time          `json:"checkedAt"`
	Version        string             `json:"version"`
	BuildTag       string             `json:"buildTag,omitempty"`
	GoVersion      string             `json:"goVersion"`
	StartedAt      time.Time          `json:"startedAt"`
	UptimeSeconds  float64            `json:"uptimeSeconds"`
	Roles          []string           `json:"roles"`
	AbsentRoles    []string           `json:"absentRoles"`
	Issues         []Issue            `json:"issues"`
	Database       DBReport           `json:"database"`
	TSDB           TSDBReport         `json:"tsdb"`
	Loops          []LoopReport       `json:"loops"`
	VDCMs          []VDCMReport       `json:"vdcms"`
	Notifications  NotificationReport `json:"notifications"`
	Alarms         *Alarms            `json:"alarms"`
	VDCMsFailing   int                `json:"vdcmsFailing"`
	VDCMsPolled    int                `json:"vdcmsPolled"`
	ObservedWindow int                `json:"observedWindow"`
}

func (s *Service) now() time.Time {
	if s.Clock == nil {
		return time.Now()
	}
	return s.Clock.Now()
}

// Report returns the current report, reusing the last one for CacheFor.
func (s *Service) Report(ctx context.Context) *Report {
	ttl := s.CacheFor
	if ttl == 0 {
		ttl = 5 * time.Second
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached != nil && ttl > 0 && s.now().Sub(s.cachedAt) < ttl {
		return s.cached
	}
	r := s.build(ctx)
	s.cached, s.cachedAt = r, s.now()
	return r
}

func (s *Service) build(ctx context.Context) *Report {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	now := s.now()
	rep := &Report{
		CheckedAt: now, Version: s.Version, BuildTag: s.BuildTag, GoVersion: runtime.Version(),
		StartedAt: s.Started, Roles: append([]string{}, s.Roles...), Issues: []Issue{}, ObservedWindow: ringSize,
		Loops: []LoopReport{}, VDCMs: []VDCMReport{}, // arrays, never null, whichever sources are present
	}
	if !s.Started.IsZero() {
		rep.UptimeSeconds = now.Sub(s.Started).Seconds()
	}
	rep.AbsentRoles = []string{}
	for _, r := range s.AllRoles {
		if !contains(s.Roles, r) {
			rep.AbsentRoles = append(rep.AbsentRoles, r)
		}
	}
	add := func(code, sev, format string, a ...any) {
		rep.Issues = append(rep.Issues, Issue{Code: code, Severity: sev, Message: fmt.Sprintf(format, a...)})
	}

	// Database: reachability and latency are measured now; the schema version is a second, cheaper query.
	if s.Database != nil {
		lat, err := s.Database(ctx)
		rep.Database = DBReport{OK: err == nil, LatencyMs: ms(lat)}
		if err != nil {
			rep.Database.Error = err.Error()
			add("database_down", SeverityCritical, "The database is not reachable: alarms and states cannot be stored or read.")
		} else if s.Schema != nil {
			v, pending, serr := s.Schema(ctx)
			if serr == nil {
				rep.Database.SchemaVersion, rep.Database.MigrationsPending = &v, pending
				if pending {
					add("migrations_pending", SeverityWarning, "Database migrations are pending; the schema is older than this version expects.")
				}
			}
		}
	}

	// Metrics store.
	if s.TSDB != nil {
		rep.TSDB.Configured = true
		lat, err := s.TSDB(ctx)
		rep.TSDB.OK, rep.TSDB.LatencyMs = err == nil, ms(lat)
		if err != nil {
			rep.TSDB.Error = err.Error()
			add("tsdb_down", SeverityCritical, "The metrics store is not reachable: charts show no history and new samples are buffered.")
		}
	}
	if s.TSDBWriter != nil {
		if stats := s.TSDBWriter(); len(stats) > 0 {
			w := &WriterStats{Targets: len(stats)}
			for _, st := range stats {
				w.QueuedBytes += st.QueuedBytes
				w.QueuedChunks += st.QueuedChunks
				w.SamplesQueued += st.SamplesQueued
				w.SamplesSent += st.SamplesSent
				w.SamplesDropped += st.SamplesDropped
				w.SamplesRejected += st.SamplesRejected
				w.Failures += st.Failures
				if st.ConsecutiveFails > w.ConsecutiveFailures {
					w.ConsecutiveFailures, w.LastError = st.ConsecutiveFails, st.LastError
				}
				if !st.LastSuccess.IsZero() && (w.LastSuccess == nil || st.LastSuccess.After(*w.LastSuccess)) {
					t := st.LastSuccess
					w.LastSuccess = &t
				}
			}
			rep.TSDB.Writer = w
			if w.ConsecutiveFailures >= 3 {
				add("tsdb_writer_failing", SeverityWarning, "The last %d writes to the metrics store failed; samples are queued in memory.", w.ConsecutiveFailures)
			}
			if s.recentDrops(w.SamplesDropped, now) {
				add("tsdb_dropping", SeverityWarning, "Samples were dropped in the last 10 minutes because the metrics store could not keep up; charts have gaps.")
			}
		}
	}

	// Loops and vDCMs.
	if s.Recorder != nil {
		snap := s.Recorder.Snapshot()
		rep.Loops, rep.VDCMs = snap.Loops, snap.VDCMs
		for _, l := range snap.Loops {
			switch {
			case l.Status == LoopStale && l.Critical:
				add("loop_stale:"+l.Name, SeverityCritical, "The %s loop has not run for %s (expected every %s).",
					l.Name, humanSeconds(l.LagSeconds), humanSeconds(l.IntervalSeconds))
			case l.Status == LoopStale:
				add("loop_stale:"+l.Name, SeverityWarning, "The %s loop has not run for %s (expected every %s).",
					l.Name, humanSeconds(l.LagSeconds), humanSeconds(l.IntervalSeconds))
			case l.Status == LoopFailing:
				add("loop_failing:"+l.Name, SeverityWarning, "The %s loop failed its last run.", l.Name)
			}
		}
		rep.VDCMsPolled = len(rep.VDCMs)
		for _, v := range rep.VDCMs {
			if v.ErrorRate >= 0.5 {
				rep.VDCMsFailing++
			}
		}
		if rep.VDCMsPolled >= 3 && rep.VDCMsFailing*2 >= rep.VDCMsPolled {
			add("vdcms_failing", SeverityWarning, "%d of %d devices fail most of their polls: check the monitor's own network path before suspecting the devices.",
				rep.VDCMsFailing, rep.VDCMsPolled)
		}
	}
	if s.Names != nil && len(rep.VDCMs) > 0 {
		if names, err := s.Names(ctx); err == nil {
			for i := range rep.VDCMs {
				rep.VDCMs[i].Name = names[rep.VDCMs[i].ID]
			}
		}
	}

	// Optional sources: failure to read them is "not available", never an error of the report.
	if s.Notifications != nil {
		if q, err := s.Notifications(ctx); err == nil {
			rep.Notifications = NotificationReport{Available: true, Queue: &q}
			if q.OldestAgeSeconds > 300 {
				add("notifications_backlog", SeverityWarning, "The oldest queued notification is %s old.", humanSeconds(q.OldestAgeSeconds))
			}
		}
	}
	if s.OpenAlarms != nil {
		if a, err := s.OpenAlarms(ctx); err == nil {
			rep.Alarms = &a
		}
	}

	if s.Extra != nil {
		rep.Issues = append(rep.Issues, s.Extra(ctx)...)
	}

	rep.Status = StatusOK
	for _, is := range rep.Issues {
		switch {
		case is.Severity == SeverityCritical:
			rep.Status = StatusCritical
		case rep.Status == StatusOK:
			rep.Status = StatusDegraded
		}
	}
	return rep
}

// recentDrops reports whether the writer's dropped-sample counter grew within
// the last ten minutes. The counter only ever increases, so the age of the last
// growth is what says whether data is being lost now.
func (s *Service) recentDrops(dropped uint64, now time.Time) bool {
	s.dropMu.Lock()
	defer s.dropMu.Unlock()
	if dropped > s.lastDropped {
		s.lastDropAt = now
	}
	s.lastDropped = dropped
	return !s.lastDropAt.IsZero() && now.Sub(s.lastDropAt) < 10*time.Minute
}

// Summary is the part of a Report every signed-in user may see, for the banner.
type Summary struct {
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checkedAt"`
	Issues    []Issue   `json:"issues"`
}

// Summary returns the banner view of the current report.
func (s *Service) Summary(ctx context.Context) Summary {
	r := s.Report(ctx)
	return Summary{Status: r.Status, CheckedAt: r.CheckedAt, Issues: r.Issues}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func humanSeconds(sec float64) string {
	d := time.Duration(sec * float64(time.Second))
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Round(time.Second)/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Round(time.Minute)/time.Minute))
	}
	return fmt.Sprintf("%.1f h", d.Hours())
}

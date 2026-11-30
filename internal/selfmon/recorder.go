// Package selfmon is the monitor watching itself (docs/TASKS.md M7-08,
// docs/ARCHITECTURE.md §13, docs/UI_DESIGN.md §4.11). A Recorder collects what
// the loops report, a Service combines it with live checks of the database and
// the metrics store into a Report, and the handlers serve that report to the
// Admin page, a light summary to the global banner, and Prometheus text on
// /metrics.
//
// Everything here is in-process: the Report describes the process that serves
// the request, and says which roles that process does not run.
package selfmon

import (
	"slices"
	"sort"
	"sync"
	"time"

	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
)

// Loop kinds.
const (
	KindCollector = "collector" // one run per device, aggregated here
	KindEngine    = "engine"    // one instance per process
)

// CollectorBackoff is the longest wait the collector supervisor puts between
// two attempts of a failing loop (collector.DefaultMaxBackoff). A loop that
// fails on every vDCM runs that rarely, so staleness is judged against it.
const CollectorBackoff = collector.DefaultMaxBackoff

// StaleFactor is how many intervals without a run make a loop stale.
const StaleFactor = 3

// LoopSpec describes a loop the Recorder expects runs from.
type LoopSpec struct {
	Name     string
	Kind     string
	Interval time.Duration
	// Critical loops make the monitor unhealthy when they go stale: without
	// them the absence of alarms cannot be trusted.
	Critical bool
}

// StaleAfter is the time without a run after which the loop counts as stale:
// three intervals, or three back-off periods for a collector loop whose
// interval is shorter than the back-off.
func (s LoopSpec) StaleAfter() time.Duration {
	base := s.Interval
	if s.Kind == KindCollector && base < CollectorBackoff {
		base = CollectorBackoff
	}
	return StaleFactor * base
}

// criticalCollectorLoops are the per-vDCM loops without which alarms, states or
// the inventory go stale. alarm_audit is informational (hourly settings check).
var criticalCollectorLoops = map[string]bool{
	"liveness": true, "inventory": true, "alarm_cursor": true, "alarm_open": true,
	"svc_metrics": true, "host_metrics": true, "monitor_state": true,
}

// ringSize is the number of results kept per (vDCM, loop); error rate and
// latency are computed over them.
const ringSize = 60

type sample struct {
	at  time.Time
	dur time.Duration
	ok  bool
}

type ring struct {
	buf   [ringSize]sample
	n     int // samples stored (<= ringSize)
	next  int
	last  sample
	lastE string
	runs  uint64
	errs  uint64
	brk   bool
}

func (r *ring) add(s sample, errText string) {
	r.buf[r.next] = s
	r.next = (r.next + 1) % ringSize
	r.n = min(r.n+1, ringSize)
	r.last = s
	r.runs++
	if !s.ok {
		r.errs++
		r.lastE = errText
	}
}

func (r *ring) window() []sample {
	out := make([]sample, 0, r.n)
	for i := 0; i < r.n; i++ {
		out = append(out, r.buf[(r.next-r.n+i+ringSize)%ringSize])
	}
	return out
}

type loopState struct {
	spec         LoopSpec
	registeredAt time.Time
	runs, errs   uint64
	lastRun      time.Time
	lastSuccess  time.Time
	lastDuration time.Duration
	lastError    string
	lastErrorAt  time.Time
}

// Recorder keeps what the loops report. It implements collector.Metrics for the
// per-vDCM loops and has Observe for the loops that exist once per process.
// All methods are safe for concurrent use.
type Recorder struct {
	clock clock.Clock

	mu      sync.Mutex
	loops   map[string]*loopState
	targets map[string]map[string]*ring // device id -> loop -> results
	// active lists the vDCMs the supervisor currently runs (nil: no pruning).
	active func() []string
}

// NewRecorder returns an empty Recorder. A nil clock is the real one.
func NewRecorder(clk clock.Clock) *Recorder {
	if clk == nil {
		clk = clock.Real{}
	}
	return &Recorder{clock: clk, loops: map[string]*loopState{}, targets: map[string]map[string]*ring{}}
}

// SetActiveTargets tells the Recorder how to list the vDCMs that are currently
// supervised: results of removed vDCMs are dropped from reports, and
// collector loops count as idle (not stale) while there are none.
func (r *Recorder) SetActiveTargets(f func() []string) {
	r.mu.Lock()
	r.active = f
	r.mu.Unlock()
}

// Register declares a loop. It is safe to call repeatedly (the supervisor
// calls the loop factory every time a vDCM starts); the first call fixes the
// registration time that "never ran" is judged from.
func (r *Recorder) Register(spec LoopSpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.loops[spec.Name]; l != nil {
		l.spec = spec
		return
	}
	r.loops[spec.Name] = &loopState{spec: spec, registeredAt: r.clock.Now()}
}

// WatchFactory registers every loop the factory returns, so that intervals are
// the ones actually running and not a copy of them.
func (r *Recorder) WatchFactory(f collector.LoopFactory) collector.LoopFactory {
	return func(t collector.Target) []collector.Loop {
		loops := f(t)
		for _, l := range loops {
			r.Register(LoopSpec{Name: l.Name, Kind: KindCollector, Interval: l.Interval, Critical: criticalCollectorLoops[l.Name]})
		}
		return loops
	}
}

func (r *Recorder) loop(name, kind string) *loopState {
	l := r.loops[name]
	if l == nil { // reported before it was registered: unknown interval, never judged stale
		l = &loopState{spec: LoopSpec{Name: name, Kind: kind}, registeredAt: r.clock.Now()}
		r.loops[name] = l
	}
	return l
}

func (r *Recorder) record(name, kind string, d time.Duration, err error) {
	now := r.clock.Now()
	l := r.loop(name, kind)
	l.runs++
	l.lastRun, l.lastDuration = now, d
	if err == nil && l.spec.Kind == KindEngine {
		l.lastError = "" // a single-instance loop is "failing" only while its last run failed
	}
	if err != nil {
		l.errs++
		l.lastError, l.lastErrorAt = err.Error(), now
		return
	}
	l.lastSuccess = now
}

// Observe records a finished run of a loop that exists once per process
// (correlation engine, path engine, health updater).
func (r *Recorder) Observe(name string, d time.Duration, err error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record(name, KindEngine, d, err)
}

// RunObserved implements collector.Metrics.
func (r *Recorder) RunObserved(targetID, loop string, d time.Duration, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record(loop, KindCollector, d, err)
	m := r.targets[targetID]
	if m == nil {
		m = map[string]*ring{}
		r.targets[targetID] = m
	}
	rg := m[loop]
	if rg == nil {
		rg = &ring{}
		m[loop] = rg
	}
	text := ""
	if err != nil {
		text = err.Error()
	}
	rg.add(sample{at: r.clock.Now(), dur: d, ok: err == nil}, text)
}

// RunSkipped implements collector.Metrics. A skipped tick means the previous
// run is still going; the loop is not stale for it.
func (r *Recorder) RunSkipped(string, string) {}

// BreakerChanged implements collector.Metrics.
func (r *Recorder) BreakerChanged(targetID, loop string, state collector.BreakerState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rg := r.targets[targetID][loop]; rg != nil {
		rg.brk = state == collector.BreakerOpen
	}
}

var _ collector.Metrics = (*Recorder)(nil)

// Loop statuses.
const (
	LoopOK       = "ok"
	LoopDegraded = "degraded" // runs on time, but some devices fail it
	LoopFailing  = "failing"  // runs on time, the last run failed
	LoopStale    = "stale"
	LoopIdle     = "idle" // nothing to run yet (no devices) or first run not yet due
)

// LoopReport is the state of one loop.
type LoopReport struct {
	Name            string     `json:"name"`
	Kind            string     `json:"kind"`
	Critical        bool       `json:"critical"`
	IntervalSeconds float64    `json:"intervalSeconds"`
	StaleAfter      float64    `json:"staleAfterSeconds"`
	Status          string     `json:"status"`
	LastRunAt       *time.Time `json:"lastRunAt"`
	LastSuccessAt   *time.Time `json:"lastSuccessAt"`
	LastDurationMs  float64    `json:"lastDurationMs"`
	// LagSeconds is the time since the last run ended (from registration when it never ran).
	LagSeconds  float64    `json:"lagSeconds"`
	Runs        uint64     `json:"runs"`
	Errors      uint64     `json:"errors"`
	LastError   string     `json:"lastError,omitempty"`
	Targets     int        `json:"targets,omitempty"`
	FailingNow  int        `json:"failingTargets,omitempty"`
	LastErrorAt *time.Time `json:"lastErrorAt"`
}

// PollStats summarises the recent runs of one loop of one vDCM.
type PollStats struct {
	Runs      int     `json:"runs"`
	Errors    int     `json:"errors"`
	AvgMs     float64 `json:"avgMs"`
	P95Ms     float64 `json:"p95Ms"`
	LastMs    float64 `json:"lastMs"`
	LastError string  `json:"lastError,omitempty"`
	LastOK    bool    `json:"lastOk"`
}

// VDCMReport is how polling of one vDCM is going, over the last results of each loop.
type VDCMReport struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// ErrorRate is errors/runs over every loop's window, 0 to 1.
	ErrorRate    float64              `json:"errorRate"`
	Runs         int                  `json:"runs"`
	BreakerOpen  bool                 `json:"breakerOpen"`
	LastError    string               `json:"lastError,omitempty"`
	LastActivity *time.Time           `json:"lastActivity"`
	Polls        map[string]PollStats `json:"polls"`
}

// pollLoops are the loops shown as the poll latency of a vDCM: the REST
// liveness probe and the two metrics scrapes.
var pollLoops = []string{"liveness", "svc_metrics", "host_metrics"}

func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	i := int(float64(len(sorted)-1)*p + 0.5)
	return sorted[i]
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func statsOf(rg *ring) PollStats {
	w := rg.window()
	ps := PollStats{Runs: len(w), LastMs: ms(rg.last.dur), LastOK: rg.last.ok, LastError: rg.lastE}
	if !rg.last.ok {
		ps.LastError = rg.lastE
	} else {
		ps.LastError = ""
	}
	durs := make([]time.Duration, 0, len(w))
	var sum time.Duration
	for _, s := range w {
		if !s.ok {
			ps.Errors++
		}
		durs = append(durs, s.dur)
		sum += s.dur
	}
	if len(w) > 0 {
		ps.AvgMs = ms(sum / time.Duration(len(w)))
		slices.Sort(durs)
		ps.P95Ms = ms(percentile(durs, 0.95))
	}
	return ps
}

// Snapshot is a consistent copy of everything the Recorder holds.
type Snapshot struct {
	Loops []LoopReport
	VDCMs []VDCMReport
}

// Snapshot evaluates every loop against the clock. Staleness is decided here,
// from the clock the Recorder was built with, so tests can drive it.
func (r *Recorder) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clock.Now()
	var active map[string]bool
	if r.active != nil {
		active = map[string]bool{}
		for _, id := range r.active() {
			active[id] = true
		}
		for id := range r.targets {
			if !active[id] {
				delete(r.targets, id)
			}
		}
	}

	snap := Snapshot{Loops: []LoopReport{}, VDCMs: []VDCMReport{}} // never null in JSON
	for _, l := range r.loops {
		rep := LoopReport{
			Name: l.spec.Name, Kind: l.spec.Kind, Critical: l.spec.Critical,
			IntervalSeconds: l.spec.Interval.Seconds(), StaleAfter: l.spec.StaleAfter().Seconds(),
			LastDurationMs: ms(l.lastDuration), Runs: l.runs, Errors: l.errs, LastError: l.lastError,
		}
		since := l.registeredAt
		if !l.lastRun.IsZero() {
			t := l.lastRun
			rep.LastRunAt, since = &t, l.lastRun
		}
		if !l.lastSuccess.IsZero() {
			t := l.lastSuccess
			rep.LastSuccessAt = &t
		}
		if !l.lastErrorAt.IsZero() {
			t := l.lastErrorAt
			rep.LastErrorAt = &t
		}
		rep.LagSeconds = now.Sub(since).Seconds()
		if l.spec.Kind == KindCollector {
			for _, m := range r.targets {
				if rg := m[l.spec.Name]; rg != nil {
					rep.Targets++
					if !rg.last.ok {
						rep.FailingNow++
					}
				}
			}
		}
		rep.Status = r.statusOf(l, rep, now, active)
		snap.Loops = append(snap.Loops, rep)
	}
	sort.Slice(snap.Loops, func(i, j int) bool {
		a, b := snap.Loops[i], snap.Loops[j]
		if a.Kind != b.Kind {
			return a.Kind > b.Kind // collector before engine
		}
		return a.Name < b.Name
	})

	for id, m := range r.targets {
		v := VDCMReport{ID: id, Polls: map[string]PollStats{}}
		var runs, errs int
		var latest time.Time
		for name, rg := range m {
			ps := statsOf(rg)
			runs += ps.Runs
			errs += ps.Errors
			v.BreakerOpen = v.BreakerOpen || rg.brk
			if rg.last.at.After(latest) {
				latest = rg.last.at
			}
			if !rg.last.ok && v.LastError == "" {
				v.LastError = rg.lastE
			}
			if slices.Contains(pollLoops, name) {
				v.Polls[name] = ps
			}
		}
		v.Runs = runs
		if runs > 0 {
			v.ErrorRate = float64(errs) / float64(runs)
		}
		if !latest.IsZero() {
			v.LastActivity = &latest
		}
		snap.VDCMs = append(snap.VDCMs, v)
	}
	sort.Slice(snap.VDCMs, func(i, j int) bool {
		a, b := snap.VDCMs[i], snap.VDCMs[j]
		if a.ErrorRate != b.ErrorRate {
			return a.ErrorRate > b.ErrorRate
		}
		return a.ID < b.ID
	})
	return snap
}

func (r *Recorder) statusOf(l *loopState, rep LoopReport, now time.Time, active map[string]bool) string {
	if l.spec.Interval <= 0 {
		return LoopOK // an interval is unknown: staleness cannot be judged
	}
	if l.spec.Kind == KindCollector && active != nil && len(active) == 0 {
		return LoopIdle // no device is supervised, so nothing is expected to run
	}
	if rep.LagSeconds > l.spec.StaleAfter().Seconds() {
		return LoopStale
	}
	if l.lastRun.IsZero() {
		return LoopIdle // registered, first run not yet due
	}
	if l.spec.Kind == KindCollector {
		if rep.FailingNow > 0 {
			return LoopDegraded
		}
		return LoopOK
	}
	if l.lastError != "" {
		return LoopFailing
	}
	return LoopOK
}

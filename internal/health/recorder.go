package health

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"sync"
	"time"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

// Write limits.
const (
	// hostWriteEvery is how often the host summary is written when nothing
	// that matters changed (an interface or bond state, a process set, the
	// boot time, the sync flag). At 200 vDCMs that is about 3 writes a second.
	hostWriteEvery = time.Minute
	// dbTimeout bounds the database work of one call; the scrape sink cannot
	// report failure, so a slow database costs a log line, not a stuck loop.
	dbTimeout = 5 * time.Second
	// restartMemory is how many hours of restarts the alarm keeps in memory.
	restartMemory = time.Hour
	// forgetStopped is how long a stopped process stays in the table.
	forgetStopped = 24 * time.Hour
	// skewMemory is how long a clock skew measurement is used (it is renewed
	// with the five-minute full snapshot).
	skewMemory = 30 * time.Minute
	// entityTTL is how long the packager entity map of a vDCM is reused.
	entityTTL = time.Minute
)

// Recorder builds the host and application health of every vDCM from what the
// collector loops see, keeps it in memory for the alarm evaluation, and stores
// it for the API. It implements scrape.Sink for the host samples and the
// observations (packager flags, clock skew); wire it into the scrape sink next
// to the time-series writer. Methods are safe for concurrent use.
type Recorder struct {
	Store *Store // nil keeps the state in memory only (tests)
	Clock clock.Clock
	Log   *slog.Logger

	mu     sync.Mutex
	states map[string]*vdcmState
}

var _ scrape.Sink = (*Recorder)(nil)

type vdcmState struct {
	mu sync.Mutex

	loaded   bool
	tracker  *Tracker
	counters *Counters
	snap     *Snapshot
	events   []Event // everything the tracker reported since start-up (kept for alarms)
	restarts map[string][]time.Time

	skew   *time.Duration
	skewAt time.Time

	app   *AppView
	slow  *SlowView
	slowT time.Time // when the slow facts were last read, from memory or the database

	lastWrite time.Time
	lastShape string
	trackerJS string // tracker memory as last written

	entities   map[string]string
	entitiesAt time.Time
}

func (r *Recorder) clock() clock.Clock {
	if r.Clock != nil {
		return r.Clock
	}
	return clock.Real{}
}

func (r *Recorder) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

func (r *Recorder) state(id string) *vdcmState {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.states == nil {
		r.states = map[string]*vdcmState{}
	}
	st := r.states[id]
	if st == nil {
		st = &vdcmState{tracker: NewTracker(), restarts: map[string][]time.Time{}}
		r.states[id] = st
	}
	return st
}

// Reset forgets the in-memory state of a vDCM whose loops restart. The stored
// tracker memory is kept: the restart detection must survive it.
func (r *Recorder) Reset(vdcmID string) {
	r.mu.Lock()
	delete(r.states, vdcmID)
	r.mu.Unlock()
}

// load reads what the database knows, once per vDCM and process: the tracker
// memory, the recent restarts, the slow-facts age. The caller holds st.mu.
func (r *Recorder) load(ctx context.Context, id string, st *vdcmState) {
	if st.loaded || r.Store == nil {
		st.loaded = true
		return
	}
	st.loaded = true
	if raw, err := r.Store.LoadTracker(ctx, id); err != nil {
		r.log().Warn("loading the process tracker", "vdcm", id, "error", err.Error())
	} else {
		st.tracker = LoadTracker(raw)
		st.trackerJS = string(raw)
	}
	now := r.clock().Now()
	if evs, err := r.Store.RecentKind(ctx, id, EventProcessRestart, 200); err != nil {
		r.log().Warn("loading recent restarts", "vdcm", id, "error", err.Error())
	} else {
		for _, e := range evs {
			if now.Sub(e.At) <= restartMemory {
				st.restarts[e.Subject] = append(st.restarts[e.Subject], e.At)
			}
		}
	}
	if stored, err := r.Store.Load(ctx, id); err == nil {
		if stored.Slow != nil && stored.SlowAt != nil {
			st.slow, st.slowT = stored.Slow, *stored.SlowAt
		}
		if stored.App != nil {
			st.app = stored.App
		}
	}
}

// Samples implements scrape.Sink: it takes the host samples.
func (r *Recorder) Samples(vdcmID string, samples []scrape.Sample) {
	if len(samples) == 0 || samples[0].Labels[scrape.LabelSource] != string(scrape.SourceHost) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()
	st := r.state(vdcmID)
	st.mu.Lock()
	defer st.mu.Unlock()
	r.load(ctx, vdcmID, st)
	now := r.clock().Now()
	r.applyHost(ctx, vdcmID, st, samples, now)
}

// applyHost updates a vDCM from one host scrape. The caller holds st.mu.
func (r *Recorder) applyHost(ctx context.Context, id string, st *vdcmState, samples []scrape.Sample, now time.Time) {
	snap, counters, ok := BuildHost(samples, now, st.counters)
	if !ok {
		return
	}
	st.counters = counters

	var boot time.Time
	if snap.Host.BootTime != nil {
		boot = *snap.Host.BootTime
	}
	obs := make([]ProcObs, 0, len(snap.Processes.Processes))
	for _, p := range snap.Processes.Processes {
		obs = append(obs, ProcObs{Name: p.Name, Count: p.Count, CPU: p.CPUSeconds})
	}
	events := st.tracker.Observe(now, boot, obs)
	st.tracker.Forget(now, forgetStopped)
	snap.Processes.Processes = st.tracker.Rows(snap.Processes.Processes)

	for _, e := range events {
		if e.Kind == EventProcessRestart {
			st.restarts[e.Subject] = append(st.restarts[e.Subject], e.At)
		}
		r.log().Info("host event", "vdcm", id, "kind", e.Kind, "process", e.Subject, "detail", e.Detail)
	}
	for name, ts := range st.restarts { // forget what the alarms no longer need
		keep := ts[:0]
		for _, t := range ts {
			if now.Sub(t) <= restartMemory {
				keep = append(keep, t)
			}
		}
		if len(keep) == 0 {
			delete(st.restarts, name)
		} else {
			st.restarts[name] = keep
		}
	}
	st.snap = &snap

	if r.Store == nil {
		return
	}
	if len(events) > 0 {
		if err := r.Store.InsertEvents(ctx, id, events); err != nil {
			r.log().Warn("storing host events", "vdcm", id, "error", err.Error())
		}
	}
	shape := shapeOf(&snap)
	tj, _ := json.Marshal(st.tracker)
	// Events change the process rows (since when, stopped), so they are
	// written with the summary, not later.
	if len(events) == 0 && shape == st.lastShape && now.Sub(st.lastWrite) < hostWriteEvery {
		return
	}
	if err := r.Store.SaveHost(ctx, id, &snap, tj, now); err != nil {
		r.log().Warn("storing the host summary", "vdcm", id, "error", err.Error())
		return
	}
	st.lastShape, st.lastWrite, st.trackerJS = shape, now, string(tj)
}

// shapeOf is the part of a snapshot whose change is written at once: states,
// not measurements.
func shapeOf(s *Snapshot) string {
	type shape struct {
		Boot   *time.Time
		Synced *bool
		Ifaces []string
		Bonds  []int
		Procs  []string
	}
	var sh shape
	sh.Boot, sh.Synced = s.Host.BootTime, s.Host.TimeSync.Synced
	for _, i := range s.Interfaces.Interfaces {
		sh.Ifaces = append(sh.Ifaces, i.Name+"="+i.State+"/"+i.Bond)
	}
	for _, b := range s.Interfaces.Bonds {
		sh.Bonds = append(sh.Bonds, b.Active, b.Configured)
	}
	for _, p := range s.Processes.Processes {
		run := "0"
		if p.Running {
			run = "1"
		}
		sh.Procs = append(sh.Procs, p.Name+"="+run)
	}
	b, _ := json.Marshal(sh)
	return string(b)
}

// Observations implements scrape.Sink: it takes the clock skew and the
// packager flags out of the observations.
func (r *Recorder) Observations(vdcmID string, obs []scrape.Observation, _ bool) {
	var relevant bool
	for _, o := range obs {
		switch o.Fact.(type) {
		case scrape.HostTime, scrape.PackagerState:
			relevant = true
		}
	}
	if !relevant {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()
	st := r.state(vdcmID)
	st.mu.Lock()
	defer st.mu.Unlock()
	r.load(ctx, vdcmID, st)

	packagersChanged := false
	for _, o := range obs {
		switch f := o.Fact.(type) {
		case scrape.HostTime:
			if !f.NodeTime.IsZero() {
				skew := f.Skew
				st.skew, st.skewAt = &skew, o.ObservedAt
			}
		case scrape.PackagerState:
			if st.app == nil {
				st.app = &AppView{ObservedAt: o.ObservedAt}
			}
			name := f.GroupID
			if name == "" {
				name = f.ChannelID
			}
			packagersChanged = setPackager(st.app, name, f.Alarmed, o.Change == scrape.ChangeRemoved) || packagersChanged
		}
	}
	if packagersChanged {
		r.bindPackagers(ctx, vdcmID, st)
		r.saveApp(ctx, vdcmID, st, r.clock().Now())
	}
}

// setPackager records one packager flag; it reports whether anything changed.
func setPackager(a *AppView, name string, alarmed, removed bool) bool {
	for i, p := range a.Packagers {
		if p.Name != name {
			continue
		}
		if removed {
			a.Packagers = append(a.Packagers[:i], a.Packagers[i+1:]...)
			return true
		}
		if p.Alarmed == alarmed {
			return false
		}
		a.Packagers[i].Alarmed = alarmed
		return true
	}
	if removed {
		return false
	}
	a.Packagers = append(a.Packagers, PackagerAlarm{Name: name, Alarmed: alarmed})
	sort.Slice(a.Packagers, func(i, j int) bool { return a.Packagers[i].Name < a.Packagers[j].Name })
	return true
}

// bindPackagers ties packager flags to the packager entity of the same name.
// The caller holds st.mu.
func (r *Recorder) bindPackagers(ctx context.Context, id string, st *vdcmState) {
	if r.Store == nil || st.app == nil || len(st.app.Packagers) == 0 {
		return
	}
	now := r.clock().Now()
	if st.entities == nil || now.Sub(st.entitiesAt) > entityTTL {
		m, err := r.Store.PackagerEntities(ctx, id)
		if err != nil {
			r.log().Warn("loading packager entities", "vdcm", id, "error", err.Error())
			return
		}
		st.entities, st.entitiesAt = m, now
	}
	for i := range st.app.Packagers {
		if e, ok := st.entities[st.app.Packagers[i].Name]; ok {
			st.app.Packagers[i].EntityID = e
		}
	}
}

// saveApp stores the application view. The caller holds st.mu.
func (r *Recorder) saveApp(ctx context.Context, id string, st *vdcmState, now time.Time) {
	if r.Store == nil || st.app == nil {
		return
	}
	if err := r.Store.SaveApp(ctx, id, st.app, now); err != nil {
		r.log().Warn("storing the application status", "vdcm", id, "error", err.Error())
	}
}

// SetStatus records the result of the device status poll (Node/Status and the
// application status). A nil node or app part means that call failed.
func (r *Recorder) SetStatus(ctx context.Context, id string, v AppView) {
	st := r.state(id)
	st.mu.Lock()
	defer st.mu.Unlock()
	r.load(ctx, id, st)
	if st.app != nil { // keep what other loops contributed
		v.Packagers = st.app.Packagers
		v.Processing, v.ProcessingPolled = st.app.Processing, st.app.ProcessingPolled
	}
	st.app = &v
	r.bindPackagers(ctx, id, st)
	r.saveApp(ctx, id, st, v.ObservedAt)
}

// SetProcessing records the status of the processing services and packagers.
func (r *Recorder) SetProcessing(ctx context.Context, id string, items []ProcessingStatus, at time.Time) {
	st := r.state(id)
	st.mu.Lock()
	defer st.mu.Unlock()
	r.load(ctx, id, st)
	if st.app == nil {
		st.app = &AppView{ObservedAt: at}
	}
	st.app.Processing, st.app.ProcessingPolled = items, &at
	r.saveApp(ctx, id, st, st.app.ObservedAt)
}

// SetSlow records the licence and time-sync facts.
func (r *Recorder) SetSlow(ctx context.Context, id string, v SlowView) {
	st := r.state(id)
	st.mu.Lock()
	defer st.mu.Unlock()
	r.load(ctx, id, st)
	st.slow, st.slowT = &v, v.ObservedAt
	if r.Store != nil {
		if err := r.Store.SaveSlow(ctx, id, &v, v.ObservedAt); err != nil {
			r.log().Warn("storing the licence facts", "vdcm", id, "error", err.Error())
		}
	}
}

// SlowDue reports whether the slow facts of a vDCM are older than every.
func (r *Recorder) SlowDue(ctx context.Context, id string, every time.Duration) bool {
	st := r.state(id)
	st.mu.Lock()
	defer st.mu.Unlock()
	r.load(ctx, id, st)
	return st.slow == nil || r.clock().Now().Sub(st.slowT) >= every
}

// Input returns the state the alarm conditions are evaluated from.
func (r *Recorder) Input(ctx context.Context, id string) Input {
	st := r.state(id)
	st.mu.Lock()
	defer st.mu.Unlock()
	r.load(ctx, id, st)
	in := Input{Now: r.clock().Now(), Snapshot: st.snap, App: st.app, Slow: st.slow, Skew: st.skew}
	if st.skew != nil && in.Now.Sub(st.skewAt) > skewMemory {
		in.Skew = nil // too old to say anything about the clock now
	}
	in.Restarts = make(map[string][]time.Time, len(st.restarts))
	for k, v := range st.restarts {
		in.Restarts[k] = append([]time.Time(nil), v...)
	}
	return in
}

// Prune deletes the expired events of a vDCM; call it now and then.
func (r *Recorder) Prune(ctx context.Context, id string) {
	if r.Store == nil {
		return
	}
	if n, err := r.Store.Prune(ctx, id, r.clock().Now()); err != nil {
		r.log().Warn("pruning host events", "vdcm", id, "error", err.Error())
	} else if n > 0 {
		r.log().Info("pruned host events", "vdcm", id, "deleted", n)
	}
}

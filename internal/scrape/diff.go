package scrape

import (
	"sort"
	"sync"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// DefaultFullEvery is the interval of the full-snapshot safety net
// (docs/ARCHITECTURE.md §5.2).
const DefaultFullEvery = 5 * time.Minute

// Change says how a fact differs from the previous scrape.
type Change string

const (
	ChangeAdded     Change = "added"     // not present in the previous scrape
	ChangeChanged   Change = "changed"   // present before with a different State
	ChangeRemoved   Change = "removed"   // present before, absent now; Fact is the last known value
	ChangeUnchanged Change = "unchanged" // only in full snapshots
)

// Observation is a fact together with how it changed.
type Observation struct {
	Change Change
	Source Source
	// ObservedAt is the monitor-clock time of the scrape that produced it.
	ObservedAt time.Time
	// DeviceTime is the device's own timestamp when the fact has one (alarm
	// history entries, the device clock); zero otherwise.
	DeviceTime time.Time
	Fact       Fact
}

// Kind and Key forward to the fact.
func (o Observation) Kind() Kind  { return o.Fact.Kind() }
func (o Observation) Key() string { return o.Fact.Key() }

// Differ keeps the previous fact set of every (vDCM, source) pair and turns
// each new scrape into changes. It is safe for concurrent use; the service
// and host loops of one vDCM may call it at the same time.
//
// A call returns full=true for the first scrape of a pair and then once every
// FullEvery. A full result lists every current fact (unchanged ones with
// ChangeUnchanged) plus the removals, so a consumer can rebuild its view from
// that call alone. Other calls list only added, changed and removed facts.
// Events (see Kind.IsEvent) are reported when they appear, never as removed.
type Differ struct {
	clock     clock.Clock
	fullEvery time.Duration

	mu     sync.Mutex
	states map[stateKey]*pairState
}

type stateKey struct {
	vdcm   string
	source Source
}

type entry struct {
	fact  Fact
	state string
}

type pairState struct {
	facts    map[string]entry
	lastFull time.Time
	started  bool
}

// NewDiffer returns a Differ. A fullEvery of zero or less selects
// DefaultFullEvery; a nil clock selects clock.Real.
func NewDiffer(clk clock.Clock, fullEvery time.Duration) *Differ {
	if clk == nil {
		clk = clock.Real{}
	}
	if fullEvery <= 0 {
		fullEvery = DefaultFullEvery
	}
	return &Differ{clock: clk, fullEvery: fullEvery, states: make(map[stateKey]*pairState)}
}

// Diff compares facts with the previous call for the same vDCM and source,
// remembers them and returns the observations to publish. Facts with the same
// identity within one call collapse to the last one. Observations are sorted
// by kind, key.
func (d *Differ) Diff(vdcmID string, src Source, facts []Fact) (obs []Observation, full bool) {
	cur := indexFacts(facts)
	now := d.clock.Now()

	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.pair(stateKey{vdcmID, src})
	full = !st.started || now.Sub(st.lastFull) >= d.fullEvery

	for id, e := range cur {
		prev, seen := st.facts[id]
		switch {
		case !seen:
			obs = append(obs, newObservation(ChangeAdded, src, now, e.fact))
		case prev.state != e.state:
			obs = append(obs, newObservation(ChangeChanged, src, now, e.fact))
		case full:
			obs = append(obs, newObservation(ChangeUnchanged, src, now, e.fact))
		}
	}
	for id, prev := range st.facts {
		if _, still := cur[id]; !still && !prev.fact.Kind().IsEvent() {
			obs = append(obs, newObservation(ChangeRemoved, src, now, prev.fact))
		}
	}
	sortObservations(obs)

	st.facts, st.started = cur, true
	if full {
		st.lastFull = now
	}
	return obs, full
}

// Forget drops the remembered state of a vDCM (after it is deleted or its
// address changes), so that its next scrape is a full one.
func (d *Differ) Forget(vdcmID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k := range d.states {
		if k.vdcm == vdcmID {
			delete(d.states, k)
		}
	}
}

func (d *Differ) pair(k stateKey) *pairState {
	st := d.states[k]
	if st == nil {
		st = &pairState{}
		d.states[k] = st
	}
	return st
}

func indexFacts(facts []Fact) map[string]entry {
	cur := make(map[string]entry, len(facts))
	for _, f := range facts {
		cur[string(f.Kind())+"\x00"+f.Key()] = entry{fact: f, state: f.State()}
	}
	return cur
}

func newObservation(c Change, src Source, at time.Time, f Fact) Observation {
	o := Observation{Change: c, Source: src, ObservedAt: at, Fact: f}
	if dt, ok := f.(interface{ DeviceTime() time.Time }); ok {
		o.DeviceTime = dt.DeviceTime()
	}
	return o
}

func sortObservations(obs []Observation) {
	sort.Slice(obs, func(i, j int) bool {
		if ki, kj := obs[i].Kind(), obs[j].Kind(); ki != kj {
			return ki < kj
		}
		return obs[i].Key() < obs[j].Key()
	})
}

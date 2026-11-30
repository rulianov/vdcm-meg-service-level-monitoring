package monitor

import (
	"sync"
	"time"

	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/scrape"
)

// Observed holds, in memory, what the loops have seen of each vDCM and what
// the monitor raises its own alarms from: the application state of /State,
// when each metrics endpoint last answered, and whether the last discovery was
// complete. Reachability is not kept here; the collector supervisor owns it.
// Methods are safe for concurrent use and are no-ops on a nil *Observed.
type Observed struct {
	clock clock.Clock

	mu      sync.Mutex
	targets map[string]*observedTarget
}

type observedTarget struct {
	started  time.Time
	appKnown bool   // /State has answered or failed at least once since start-up
	appState string // "Ready", "NotReady", ...; "" when the last probe failed
	scrapes  map[scrape.Source]scrapeState
	// discovery is nil until a discovery has finished since start-up.
	discovery *discoveryState
}

type scrapeState struct {
	lastOK  time.Time
	lastErr string
}

type discoveryState struct {
	partial  bool
	warnings []string
}

// NewObserved returns an empty Observed.
func NewObserved(clk clock.Clock) *Observed {
	if clk == nil {
		clk = clock.Real{}
	}
	return &Observed{clock: clk, targets: map[string]*observedTarget{}}
}

func (o *Observed) target(id string) *observedTarget {
	t := o.targets[id]
	if t == nil {
		t = &observedTarget{started: o.clock.Now(), scrapes: map[scrape.Source]scrapeState{}}
		o.targets[id] = t
	}
	return t
}

// Start records that the loops of a vDCM have just been (re)started: the
// freshness of its metrics endpoints counts from now.
func (o *Observed) Start(id string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	t := o.target(id)
	t.started = o.clock.Now()
	t.scrapes = map[scrape.Source]scrapeState{}
}

// AppState records the result of a /State probe; an empty state is a failed
// probe.
func (o *Observed) AppState(id, state string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	t := o.target(id)
	t.appKnown, t.appState = true, state
}

// ScrapeResult records the outcome of one scrape of an endpoint.
func (o *Observed) ScrapeResult(id string, src scrape.Source, err error) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	t := o.target(id)
	st := t.scrapes[src]
	if err == nil {
		st.lastOK, st.lastErr = o.clock.Now(), ""
	} else {
		st.lastErr = err.Error()
	}
	t.scrapes[src] = st
}

// Discovery records the result of a finished discovery.
func (o *Observed) Discovery(id string, res discovery.Result) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.target(id).discovery = &discoveryState{partial: res.Degraded, warnings: append([]string(nil), res.Faults...)}
}

// view is a consistent copy of one vDCM's observations.
type view struct {
	started  time.Time
	appKnown bool
	appState string
	scrapes  map[scrape.Source]scrapeState
	// discoveryKnown is false until a discovery has finished since start-up.
	discoveryKnown   bool
	discoveryPartial bool
	warnings         []string
}

func (o *Observed) view(id string) view {
	if o == nil {
		return view{}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	t := o.target(id)
	v := view{started: t.started, appKnown: t.appKnown, appState: t.appState, scrapes: map[scrape.Source]scrapeState{}}
	for k, s := range t.scrapes {
		v.scrapes[k] = s
	}
	if t.discovery != nil {
		v.discoveryKnown, v.discoveryPartial, v.warnings = true, t.discovery.partial, t.discovery.warnings
	}
	return v
}

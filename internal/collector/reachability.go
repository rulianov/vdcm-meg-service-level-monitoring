package collector

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

// ErrRunTimeout wraps the error of a run that was cancelled because it
// exceeded Loop.Timeout.
var ErrRunTimeout = errors.New("collector: loop run timed out")

// ErrRunPanic wraps a panic recovered from Loop.Run.
var ErrRunPanic = errors.New("collector: loop run panicked")

// classify maps a run result to a reachability state. The second result is
// false when the result says nothing about reachability (an unrecognised
// error), in which case the previous state is kept.
//
// Typed adapter errors follow docs/API_SPEC.md §7.4: TLS and authentication
// failures and unreachability change the state; errors that prove the device
// answered (busy, not supported, decode, endpoint failure) count as up.
func classify(err error) (State, bool) {
	switch {
	case err == nil:
		return StateUp, true
	case errors.Is(err, vdcm.ErrTLS):
		return StateTLSError, true
	case errors.Is(err, vdcm.ErrAuth), errors.Is(err, vdcm.ErrForbidden):
		return StateAuthFailed, true
	case errors.Is(err, vdcm.ErrUnreachable), errors.Is(err, ErrRunTimeout):
		return StateDown, true
	case errors.Is(err, vdcm.ErrBusy), errors.Is(err, vdcm.ErrNotSupported),
		errors.Is(err, vdcm.ErrDecode), errors.Is(err, vdcm.ErrEndpointFailed):
		return StateUp, true
	default:
		return "", false
	}
}

// severity orders states when several loops share a class: the worst wins.
func severity(s State) int {
	switch s {
	case StateTLSError:
		return 3
	case StateAuthFailed:
		return 2
	case StateDown:
		return 1
	default:
		return 0
	}
}

// ClassStatus is the published reachability of one interface class.
type ClassStatus struct {
	State State
	Since time.Time
}

type classState struct {
	loops map[string]State
	state State
	since time.Time
}

// tracker holds reachability per target and class and publishes changes.
type tracker struct {
	clock clock.Clock
	sink  StateSink

	mu      sync.Mutex
	targets map[string]map[string]*classState
}

func newTracker(c clock.Clock, sink StateSink) *tracker {
	return &tracker{clock: c, sink: sink, targets: make(map[string]map[string]*classState)}
}

// record folds one loop result into the class state. Results of cancelled
// runners (ctx done) are dropped so that a stopped target cannot reappear.
func (t *tracker) record(ctx context.Context, targetID, class, loop string, err error, at time.Time) {
	st, ok := classify(err)
	if !ok {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	classes := t.targets[targetID]
	if classes == nil {
		classes = make(map[string]*classState)
		t.targets[targetID] = classes
	}
	cs := classes[class]
	if cs == nil {
		cs = &classState{loops: make(map[string]State), state: StateUnknown}
		classes[class] = cs
	}
	cs.loops[loop] = st
	worst := StateUp
	for _, s := range cs.loops {
		if severity(s) > severity(worst) {
			worst = s
		}
	}
	if worst == cs.state {
		return
	}
	cs.state, cs.since = worst, at
	if t.sink != nil {
		t.sink.ReachabilityChanged(targetID, class, worst, at)
	}
}

// retain drops per-loop entries of loops that no longer exist (after a
// restart with a different loop set) while keeping the published state.
func (t *tracker) retain(targetID string, loops map[string]bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, cs := range t.targets[targetID] {
		for name := range cs.loops {
			if !loops[name] {
				delete(cs.loops, name)
			}
		}
	}
}

// clear forgets a target entirely.
func (t *tracker) clear(targetID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.targets, targetID)
}

func (t *tracker) snapshot(targetID string) map[string]ClassStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]ClassStatus, len(t.targets[targetID]))
	for class, cs := range t.targets[targetID] {
		out[class] = ClassStatus{State: cs.state, Since: cs.since}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

package redundancy

import (
	"sort"
	"sync"
	"time"

	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/splice"
)

// What the engine remembers between cycles: why the carrying leg of a group changed (GroupState.Cause), for how long the
// device and the gauge have disagreed, and which groups changed their carrying leg this cycle. Memory is per process:
// after a restart every cause is "unknown" until the next change.

// Causes of a change of the carrying leg (GroupState.Cause). Informational only: a Revertive channel that returns to its
// main switches between two healthy legs, so "manual" can never be claimed.
const (
	CauseFailure = "failure" // the previous carrying leg had a loss alarm or loss gauge in the 60 s before the change
	CauseOther   = "other"   // the previous carrying leg was healthy
	CauseUnknown = "unknown" // no history
)

// CauseWindow is how far back a loss of the previous carrying leg counts as the cause of a change.
const CauseWindow = 60 * time.Second

type groupMemory struct {
	active        []int
	known         bool
	lostAt        map[int]time.Time // the last time each leg was seen lost (alarm, gauge or unreachable device)
	cause         string
	duringSplice  bool // the last change of the carrying leg happened during a splice; kept until the next change
	conflictSince time.Time
}

// memory is the state of the engine between cycles.
type memory struct {
	mu     sync.Mutex
	groups map[string]*groupMemory
}

// observe records this cycle's state of a group, sets st.Cause and returns whether the carrying leg changed since the
// last cycle (only when both the previous and the present carrying leg are known) and how long the conflict has lasted
// (0 when there is none).
func (m *memory) observe(now time.Time, st *redgroup.GroupState) (changed bool, conflictFor time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.groups == nil {
		m.groups = map[string]*groupMemory{}
	}
	prev := m.groups[st.GroupID]
	cur := &groupMemory{active: append([]int(nil), st.Active...), known: st.ActiveKnown, lostAt: map[int]time.Time{}, cause: CauseUnknown}
	for _, l := range st.Legs {
		if l.Health == redgroup.LegLost {
			cur.lostAt[l.Pos] = now
		}
	}
	if prev != nil {
		cur.cause = prev.cause
		cur.duringSplice = prev.duringSplice
		for pos, at := range prev.lostAt {
			if _, again := cur.lostAt[pos]; !again && now.Sub(at) <= CauseWindow {
				cur.lostAt[pos] = at // remember a loss for the window, so that a leg that recovers still explains the change
			}
		}
		cur.conflictSince = prev.conflictSince
		if prev.known && st.ActiveKnown && !sameInts(prev.active, st.Active) {
			changed = true
			cur.duringSplice = false
			cur.cause = CauseOther
			for _, pos := range prev.active {
				if at, lost := cur.lostAt[pos]; lost && now.Sub(at) <= CauseWindow {
					cur.cause = CauseFailure
				}
			}
		}
	}
	if st.Conflict {
		if cur.conflictSince.IsZero() {
			cur.conflictSince = now
		}
		conflictFor = now.Sub(cur.conflictSince)
	} else {
		cur.conflictSince = time.Time{}
	}
	st.Cause = cur.cause
	m.groups[st.GroupID] = cur
	return changed, conflictFor
}

// setDuringSplice records whether the change of the carrying leg that was just observed happened during a splice. The flag
// stays until the carrying leg changes again, so that the alarm raised a few cycles later (it is debounced) still has it.
func (m *memory) setDuringSplice(id string, v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if g := m.groups[id]; g != nil {
		g.duringSplice = v
	}
}

// spliceFlags are the groups whose last change of the carrying leg happened during a splice.
func (m *memory) spliceFlags() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]bool{}
	for id, g := range m.groups {
		if g.duringSplice {
			out[id] = true
		}
	}
	return out
}

// forgetExcept drops the memory of groups that are not in keep.
func (m *memory) forgetExcept(keep map[string]redgroup.GroupState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.groups {
		if _, ok := keep[id]; !ok {
			delete(m.groups, id)
		}
	}
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]int(nil), a...), append([]int(nil), b...)
	sort.Ints(x)
	sort.Ints(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// changedServices lists the services (by id, sorted) that hold a group whose carrying leg changed.
func changedServices(svcs []Service, changed map[string]bool) []string {
	var out []string
	for _, s := range svcs {
		if holdsChanged(s, changed) {
			out = append(out, s.ID)
		}
	}
	sort.Strings(out)
	return out
}

func holdsChanged(s Service, changed map[string]bool) bool {
	for _, st := range s.Graph.Stages {
		for _, h := range st.Hops {
			for _, g := range h.Groups {
				if changed[g.ID] {
					return true
				}
			}
		}
	}
	return false
}

// duringSplice returns the groups of changed whose service has a splice channel in insertion, or one that changed state
// within splice.RecentChange (docs/REDUNDANCY_DELTAS.md section 3); splice.DuringSplice decides. channels are the splice
// channels by service id (splice.LoadForServices).
func duringSplice(now time.Time, svcs []Service, changed map[string]bool, channels map[string][]redgroup.SpliceState) map[string]bool {
	out := map[string]bool{}
	if len(changed) == 0 || len(channels) == 0 {
		return out
	}
	for _, s := range svcs {
		if !splice.DuringSplice(channels[s.ID], now) {
			continue
		}
		for _, st := range s.Graph.Stages {
			for _, h := range st.Hops {
				for _, g := range h.Groups {
					if changed[g.ID] {
						out[g.ID] = true
					}
				}
			}
		}
	}
	return out
}

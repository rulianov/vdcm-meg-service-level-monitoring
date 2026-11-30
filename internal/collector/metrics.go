package collector

import (
	"sync"
	"time"
)

// Metrics receives the supervisor's self-metrics. Implementations must be
// safe for concurrent use and must not block.
type Metrics interface {
	// RunObserved records a finished run: its duration on the injected clock
	// and its error (nil on success).
	RunObserved(targetID, loop string, d time.Duration, err error)
	// RunSkipped records a tick skipped because the previous run was still
	// executing.
	RunSkipped(targetID, loop string)
	// BreakerChanged records a circuit breaker transition.
	BreakerChanged(targetID, loop string, state BreakerState)
}

// NopMetrics discards everything. It is the default.
type NopMetrics struct{}

func (NopMetrics) RunObserved(string, string, time.Duration, error) {}
func (NopMetrics) RunSkipped(string, string)                        {}
func (NopMetrics) BreakerChanged(string, string, BreakerState)      {}

// LoopKey identifies a loop of a target in MemoryMetrics.
type LoopKey struct{ Target, Loop string }

// LoopMetrics is the aggregate recorded by MemoryMetrics for one loop.
type LoopMetrics struct {
	Runs          int
	Errors        int
	Skipped       int
	TotalDuration time.Duration
	LastDuration  time.Duration
	Breaker       BreakerState
}

// MemoryMetrics is a simple in-memory Metrics implementation for tests and
// diagnostics.
type MemoryMetrics struct {
	mu sync.Mutex
	m  map[LoopKey]*LoopMetrics
}

// NewMemoryMetrics returns an empty MemoryMetrics.
func NewMemoryMetrics() *MemoryMetrics {
	return &MemoryMetrics{m: make(map[LoopKey]*LoopMetrics)}
}

func (m *MemoryMetrics) get(k LoopKey) *LoopMetrics {
	lm := m.m[k]
	if lm == nil {
		lm = &LoopMetrics{}
		m.m[k] = lm
	}
	return lm
}

// RunObserved implements Metrics.
func (m *MemoryMetrics) RunObserved(targetID, loop string, d time.Duration, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lm := m.get(LoopKey{targetID, loop})
	lm.Runs++
	lm.TotalDuration += d
	lm.LastDuration = d
	if err != nil {
		lm.Errors++
	}
}

// RunSkipped implements Metrics.
func (m *MemoryMetrics) RunSkipped(targetID, loop string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.get(LoopKey{targetID, loop}).Skipped++
}

// BreakerChanged implements Metrics.
func (m *MemoryMetrics) BreakerChanged(targetID, loop string, state BreakerState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.get(LoopKey{targetID, loop}).Breaker = state
}

// Loop returns a copy of the aggregate for one loop (zero if never seen).
func (m *MemoryMetrics) Loop(targetID, loop string) LoopMetrics {
	m.mu.Lock()
	defer m.mu.Unlock()
	if lm := m.m[LoopKey{targetID, loop}]; lm != nil {
		return *lm
	}
	return LoopMetrics{}
}

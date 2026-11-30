// Package collector supervises the per-vDCM polling loops of the monitor
// (docs/ARCHITECTURE.md §5.2, §10.1).
//
// A Supervisor watches a Registry of vDCMs and a Leaser that decides which of
// them this replica owns. For every owned, enabled vDCM it asks a LoopFactory
// for the named loops to run and drives each one independently: jittered
// start, fixed interval, per-run timeout, overlap guard, exponential back-off
// and a circuit breaker. Loop results also feed a per-interface reachability
// tracker whose changes are published through a StateSink.
//
// The package holds no database or HTTP code. Later tasks plug in alarm,
// scrape, redundancy and inventory loops by registering a LoopFactory; see
// README.md.
package collector

import (
	"context"
	"time"
)

// Interface classes for reachability tracking. A Loop declares the class it
// exercises through Loop.Class.
const (
	ClassREST        = "rest"
	ClassSvcMetrics  = "svc_metrics"
	ClassHostMetrics = "host_metrics"
)

// Target is a vDCM to supervise. It carries only what the supervisor needs;
// loop implementations look up credentials and clients by ID. Target must stay
// comparable: the supervisor restarts a target's loops when the value changes.
type Target struct {
	ID      string
	Name    string
	Enabled bool
	// Address is the management address; it is part of the identity of a
	// running target so that a changed address restarts its loops.
	Address string
	// MetricsSvcPort and MetricsHostPort are the ports of the service and
	// host metrics endpoints (0: the defaults, 9123 and 9103).
	MetricsSvcPort  int
	MetricsHostPort int
	// Revision lets the registry force a restart (for example after a
	// credential or TLS-mode edit) without changing any other field.
	Revision int64
}

// Registry lists the vDCMs to supervise.
type Registry interface {
	// List returns every registered target, enabled or not.
	List(ctx context.Context) ([]Target, error)
	// Changes signals that the registry content may have changed. A nil
	// channel means the registry never changes on its own. Signals may be
	// coalesced; the supervisor re-lists on every one.
	Changes() <-chan struct{}
}

// Loop is one named unit of periodic work for a single vDCM.
type Loop struct {
	// Name identifies the loop within its target (for example "liveness").
	Name string
	// Class is the interface class the loop exercises (ClassREST, ...). Empty
	// means the loop does not contribute to reachability.
	Class string
	// Interval is the period between run starts. Must be positive.
	Interval time.Duration
	// Timeout bounds a single run; the context passed to Run is cancelled when
	// it elapses. Zero means Interval. Run must honour its context.
	Timeout time.Duration
	// Run performs one cycle. Return errors from the adapter unchanged or
	// wrapped with %w so that reachability can be classified with errors.Is.
	Run func(ctx context.Context) error
}

// LoopFactory returns the loops to run for a target. It is called each time
// the target's loops are (re)started.
type LoopFactory func(t Target) []Loop

// State is the reachability of one interface class of one vDCM.
type State string

const (
	// StateUnknown means no run has completed yet; it is never published.
	StateUnknown    State = "unknown"
	StateUp         State = "up"
	StateDown       State = "down"
	StateAuthFailed State = "auth_failed"
	StateTLSError   State = "tls_error"
)

// StateSink receives reachability changes. It is called once per change, from
// the goroutine that observed it, while the tracker lock is held to keep
// per-target ordering: implementations must return quickly and must not call
// back into the Supervisor.
type StateSink interface {
	ReachabilityChanged(targetID, class string, state State, since time.Time)
}

// Leaser decides which targets this replica collects from.
type Leaser interface {
	// Owns reports whether this replica currently owns the target.
	Owns(ctx context.Context, targetID string) bool
	// Changes signals that ownership may have changed (nil: never).
	Changes() <-chan struct{}
}

// SingleReplica is the Leaser for a deployment with one collector: it owns
// everything and never changes. The zero value is ready to use.
type SingleReplica struct{}

// Owns always returns true.
func (SingleReplica) Owns(context.Context, string) bool { return true }

// Changes returns a nil channel, which never fires.
func (SingleReplica) Changes() <-chan struct{} { return nil }

// BreakerState is the circuit breaker state of a loop.
type BreakerState int

const (
	// BreakerClosed is normal operation.
	BreakerClosed BreakerState = iota
	// BreakerOpen means the loop failed repeatedly and only probes once per
	// back-off period until a run succeeds.
	BreakerOpen
)

func (b BreakerState) String() string {
	if b == BreakerOpen {
		return "open"
	}
	return "closed"
}

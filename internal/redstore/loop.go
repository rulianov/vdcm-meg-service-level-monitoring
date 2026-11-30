// Owner: WP2. The fast redundancy state loop (docs/REDUNDANCY_REBUILD.md A.5, docs/REDUNDANCY_DELTAS.md 6.3 WP2).
//
// One collector loop per enabled device, "redundancy_state". The collector ticks it every 5 s; the loop itself runs only
// when Every() has passed since its last run on that device (default 30 s), so a change of the setting takes effect
// within one tick. A run reads Client.Redundancy (four small REST calls), and writes only redundancy_leg.active/state
// and redundancy_group.observed_at through ApplyState. It never writes entity_edge and never creates or deletes a row.
//
// Fail safe: an unreachable device, a read error or a store error is logged and the cycle skipped (the loop returns nil,
// so the collector keeps its 5 s cadence and our own gating applies); the stored state stays as it was, and its
// observed_at ages, which the rules read as "says nothing about now".
package redstore

import (
	"context"
	"errors"
	"hash/fnv"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
)

// Timings of the loop.
const (
	// Tick is the collector interval of the loop; the real period is Every().
	Tick = 5 * time.Second
	// DefaultEvery is the period when Loops.Every is nil or returns a non-positive value.
	DefaultEvery = 30 * time.Second
	// RunTimeout bounds one run (four REST calls and one statement).
	RunTimeout = 20 * time.Second
	// TriggerEvery is the least time between two discoveries triggered for one device by a mismatch. When the same
	// mismatch is still there after a discovery, the gap doubles up to TriggerMax.
	TriggerEvery = 2 * time.Minute
	TriggerMax   = 30 * time.Minute
)

// Store is the database handle of the package.
type Store struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
}

func (s *Store) clock() clock.Clock {
	if s != nil && s.Clock != nil {
		return s.Clock
	}
	return clock.Real{}
}

// Reader is the part of the adapter client the loop uses. *vdcm.Client satisfies it.
type Reader interface {
	Redundancy(ctx context.Context) (vdcm.RedundancyState, error)
}

// Loops registers the fast redundancy state loop.
type Loops struct {
	Store *Store
	// Reader returns the reader of a registered vDCM. A nil Reader, or one that returns an error or a nil Reader, skips the device.
	Reader func(ctx context.Context, vdcmID string) (Reader, error)
	// Every is the period (appsettings RedundancyModel.FastEvery()); nil or a non-positive value means 30 s.
	Every func(ctx context.Context) time.Duration
	// Trigger starts a discovery of the device with delay 0 (discovery.Service.Trigger); nil means none.
	Trigger func(vdcmID string)
	// OnChange is called after a run stored a changed active flag or leg state of the device (the carrying leg moved):
	// the wiring starts the path engine so that the stored path follows within seconds, not at its next timer. nil means none.
	OnChange func(vdcmID string)
	Log      *slog.Logger

	mu  sync.Mutex
	dev map[string]*devState
	// apply and spread are seams for the tests; nil means ApplyState on Store.Pool and a hash of the device id.
	apply  func(ctx context.Context, vdcmID string, groups []vdcm.Group, complete bool, now time.Time) (StateResult, error)
	spread func(vdcmID string, every time.Duration) time.Duration
}

// devState is what the loop remembers about one device; it survives a restart of the device's loops.
type devState struct {
	next        time.Time // not before this instant
	failing     bool
	lastTrigger time.Time
	gap         time.Duration
	signature   string
}

func (l *Loops) log() *slog.Logger {
	if l.Log != nil {
		return l.Log
	}
	return slog.Default()
}

func (l *Loops) every(ctx context.Context) time.Duration {
	if l.Every != nil {
		if d := l.Every(ctx); d > 0 {
			return d
		}
	}
	return DefaultEvery
}

// Factory returns the loops of one vDCM: one loop "redundancy_state". It has no interface class: a device that does
// not answer must not change the reachability the liveness loop reports.
func (l *Loops) Factory() collector.LoopFactory {
	return func(t collector.Target) []collector.Loop {
		return []collector.Loop{{
			Name: "redundancy_state", Interval: Tick, Timeout: RunTimeout,
			Run: func(ctx context.Context) error {
				l.runOnce(ctx, t.ID)
				return nil
			},
		}}
	}
}

func (l *Loops) state(id string) *devState {
	if l.dev == nil {
		l.dev = map[string]*devState{}
	}
	s := l.dev[id]
	if s == nil {
		s = &devState{}
		l.dev[id] = s
	}
	return s
}

func (l *Loops) offset(id string, every time.Duration) time.Duration {
	if l.spread != nil {
		return l.spread(id, every)
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return time.Duration(uint64(h.Sum32()) % uint64(every))
}

// due says whether this tick runs the device, and books the next run. The first sight of a device is delayed by a
// hash of its id, so that 200 devices do not all start in the same tick.
func (l *Loops) due(ctx context.Context, id string, now time.Time) bool {
	every := l.every(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.state(id)
	if s.next.IsZero() {
		s.next = now.Add(l.offset(id, every))
	}
	if now.Before(s.next) {
		return false
	}
	s.next = now.Add(every)
	return true
}

func (l *Loops) runOnce(ctx context.Context, id string) {
	clk := l.Store.clock()
	if !l.due(ctx, id, clk.Now()) {
		return
	}
	_, _ = l.read(ctx, id)
}

// RunNow reads the redundancy state of the device and stores it now, whatever the period says. A caller that has just
// changed the device (a redundancy action, internal/actions) uses it so that the stored legs, and with them the path
// and the actions of the service, follow the switch at once instead of at the next run (up to Every() later). It
// reports whether a stored flag changed, and an error when the device could not be read or the state not stored. The
// regular schedule is not moved.
func (l *Loops) RunNow(ctx context.Context, id string) (changed bool, err error) {
	return l.read(ctx, id)
}

// read is one run: the four REST calls and the write. The failures are logged and returned; the stored state stays.
func (l *Loops) read(ctx context.Context, id string) (bool, error) {
	if l.Reader == nil {
		return false, nil
	}
	r, err := l.Reader(ctx, id)
	if err != nil || r == nil {
		if err == nil {
			err = errors.New("no reader")
		}
		l.failed(id, "no reader", err)
		return false, err
	}
	st, err := r.Redundancy(ctx)
	if err != nil {
		l.failed(id, "read redundancy state", err)
		return false, err
	}
	if len(st.Groups) == 0 {
		l.recovered(id)
		return false, nil // nothing to write; a group the device no longer reports is deleted by the next discovery
	}
	now := l.Store.clock().Now() // the flags are as of the answer
	res, err := l.applyState(ctx, id, st.Groups, st.GroupsComplete, now)
	if err != nil {
		l.failed(id, "store redundancy state", err)
		return false, err
	}
	l.recovered(id)
	l.mismatch(id, res.Mismatched, now)
	if res.Changed > 0 && l.OnChange != nil {
		l.OnChange(id)
	}
	return res.Changed > 0, nil
}

func (l *Loops) applyState(ctx context.Context, id string, groups []vdcm.Group, complete bool, now time.Time) (StateResult, error) {
	if l.apply != nil {
		return l.apply(ctx, id, groups, complete, now)
	}
	return ApplyState(ctx, l.Store.Pool, id, groups, complete, now)
}

func (l *Loops) failed(id, what string, err error) {
	l.mu.Lock()
	s := l.state(id)
	first := !s.failing
	s.failing = true
	l.mu.Unlock()
	lg := l.log().With("loop", "redundancy_state", "vdcm", id)
	if first {
		lg.Warn("redundancy state skipped, stored state kept", "step", what, "err", err)
	} else {
		lg.Debug("redundancy state skipped", "step", what, "err", err)
	}
}

func (l *Loops) recovered(id string) {
	l.mu.Lock()
	s := l.state(id)
	was := s.failing
	s.failing = false
	l.mu.Unlock()
	if was {
		l.log().Info("redundancy state read again", "loop", "redundancy_state", "vdcm", id)
	}
}

// mismatch asks for a discovery when the device's groups differ from the stored ones, at most once per TriggerEvery per
// device; a difference that a discovery did not remove backs off (the gap doubles up to TriggerMax) so that a lasting
// difference between the two builders can never turn into a discovery every two minutes.
func (l *Loops) mismatch(id string, ids []string, now time.Time) {
	l.mu.Lock()
	s := l.state(id)
	if len(ids) == 0 {
		s.gap, s.signature = 0, ""
		l.mu.Unlock()
		return
	}
	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)
	sig := strings.Join(sorted, ",")
	gap := s.gap
	if gap == 0 {
		gap = TriggerEvery
	}
	if !s.lastTrigger.IsZero() && now.Sub(s.lastTrigger) < gap {
		l.mu.Unlock()
		return
	}
	if sig == s.signature {
		gap *= 2
		if gap > TriggerMax {
			gap = TriggerMax
		}
	} else {
		gap = TriggerEvery
	}
	s.gap, s.signature, s.lastTrigger = gap, sig, now
	trig := l.Trigger
	l.mu.Unlock()
	l.log().Info("redundancy groups differ from the stored ones, discovery requested",
		"loop", "redundancy_state", "vdcm", id, "groups", sorted, "nextAfter", gap.String())
	if trig != nil {
		trig(id)
	}
}

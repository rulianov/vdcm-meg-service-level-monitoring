package alarm

import "time"

// Alarm states (docs/ARCHITECTURE.md §8.3).
const (
	StateSoaking  = "soaking"  // raised on the device, held back until the raise soak has passed
	StateOpen     = "open"     // counts for health, incidents and notifications
	StateFlapping = "flapping" // toggling: one alarm, kept until it has been stable for the hold-down
	StateClearing = "clearing" // cleared on the device, held until the clear soak has passed
	StateCleared  = "cleared"
)

// IsActive reports whether alarms in the state count for service health, open
// counts and incidents: everything except soaking and cleared.
func IsActive(state string) bool {
	return state == StateOpen || state == StateFlapping || state == StateClearing
}

// ObservationLag is added to a raise soak that is longer than zero. The
// monitor learns of a clear up to one history poll (5 s) after it happened; an
// alarm that lasted 2 s must not be promoted just because its clear is still
// on the way.
const ObservationLag = 6 * time.Second

// Params are the timing parameters of one alarm (alarm_class_policy and
// alarm_policy). The zero value is not useful; see DefaultParams.
type Params struct {
	RaiseSoak time.Duration // 0: the alarm is open at once
	ClearSoak time.Duration // how long a cleared alarm is held before it is cleared
	// FlapCount raw transitions within FlapWindow make the alarm flapping; it
	// leaves that state after FlapHold without a transition.
	FlapCount  int
	FlapWindow time.Duration
	FlapHold   time.Duration
}

// Life is the state of one alarm occurrence. It is a plain value: the
// functions below change it and return the events to record, and the callers
// (ingestion, the lifecycle tick) store it. Nothing here reads a clock; every
// time is passed in, which is what makes the timing testable.
type Life struct {
	State string
	// Cond is the raw condition: true while the vDCM reports the alarm.
	Cond bool
	// CondSince is the time of the last raw transition (the clear time while
	// Cond is false).
	CondSince time.Time
	// StateSince is when State was entered, on the monitor's clock.
	StateSince time.Time
	// Times are the raw transitions inside the flap window, oldest first.
	Times     []time.Time
	FlapCount int
	// ClearedAt is set once the state is cleared.
	ClearedAt  time.Time
	Suppressed bool
}

// Effect is an event to record for an alarm (alarm_event).
type Effect struct {
	Kind    string
	At      time.Time
	Payload map[string]any
}

func (p Params) soak() time.Duration {
	if p.RaiseSoak <= 0 {
		return 0
	}
	return p.RaiseSoak + ObservationLag
}

// prune keeps the transitions that are inside the window ending at t.
func prune(times []time.Time, t time.Time, window time.Duration) []time.Time {
	var out []time.Time
	for _, x := range times {
		if t.Sub(x) <= window {
			out = append(out, x)
		}
	}
	return out
}

func (l *Life) record(at time.Time, p Params) {
	l.Times = append(prune(l.Times, at, p.FlapWindow), at)
	l.CondSince = at
}

func (l *Life) flapping(p Params) bool { return len(l.Times) >= p.FlapCount }

// NewLife starts the life of an alarm that was first seen at the given time.
// prior are the raw transitions of the occurrence of the same identity that
// cleared last (they carry the flap history across occurrences). The first
// observation is itself a transition.
func NewLife(at time.Time, p Params, prior []time.Time) (Life, []Effect) {
	l := Life{Cond: true, StateSince: at}
	l.Times = prune(prior, at, p.FlapWindow)
	l.record(at, p)
	switch {
	case l.flapping(p):
		l.State, l.FlapCount = StateFlapping, len(l.Times)
		return l, []Effect{{Kind: "flap_start", At: at, Payload: map[string]any{"transitions": l.FlapCount}}}
	case p.RaiseSoak <= 0:
		l.State = StateOpen
		return l, []Effect{{Kind: "raised", At: at}}
	}
	l.State = StateSoaking
	return l, []Effect{{Kind: "soaking", At: at, Payload: map[string]any{"soakSeconds": int(p.RaiseSoak / time.Second)}}}
}

// On applies a raw raise of an alarm whose condition was off (clearing, or
// flapping between two raises). It does nothing when the condition is on.
func (l *Life) On(at time.Time, p Params) []Effect {
	if l.Cond || l.State == StateCleared {
		return nil
	}
	l.Cond = true
	l.record(at, p)
	switch l.State {
	case StateFlapping:
		l.FlapCount++
		return nil
	case StateClearing:
		if l.flapping(p) {
			l.enterFlapping(at)
			return []Effect{{Kind: "flap_start", At: at, Payload: map[string]any{"transitions": l.FlapCount}}}
		}
		// Came back inside the hold: the same alarm, as if nothing happened.
		l.State, l.StateSince = StateOpen, at
		return []Effect{{Kind: "flap", At: at, Payload: map[string]any{"to": "on", "transitions": len(l.Times)}}}
	}
	return nil
}

func (l *Life) enterFlapping(at time.Time) {
	l.State, l.StateSince = StateFlapping, at
	l.FlapCount = len(l.Times)
}

// Off applies a raw clear. A clear inside the raise soak is a blip: the alarm
// never became open and ends as a suppressed occurrence.
func (l *Life) Off(at time.Time, p Params) []Effect {
	if !l.Cond || l.State == StateCleared {
		return nil
	}
	var fx []Effect
	if l.State == StateSoaking && at.Sub(l.CondSince) >= p.soak() {
		// The soak had run out before this clear was seen: it was open.
		l.State, l.StateSince = StateOpen, l.CondSince.Add(p.soak())
		fx = append(fx, Effect{Kind: "raised", At: l.StateSince})
	}
	since := l.CondSince
	l.Cond = false
	l.record(at, p)
	switch l.State {
	case StateSoaking:
		l.State, l.StateSince, l.ClearedAt, l.Suppressed = StateCleared, at, at, true
		return append(fx, Effect{Kind: "blip", At: at, Payload: map[string]any{
			"heldSeconds": int(at.Sub(since) / time.Second), "transitions": len(l.Times)}})
	case StateFlapping:
		l.FlapCount++
		return fx
	case StateOpen:
		if l.flapping(p) {
			l.enterFlapping(at)
			return append(fx, Effect{Kind: "flap_start", At: at, Payload: map[string]any{"transitions": l.FlapCount}})
		}
		if p.ClearSoak <= 0 {
			l.State, l.StateSince, l.ClearedAt = StateCleared, at, at
			return append(fx, Effect{Kind: "cleared", At: at})
		}
		l.State, l.StateSince = StateClearing, at
	}
	return fx
}

// Tick moves an alarm along when time alone has passed: a raise soak that has
// run out, a clear hold that has run out, a flapping alarm that has been
// stable for the hold-down.
func (l *Life) Tick(now time.Time, p Params) []Effect {
	switch l.State {
	case StateSoaking:
		if l.Cond && now.Sub(l.CondSince) >= p.soak() {
			l.State, l.StateSince = StateOpen, now
			return []Effect{{Kind: "raised", At: now, Payload: map[string]any{"soaked": true}}}
		}
	case StateClearing:
		if now.Sub(l.StateSince) >= p.ClearSoak {
			l.State, l.StateSince, l.ClearedAt = StateCleared, now, l.CondSince
			return []Effect{{Kind: "cleared", At: l.CondSince}}
		}
	case StateFlapping:
		if now.Sub(l.CondSince) < p.FlapHold {
			return nil
		}
		// Stable: the flapping is over. Whatever the condition is now is the
		// alarm's state; the history of toggling starts afresh.
		fx := []Effect{{Kind: "flap_end", At: now, Payload: map[string]any{"transitions": l.FlapCount}}}
		l.Times = []time.Time{}
		if l.Cond {
			l.State, l.StateSince = StateOpen, now
		} else {
			l.State, l.StateSince = StateClearing, now
		}
		return fx
	}
	return nil
}

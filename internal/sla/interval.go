// Package sla turns the health history of services and vDCMs into
// availability figures (docs/ARCHITECTURE.md §5.13, task M5-06).
//
// The arithmetic in this file is pure: it works on time spans and knows
// nothing about PostgreSQL. All times are cut to whole seconds on the way in,
// so every duration is an integer, durations of adjacent periods add up
// exactly, and a figure computed over a month equals the sum of its days.
//
// What "time" means. Three things decide how a second is counted:
//
//   - the recorded health state of the subject (state_interval),
//   - coverage: whether the monitor was computing health at all. A second
//     outside coverage is "unmonitored", never "OK", because state intervals
//     stay open while the monitor is down,
//   - maintenance windows, which turn the seconds they cover into
//     MAINTENANCE.
//
// Availability is available / (available + alarm) where available is OK plus
// WARNING (a degraded service is still on air, docs/UI_DESIGN.md §3.2).
// MAINTENANCE and UNKNOWN are outside that ratio by default and reported on
// their own; Policy changes this.
package sla

import (
	"sort"
	"time"
)

// Categories a second can fall into. The first five are health states.
const (
	OK          = "OK"
	Warning     = "WARNING"
	Alarm       = "ALARM"
	Unknown     = "UNKNOWN"
	Maintenance = "MAINTENANCE"
	// Unmonitored is time without coverage or without any recorded state.
	Unmonitored = "UNMONITORED"
)

// Span is the half-open time range [From, To).
type Span struct{ From, To time.Time }

// Empty reports whether the span holds no time.
func (s Span) Empty() bool { return !s.To.After(s.From) }

// Seconds is the length of the span in whole seconds.
func (s Span) Seconds() int64 {
	if s.Empty() {
		return 0
	}
	return int64(s.To.Sub(s.From) / time.Second)
}

// Contains reports whether t is inside the span.
func (s Span) Contains(t time.Time) bool { return !t.Before(s.From) && t.Before(s.To) }

// Intersect is the part both spans share (empty when they do not overlap).
func Intersect(a, b Span) Span {
	r := a
	if b.From.After(r.From) {
		r.From = b.From
	}
	if b.To.Before(r.To) {
		r.To = b.To
	}
	if r.Empty() {
		return Span{}
	}
	return r
}

func sec(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

// Normalize sorts the spans, cuts them to whole seconds, drops empty ones and
// merges overlapping or touching ones.
func Normalize(in []Span) []Span {
	out := make([]Span, 0, len(in))
	for _, s := range in {
		s = Span{sec(s.From), sec(s.To)}
		if !s.Empty() {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].From.Before(out[j].From) })
	merged := out[:0]
	for _, s := range out {
		if n := len(merged); n > 0 && !s.From.After(merged[n-1].To) {
			if s.To.After(merged[n-1].To) {
				merged[n-1].To = s.To
			}
			continue
		}
		merged = append(merged, s)
	}
	return merged
}

// Clip returns the parts of the (normalized) spans inside w.
func Clip(spans []Span, w Span) []Span {
	var out []Span
	for _, s := range spans {
		if c := Intersect(s, w); !c.Empty() {
			out = append(out, c)
		}
	}
	return out
}

// StateSpan is a recorded health state. A zero To means the state is still
// current (no end recorded yet).
type StateSpan struct {
	State    string
	From, To time.Time
}

// resolveStates cuts the spans to whole seconds, closes open ones at end and
// settles overlaps: a state ends when the next one starts, so a later record
// wins. The result is sorted and disjoint.
func resolveStates(in []StateSpan, end time.Time) []StateSpan {
	cp := make([]StateSpan, 0, len(in))
	for _, s := range in {
		s.From = sec(s.From)
		if s.To.IsZero() {
			s.To = end
		} else {
			s.To = sec(s.To)
		}
		cp = append(cp, s)
	}
	sort.SliceStable(cp, func(i, j int) bool { return cp[i].From.Before(cp[j].From) })
	for i := 0; i+1 < len(cp); i++ {
		if cp[i].To.After(cp[i+1].From) {
			cp[i].To = cp[i+1].From
		}
	}
	out := cp[:0]
	for _, s := range cp {
		if s.To.After(s.From) {
			out = append(out, s)
		}
	}
	return out
}

// Segment is a stretch of time in one category.
type Segment struct {
	Cat      string
	From, To time.Time
}

// Seconds is the length of the segment.
func (s Segment) Seconds() int64 { return Span{s.From, s.To}.Seconds() }

// Input is everything Classify needs about one subject.
type Input struct {
	// Window is the range to classify. Its end is "now" or the end of the
	// period, whichever is earlier; its start reaches back before the period
	// so that outages that began earlier are seen whole.
	Window      Span
	States      []StateSpan
	Coverage    []Span
	Maintenance []Span
}

// normalState maps what the database holds to a category.
func normalState(s string) string {
	switch s {
	case OK, Warning, Alarm, Unknown, Maintenance:
		return s
	}
	return Unknown
}

// Classify assigns every second of the window to exactly one category and
// returns contiguous segments (adjacent ones with the same category are
// merged), in time order.
//
// Precedence: no coverage or no recorded state means unmonitored; inside
// coverage a maintenance window makes it MAINTENANCE whatever the state; then
// the recorded state counts.
func Classify(in Input) []Segment {
	w := Span{sec(in.Window.From), sec(in.Window.To)}
	if w.Empty() {
		return nil
	}
	states := resolveStates(in.States, w.To)
	cov := Normalize(in.Coverage)
	mnt := Normalize(in.Maintenance)

	pts := []time.Time{w.From, w.To}
	add := func(t time.Time) {
		if t.After(w.From) && t.Before(w.To) {
			pts = append(pts, t)
		}
	}
	for _, s := range states {
		add(s.From)
		add(s.To)
	}
	for _, s := range cov {
		add(s.From)
		add(s.To)
	}
	for _, s := range mnt {
		add(s.From)
		add(s.To)
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].Before(pts[j]) })

	var out []Segment
	for i := 0; i+1 < len(pts); i++ {
		a, b := pts[i], pts[i+1]
		if !b.After(a) {
			continue
		}
		cat := categoryAt(a, states, cov, mnt)
		if n := len(out); n > 0 && out[n-1].Cat == cat && out[n-1].To.Equal(a) {
			out[n-1].To = b
			continue
		}
		out = append(out, Segment{Cat: cat, From: a, To: b})
	}
	return out
}

func categoryAt(t time.Time, states []StateSpan, cov, mnt []Span) string {
	if !spanAt(cov, t) {
		return Unmonitored
	}
	i := sort.Search(len(states), func(i int) bool { return states[i].To.After(t) })
	if i == len(states) || states[i].From.After(t) {
		return Unmonitored
	}
	if spanAt(mnt, t) {
		return Maintenance
	}
	return normalState(states[i].State)
}

func spanAt(spans []Span, t time.Time) bool {
	i := sort.Search(len(spans), func(i int) bool { return spans[i].To.After(t) })
	return i < len(spans) && !spans[i].From.After(t)
}

// Run is one outage: an unbroken stretch of ALARM time.
type Run struct {
	Start, End time.Time
	// Open: the run reaches the end of the classified window, so it is not
	// known to have ended.
	Open bool
	// Restored: the run ended because the subject went back to OK or WARNING.
	// An outage that stops counting because the monitor went away, a
	// maintenance window began or the state turned UNKNOWN is not restored.
	Restored bool
	// Seconds is the full length of the run inside the window;
	// InPeriodSeconds the part inside the period.
	Seconds, InPeriodSeconds int64
}

// Summary is what a period adds up to.
type Summary struct {
	OK, Warning, Alarm, Unknown, Maintenance, Unmonitored int64
	// Outages is the number of outages that started in the period.
	Outages int
	// Restored and RestoredSeconds: outages that ended (restored) in the
	// period and their full lengths, for the mean time to restore.
	Restored        int
	RestoredSeconds int64
	// Longest is the longest outage time inside the period in one run.
	Longest int64
	// Runs are the outages that overlap the period, in time order.
	Runs []Run
}

// Monitored is the time the monitor had a state for.
func (s Summary) Monitored() int64 { return s.OK + s.Warning + s.Alarm + s.Unknown + s.Maintenance }

// Add accumulates the figures of another period (Runs are not carried over).
func (s *Summary) Add(o Summary) {
	s.OK += o.OK
	s.Warning += o.Warning
	s.Alarm += o.Alarm
	s.Unknown += o.Unknown
	s.Maintenance += o.Maintenance
	s.Unmonitored += o.Unmonitored
	s.Outages += o.Outages
	s.Restored += o.Restored
	s.RestoredSeconds += o.RestoredSeconds
	if o.Longest > s.Longest {
		s.Longest = o.Longest
	}
}

// MTTR is the mean time to restore in seconds; false when no outage ended in
// the period.
func (s Summary) MTTR() (float64, bool) {
	if s.Restored == 0 {
		return 0, false
	}
	return float64(s.RestoredSeconds) / float64(s.Restored), true
}

// Policy chooses how availability treats the states that are neither up nor
// down.
type Policy struct {
	// IncludeMaintenance counts MAINTENANCE as available time instead of
	// leaving it out of the ratio.
	IncludeMaintenance bool
	// UnknownAsDown counts UNKNOWN as downtime instead of leaving it out.
	UnknownAsDown bool
}

// Availability is the fraction (0..1) of rated time the subject was up; false
// when there was no rated time at all, in which case no figure is honest.
func (s Summary) Availability(p Policy) (float64, bool) {
	up := s.OK + s.Warning
	down := s.Alarm
	if p.IncludeMaintenance {
		up += s.Maintenance
	}
	if p.UnknownAsDown {
		down += s.Unknown
	}
	if up+down == 0 {
		return 0, false
	}
	return float64(up) / float64(up+down), true
}

// Summarize adds up the classified segments over the period. The segments
// should cover more than the period at its start (see Input.Window) so that
// outages are seen from their real start.
func Summarize(segs []Segment, period Span) Summary {
	period = Span{sec(period.From), sec(period.To)}
	var sum Summary
	if len(segs) == 0 {
		return sum
	}
	windowEnd := segs[len(segs)-1].To
	for i, g := range segs {
		in := Intersect(Span{g.From, g.To}, period).Seconds()
		switch g.Cat {
		case OK:
			sum.OK += in
		case Warning:
			sum.Warning += in
		case Alarm:
			sum.Alarm += in
		case Unknown:
			sum.Unknown += in
		case Maintenance:
			sum.Maintenance += in
		default:
			sum.Unmonitored += in
		}
		if g.Cat != Alarm {
			continue
		}
		run := Run{Start: g.From, End: g.To, Open: g.To.Equal(windowEnd), Seconds: g.Seconds(), InPeriodSeconds: in}
		if !run.Open && i+1 < len(segs) {
			c := segs[i+1].Cat
			run.Restored = c == OK || c == Warning
		}
		started := period.Contains(run.Start)
		restored := run.Restored && period.Contains(run.End)
		if in == 0 && !started && !restored {
			continue // lookback only: it does not touch the period
		}
		if started {
			sum.Outages++
		}
		if restored {
			sum.Restored++
			sum.RestoredSeconds += run.Seconds
		}
		if in > sum.Longest {
			sum.Longest = in
		}
		sum.Runs = append(sum.Runs, run)
	}
	return sum
}

// Compute classifies and summarizes in one step: the period's figures for one
// subject. lookback is how far before the period the window reaches to find
// where an outage began (an outage older than that is taken to start there);
// asOf is the end of knowledge, normally "now".
func Compute(period Span, asOf time.Time, lookback time.Duration, states []StateSpan, coverage, maintenance []Span) Summary {
	period = Span{sec(period.From), sec(period.To)}
	end := sec(asOf)
	if period.To.Before(end) {
		end = period.To
	}
	w := Span{period.From.Add(-lookback), end}
	if !end.After(period.From) {
		return Summary{}
	}
	segs := Classify(Input{Window: w, States: states, Coverage: coverage, Maintenance: maintenance})
	// Everything after "end" is outside the window, and so outside the sums.
	return Summarize(segs, Span{period.From, end})
}

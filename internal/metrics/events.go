package metrics

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"vdcm-monitor/internal/tsdb"
)

// Events are the counters of things that happen (continuity errors, PCR
// resets, dropped frames): the chart shows how many happened in each step, as
// dots, and which PID they happened on. The device exports a cumulative
// counter, so the number per step is the difference between two samples. It is
// computed here, from the counter as the store holds it, because the store's
// own increase functions extrapolate or assume start values in ways that are
// wrong for a sparse counter, and because the rules below can be tested.

const (
	// eventSeriesCap is the most series per block of a service in an events
	// answer (the PIDs with the most events); the rest are summed into one more
	// series labelled "other". It bounds the answer however many PIDs a stream has.
	eventSeriesCap = 12

	// freshStartMax is the largest value believed to be a count since zero. A
	// counter that is first seen with this value (a PID that had its first
	// errors, a device that restarted) counts those events; a bigger value is a
	// long-lived counter that was out of sight, whose history is not an event of
	// this step.
	freshStartMax = 1000

	// Labels of the series that are not one PID.
	pidOther        = "other"        // the PIDs beyond eventSeriesCap
	pidUnattributed = "unattributed" // events of the per-TS counter that no per-PID counter explains
)

// eventDeltas turns the samples of one cumulative series into events per step.
// pts are the samples on the step grid in time order (the store omits steps it
// has no sample for); step is in seconds; samples before from only serve as the
// baseline for the first step and produce no event.
//
//   - Normal case: the difference to the sample one step earlier.
//   - Reset (the value fell): the counter restarted from zero, so the new value
//     is the number of events since the restart, believed when it is at most
//     freshStartMax and otherwise dropped for that step.
//   - Gap (steps without a sample): the errors of an outage cannot be placed in
//     time. The sample after the gap is a new baseline and produces no event.
//   - First sample of a series that was not there before from: it appeared
//     during the range, as a counter that starts from zero (a PID creates its
//     series on its first error), so its value is the events of that step, with
//     the same limit.
//
// The result holds only steps at or after from where an event count is known;
// zero means "no events in this step".
func eventDeltas(pts []tsdb.Point, step, from int64) []tsdb.Point {
	var out []tsdb.Point
	var prev tsdb.Point
	have := false // prev is the sample one step before the next one
	seen := false // a sample came before this one
	for _, p := range pts {
		if math.IsNaN(p.V) || math.IsInf(p.V, 0) || p.V < 0 {
			have = false
			continue
		}
		var d float64
		known := false
		switch {
		case have && p.T-prev.T <= step:
			switch {
			case p.V >= prev.V:
				d, known = p.V-prev.V, true
			case p.V <= freshStartMax:
				d, known = p.V, true
			}
		case !seen && p.T >= from:
			if p.V <= freshStartMax {
				d, known = p.V, true
			}
		}
		if known && p.T >= from {
			out = append(out, tsdb.Point{T: p.T, V: d})
		}
		prev, have, seen = p, true, true
	}
	return out
}

type eventGroup struct {
	ent    int
	labels map[string]string
	key    string
	sum    map[int64]float64
	total  float64
}

func (g *eventGroup) add(pts []tsdb.Point) {
	for _, p := range pts {
		g.sum[p.T] += p.V
		g.total += p.V
	}
}

func newGroup(ent int, labels map[string]string) *eventGroup {
	return &eventGroup{ent: ent, labels: labels, key: labelKey(labels), sum: map[int64]float64{}}
}

func labelKey(l map[string]string) string {
	keys := make([]string, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + l[k] + "\x00")
	}
	return b.String()
}

func (g *eventGroup) points() []Point {
	ts := make([]int64, 0, len(g.sum))
	for t := range g.sum {
		ts = append(ts, t)
	}
	sort.Slice(ts, func(a, b int) bool { return ts[a] < ts[b] })
	out := make([]Point, len(ts))
	for i, t := range ts {
		out[i] = Point{T: t, V: g.sum[t]}
	}
	return out
}

// shapeEvents is shape for an events metric: rs are the cumulative samples of
// every device series, from one step before start. Each is differenced on its
// own (so a reset of one device series does not disturb another), the
// differences are summed per block and label set, and the answer is bounded:
//
//   - A metric with a fallback family returns the per-PID series when the
//     device exports them. What the per-TS counter saw beyond them is added as
//     an "unattributed" series; with no per-PID series at all, the per-TS
//     counter is the answer, without a pid label.
//   - A block keeps its eventSeriesCap series with the most events; the rest
//     are summed into one more series whose labels are all "other".
//   - A series without any event in the range is not sent. A block that has
//     samples but no events gets one series of zeros, which tells "no errors"
//     from "no data".
func (s *Service) shapeEvents(j job, rs []tsdb.Series, start time.Time, step time.Duration) []Series {
	stepS, from := int64(step/time.Second), start.Unix()
	byKey := map[string]int{}
	for i, e := range j.ents {
		k := joinKey(j.m.Join, e)
		if _, dup := byKey[k]; !dup {
			byKey[k] = i
		}
	}
	split := j.m.Fallback != ""
	groups := map[int]map[string]*eventGroup{} // block -> label key -> group
	totals := map[int]*eventGroup{}            // block -> the per-TS counter
	seenEnt := map[int]bool{}
	var order []int
	for _, r := range rs {
		idx := 0
		if j.m.Join != JoinVDCM {
			i, ok := byKey[seriesKey(j.m.Join, r.Labels)]
			if !ok {
				continue // matched by the regex but not one of ours
			}
			idx = i
		}
		if !seenEnt[idx] {
			seenEnt[idx] = true
			order = append(order, idx)
			groups[idx] = map[string]*eventGroup{}
		}
		d := eventDeltas(r.Points, stepS, from)
		if split && r.Labels[labelPID] == "" {
			if totals[idx] == nil {
				totals[idx] = newGroup(idx, nil)
			}
			totals[idx].add(d)
			continue
		}
		l := map[string]string{}
		for _, name := range j.m.Labels {
			if v := r.Labels[name]; v != "" {
				l[name] = v
			}
		}
		g := groups[idx][labelKey(l)]
		if g == nil {
			g = newGroup(idx, l)
			groups[idx][labelKey(l)] = g
		}
		g.add(d)
	}
	sort.Ints(order)

	var out []Series
	for _, idx := range order {
		gs := groups[idx]
		if t := totals[idx]; t != nil {
			rest := remainder(t, gs)
			if rest != nil {
				l := map[string]string{}
				if len(gs) > 0 {
					l[labelPID] = pidUnattributed
				}
				rest.labels, rest.key = l, labelKey(l)
				gs[rest.key] = rest
			}
		}
		var list []*eventGroup
		for _, g := range gs {
			list = append(list, g)
		}
		out = append(out, s.eventSeries(j, idx, list)...)
	}
	return out
}

// remainder is what the per-TS counter counted that the per-PID counters did
// not: per step, total minus the sum over the PIDs, never below zero. It is nil
// when the per-PID counters explain everything and there are some; with no
// per-PID series it is the per-TS counter itself.
func remainder(total *eventGroup, pids map[string]*eventGroup) *eventGroup {
	rest := newGroup(total.ent, nil)
	for t, v := range total.sum {
		for _, g := range pids {
			v -= g.sum[t]
		}
		if v < 1e-9 {
			v = 0
		}
		rest.sum[t] = v
		rest.total += v
	}
	if len(pids) > 0 && rest.total == 0 {
		return nil
	}
	if len(rest.sum) == 0 {
		return nil
	}
	return rest
}

// eventSeries turns the groups of one block into series: those with events,
// capped, or one series of zeros when there are none.
func (s *Service) eventSeries(j job, idx int, list []*eventGroup) []Series {
	var withEvents []*eventGroup
	for _, g := range list {
		if g.total > 0 {
			withEvents = append(withEvents, g)
		}
	}
	mk := func(g *eventGroup) Series {
		se := Series{Metric: j.m.Key, Unit: j.m.Unit, Kind: apiKind(j.m, false), Labels: g.labels, Points: g.points()}
		if se.Labels == nil {
			se.Labels = map[string]string{}
		}
		if j.m.Join == JoinVDCM {
			v := j.vdcm
			se.VDCM = &v
		} else {
			c := j.ents[idx]
			se.Entity = &c
		}
		return se
	}
	if len(withEvents) == 0 {
		// Samples exist (else the block would not be here): say it was quiet.
		quiet := newGroup(idx, nil)
		for _, g := range list {
			for t := range g.sum {
				quiet.sum[t] = 0
			}
		}
		if len(quiet.sum) == 0 {
			return nil
		}
		return []Series{mk(quiet)}
	}
	sort.Slice(withEvents, func(a, b int) bool {
		if withEvents[a].total != withEvents[b].total {
			return withEvents[a].total > withEvents[b].total
		}
		return withEvents[a].key < withEvents[b].key
	})
	if len(withEvents) > eventSeriesCap {
		other := newGroup(idx, map[string]string{})
		for _, g := range withEvents[eventSeriesCap:] {
			for t, v := range g.sum {
				other.sum[t] += v
			}
			other.total += g.total
			for name := range g.labels {
				other.labels[name] = pidOther
			}
		}
		withEvents = append(withEvents[:eventSeriesCap:eventSeriesCap], other)
	}
	sort.SliceStable(withEvents, func(a, b int) bool { return labelLess(withEvents[a], withEvents[b]) })
	out := make([]Series, len(withEvents))
	for i, g := range withEvents {
		out[i] = mk(g)
	}
	return out
}

// labelLess orders label sets so that numbers (PIDs) sort as numbers and the
// "other" and "unattributed" series come last.
func labelLess(a, b *eventGroup) bool {
	rank := func(g *eventGroup) int {
		for _, v := range g.labels {
			if v == pidOther || v == pidUnattributed {
				return 1
			}
		}
		return 0
	}
	if ra, rb := rank(a), rank(b); ra != rb {
		return ra < rb
	}
	na, ea := strconv.Atoi(a.labels[labelPID])
	nb, eb := strconv.Atoi(b.labels[labelPID])
	if ea == nil && eb == nil && na != nb {
		return na < nb
	}
	return a.key < b.key
}

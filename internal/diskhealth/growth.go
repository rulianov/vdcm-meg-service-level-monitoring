package diskhealth

import (
	"math"
	"time"
)

// Pt is one point of a history: unix seconds and a value.
type Pt struct {
	T int64
	V float64
}

// A fit needs at least this many points covering at least this fraction of the window; fewer say nothing reliable.
const (
	minFitPoints   = 6
	minFitCoverage = 0.3
	secondsPerDay  = 86400.0
)

// SlopePerDay is the least-squares slope of the points in value units per day. ok is false when there are too few
// points, or they cover too little of the window, for a trend to mean anything.
func SlopePerDay(points []Pt, window time.Duration) (slope float64, ok bool) {
	pts := make([]Pt, 0, len(points))
	for _, p := range points {
		if !math.IsNaN(p.V) && !math.IsInf(p.V, 0) {
			pts = append(pts, p)
		}
	}
	if len(pts) < minFitPoints {
		return 0, false
	}
	first, last := pts[0].T, pts[len(pts)-1].T
	if last <= first || float64(last-first) < minFitCoverage*window.Seconds() {
		return 0, false
	}
	// Centre the time axis so the sums stay small and exact enough.
	var sx, sy float64
	for _, p := range pts {
		sx += float64(p.T - first)
		sy += p.V
	}
	n := float64(len(pts))
	mx, my := sx/n, sy/n
	var sxx, sxy float64
	for _, p := range pts {
		dx := float64(p.T-first) - mx
		sxx += dx * dx
		sxy += dx * (p.V - my)
	}
	if sxx == 0 {
		return 0, false
	}
	return sxy / sxx * secondsPerDay, true
}

// FitGrowth fits the free space of a disk over a window. The consumption is the negated slope of the free space.
// free is the current free space, which the estimate counts down from.
func FitGrowth(name string, window time.Duration, freeHistory []Pt, free uint64) (Growth, bool) {
	slope, ok := SlopePerDay(freeHistory, window)
	if !ok {
		return Growth{}, false
	}
	g := Growth{Window: name, ConsumedPerDay: -slope, Points: len(freeHistory)}
	if g.ConsumedPerDay > 0 {
		d := float64(free) / g.ConsumedPerDay
		g.DaysUntilFull = &d
	}
	return g, true
}

// Estimate builds the forecast of a disk from the fits of its windows. The headline estimate is the shortest one:
// the more pessimistic window wins, because the point of the number is to warn.
func Estimate(windows []Growth, components map[string]float64) *Forecast {
	if windows == nil {
		windows = []Growth{} // the page reads .length: an empty list, never null
	}
	f := &Forecast{Windows: windows, Components: components}
	for i := range windows {
		g := windows[i]
		if g.DaysUntilFull == nil {
			continue
		}
		if f.DaysUntilFull == nil || *g.DaysUntilFull < *f.DaysUntilFull {
			d := *g.DaysUntilFull
			f.DaysUntilFull, f.Basis = &d, g.Window
		}
	}
	switch {
	case len(windows) == 0:
		f.Note = "Not enough history yet to estimate a trend. At least a few hours of samples are needed."
	case f.DaysUntilFull == nil:
		f.Note = "The free space is not shrinking over the measured windows."
	case *f.DaysUntilFull > 5*365:
		f.Note = "At the current rate the disk would take more than five years to fill: no foreseeable end."
		f.DaysUntilFull = nil
	default:
		f.Note = "Estimate at the current rate; real growth changes with the number of devices, services and alarms."
	}
	return f
}

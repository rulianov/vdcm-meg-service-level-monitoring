// Package maintenance holds maintenance windows: planned work during which the
// affected services report MAINTENANCE and nobody is notified (docs/ARCHITECTURE.md
// §8.5, docs/UI_DESIGN.md §6.5). The notifier uses the windows to suppress
// notifications and the health updater uses them to set the service state.
package maintenance

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // recurring windows are evaluated in a named time zone, also in minimal images
)

// Scope says what a window covers. A service is covered when it is listed, when
// it carries one of the tags, or when every vDCM it runs on is covered (listed,
// or a member of a listed HA group). An alarm is covered when its vDCM is, or
// when every service it affects is.
type Scope struct {
	ServiceIDs []string `json:"serviceIds"`
	VDCMIDs    []string `json:"vdcmIds"`
	HAGroupIDs []string `json:"haGroupIds"`
	Tags       []string `json:"tags"`
}

// Grouping widens service ids to the merged services they belong to (*servicegroup.Groups).
type Grouping interface {
	Expand(ids []string) []string
}

// Expanded returns the scope as it applies now: a listed service stands for the whole merged service it belongs to
// (the services that read the same input service), so ServiceIDs holds every live member of each listed service.
// What is stored in the window stays what the user picked; the expansion is made each time the window is
// evaluated, so a service that joined the group is covered from then on and one that left it is not (unless it was
// listed itself). A nil g leaves the scope as it is.
func (s Scope) Expanded(g Grouping) Scope {
	if g == nil || len(s.ServiceIDs) == 0 {
		return s
	}
	s.ServiceIDs = g.Expand(s.ServiceIDs)
	return s
}

// Empty reports a scope that covers nothing.
func (s Scope) Empty() bool {
	return len(s.ServiceIDs)+len(s.VDCMIDs)+len(s.HAGroupIDs)+len(s.Tags) == 0
}

// CoversVDCM reports whether the vDCM is in scope, directly or by HA group.
func (s Scope) CoversVDCM(vdcmID, haGroupID string) bool {
	return contains(s.VDCMIDs, vdcmID) || (haGroupID != "" && contains(s.HAGroupIDs, haGroupID))
}

// CoversService reports whether the service is in scope by ID or by tag.
func (s Scope) CoversService(serviceID string, tags []string) bool {
	if contains(s.ServiceIDs, serviceID) {
		return true
	}
	for _, t := range tags {
		if containsFold(s.Tags, t) {
			return true
		}
	}
	return false
}

// Recurrence repeats the first occurrence of a window at the same local wall
// time, in the window's time zone, on the listed days.
type Recurrence struct {
	Freq string `json:"freq"` // "daily" or "weekly"
	// Days are ISO weekdays, 1 = Monday .. 7 = Sunday. Weekly only; empty means
	// the weekday of the first occurrence.
	Days  []int      `json:"days,omitempty"`
	Until *time.Time `json:"until,omitempty"` // no occurrence starts after this instant
}

// Window is one maintenance window. Start and End bound the first (or only)
// occurrence.
type Window struct {
	ID         string      `json:"id"`
	Scope      Scope       `json:"scope"`
	Start      time.Time   `json:"from"`
	End        time.Time   `json:"to"`
	TZ         string      `json:"tz"`
	Recurrence *Recurrence `json:"recurrence,omitempty"`
	Reason     string      `json:"reason"`
	CreatedBy  string      `json:"createdBy"`
	CreatedAt  time.Time   `json:"createdAt"`
}

// Interval is one occurrence of a window.
type Interval struct {
	Start time.Time `json:"from"`
	End   time.Time `json:"to"`
}

// MaxDuration is the longest a single occurrence may last.
const MaxDuration = 31 * 24 * time.Hour

// Validate checks the window and returns one message per problem.
func (w Window) Validate() []string {
	var out []string
	if w.Scope.Empty() {
		out = append(out, "scope: name at least one service, device, HA group or tag")
	}
	if !w.End.After(w.Start) {
		out = append(out, "to: must be after from")
	} else if w.End.Sub(w.Start) > MaxDuration {
		out = append(out, "to: a window may last at most 31 days")
	}
	if _, err := time.LoadLocation(w.zone()); err != nil {
		out = append(out, "tz: unknown time zone")
	}
	if r := w.Recurrence; r != nil {
		switch r.Freq {
		case "daily":
			if len(r.Days) > 0 {
				out = append(out, "recurrence.days: only for weekly recurrence")
			}
			if w.End.Sub(w.Start) > 24*time.Hour {
				out = append(out, "to: a daily window may last at most 24 hours")
			}
		case "weekly":
			if w.End.Sub(w.Start) > 7*24*time.Hour {
				out = append(out, "to: a weekly window may last at most 7 days")
			}
			for _, d := range r.Days {
				if d < 1 || d > 7 {
					out = append(out, "recurrence.days: weekdays are 1 (Monday) to 7 (Sunday)")
					break
				}
			}
		default:
			out = append(out, "recurrence.freq: must be daily or weekly")
		}
		if r.Until != nil && !r.Until.After(w.Start) {
			out = append(out, "recurrence.until: must be after from")
		}
	}
	return out
}

func (w Window) zone() string {
	if w.TZ == "" {
		return "UTC"
	}
	return w.TZ
}

func (w Window) location() *time.Location {
	loc, err := time.LoadLocation(w.zone())
	if err != nil {
		return time.UTC
	}
	return loc
}

// Occurrences lists the occurrences that overlap [from, to), oldest first.
func (w Window) Occurrences(from, to time.Time) []Interval {
	if !to.After(from) {
		return nil
	}
	if w.Recurrence == nil {
		if w.Start.Before(to) && w.End.After(from) {
			return []Interval{{w.Start, w.End}}
		}
		return nil
	}
	loc := w.location()
	s, e := w.Start.In(loc), w.End.In(loc)
	// Whole days between the local start date and the local end date: an
	// occurrence that ends after midnight keeps doing so.
	dayDelta := daysBetween(s, e)
	days := map[int]bool{}
	switch w.Recurrence.Freq {
	case "weekly":
		if len(w.Recurrence.Days) == 0 {
			days[isoWeekday(s)] = true
		}
		for _, d := range w.Recurrence.Days {
			days[d] = true
		}
	}
	var out []Interval
	// An occurrence that started up to dayDelta+1 days before from can still
	// overlap it; the +1 absorbs time zone offsets.
	first := from.In(loc).AddDate(0, 0, -(dayDelta + 1))
	d := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, loc)
	if startDay := time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, loc); d.Before(startDay) {
		d = startDay
	}
	for ; ; d = d.AddDate(0, 0, 1) {
		start := time.Date(d.Year(), d.Month(), d.Day(), s.Hour(), s.Minute(), s.Second(), 0, loc)
		if !start.Before(to) {
			break
		}
		if w.Recurrence.Until != nil && start.After(*w.Recurrence.Until) {
			break
		}
		if w.Recurrence.Freq == "weekly" && !days[isoWeekday(d)] {
			continue
		}
		end := time.Date(d.Year(), d.Month(), d.Day()+dayDelta, e.Hour(), e.Minute(), e.Second(), 0, loc)
		if !end.After(start) { // a skipped local hour can collapse a very short occurrence
			end = start.Add(w.End.Sub(w.Start))
		}
		if start.Before(w.Start) { // the recurrence starts with the first occurrence
			continue
		}
		if end.After(from) {
			out = append(out, Interval{start.UTC(), end.UTC()})
		}
	}
	return out
}

// ActiveAt reports whether an occurrence covers t.
func (w Window) ActiveAt(t time.Time) bool {
	if w.Recurrence == nil {
		return !t.Before(w.Start) && t.Before(w.End)
	}
	for _, o := range w.Occurrences(t.Add(-time.Minute), t.Add(time.Minute)) {
		if !t.Before(o.Start) && t.Before(o.End) {
			return true
		}
	}
	return false
}

// State is "active", "upcoming" or "ended" at t.
func (w Window) State(t time.Time) string {
	if w.ActiveAt(t) {
		return "active"
	}
	if next, ok := w.NextStart(t); ok && next.After(t) {
		return "upcoming"
	}
	return "ended"
}

// NextStart is the start of the first occurrence that begins after t.
func (w Window) NextStart(t time.Time) (time.Time, bool) {
	horizon := t.AddDate(1, 0, 0)
	if w.Recurrence == nil {
		return w.Start, w.Start.After(t)
	}
	for _, o := range w.Occurrences(t, horizon) {
		if o.Start.After(t) {
			return o.Start, true
		}
	}
	return time.Time{}, false
}

// ---- storage format of the recurrence ------------------------------------------

// RRule renders the recurrence in the form stored in maintenance_window.rrule:
// a subset of RFC 5545 ("FREQ=WEEKLY;BYDAY=MO,WE;UNTIL=20261231T000000Z").
func (r *Recurrence) RRule() string {
	if r == nil {
		return ""
	}
	parts := []string{"FREQ=" + strings.ToUpper(r.Freq)}
	if len(r.Days) > 0 {
		days := append([]int(nil), r.Days...)
		sort.Ints(days)
		var names []string
		for _, d := range days {
			names = append(names, weekdayCodes[d-1])
		}
		parts = append(parts, "BYDAY="+strings.Join(names, ","))
	}
	if r.Until != nil {
		parts = append(parts, "UNTIL="+r.Until.UTC().Format("20060102T150405Z"))
	}
	return strings.Join(parts, ";")
}

var weekdayCodes = []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}

// ParseRRule reads what RRule wrote. An empty string is no recurrence.
func ParseRRule(s string) (*Recurrence, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	r := &Recurrence{}
	for _, part := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return nil, fmt.Errorf("malformed recurrence %q", s)
		}
		switch strings.ToUpper(k) {
		case "FREQ":
			r.Freq = strings.ToLower(v)
		case "BYDAY":
			for _, c := range strings.Split(v, ",") {
				found := false
				for i, name := range weekdayCodes {
					if strings.EqualFold(c, name) {
						r.Days = append(r.Days, i+1)
						found = true
					}
				}
				if !found {
					return nil, fmt.Errorf("unknown weekday %q", c)
				}
			}
		case "UNTIL":
			t, err := time.Parse("20060102T150405Z", v)
			if err != nil {
				return nil, errors.New("malformed UNTIL")
			}
			r.Until = &t
		default:
			return nil, fmt.Errorf("unsupported recurrence part %q", k)
		}
	}
	if r.Freq != "daily" && r.Freq != "weekly" {
		return nil, fmt.Errorf("unsupported frequency %q", r.Freq)
	}
	return r, nil
}

func isoWeekday(t time.Time) int {
	if wd := int(t.Weekday()); wd != 0 {
		return wd
	}
	return 7
}

// daysBetween counts calendar days from a's date to b's date (same location).
func daysBetween(a, b time.Time) int {
	ad := time.Date(a.Year(), a.Month(), a.Day(), 12, 0, 0, 0, time.UTC)
	bd := time.Date(b.Year(), b.Month(), b.Day(), 12, 0, 0, 0, time.UTC)
	return int(bd.Sub(ad).Hours() / 24)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

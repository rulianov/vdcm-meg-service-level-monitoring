package notify

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // rule schedules name time zones, also in minimal images
)

// EventFor maps an alarm_event row to the event the notifier acts on. It
// returns false for everything that is not an open, cleared or flapping
// transition: soaking, blips, clearing, the end of flapping, severity changes,
// bindings, acknowledgements, comments and incident events are not
// notifications. The one binding that is: "bound" with a "serviceAdded" payload. kind and payload come from the row, state is the alarm's
// current state. All are plain strings, so a state or an event kind the alarm
// engine adds later is ignored instead of breaking this function.
//
// "raised" means the alarm became open: immediately, or once its raise soak had
// passed (the engine writes "soaking" when the soak starts and "raised" when it
// ends). "flap_start" means it began flapping; "cleared" is written once the
// clear soak has passed. "bound" with "serviceAdded" is written when a service
// joins an open alarm (a backup service went on air): the alarm is open for
// that service as well, so it maps to EventOpen, with the same dedupe key as
// the original open. A rule that already announced the alarm does not repeat
// (the key, and plan), and a rule that only matches the services now sends.
func EventFor(kind string, payload json.RawMessage, state string) (Event, bool) {
	switch kind {
	case "cleared":
		return EventCleared, true
	case "flap_start":
		return EventFlapping, true
	case "bound":
		if !serviceAdded(payload) {
			return "", false
		}
		fallthrough
	case "raised":
		// A "raised" row of an alarm that is still soaking would be an engine
		// that writes it early; never announce an unconfirmed alarm.
		if state == "soaking" || declared(payload) == "soaking" {
			return "", false
		}
		return EventOpen, true
	}
	return "", false
}

// serviceAdded reports whether a "bound" payload names the service that joined the alarm.
func serviceAdded(payload json.RawMessage) bool {
	var m struct {
		ServiceAdded string `json:"serviceAdded"`
	}
	return len(payload) > 0 && json.Unmarshal(payload, &m) == nil && m.ServiceAdded != ""
}

// declared is the state a payload says the alarm moved to, "" if it does not.
func declared(payload json.RawMessage) string {
	if len(payload) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(payload, &m) != nil {
		return ""
	}
	for _, k := range []string{"state", "toState", "newState"} {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// WantsEvent reports whether the rule is interested in the event at all.
func (r Rule) WantsEvent(e Event) bool {
	switch e {
	case EventOpen:
		return len(r.Match.Events) == 0 || has(r.Match.Events, "open")
	case EventFlapping:
		return has(r.Match.Events, "flapping")
	case EventCleared:
		return r.NotifyOnResolve || has(r.Match.Events, "cleared")
	}
	return false
}

// Matches reports whether the alarm satisfies the conditions of the rule at
// time now (only the schedule looks at the time).
func (r Rule) Matches(f AlarmFacts, e Event, now time.Time) bool {
	if !r.Enabled || !r.WantsEvent(e) {
		return false
	}
	return r.Match.MatchesAlarm(f, now)
}

// MatchesAlarm checks every condition except the event.
func (m Match) MatchesAlarm(f AlarmFacts, now time.Time) bool {
	if m.MinSeverity != "" {
		if SeverityRank(f.Severity) < SeverityRank(m.MinSeverity) {
			return false
		}
	}
	if len(m.Categories) > 0 && !hasFold(m.Categories, f.Category) {
		return false
	}
	if len(m.VDCMIDs) > 0 && !has(m.VDCMIDs, f.VDCMID) {
		return false
	}
	if len(m.HAGroupIDs) > 0 && (f.HAGroupID == "" || !has(m.HAGroupIDs, f.HAGroupID)) {
		return false
	}
	if len(m.ServiceTags) > 0 {
		ok := false
		for _, s := range f.Services {
			for _, t := range s.Tags {
				if hasFold(m.ServiceTags, t) {
					ok = true
				}
			}
		}
		if !ok {
			return false
		}
	}
	if m.AlarmNamePattern != "" {
		re, err := compilePattern(m.AlarmNamePattern)
		if err != nil || !re.MatchString(f.Name) {
			return false
		}
	}
	if m.Schedule != nil && !m.Schedule.Contains(now) {
		return false
	}
	return true
}

var patternCache = newPatternCache()

func compilePattern(p string) (*regexp.Regexp, error) { return patternCache.get(p) }

// ValidatePattern checks an alarm name pattern.
func ValidatePattern(p string) error {
	if len(p) > 200 {
		return fmt.Errorf("at most 200 characters")
	}
	_, err := regexp.Compile("(?i)" + p)
	return err
}

// Contains reports whether t falls inside the schedule. An invalid schedule
// never matches, so a broken rule is silent rather than noisy; Validate keeps
// them from being saved.
func (s Schedule) Contains(t time.Time) bool {
	loc, err := time.LoadLocation(s.zone())
	if err != nil {
		return false
	}
	from, e1 := parseClock(s.From)
	to, e2 := parseClock(s.To)
	if e1 != nil || e2 != nil {
		return false
	}
	local := t.In(loc)
	minute := local.Hour()*60 + local.Minute()
	dayOK := func(d time.Time) bool {
		if len(s.Days) == 0 {
			return true
		}
		wd := int(d.Weekday())
		if wd == 0 {
			wd = 7
		}
		for _, x := range s.Days {
			if x == wd {
				return true
			}
		}
		return false
	}
	switch {
	case from == to: // "00:00"-"00:00" and "00:00"-"24:00" are the whole day
		return dayOK(local)
	case from < to:
		return minute >= from && minute < to && dayOK(local)
	default: // wraps past midnight: the listed day is the day the interval starts
		if minute >= from {
			return dayOK(local)
		}
		return minute < to && dayOK(local.AddDate(0, 0, -1))
	}
}

func (s Schedule) zone() string {
	if s.TZ == "" {
		return "UTC"
	}
	return s.TZ
}

// Validate returns the problems of the schedule.
func (s Schedule) Validate() []string {
	var out []string
	if _, err := time.LoadLocation(s.zone()); err != nil {
		out = append(out, "schedule.tz: unknown time zone")
	}
	if _, err := parseClock(s.From); err != nil {
		out = append(out, "schedule.from: want HH:MM")
	}
	if _, err := parseClock(s.To); err != nil {
		out = append(out, "schedule.to: want HH:MM or 24:00")
	}
	for _, d := range s.Days {
		if d < 1 || d > 7 {
			out = append(out, "schedule.days: weekdays are 1 (Monday) to 7 (Sunday)")
			break
		}
	}
	return out
}

// parseClock reads "HH:MM" as minutes since midnight; "24:00" is 1440.
func parseClock(s string) (int, error) {
	h, m, ok := strings.Cut(s, ":")
	if !ok || len(h) != 2 || len(m) != 2 {
		return 0, fmt.Errorf("bad time %q", s)
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || mm < 0 || mm > 59 || hh < 0 || hh > 24 || (hh == 24 && mm != 0) {
		return 0, fmt.Errorf("bad time %q", s)
	}
	return hh*60 + mm, nil
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func hasFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

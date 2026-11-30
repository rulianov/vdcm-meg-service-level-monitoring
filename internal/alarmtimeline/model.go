// Package alarmtimeline serves the alarms of a service or a vDCM as intervals
// on a time axis (docs/API_SPEC.md §3.4, alarm timeline): every alarm that was
// open at some point of a range, with its start and end, for swim-lane graphs.
// It also names the ETR 290 priority group of each alarm and says on which
// vDCMs the required alarms are not enabled northbound, because an alarm that
// the device does not send cannot appear in a graph, and its absence is not
// health.
package alarmtimeline

import (
	"errors"
	"time"
)

// ErrNotFound is returned for a service or vDCM that does not exist (or was retired).
var ErrNotFound = errors.New("not found")

// Interval is one occurrence of an alarm. End is nil while the alarm is not
// cleared; Start and End are the alarm's own times, not clipped to the range.
type Interval struct {
	AlarmID string `json:"alarmId"`
	// Identity is the same for the occurrences of one alarm on one block, so a
	// graph can draw them on one lane. It is opaque.
	Identity string `json:"identity"`
	Name     string `json:"name"`
	Severity string `json:"severity"`
	Category string `json:"category"`
	TypeID   *int   `json:"typeId,omitempty"`
	// Priority is p1, p2 or p3 for the ETR 290 groups, empty for other alarms.
	Priority string `json:"priority,omitempty"`
	// PIDs are the PIDs the alarm is about (detail.measureDetail.PID, else the subject text), empty when it
	// is not PID specific. See ExtractPIDs.
	PIDs        []string   `json:"pids,omitempty"`
	VDCMID      string     `json:"vdcmId"`
	VDCMName    string     `json:"vdcmName"`
	EntityID    string     `json:"entityId,omitempty"`
	EntityKind  string     `json:"entityKind,omitempty"`
	EntityLabel string     `json:"entityLabel"`
	Start       time.Time  `json:"start"`
	End         *time.Time `json:"end"`
	// State is the alarm's state as a string: soaking, open, flapping,
	// clearing or cleared (and whatever the alarm engine adds later).
	State         string `json:"state"`
	FlapCount     int    `json:"flapCount"`
	ClearInferred bool   `json:"clearInferred,omitempty"`
	// Suppressed marks an occurrence that ended inside its raise soak (a blip): it is one interval like any other,
	// from the raise to the clear, but it never became an open alarm.
	Suppressed bool `json:"suppressed,omitempty"`
	// ActiveSeconds is how long the alarm was active inside the range; an open
	// alarm counts up to the end of the range or now, whichever is earlier.
	ActiveSeconds int64 `json:"activeSeconds"`
}

// Overlaps reports whether an interval touches [from, to): it started before
// the range ended and had not ended before it began. An alarm that ended
// exactly at from, or started exactly at to, is outside.
func Overlaps(start time.Time, end *time.Time, from, to time.Time) bool {
	if !start.Before(to) {
		return false
	}
	return end == nil || end.After(from)
}

// ClipSeconds is the number of whole seconds of [start, end) inside [from, to).
// A nil end means "still active" and runs to now. Negative results are zero.
func ClipSeconds(start time.Time, end *time.Time, from, to, now time.Time) int64 {
	e := now
	if end != nil {
		e = *end
	}
	if e.After(to) {
		e = to
	}
	s := start
	if s.Before(from) {
		s = from
	}
	if !e.After(s) {
		return 0
	}
	return int64(e.Sub(s) / time.Second)
}

// ScopeKind says what the intervals are about.
type ScopeKind string

const (
	// ScopeService: alarms bound to any member of a service, on any vDCM.
	ScopeService ScopeKind = "service"
	// ScopeVDCM: every alarm of one vDCM, bound to a block or to the node.
	ScopeVDCM ScopeKind = "vdcm"
)

// ScopeRef identifies the subject of a response.
type ScopeRef struct {
	Kind ScopeKind `json:"kind"`
	ID   string    `json:"id"`
	Name string    `json:"name"`
}

// VDCMRef is a vDCM by id and display name.
type VDCMRef struct {
	ID   string `json:"vdcmId"`
	Name string `json:"vdcmName"`
}

// ScopeInfo is what the store knows about the subject: its name and the vDCMs
// it spans (the members' vDCMs of a service, the vDCM itself).
type ScopeInfo struct {
	Name  string
	VDCMs []VDCMRef
}

// ETR290Alarm is one of the alarms the P1/P2/P3 graph is about.
type ETR290Alarm struct {
	AlarmID  int    `json:"alarmId"`
	Name     string `json:"name"`
	Priority string `json:"priority"`
	// Required: the audit baseline requires the alarm to be sent. Listed alarms that are not required are
	// here because an empty series needs a note (see Applicability).
	Required bool `json:"required"`
}

// ETR290Group is one priority group with the alarms that make it up.
type ETR290Group struct {
	Key         string        `json:"key"` // p1, p2, p3
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Alarms      []ETR290Alarm `json:"alarms"`
}

// AuditNote says that a required alarm is not sent by a vDCM.
type AuditNote struct {
	AlarmID  int      `json:"alarmId"`
	Name     string   `json:"name"`
	Priority string   `json:"priority"`
	Status   string   `json:"status"` // disabled, northbound_off, missing or unknown (the settings could not be read)
	Problems []string `json:"problems"`
}

// VDCMAudit is the alarm-settings audit of one vDCM as far as the graph needs it.
type VDCMAudit struct {
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	// Status is ok, partial, error (the last audit failed), never or unavailable.
	Status    string      `json:"status"`
	CheckedAt *time.Time  `json:"checkedAt"`
	Notes     []AuditNote `json:"notes"`
}

// Audit is the northbound state of the required alarms on the vDCMs of the subject.
type Audit struct {
	// Available is false when there is no audit profile at all.
	Available   bool        `json:"available"`
	ProfileName string      `json:"profileName,omitempty"`
	VDCMs       []VDCMAudit `json:"vdcms"`
}

// Response is the answer of both endpoints.
type Response struct {
	Scope       ScopeRef   `json:"scope"`
	From        time.Time  `json:"from"`
	To          time.Time  `json:"to"`
	GeneratedAt time.Time  `json:"generatedAt"`
	Intervals   []Interval `json:"intervals"`
	// Total counts the matching intervals; Truncated says the list was cut to
	// the limit (open alarms and the newest ones are kept).
	Total     int           `json:"total"`
	Truncated bool          `json:"truncated"`
	ETR290    []ETR290Group `json:"etr290"`
	Audit     Audit         `json:"audit"`
	// Applicability is one entry per alarm that only some blocks of a service can raise.
	Applicability []Applicability `json:"applicability"`
	Warnings      []string        `json:"warnings,omitempty"`
}

// Package notify is the notifier: it turns alarm state changes into messages
// on Email, Slack, MS Teams, Telegram and webhook channels (docs/ARCHITECTURE.md
// §5.11). It reads alarm_event after a persisted cursor, evaluates the ordered
// rules, suppresses what a maintenance window or a silence covers, groups
// within the rule's window, and delivers with retries and a per-channel rate
// limit. Every attempt is logged.
package notify

import (
	"encoding/json"
	"strings"
	"time"
)

// Event is what happened to an alarm, as the notifier sees it.
type Event string

const (
	EventOpen     Event = "open"
	EventCleared  Event = "cleared"
	EventFlapping Event = "flapping"
	// EventRepeat is a reminder that an alarm is still open; the rule's
	// repeat interval produces it.
	EventRepeat Event = "repeat"
	// EventTest is the sample a test button sends.
	EventTest Event = "test"
)

// Delivery statuses (notification_delivery.status).
const (
	StatusQueued     = "queued"
	StatusSending    = "sending"
	StatusSent       = "sent"
	StatusFailed     = "failed" // will be retried
	StatusDead       = "dead"   // gave up: permanent error or older than MaxAge
	StatusSuppressed = "suppressed"
)

// severityRank orders the monitor's severities (internal/alarm/policy.go).
var severityRank = map[string]int{"info": 0, "warning": 1, "minor": 2, "major": 3, "critical": 4}

// Severities lists the severities from lowest to highest.
var Severities = []string{"info", "warning", "minor", "major", "critical"}

// SeverityRank returns the rank of a severity, -1 for an unknown one.
func SeverityRank(s string) int {
	if r, ok := severityRank[strings.ToLower(s)]; ok {
		return r
	}
	return -1
}

// ServiceRef is a service an alarm affects.
type ServiceRef struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	Tags []string `json:"tags,omitempty"`
}

// AlarmFacts is everything the rules, the suppression and the messages need to
// know about an alarm. State and severity are plain strings so that states the
// alarm engine adds later do not break the notifier.
type AlarmFacts struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Severity   string `json:"severity"`
	Category   string `json:"category"`
	State      string `json:"state"`
	VDCMID     string `json:"vdcmId"`
	VDCMName   string `json:"vdcmName"`
	HAGroupID  string `json:"haGroupId,omitempty"`
	EntityID   string `json:"entityId,omitempty"`
	EntityName string `json:"entityName,omitempty"`
	// EntityNet is the real network endpoint of the entity when it is an SRT, RIST or Zixi input or output, in its short
	// form with its arrow (":34004", "→ 203.0.113.12:5000", "← 192.0.2.16:34001"; netendpoint.Endpoint.Text). The message
	// writes it after the entity name as "(net :34004)"; EntityName itself is unchanged, rules match on it.
	EntityNet string       `json:"entityNet,omitempty"`
	Subject   string       `json:"subject,omitempty"`
	OpenedAt  time.Time    `json:"openedAt"`
	ClearedAt *time.Time   `json:"clearedAt,omitempty"`
	Services  []ServiceRef `json:"services"`
}

// whereParts are the parts of Where: the vDCM, the entity with its network endpoint ("Output TS 3 (net :34004)") and the
// detail, which is the alarm's subject when Where carries it (a redundancy alarm's subject, or the subject of an alarm
// without an entity).
func (f AlarmFacts) whereParts() (vdcm, entity, detail string) {
	vdcm = f.VDCMName
	switch {
	case f.EntityName != "":
		entity = f.EntityName
		if f.EntityNet != "" {
			entity += " (net " + f.EntityNet + ")"
		}
		// A redundancy alarm's subject says which backup, which programme and which block of its chain failed.
		if f.Category == "redundancy" && f.Subject != "" {
			detail = f.Subject
		}
	case f.Subject != "":
		detail = f.Subject
	}
	return vdcm, entity, detail
}

// Where is "vDCM › entity" (or the alarm's subject).
func (f AlarmFacts) Where() string {
	vdcm, entity, detail := f.whereParts()
	parts := []string{}
	for _, p := range []string{vdcm, entity, detail} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " › ")
}

// Names of the monitor's backup alarms (internal/redundancy). The notifier matches rules on them as they are and shows
// them with DisplayName.
const (
	alarmRedundancyLost     = "redundancy_lost"
	alarmRedundancyDegraded = "redundancy_degraded"
	// subjectBackupLost is the marker the redundancy engine puts in the subject of the redundancy_lost alarm of a backup leg
	// (redundancy.groupSubject).
	subjectBackupLost = "Backup lost:"
)

// DisplayName is the name of the alarm in a message: "Backup degraded" for redundancy_degraded, "Backup lost" for the
// redundancy_lost alarm of a backup leg (its subject says so), the alarm's own name for everything else.
func (f AlarmFacts) DisplayName() string {
	switch {
	case f.Name == alarmRedundancyDegraded:
		return "Backup degraded"
	case f.Name == alarmRedundancyLost && strings.Contains(f.Subject, subjectBackupLost):
		return "Backup lost"
	}
	return f.Name
}

// AlarmEvent is one row of alarm_event with the alarm it belongs to.
type AlarmEvent struct {
	ID      int64
	At      time.Time
	Kind    string
	Payload json.RawMessage
	Alarm   AlarmFacts
}

// Schedule limits a rule to hours of the day.
type Schedule struct {
	TZ   string `json:"tz"`
	Days []int  `json:"days"` // ISO weekdays 1..7; empty: every day
	From string `json:"from"` // "HH:MM"
	To   string `json:"to"`   // "HH:MM" or "24:00"; from > to wraps past midnight
}

// Match are the conditions of a rule. Every condition that is set must hold;
// within a list any entry may hold.
type Match struct {
	MinSeverity      string    `json:"minSeverity,omitempty"`
	Events           []string  `json:"events,omitempty"` // open, flapping, cleared; empty: open
	Categories       []string  `json:"categories,omitempty"`
	ServiceTags      []string  `json:"serviceTags,omitempty"`
	VDCMIDs          []string  `json:"vdcmIds,omitempty"`
	HAGroupIDs       []string  `json:"haGroupIds,omitempty"`
	AlarmNamePattern string    `json:"alarmNamePattern,omitempty"` // regular expression, case-insensitive
	Schedule         *Schedule `json:"schedule,omitempty"`
}

// Rule is one notification rule.
type Rule struct {
	ID              string   `json:"id"`
	Position        int      `json:"position"`
	Name            string   `json:"name"`
	Enabled         bool     `json:"enabled"`
	Match           Match    `json:"match"`
	ChannelIDs      []string `json:"channelIds"`
	GroupWaitS      int      `json:"groupWaitSeconds"`
	RepeatS         int      `json:"repeatSeconds"` // 0: no reminders
	StopOnMatch     bool     `json:"stopOnMatch"`
	NotifyOnResolve bool     `json:"notifyOnResolve"`
}

// Item is one decision to tell a channel about an alarm.
type Item struct {
	DedupeKey string
	RuleID    string
	ChannelID string
	AlarmID   string
	Event     Event
	EventAt   time.Time
	ReadyAt   time.Time
	Facts     AlarmFacts
}

// DeliveryPayload is notification_delivery.payload: what the message is built
// from at send time.
type DeliveryPayload struct {
	Rule   string       `json:"rule"`
	Event  Event        `json:"event"`
	Alarms []AlarmFacts `json:"alarms"`
	Total  int          `json:"total"` // alarms in the group, which may exceed len(Alarms)
}

// MaxPayloadAlarms bounds the alarms stored per delivery; Total keeps the count.
const MaxPayloadAlarms = 100

// Delivery is a notification_delivery row.
type Delivery struct {
	ID            string
	CreatedAt     time.Time
	ChannelID     string
	RuleID        string
	Event         Event
	Status        string
	Attempts      int
	NextAttemptAt time.Time
	LastError     string
	Note          string
	Payload       DeliveryPayload
	SentAt        *time.Time
	AlarmCount    int
}

// Attempt is one send try.
type Attempt struct {
	DeliveryID string    `json:"deliveryId,omitempty"`
	At         time.Time `json:"at"`
	OK         bool      `json:"ok"`
	Error      string    `json:"error,omitempty"`
	HTTPStatus int       `json:"httpStatus,omitempty"`
	DurationMS int       `json:"durationMs"`
}

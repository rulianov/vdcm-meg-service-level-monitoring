// Package mask implements alarm masks: rules that stop a known alarm from
// being stored (and so from producing activity, health changes or
// notifications), either for one vDCM, for a service, or for a source and
// everything correlated to it.
//
// A rule has a selector (which alarm) and a scope (where):
//
// Selector. The vDCM alarm ID (alarmId) and/or the alarm name (the monitor's
// own alarms, such as ts_loss, have a name only). Both given: both must match.
// It can be narrowed by a PID, a port, and exact values of the alarm's
// measure detail (for example "Source IP"). The PID is read from the detail
// key PID, or from the alarm identity when the device puts it there (the last
// field of vdcm.RawAlarm.IdentityKey); the port from the identity's
// port number or from the port of the detail key TS ("0.0.0.0:25007").
//
// Scope, precisely:
//
//   - vdcm: alarms on one vDCM, optionally only those bound to one entity of it.
//   - service: alarms bound to any live member entity of the service, on any
//     vDCM the service spans.
//   - source: alarms bound to the given entity (normally a source or an input
//     of a service) and to everything correlated to it. The set is the entity,
//     plus every entity reachable from it over correlation links with status
//     auto or pinned (in either direction, transitively: the chain of vDCMs
//     the stream travels through), plus all live members of every service any
//     of those entities belongs to. See ExpandSource.
//
// Alarms that are not bound to an entity never match a source or service
// scope: they cannot be tied to the stream.
package mask

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Scope kinds.
const (
	ScopeSource  = "source"
	ScopeVDCM    = "vdcm"
	ScopeService = "service"
)

// Limits of the free-text and map fields of a rule.
const (
	MaxReasonLen = 500
	MaxNameLen   = 200
	MaxDetailKV  = 8
	MaxKVLen     = 100
)

// Selector says which alarm a rule is about.
type Selector struct {
	// AlarmID is the vDCM alarm type (alarm.type_id).
	AlarmID *int `json:"alarmId,omitempty"`
	// Name is the alarm name, compared without regard to case.
	Name   string            `json:"name,omitempty"`
	PID    *int              `json:"pid,omitempty"`
	Port   *int              `json:"port,omitempty"`
	Detail map[string]string `json:"detail,omitempty"`
}

// Target says where the rule applies. Only the fields of the kind are used.
type Target struct {
	Kind      string `json:"kind"`
	VDCMID    string `json:"vdcmId,omitempty"`
	EntityID  string `json:"entityId,omitempty"`
	ServiceID string `json:"serviceId,omitempty"`
}

// Rule is a stored mask.
type Rule struct {
	ID        string     `json:"id"`
	Selector  Selector   `json:"selector"`
	Scope     Target     `json:"scope"`
	Reason    string     `json:"reason"`
	CreatedBy string     `json:"createdBy"`
	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
	ExpiresAt *time.Time `json:"expiresAt"`
	Enabled   bool       `json:"enabled"`
	Hits      int64      `json:"hits"`
	LastHitAt *time.Time `json:"lastHitAt"`
}

// Rule states as shown to operators.
const (
	StatusActive   = "active"
	StatusDisabled = "disabled"
	StatusExpired  = "expired"
)

// Status says whether the rule is in force at now.
func (r Rule) Status(now time.Time) string {
	switch {
	case !r.Enabled:
		return StatusDisabled
	case r.ExpiresAt != nil && !r.ExpiresAt.After(now):
		return StatusExpired
	}
	return StatusActive
}

// Active reports whether the rule blocks alarms at now.
func (r Rule) Active(now time.Time) bool { return r.Status(now) == StatusActive }

// FieldError is one invalid input field.
type FieldError struct{ Field, Code, Message string }

// ValidationError lists everything wrong with an input.
type ValidationError struct{ Fields []FieldError }

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + ": " + f.Message
	}
	return strings.Join(parts, "; ")
}

func (e *ValidationError) add(field, msg string) {
	e.Fields = append(e.Fields, FieldError{Field: field, Code: "invalid", Message: msg})
}

// Input is what a client sends to create a rule or to preview one.
type Input struct {
	Selector  Selector   `json:"selector"`
	Scope     Target     `json:"scope"`
	Reason    string     `json:"reason"`
	ExpiresAt *time.Time `json:"expiresAt"`
}

// IsUUID reports whether s has the shape of a UUID.
func IsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// Normalise trims the text fields. It does not validate.
func (in *Input) Normalise() {
	in.Selector.Name = strings.TrimSpace(in.Selector.Name)
	in.Reason = strings.TrimSpace(in.Reason)
	if len(in.Selector.Detail) > 0 {
		d := make(map[string]string, len(in.Selector.Detail))
		for k, v := range in.Selector.Detail {
			d[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
		in.Selector.Detail = d
	}
	in.Scope.VDCMID = strings.ToLower(strings.TrimSpace(in.Scope.VDCMID))
	in.Scope.EntityID = strings.ToLower(strings.TrimSpace(in.Scope.EntityID))
	in.Scope.ServiceID = strings.ToLower(strings.TrimSpace(in.Scope.ServiceID))
}

// ValidateSelector checks the selector alone (used by the preview, which has no reason).
func ValidateSelector(s Selector) *ValidationError {
	ve := &ValidationError{}
	if s.AlarmID == nil && s.Name == "" {
		ve.add("selector", "give the alarm ID or the alarm name")
	}
	if s.AlarmID != nil && (*s.AlarmID < 0 || *s.AlarmID > 1<<20) {
		ve.add("selector.alarmId", "must be a non-negative alarm ID")
	}
	if utf8.RuneCountInString(s.Name) > MaxNameLen {
		ve.add("selector.name", "too long")
	}
	if s.PID != nil && (*s.PID < 0 || *s.PID > 8191) {
		ve.add("selector.pid", "a PID is between 0 and 8191")
	}
	if s.Port != nil && (*s.Port < 0 || *s.Port > 65535) {
		ve.add("selector.port", "a port is between 0 and 65535")
	}
	if len(s.Detail) > MaxDetailKV {
		ve.add("selector.detail", fmt.Sprintf("at most %d entries", MaxDetailKV))
	}
	for k, v := range s.Detail {
		if k == "" || utf8.RuneCountInString(k) > MaxKVLen || utf8.RuneCountInString(v) > MaxKVLen {
			ve.add("selector.detail", "keys must be non-empty and keys and values at most 100 characters")
			break
		}
	}
	if len(ve.Fields) == 0 {
		return nil
	}
	return ve
}

// ValidateTarget checks the shape of the scope (not that the references exist).
func ValidateTarget(t Target) *ValidationError {
	ve := &ValidationError{}
	switch t.Kind {
	case ScopeSource:
		if !IsUUID(t.EntityID) {
			ve.add("scope.entityId", "the source scope needs the entity of the source")
		}
	case ScopeVDCM:
		if !IsUUID(t.VDCMID) {
			ve.add("scope.vdcmId", "the device scope needs a device")
		}
		if t.EntityID != "" && !IsUUID(t.EntityID) {
			ve.add("scope.entityId", "not an entity ID")
		}
	case ScopeService:
		if !IsUUID(t.ServiceID) {
			ve.add("scope.serviceId", "the service scope needs a service")
		}
	default:
		ve.add("scope.kind", "must be source, vdcm or service")
	}
	if len(ve.Fields) == 0 {
		return nil
	}
	return ve
}

// Validate checks a create request.
func (in Input) Validate(now time.Time) *ValidationError {
	ve := &ValidationError{}
	if e := ValidateSelector(in.Selector); e != nil {
		ve.Fields = append(ve.Fields, e.Fields...)
	}
	if e := ValidateTarget(in.Scope); e != nil {
		ve.Fields = append(ve.Fields, e.Fields...)
	}
	if in.Reason == "" {
		ve.add("reason", "say why the alarm is masked")
	} else if utf8.RuneCountInString(in.Reason) > MaxReasonLen {
		ve.add("reason", fmt.Sprintf("at most %d characters", MaxReasonLen))
	}
	if in.ExpiresAt != nil && !in.ExpiresAt.After(now) {
		ve.add("expiresAt", "must be in the future")
	}
	if len(ve.Fields) == 0 {
		return nil
	}
	return ve
}

// Describe renders the selector for logs and audit entries.
func (s Selector) Describe() string {
	var parts []string
	if s.AlarmID != nil {
		parts = append(parts, "alarm "+strconv.Itoa(*s.AlarmID))
	}
	if s.Name != "" {
		parts = append(parts, strconv.Quote(s.Name))
	}
	if s.PID != nil {
		parts = append(parts, "PID "+strconv.Itoa(*s.PID))
	}
	if s.Port != nil {
		parts = append(parts, "port "+strconv.Itoa(*s.Port))
	}
	return strings.Join(parts, " ")
}

// Package auditcfg audits the alarm settings of every vDCM against a profile
// of required alarms and can switch the missing flags on
// (docs/ARCHITECTURE.md §5.12, task M6-08).
//
// An alarm reaches the monitor only when both enable and enableNorthbound are
// set on the device (docs/OPEN_QUESTIONS.md C-6), so the audit compares those
// two flags (plus, optionally, a minimum severity and debounce limits) with a
// named profile. The pure part is Audit; the rest stores the results, runs the
// audit hourly and on demand, raises a drift alarm, serves the read API and
// performs the remediation, which is the monitor's only write path.
package auditcfg

import (
	"errors"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

var (
	// ErrNotFound is returned when a profile or result does not exist.
	ErrNotFound = errors.New("not found")
	// ErrNoPrivilegedCredential is returned by remediation when the vDCM has no
	// privileged credential (or it cannot be decrypted). Nothing is sent.
	ErrNoPrivilegedCredential = errors.New("this device has no usable privileged credential")
)

// Scopes of a finding: the three alarm families, plus two pseudo scopes for
// profile options that are not alarms.
const (
	ScopeNode      = string(vdcm.ScopeNode)
	ScopeXgress    = string(vdcm.ScopeXgress)
	ScopeVMFP      = string(vdcm.ScopeVMFP)
	ScopeThumbnail = "thumbnail"
	ScopeOptions   = "options"
	// ScopeMetrics is RestConfig.ApiMetricsMode (REST metrics exposure). It is
	// not part of any profile; only the readiness flow (internal/readiness)
	// plans a change in this scope.
	ScopeMetrics = "metrics"
)

// Status says why a finding is not compliant.
type Status string

const (
	StatusCompliant Status = "compliant"
	// StatusDisabled: enable is off (northbound may be off too).
	StatusDisabled Status = "disabled"
	// StatusNorthboundOff: enabled on the device, but enableNorthbound is off,
	// so the alarm never reaches the REST API.
	StatusNorthboundOff Status = "northbound_off"
	StatusSeverityLow   Status = "severity_low"
	StatusDebounce      Status = "debounce_exceeded"
	// StatusMissing: the device has no such alarm (ID and name).
	StatusMissing Status = "missing"
	// StatusUnknown: the family could not be read, so nothing is known.
	StatusUnknown Status = "unknown"
	// StatusMismatch: a profile option (thumbnail, generateAlarms) differs.
	StatusMismatch Status = "mismatch"
)

// Item is one required alarm of a profile. It is matched by scope, ID and name.
type Item struct {
	AlarmID    int    `json:"alarmId"`
	Name       string `json:"name"`
	Scope      string `json:"scope"` // node, xgress or vmfp
	Enable     bool   `json:"enable"`
	Northbound bool   `json:"northbound"`
	// MinSeverity, when set, is the lowest acceptable severity on the device
	// (Information < Warning < Minor < Major < Critical).
	MinSeverity string `json:"minSeverity,omitempty"`
	// MaxDebounceBegin and MaxDebounceEnd, when set, are upper limits in seconds.
	MaxDebounceBegin *int `json:"maxDebounceBegin,omitempty"`
	MaxDebounceEnd   *int `json:"maxDebounceEnd,omitempty"`
}

// Options are profile-level expectations that are not alarms.
type Options struct {
	ThumbnailEnabled *bool  `json:"thumbnailEnabled,omitempty"`
	GenerateAlarms   string `json:"generateAlarms,omitempty"`
}

// Profile is a named list of required alarms.
type Profile struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	IsDefault   bool      `json:"isDefault"`
	Items       []Item    `json:"items"`
	Options     Options   `json:"options"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Setting is the state of one alarm (or option) as expected or as found. Only
// the fields that apply are set.
type Setting struct {
	Enable           *bool  `json:"enable,omitempty"`
	Northbound       *bool  `json:"enableNorthbound,omitempty"`
	Severity         string `json:"severity,omitempty"`
	DebounceBegin    *int   `json:"debounceBegin,omitempty"`
	DebounceEnd      *int   `json:"debounceEnd,omitempty"`
	ThumbnailEnabled *bool  `json:"thumbnailEnabled,omitempty"`
	GenerateAlarms   string `json:"generateAlarms,omitempty"`
	// RestMetricsMode is RestConfig.ApiMetricsMode (scope metrics).
	RestMetricsMode string `json:"restMetricsMode,omitempty"`
}

// Finding is the audit of one required alarm (or option) on one vDCM.
type Finding struct {
	Scope    string   `json:"scope"`
	AlarmID  int      `json:"alarmId"`
	Name     string   `json:"name"`
	Status   Status   `json:"status"`
	Problems []string `json:"problems"` // every reason, e.g. ["disabled","northbound_off"]
	Expected Setting  `json:"expected"`
	// Actual is nil when the alarm was not found or the family not read.
	Actual *Setting `json:"actual"`
	// Remediable: enable and enableNorthbound (or the thumbnail switch) can be
	// switched on with a documented PATCH. Severity, debounce and
	// generateAlarms are reported, never changed.
	Remediable bool `json:"remediable"`
}

// Compliant reports whether the finding needs no action.
func (f Finding) Compliant() bool { return f.Status == StatusCompliant }

// Result is the audit of one vDCM against one profile. It is what Audit
// returns; the service adds when it was checked.
type Result struct {
	ProfileID   string `json:"profileId"`
	ProfileName string `json:"profileName"`
	// Required is the number of findings, Compliant those that are fine,
	// Drifted those that are not, Unknown those that could not be judged
	// because the family was not readable.
	Required  int       `json:"required"`
	Compliant int       `json:"compliant"`
	Drifted   int       `json:"drifted"`
	Unknown   int       `json:"unknown"`
	Findings  []Finding `json:"findings"`
	Facts     Facts     `json:"facts"`
}

// Facts are the device values read next to the alarms.
type Facts struct {
	GenerateAlarms     string   `json:"generateAlarms,omitempty"`
	ThumbnailEnabled   *bool    `json:"thumbnailEnabled,omitempty"`
	NodeSendNorthbound *bool    `json:"nodeSendNorthbound,omitempty"`
	MissingFamilies    []string `json:"missingFamilies,omitempty"`
	Notes              []string `json:"notes,omitempty"`
}

// DriftedFindings returns the findings that are not compliant and were judged.
func (r Result) DriftedFindings() []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Status != StatusCompliant && f.Status != StatusUnknown {
			out = append(out, f)
		}
	}
	return out
}

// RunStatus is the outcome of an audit run.
type RunStatus string

const (
	// RunOK: every family needed by the profile was read.
	RunOK RunStatus = "ok"
	// RunPartial: some findings could not be judged (family not readable).
	RunPartial RunStatus = "partial"
	// RunError: nothing could be judged.
	RunError RunStatus = "error"
	// RunNever: reported for a vDCM that was never audited; not stored.
	RunNever RunStatus = "never"
)

// Stored is the latest result of one vDCM and profile as kept in the database.
type Stored struct {
	VDCMID      string     `json:"vdcmId"`
	ProfileID   string     `json:"profileId"`
	ProfileName string     `json:"profileName"`
	Status      RunStatus  `json:"status"`
	Error       string     `json:"error,omitempty"`
	CheckedAt   *time.Time `json:"checkedAt"`
	AttemptedAt *time.Time `json:"attemptedAt"`
	Trigger     string     `json:"trigger,omitempty"`
	Required    int        `json:"required"`
	Compliant   int        `json:"compliant"`
	Drifted     int        `json:"drifted"`
	Unknown     int        `json:"unknown"`
	Facts       Facts      `json:"facts"`
	Findings    []Finding  `json:"findings"`
}

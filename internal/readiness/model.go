// Package readiness answers "can the monitor see this vDCM?" and switches on
// what is missing: the alarms the monitor needs (enable and enableNorthbound),
// the thumbnail service and the metrics exposure of the REST agent
// (RestConfig.ApiMetricsMode).
//
// It owns no write path. The state comes from the stored alarm-settings audit
// (alarms, thumbnails) and from the stored last read of RestConfig (metrics),
// or from a live read with the read credential ("check now"). Switching on goes
// through internal/auditcfg: plan from a fresh read, the privileged credential
// only, one write per setting with read-before and verify-after, and an audit
// record per run (docs/API_SPEC.md §3.10a).
package readiness

import (
	"errors"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Item is one thing a vDCM needs for the monitor to see it.
type Item string

const (
	ItemAlarms     Item = "alarms"
	ItemThumbnails Item = "thumbnails"
	ItemMetrics    Item = "metrics"
)

// AllItems lists the items in display order.
var AllItems = []Item{ItemAlarms, ItemThumbnails, ItemMetrics}

func (i Item) valid() bool { return i == ItemAlarms || i == ItemThumbnails || i == ItemMetrics }

// Label is the name shown to people.
func (i Item) Label() string {
	switch i {
	case ItemAlarms:
		return "Alarms"
	case ItemThumbnails:
		return "Thumbnails"
	case ItemMetrics:
		return "Metrics exposure"
	}
	return string(i)
}

// State of an item.
type State string

const (
	StateOK          State = "ok"
	StateNeedsEnable State = "needs_enable"
	// StateUnknown: not read yet, or the read failed.
	StateUnknown State = "unknown"
	// StateNotSupported: the device (or the monitor's profile) has no such setting.
	StateNotSupported State = "not_supported"
)

// Reason codes of a state or a refusal.
const (
	ReasonNeverChecked   = "never_checked"
	ReasonNotRead        = "not_read"
	ReasonNoProfile      = "no_profile"
	ReasonOldRelease     = "release_too_old"
	ReasonVDCMDisabled   = "vdcm_disabled"
	ReasonRESTDown       = "rest_down"
	ReasonNoPrivileged   = "no_privileged_credential"
	ReasonNoMasterKey    = "no_master_key"
	ReasonBusy           = "busy"
	ReasonNotFound       = "not_found"
	ReasonReadFailed     = "read_failed"
	ReasonTimeout        = "timeout"
	ReasonRoleRequired   = "admin_required"
	ReasonCancelled      = "cancelled"
	reasonAlarmsOff      = "alarms_off"
	reasonThumbsOff      = "thumbnails_off"
	reasonMetricsOff     = "metrics_off"
	reasonCompliant      = "compliant"
	reasonSomeUnreadable = "some_unreadable"
)

// WantedMetricsMode is the ApiMetricsMode the monitor sets when it is
// Disabled: the documented mode for continuous polling (the data is loaded and
// parsed every 30 s in a separate thread, so a REST call is answered from the
// cache). A device already in SingleRequest or DataPreload is left alone.
const WantedMetricsMode = vdcm.ApiMetricsDataPreloadAndParse

// ItemState is the readiness of one item of one vDCM.
type ItemState struct {
	Item  Item   `json:"item"`
	Label string `json:"label"`
	State State  `json:"state"`
	// ReasonCode is a stable code; Reason is the sentence for people.
	ReasonCode string `json:"reasonCode,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// Current and Wanted are short descriptions of the setting as found (as last
	// read) and as the monitor wants it.
	Current string `json:"current,omitempty"`
	Wanted  string `json:"wanted,omitempty"`
	// Change says exactly what switching the item on would write ("" when nothing).
	Change string `json:"change,omitempty"`
	// Source is "audit" (stored alarm-settings audit), "rest_config" (stored read of RestConfig),
	// "live" (just read) or "none".
	Source    string     `json:"source"`
	CheckedAt *time.Time `json:"checkedAt"`
}

// VDCMRef identifies the device in a response.
type VDCMRef struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	MgmtHost string `json:"mgmtHost"`
	Enabled  bool   `json:"enabled"`
	// HasPrivilegedCredential is shown to engineers only.
	HasPrivilegedCredential *bool `json:"hasPrivilegedCredential,omitempty"`
}

// Readiness is the answer of GET /vdcms/{id}/readiness.
type Readiness struct {
	VDCM VDCMRef `json:"vdcm"`
	// Overall is ok when every item is ok, needs_enable when one needs it, else unknown.
	Overall State `json:"overall"`
	// CanEnable is true when switching on is possible now: the device is enabled, its REST
	// API is up and a privileged credential is stored. CanEnableCode / CanEnableReason say why not.
	CanEnable       bool        `json:"canEnable"`
	CanEnableCode   string      `json:"canEnableCode,omitempty"`
	CanEnableReason string      `json:"canEnableReason,omitempty"`
	Items           []ItemState `json:"items"`
	Checked         bool        `json:"checked"` // a live check was made for this response
}

// Run statuses.
type Status string

const (
	StatusDone       Status = "done"
	StatusUnchanged  Status = "unchanged"
	StatusFailed     Status = "failed"
	StatusUnverified Status = "unverified"
	// StatusPlanned is a dry run: the item would be switched on.
	StatusPlanned Status = "planned"
)

// ChangeDetail is one alarm (or setting) of an item.
type ChangeDetail struct {
	Scope  string `json:"scope"`
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
	Error  string `json:"error,omitempty"`
}

// ItemResult is the outcome of one item of a run.
type ItemResult struct {
	Item    Item   `json:"item"`
	Label   string `json:"label"`
	Status  Status `json:"status"`
	Message string `json:"message"`
	Before  string `json:"before,omitempty"`
	After   string `json:"after,omitempty"`
	// Changes lists the individual settings (the alarms) behind the item.
	Changes []ChangeDetail `json:"changes,omitempty"`
}

// Refusal says why a vDCM was not touched.
type Refusal struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// RunResult is the outcome of a run on one vDCM.
type RunResult struct {
	VDCM   VDCMRef `json:"vdcm"`
	DryRun bool    `json:"dryRun"`
	// Status is the worst item status (failed > unverified > done/planned > unchanged), or "refused".
	Status  string       `json:"status"`
	Refused *Refusal     `json:"refused,omitempty"`
	Items   []ItemResult `json:"items"`
	// Readiness is the state after a real run (stored values, refreshed by the run).
	Readiness *Readiness `json:"readiness,omitempty"`
}

// EnableRequest is the body of POST /vdcms/{id}/readiness/enable.
type EnableRequest struct {
	Items   []Item `json:"items"`
	Confirm bool   `json:"confirm"`
	Reason  string `json:"reason"`
	DryRun  bool   `json:"dryRun"`
}

// BulkRequest is the body of POST /vdcms/readiness/enable.
type BulkRequest struct {
	VDCMIDs []string `json:"vdcmIds"`
	EnableRequest
}

// BulkResult is the answer of the bulk call.
type BulkResult struct {
	DryRun  bool        `json:"dryRun"`
	Items   []Item      `json:"items"`
	Results []RunResult `json:"results"`
	Totals  BulkTotals  `json:"totals"`
}

// BulkTotals counts the vDCMs by outcome.
type BulkTotals struct {
	VDCMs      int `json:"vdcms"`
	Done       int `json:"done"`
	Unchanged  int `json:"unchanged"`
	Planned    int `json:"planned"`
	Failed     int `json:"failed"`
	Unverified int `json:"unverified"`
	Refused    int `json:"refused"`
}

// MaxBulk is the most vDCMs one bulk call accepts.
const MaxBulk = 50

// Errors.
var (
	// ErrInvalid wraps a problem with the request; the text names the field.
	ErrInvalid = errors.New("invalid request")
	// ErrNotFound: no such vDCM.
	ErrNotFound = errors.New("no such device")
)

// InvalidError is a request problem with the field it concerns.
type InvalidError struct{ Field, Message string }

func (e *InvalidError) Error() string { return e.Field + ": " + e.Message }
func (e *InvalidError) Unwrap() error { return ErrInvalid }

// RefusedError is returned by a single-vDCM call that was refused before the
// device was written to; the bulk call reports it per vDCM instead.
type RefusedError struct{ Refusal }

func (e *RefusedError) Error() string { return e.Message }

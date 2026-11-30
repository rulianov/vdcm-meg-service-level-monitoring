// Package actions lets an engineer switch the redundancy of a service by hand
// from the monitor: output backup (main to backup and back), the active input
// of a TS backup group, and the processing-service backup. The possible
// actions are computed from the stored path of the service and the in-device
// edges the discovery stored (plan.go); executing one re-validates it against
// the current path, re-reads the device through the adapter's write path
// (internal/adapter/vdcm/actions.go), verifies the result by reading the
// device again and writes an audit record (service.go, http.go).
//
// Nothing here talks to a device except through the vdcm.Writer, which is
// built from the privileged ("Rest user") credential and has its own allow-list.
package actions

import "time"

// Kinds of action (docs/API_SPEC.md §3.3, "Redundancy actions").
const (
	// KindSwitchLeg selects the leg (main, backup or alternate input) that
	// feeds an output service, or hands the service to the other device of a
	// main/backup pair (level "device", not available).
	KindSwitchLeg = "switch_leg"
	// KindActivateInput selects the active TS of a source that has TS backup.
	KindActivateInput = "activate_input"
	// KindSwitchProcessing selects the leg that feeds a processing service.
	KindSwitchProcessing = "switch_processing"
)

// Levels of the redundancy an action works on.
const (
	LevelInput      = "input"
	LevelOutput     = "output"
	LevelProcessing = "processing"
	LevelDevice     = "device"
)

// Reason codes of an unavailable action.
const (
	ReasonDeviceUnreachable = "device_unreachable"
	ReasonDeviceDisabled    = "device_disabled"
	ReasonNoCredential      = "no_privileged_credential"
	ReasonAlreadyActive     = "already_active"
	ReasonAmbiguous         = "ambiguous"
	ReasonNotSupported      = "not_supported"
	// ReasonActiveActive: the device is one of an active/active pair (ha_group.mode). Both devices carry the
	// service, so there is no active leg to hand over and the switch is not offered.
	ReasonActiveActive = "active_active"
)

// Where an execution was requested from (ExecuteRequest.Via, audit field "via").
const (
	ViaPath  = "path"
	ViaPanel = "panel"
	ViaAPI   = "api"
)

// Outcome statuses of an execution.
const (
	// StatusDone: the device reports the requested state (also when it was
	// there already and nothing was sent).
	StatusDone = "done"
	// StatusFailed: the request was refused, or the device did not take it.
	StatusFailed = "failed"
	// StatusUnverified: the request was accepted but the device did not show
	// the new state while it was being read back.
	StatusUnverified = "unverified"
)

// Leg is one side of a switch: a role in the redundancy and the input behind it.
type Leg struct {
	// Role is main, backup or alternate.
	Role string `json:"role"`
	// Label is the display name of the input, for example "IN 233.33.1.2:50000".
	Label string `json:"label"`
	// EntityID is the entity of the input; empty when the leg has none.
	EntityID string `json:"entityId,omitempty"`
}

// EntityRef names the thing an action works on.
type EntityRef struct {
	EntityID string `json:"entityId"`
	Kind     string `json:"kind"`
	Label    string `json:"label"`
}

// Action is one thing an engineer can do to a service.
type Action struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Level string `json:"level"`
	// ServiceID is the service whose plan the action came from: the member of a merged service that owns it. Run the
	// action through that service's URL.
	ServiceID string `json:"serviceId"`
	// Title is the button text: "Use input IN 233.33.1.2:50000 on MUX 01".
	Title string `json:"title"`
	// Description says what changes on which device.
	Description string `json:"description"`

	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	// Entity is what the switch belongs to: the source with TS backup, the
	// output or processing service, or the device of a pair.
	Entity EntityRef `json:"entity"`
	// From is the leg that carries the service now (may be zero when unknown),
	// To the leg the action activates.
	From Leg `json:"from"`
	To   Leg `json:"to"`
	// CurrentlyActive is true when the target already carries the service.
	CurrentlyActive bool `json:"currentlyActive"`
	// ActiveBasis says how the carrying leg of this switch is known: "rest" or "gauge" (the live state of the
	// redundancy group, as the header of the Path tab reads it) or "edge" (the in-device edge of the last inventory,
	// which may be minutes old: the plan has no live state for this switch). Absent for a device switch.
	ActiveBasis string `json:"activeBasis,omitempty"`
	// HopLeg and HopActive describe the device in the service path: a hop on
	// the backup leg that is not active is a standby device.
	HopLeg    string `json:"hopLeg"`
	HopActive bool   `json:"hopActive"`
	// HAMode is "active_active" when the device is one of an active/active pair: both devices carry the service,
	// so HopActive false means the device is not carrying (down), not that it is a standby. Absent otherwise.
	HAMode string `json:"haMode,omitempty"`

	Available  bool     `json:"available"`
	ReasonCode string   `json:"reasonCode,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`

	// plan is what Execute needs and the API does not show.
	plan execPlan
}

// execPlan identifies the target on the device by native IDs.
type execPlan struct {
	mechanism string // mechTS, mechOutput, mechProcessing, mechDevice
	// ownerNative is the output/processing service ID, or the main source of a TS backup group.
	ownerNative string
	// targetNative is the source ID of the leg to activate.
	targetNative string
	// labels maps the native ID of a leg to its display label and role.
	legs map[string]Leg
}

const (
	mechTS         = "ts_backup"
	mechOutput     = "output_service"
	mechProcessing = "processing_service"
	mechDevice     = "device"
)

// ListResponse is the body of GET /services/{id}/actions.
type ListResponse struct {
	ServiceID   string    `json:"serviceId"`
	PathVersion int       `json:"pathVersion"`
	ComputedAt  time.Time `json:"computedAt"`
	// LiveAt is the moment the live state the list was planned from was read (the liveAt of the path); absent when
	// the plan had no live state (every switch then reads the inventory's edges, ActiveBasis "edge").
	LiveAt *time.Time `json:"liveAt,omitempty"`
	// CanExecute says whether the caller's role may run the actions; the list
	// is shown read-only to operators.
	CanExecute bool     `json:"canExecute"`
	Items      []Action `json:"items"`
	Total      int      `json:"total"`
}

// ExecuteRequest is the body of POST /services/{id}/actions/{actionId}.
type ExecuteRequest struct {
	// Confirm must be true to execute (not needed for a dry run).
	Confirm bool `json:"confirm"`
	// Reason is an optional note of the operator (at most 500 characters); it is written to the audit log when given.
	Reason string `json:"reason,omitempty"`
	// Via says where the request came from: "path" (the switch on the path diagram) or "panel" (the Redundancy
	// actions panel). Empty means a direct API call. It is written to the audit log.
	Via string `json:"via,omitempty"`
	// DryRun re-validates and reads the device but sends nothing.
	DryRun bool `json:"dryRun"`
}

// State is the redundancy state of the switch as the device reports it.
type State struct {
	Active Leg   `json:"active"`
	Legs   []Leg `json:"legs"`
	// Raw facts of the device, for the audit: activeBackupTS or active sources.
	Detail string `json:"detail,omitempty"`
}

// Outcome is the body returned after an execution.
type Outcome struct {
	Status string `json:"status"`
	// DryRun is true when nothing was sent.
	DryRun bool `json:"dryRun"`
	// Changed is true when a request was sent to the device.
	Changed bool   `json:"changed"`
	Message string `json:"message"`
	Action  Action `json:"action"`
	Before  *State `json:"before,omitempty"`
	After   *State `json:"after,omitempty"`
	// Payload is the JSON body that was (or, for a dry run, would be) sent.
	Payload  string    `json:"payload,omitempty"`
	Warnings []string  `json:"warnings,omitempty"`
	At       time.Time `json:"at"`
}

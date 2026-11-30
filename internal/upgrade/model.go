// Package upgrade upgrades the software of vDCMs from the monitor (docs/DESIGN_VDCM_UPGRADE.md):
// packages uploaded from the browser in resumable chunks (files.go), a plan that orders the devices
// by strategy (plan.go), and a job that runs that plan device by device as a state machine persisted
// in the database (engine.go, store.go), so that it resumes after the monitor restarts.
//
// Every step that changes a device goes through the adapter's Upgrader (internal/adapter/vdcm/
// upgrade.go), which is built from the privileged credential only and has its own allow-list. A job
// is created as a dry run first (pre-flight only, nothing written); the real run needs the
// administrator role, the privileged credential of every device and an explicit confirmation, and
// is audited.
package upgrade

import (
	"errors"
	"time"
)

// Strategy says in which order the devices of a job are upgraded.
type Strategy string

const (
	// StrategySingle upgrades exactly one device.
	StrategySingle Strategy = "single"
	// StrategyHARolling upgrades the standby device of each HA pair first, verifies it, waits for the
	// switch-over and then upgrades the other device. Standalone devices follow one at a time.
	StrategyHARolling Strategy = "ha_rolling"
	// StrategyRolling upgrades the devices in batches of at most MaxUnavailable, never both devices of
	// a pair in one batch, standby devices before active ones.
	StrategyRolling Strategy = "rolling"
	// StrategyBulk upgrades every device at the same time. Services go off air; it needs an
	// explicit acknowledgement.
	StrategyBulk Strategy = "bulk"
)

func (s Strategy) valid() bool {
	switch s {
	case StrategySingle, StrategyHARolling, StrategyRolling, StrategyBulk:
		return true
	}
	return false
}

// Switchover says what happens before the active device of a pair is upgraded.
type Switchover string

const (
	// SwitchoverGate pauses the job until the device to upgrade is no longer the active one (an
	// operator switches the services over, on the device or with the redundancy actions of the
	// monitor) and someone presses Continue. The default.
	SwitchoverGate Switchover = "gate"
	// SwitchoverFailover upgrades the active device without waiting: the pair's own redundancy is
	// expected to fail over when the device restarts. Services see the failover.
	SwitchoverFailover Switchover = "rely_on_failover"
)

// FailurePolicy says what a failed device does to the rest of the job.
type FailurePolicy string

const (
	// FailStop stops the job at the first failed device (devices already running finish). Default.
	FailStop FailurePolicy = "stop"
	// FailContinue goes on with the other devices; a failed device of a pair still stops that pair.
	FailContinue FailurePolicy = "continue"
)

// Options of a job.
type Options struct {
	Strategy Strategy `json:"strategy"`
	// MaxUnavailable is the batch size of a rolling upgrade (default 1).
	MaxUnavailable int `json:"maxUnavailable,omitempty"`
	// SoakSeconds is how long a device must stay healthy after its upgrade before the next batch
	// starts (absent: 300; 0: no soak).
	SoakSeconds *int          `json:"soakSeconds,omitempty"`
	OnFailure   FailurePolicy `json:"onFailure,omitempty"`
	Switchover  Switchover    `json:"switchover,omitempty"`
	// AllowOpenAlarms lets the pre-flight pass a device with open critical alarms.
	AllowOpenAlarms bool `json:"allowOpenAlarms,omitempty"`
	// AcknowledgeOnAir is the explicit "services will go off air" of a bulk upgrade (and of
	// rely_on_failover); the job is refused without it.
	AcknowledgeOnAir bool `json:"acknowledgeOnAir,omitempty"`
	// CleanupDevice deletes the package from the device after a verified upgrade (default true).
	CleanupDevice *bool `json:"cleanupDevice,omitempty"`
	// RebootTimeoutSeconds bounds the wait for the device to come back (default 1800).
	RebootTimeoutSeconds int `json:"rebootTimeoutSeconds,omitempty"`
}

// Defaults.
const (
	DefaultSoak          = 300
	DefaultRebootTimeout = 1800
	MaxDevices           = 50
)

func (o Options) soak() time.Duration {
	if o.SoakSeconds == nil {
		return DefaultSoak * time.Second
	}
	return time.Duration(max(*o.SoakSeconds, 0)) * time.Second
}

func (o Options) rebootTimeout() time.Duration {
	if o.RebootTimeoutSeconds <= 0 {
		return DefaultRebootTimeout * time.Second
	}
	return time.Duration(o.RebootTimeoutSeconds) * time.Second
}

func (o Options) cleanupDevice() bool { return o.CleanupDevice == nil || *o.CleanupDevice }

// withDefaults fills the zero values.
func (o Options) withDefaults() Options {
	if o.MaxUnavailable <= 0 {
		o.MaxUnavailable = 1
	}
	if o.SoakSeconds == nil || *o.SoakSeconds < 0 {
		soak := DefaultSoak
		if o.SoakSeconds != nil {
			soak = 0
		}
		o.SoakSeconds = &soak
	}
	if o.OnFailure == "" {
		o.OnFailure = FailStop
	}
	if o.Switchover == "" {
		o.Switchover = SwitchoverGate
	}
	if o.RebootTimeoutSeconds <= 0 {
		o.RebootTimeoutSeconds = DefaultRebootTimeout
	}
	return o
}

// JobState is the state of a job.
type JobState string

const (
	// JobPlanned: created (dry run done or not), waiting for the operator to start it.
	JobPlanned JobState = "planned"
	// JobScheduled: started for a time in the future (a maintenance window).
	JobScheduled JobState = "scheduled"
	JobRunning   JobState = "running"
	// JobPaused: waiting for an operator (switch-over gate, or paused by hand).
	JobPaused    JobState = "paused"
	JobSucceeded JobState = "succeeded"
	JobFailed    JobState = "failed"
	JobCancelled JobState = "cancelled"
)

// Final reports whether the job can no longer change.
func (s JobState) Final() bool { return s == JobSucceeded || s == JobFailed || s == JobCancelled }

// Phase is the step a device is at. The order is the order of the state machine.
type Phase string

const (
	PhasePending   Phase = "pending"
	PhasePreflight Phase = "preflight"
	PhaseBackup    Phase = "backup"
	PhaseUpload    Phase = "upload"
	PhaseInstall   Phase = "install"
	PhaseRestart   Phase = "restart" // waiting for the device to come back
	PhaseVerify    Phase = "verify"
	PhaseSoak      Phase = "soak"
	PhaseCleanup   Phase = "cleanup"
	PhaseDone      Phase = "done"
)

// Phases lists the phases in order (the UI draws them as steps).
var Phases = []Phase{PhasePending, PhasePreflight, PhaseBackup, PhaseUpload, PhaseInstall, PhaseRestart, PhaseVerify, PhaseSoak, PhaseCleanup, PhaseDone}

// TargetState is the state of one device of a job.
type TargetState string

const (
	TargetWaiting TargetState = "waiting"
	TargetRunning TargetState = "running"
	// TargetGate: the device is the active one of its pair and the job waits for the switch-over.
	TargetGate      TargetState = "awaiting_switchover"
	TargetSucceeded TargetState = "succeeded"
	TargetFailed    TargetState = "failed"
	TargetSkipped   TargetState = "skipped"
	TargetCancelled TargetState = "cancelled"
)

func (s TargetState) final() bool {
	return s == TargetSucceeded || s == TargetFailed || s == TargetSkipped || s == TargetCancelled
}

// Job is one upgrade of one or more devices with one package.
type Job struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	PackageID string   `json:"packageId"`
	Package   *Package `json:"package,omitempty"`
	Options   Options  `json:"options"`
	State     JobState `json:"state"`
	// Message says why the job is paused, failed or cancelled.
	Message     string     `json:"message,omitempty"`
	Reason      string     `json:"reason"`
	CreatedBy   string     `json:"createdBy"`
	CreatedAt   time.Time  `json:"createdAt"`
	StartedBy   string     `json:"startedBy,omitempty"`
	StartAt     *time.Time `json:"startAt,omitempty"` // scheduled start
	StartedAt   *time.Time `json:"startedAt,omitempty"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
	WindowID    string     `json:"maintenanceWindowId,omitempty"`
	Targets     []Target   `json:"targets"`
	Preflight   *Preflight `json:"preflight,omitempty"`
	CurrentWave int        `json:"currentWave"`
}

// Target is one device of a job.
type Target struct {
	VDCMID   string `json:"vdcmId"`
	Name     string `json:"name"`
	MgmtHost string `json:"mgmtHost"`
	// Wave is the 0-based batch; devices of one wave run at the same time.
	Wave int `json:"wave"`
	// HAGroupID and HARole describe the pair the device belongs to ("" and standalone otherwise).
	HAGroupID   string `json:"haGroupId,omitempty"`
	HAGroupName string `json:"haGroupName,omitempty"`
	HARole      string `json:"haRole"`
	// WasActive is whether the device carried the services when the plan was made (nil: unknown).
	WasActive *bool `json:"wasActive"`
	// NeedsSwitchover: the device is (or may be) the active one of an active/standby pair, so with
	// the switch-over gate the job pauses before it until the device is no longer active.
	NeedsSwitchover bool        `json:"needsSwitchover"`
	Phase           Phase       `json:"phase"`
	State           TargetState `json:"state"`
	// Progress is 0-100 within the phase where the device reports one (upload, install).
	Progress      int        `json:"progress"`
	Message       string     `json:"message,omitempty"`
	VersionBefore string     `json:"versionBefore,omitempty"`
	VersionAfter  string     `json:"versionAfter,omitempty"`
	BackupID      string     `json:"backupId,omitempty"`
	StartedAt     *time.Time `json:"startedAt,omitempty"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
	// PhaseSince is when the current phase began (soak and restart timers count from it).
	PhaseSince *time.Time `json:"phaseSince,omitempty"`
	// DevicePackage is the name of the package on the device after the upload (for the cleanup).
	DevicePackage string `json:"devicePackage,omitempty"`
}

// PackageState is the state of an uploaded package.
type PackageState string

const (
	PackageUploading PackageState = "uploading"
	PackageReady     PackageState = "ready"
	PackageFailed    PackageState = "failed"
)

// Package is an upgrade file kept by the monitor.
type Package struct {
	ID       string       `json:"id"`
	FileName string       `json:"fileName"`
	Size     int64        `json:"sizeBytes"`
	Received int64        `json:"receivedBytes"`
	State    PackageState `json:"state"`
	// ExpectedSHA256 is the checksum the uploader typed (from the release notes); SHA256 is the one
	// computed from the bytes received.
	ExpectedSHA256 string     `json:"expectedSha256,omitempty"`
	SHA256         string     `json:"sha256,omitempty"`
	Version        string     `json:"version,omitempty"` // the version the uploader says the package installs
	Error          string     `json:"error,omitempty"`
	CreatedBy      string     `json:"createdBy"`
	CreatedAt      time.Time  `json:"createdAt"`
	CompletedAt    *time.Time `json:"completedAt,omitempty"`
	// InUse lists the jobs that are not finished and use the package (it cannot be deleted then).
	InUse []string `json:"inUse,omitempty"`
}

// Backup is a configuration backup pulled from a device before its upgrade (or by hand).
type Backup struct {
	ID        string    `json:"id"`
	VDCMID    string    `json:"vdcmId"`
	JobID     string    `json:"jobId,omitempty"`
	FileName  string    `json:"fileName"`
	Size      int64     `json:"sizeBytes"`
	SHA256    string    `json:"sha256"`
	Version   string    `json:"version,omitempty"`
	CreatedBy string    `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
}

// Event is one line of a job's log.
type Event struct {
	At      time.Time `json:"at"`
	VDCMID  string    `json:"vdcmId,omitempty"`
	Level   string    `json:"level"` // info, warning, error
	Message string    `json:"message"`
}

// Errors.
var (
	ErrInvalid  = errors.New("invalid request")
	ErrNotFound = errors.New("not found")
	// ErrConflict: the request does not fit the state (a job already running on the device, a
	// package in use).
	ErrConflict = errors.New("conflict")
)

// InvalidError is a request problem with the field it concerns.
type InvalidError struct{ Field, Message string }

func (e *InvalidError) Error() string { return e.Field + ": " + e.Message }
func (e *InvalidError) Unwrap() error { return ErrInvalid }

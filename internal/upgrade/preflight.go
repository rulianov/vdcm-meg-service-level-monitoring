package upgrade

import "time"

// CheckStatus is the outcome of one pre-flight check.
type CheckStatus string

const (
	CheckPass CheckStatus = "pass"
	// CheckWarn does not block; the operator reads it before starting.
	CheckWarn CheckStatus = "warn"
	// CheckFail blocks the device (and with the stop policy the job).
	CheckFail CheckStatus = "fail"
	// CheckUnknown could not be judged (the device does not report it); it does not block.
	CheckUnknown CheckStatus = "unknown"
)

// Check ids, stable for the UI.
const (
	CheckEnabled     = "enabled"
	CheckCredential  = "credential"
	CheckReachable   = "reachable"
	CheckVersion     = "version"
	CheckPackage     = "package"
	CheckDisk        = "device_disk"
	CheckAlarms      = "alarms"
	CheckServices    = "services"
	CheckHA          = "ha"
	CheckPartner     = "partner"
	CheckMaintenance = "maintenance"
	CheckBusy        = "busy"
	CheckBackup      = "backup"
)

// Check is one pre-flight check of one device.
type Check struct {
	ID      string      `json:"id"`
	Label   string      `json:"label"`
	Status  CheckStatus `json:"status"`
	Message string      `json:"message"`
}

// DevicePreflight is the pre-flight of one device.
type DevicePreflight struct {
	VDCMID string  `json:"vdcmId"`
	Name   string  `json:"name"`
	OK     bool    `json:"ok"`
	Checks []Check `json:"checks"`
	// Facts read live (empty when the device could not be read).
	SoftwareVersion string `json:"softwareVersion,omitempty"`
	OSVersion       string `json:"osVersion,omitempty"`
	FreeDiskBytes   *int64 `json:"freeDiskBytes,omitempty"`
}

// Preflight is the result of the pre-flight of a job (the dry run).
type Preflight struct {
	At      time.Time         `json:"at"`
	OK      bool              `json:"ok"`
	Devices []DevicePreflight `json:"devices"`
}

func (d *DevicePreflight) add(id, label string, st CheckStatus, msg string) {
	d.Checks = append(d.Checks, Check{ID: id, Label: label, Status: st, Message: msg})
}

func (d *DevicePreflight) finish() {
	d.OK = true
	for _, c := range d.Checks {
		if c.Status == CheckFail {
			d.OK = false
		}
	}
}

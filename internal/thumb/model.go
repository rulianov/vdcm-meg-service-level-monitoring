// Package thumb serves live thumbnails of a service: the picture of its input,
// of the stream between its stages and of its output, taken by the vDCM at the
// moment a viewer looks (docs/ARCHITECTURE.md §5.10, task M6-01).
//
// A vDCM captures a picture only when asked, and only ten captures can run on
// a device at once, so many viewers must never mean many captures:
//
//   - every request to a device goes through the adapter's read client and
//     carries the `runtime` query parameter (vdcm.ThumbnailRef.Query);
//   - one capture per stream is shared by all viewers: a short cache plus
//     request coalescing (cache.go);
//   - captures per device are bounded in number at a time and per second, and
//     a device that fails is left alone for a few seconds (internal/devgate);
//   - when a capture fails the last good picture is served, marked stale.
//
// Nothing is stored in PostgreSQL and no picture is kept beyond memory. The
// browser never learns a device address or credential: it asks this package
// for a position of a service (plan.go) and gets bytes back.
package thumb

import (
	"time"

	"vdcm-monitor/internal/netendpoint"
)

// Reason codes: why a position has no picture. They are part of the API.
const (
	// ReasonDisabled: an administrator switched thumbnails off (setting "thumbnails").
	ReasonDisabled = "thumbnails_disabled"
	// ReasonDeviceDisabled: thumbnail generation is off on the vDCM.
	ReasonDeviceDisabled = "device_thumbnails_disabled"
	// ReasonDeviceUnreachable: the vDCM does not answer.
	ReasonDeviceUnreachable = "device_unreachable"
	// ReasonUnsupportedKind: the vDCM offers no thumbnail for this kind of entity or stream type.
	ReasonUnsupportedKind = "unsupported_kind"
	// ReasonNoAddress: the stream's transport address is not known, so it cannot be asked for.
	ReasonNoAddress = "no_address"
	// ReasonNoVideo: the vDCM has no picture for the stream (no video, not flowing, or not found).
	ReasonNoVideo = "no_video"
	// ReasonFetchFailed: the vDCM answered with an error or something that is not a picture.
	ReasonFetchFailed = "fetch_failed"
	// ReasonBusy: the limits protecting the device are reached; try again shortly.
	ReasonBusy = "busy"
	// ReasonTimeout: the vDCM did not answer in time.
	ReasonTimeout = "timeout"
	// ReasonNoCredential: the monitor has no usable read credential for the vDCM.
	ReasonNoCredential = "no_credential"
	// ReasonNotPermitted: the monitor's account on the vDCM may not read thumbnails.
	ReasonNotPermitted = "not_permitted"
)

// ReasonText is the sentence the UI shows for a reason code.
func ReasonText(code string) string {
	switch code {
	case ReasonDisabled:
		return "Thumbnails are switched off by an administrator."
	case ReasonDeviceDisabled:
		return "Thumbnail generation is disabled on this device. Enable it in the device's thumbnail settings (the alarm-settings audit can do it)."
	case ReasonDeviceUnreachable:
		return "The device is not reachable."
	case ReasonUnsupportedKind:
		return "The device offers no thumbnail for this kind of stream."
	case ReasonNoAddress:
		return "The stream's address is not known, so the device cannot be asked for its picture."
	case ReasonNoVideo:
		return "The device has no picture for this stream: it carries no video, is not flowing, or was not found."
	case ReasonFetchFailed:
		return "The device could not produce a picture."
	case ReasonBusy:
		return "The device is busy with other pictures; try again in a moment."
	case ReasonTimeout:
		return "The device did not answer in time."
	case ReasonNoCredential:
		return "The monitor has no usable read credential for this device."
	case ReasonNotPermitted:
		return "The monitor's account on this device may not read thumbnails."
	}
	return "No picture is available."
}

// Sides of a position.
const (
	SideInput  = "input"
	SideOutput = "output"
)

// Scopes of a position's picture.
const (
	// ScopeStream: the whole TS of the source or output.
	ScopeStream = "stream"
	// ScopeService: the one service of the monitored service inside that TS.
	ScopeService = "service"
)

// Position is one place on the path of a service where a picture may be taken.
// ID is the ID of the entity, stable while the entity exists, and addresses
// the image: GET /services/{id}/thumbnails/{position}/image.
type Position struct {
	ID       string `json:"id"`
	Stage    int    `json:"stage"`
	Side     string `json:"side"`
	Leg      string `json:"leg"`
	Role     string `json:"role"`
	Active   bool   `json:"active"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	EntityID string `json:"entityId"`
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Protocol string `json:"protocol,omitempty"`
	// Endpoint is the real network endpoint of the input or output (path.EntityRef.Endpoint); absent for the rest.
	Endpoint *netendpoint.Endpoint `json:"endpoint,omitempty"`
	Health   string                `json:"health"`
	Scope    string                `json:"scope,omitempty"`

	Supported  bool   `json:"supported"`
	Reason     string `json:"reason,omitempty"`
	ReasonText string `json:"reasonText,omitempty"`
	// Last is the outcome of the latest capture of this stream, when there was one recently.
	Last *Outcome `json:"last,omitempty"`
}

// Outcome is what the latest capture of a stream gave.
type Outcome struct {
	At     time.Time `json:"at"`
	OK     bool      `json:"ok"`
	Reason string    `json:"reason,omitempty"`
}

// Listing answers GET /services/{id}/thumbnails.
type Listing struct {
	ServiceID string `json:"serviceId"`
	// Enabled is false when thumbnails are switched off for the whole monitor.
	Enabled bool `json:"enabled"`
	// RefreshSeconds is the pace at which an open page asks for new pictures.
	RefreshSeconds int        `json:"refreshSeconds"`
	PathVersion    int        `json:"pathVersion"`
	Positions      []Position `json:"positions"`
}

// Error is a failed capture with its reason code.
type Error struct {
	Code string
	// Detail is for logs and the problem document; it never contains an address.
	Detail string
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return e.Code + ": " + e.Detail
	}
	return e.Code
}

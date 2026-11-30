// Package pids serves the PID list of an input or output on demand: the programmes of the TS with PMT, PCR and
// elementary streams, and, as a second read, the bit rate of every PID. Both are what the vDCM reports at the moment
// a viewer looks (docs/DESIGN_PID_LIST.md).
//
// Nothing is stored. Every request to a device is a read-only GET through the adapter's read client; the browser
// never learns a device address or credential:
//
//   - one device read is shared by every viewer of the same entity: a short cache (structure 30 s, bit rates 5 s)
//     and request coalescing (service.go);
//   - reads per device are bounded in number at a time and per second, and a device that fails is left alone for a
//     few seconds (internal/devgate, the same gate as the thumbnails);
//   - when a read fails the last good answer is served for up to two minutes, marked stale;
//   - the alarm join (alarms.go) is a database read, never a device call.
//
// The structure and the bit rates are two routes so that a window can draw the structure first and fill the bit rates
// when they arrive. The package never writes to a device: the adapter has no method for the PUT of a TS's PID list or
// for the bit rate reset.
package pids

import (
	"errors"
	"time"

	"vdcm-monitor/internal/netendpoint"
)

// Reason codes: why an entity has no PID list. They are part of the API (errors[0].code of the problem document).
const (
	// ReasonDisabled: an administrator switched the PID list off (setting "pids").
	ReasonDisabled = "disabled"
	// ReasonNoEntity: the monitor has no such entity.
	ReasonNoEntity = "no_entity"
	// ReasonNotSupported: the kind of entity has no PID list, or the device does not offer it (404, 410, 405).
	ReasonNotSupported = "not_supported"
	// ReasonDeviceUnreachable: the vDCM is disabled in the registry, its REST API is down, or it does not answer.
	ReasonDeviceUnreachable = "device_unreachable"
	// ReasonNoCredential: the monitor has no usable read credential for the vDCM.
	ReasonNoCredential = "no_credential"
	// ReasonNotPermitted: the monitor's account on the vDCM may not read PID lists (403, or the device refuses it).
	ReasonNotPermitted = "not_permitted"
	// ReasonConflict: the device answered 409 Conflict.
	ReasonConflict = "device_conflict"
	// ReasonBusy: the limits protecting the device are reached, or the device is busy; try again shortly.
	ReasonBusy = "busy"
	// ReasonTimeout: the vDCM did not answer in time.
	ReasonTimeout = "timeout"
	// ReasonBadAnswer: the vDCM answered with something that is not a PID list.
	ReasonBadAnswer = "bad_answer"
	// ReasonFetchFailed: the vDCM failed on the request (HTTP 5xx).
	ReasonFetchFailed = "fetch_failed"
)

// Warning codes of a Structure or Bitrates answer (additive; `warnings` is always a list).
const (
	// WarnIgnoredEntries: the device sent entries that could not be used; they are left out.
	WarnIgnoredEntries = "ignored_entries"
	// WarnNoPIDRates (bit rates only): the device answered but sent no per-PID rows at all, only the totals, if that.
	WarnNoPIDRates = "no_pid_rates"
)

// ReasonText is the sentence the UI shows for a reason code.
func ReasonText(code string) string {
	switch code {
	case ReasonDisabled:
		return "The PID list is switched off by an administrator."
	case ReasonNoEntity:
		return "No such input or output."
	case ReasonNotSupported:
		return "The device offers no PID list for this kind of stream."
	case ReasonDeviceUnreachable:
		return "The device is not reachable."
	case ReasonNoCredential:
		return "The monitor has no usable read credential for this device."
	case ReasonNotPermitted:
		return "The monitor's account on this device may not read the PID list. A REST user account with read access is needed for this feature: store one as the device's read account."
	case ReasonConflict:
		return "The device reported a conflict while reading the PID list; try again."
	case ReasonBusy:
		return "The device is busy; try again in a moment."
	case ReasonTimeout:
		return "The device did not answer in time."
	case ReasonBadAnswer:
		return "The device sent a PID list that could not be read."
	case ReasonFetchFailed:
		return "The device could not read the PID list."
	}
	return "No PID list is available."
}

// Sides of an entity.
const (
	SideInput  = "input"
	SideOutput = "output"
)

// Errors a caller maps to a status.
var (
	// ErrNoEntity: the monitor has no such entity.
	ErrNoEntity = errors.New("pids: no such entity")
	// ErrNoCredential is what a ReaderSource returns for a vDCM without a usable read credential.
	ErrNoCredential = errors.New("pids: no usable read credential")
)

// Error is a failed read with its reason code.
type Error struct {
	Code string
	// Detail is for logs; it never contains an address or a credential.
	Detail string
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return e.Code + ": " + e.Detail
	}
	return e.Code
}

// ---- the response of GET /entities/{id}/pids ------------------------------

// TSInfo is what the monitor knows of the TS itself (ON ID and TS ID of the entity); a field is absent when unknown.
type TSInfo struct {
	ONID *int `json:"onId,omitempty"`
	TSID *int `json:"tsId,omitempty"`
}

// Language is one language of a stream: the ISO 639-2 code lower-cased, and the audio type as the device sent it.
type Language struct {
	Code string `json:"code"`
	// AudioType is the raw value (absent when the device sent none); AudioTypeText is its meaning, "undefined" for
	// a value the standard does not define.
	AudioType     *int   `json:"audioType,omitempty"`
	AudioTypeText string `json:"audioTypeText"`
}

// Stream is one PID row of a programme: an elementary stream, the PMT, or a PCR PID that carries no stream.
type Stream struct {
	PID int    `json:"pid"`
	Hex string `json:"hex"`
	// Role is one or more of pmt, pcr, video, audio, data. A PCR PID that is also an elementary stream is one row
	// with roles ["pcr", "video"].
	Role []string `json:"role"`
	// StreamType is the numeric type (null on a PMT row or a PCR-only row and when the device sent none).
	StreamType    *int   `json:"streamType"`
	StreamTypeHex string `json:"streamTypeHex,omitempty"`
	// TypeText is the monitor's wording for the type; DeviceType is the device's own text, kept as given.
	TypeText   string     `json:"typeText,omitempty"`
	DeviceType string     `json:"deviceType,omitempty"`
	Languages  []Language `json:"languages"`
	// ComponentTag is null when the device sent none or 0xFF.
	ComponentTag *int `json:"componentTag"`
	// Scrambled is clear, scrambled, descrambled, descramble_failed or unknown.
	Scrambled string `json:"scrambled"`
	ECM       []CA   `json:"ecm"`
	// SourcePID is the input PID an output stream came from (output side; null otherwise).
	SourcePID *int `json:"sourcePid"`
	// MissingAtInput is set on the output side only: the stream's PID is not present in the input TS. It reads bit 0
	// of pidProperty as "PID present in input" (the API document does not say which value means present; check it
	// on a device before showing it as a warning, docs/DESIGN_PID_LIST.md section 9).
	MissingAtInput *bool `json:"missingAtInput"`
	// PIDProperty is the raw bit field of the output side (null on the input side).
	PIDProperty *int     `json:"pidProperty"`
	AlarmIDs    []string `json:"alarmIds"`
}

// CA is an ECM, an EMM or an unreferenced PID. Fields the device did not send are null.
type CA struct {
	PID         *int     `json:"pid"`
	Hex         string   `json:"hex,omitempty"`
	Role        []string `json:"role"`
	CASystemID  *int     `json:"caSystemId"`
	CASystemHex string   `json:"caSystemHex,omitempty"`
	// Source is where an output PID comes from (output side).
	Source   *Origin  `json:"source,omitempty"`
	AlarmIDs []string `json:"alarmIds"`
}

// Origin is the input an output PID is routed from; the URL has no user information and its query values are masked.
type Origin struct {
	SourceID string `json:"sourceId,omitempty"`
	URL      string `json:"url,omitempty"`
	PID      *int   `json:"pid"`
}

// Point is the PMT or the PCR of a programme.
type Point struct {
	PID         int    `json:"pid"`
	Hex         string `json:"hex"`
	PIDProperty *int   `json:"pidProperty"`
}

// Program is one service of the TS.
type Program struct {
	SID  *int   `json:"sid"`
	Name string `json:"name"`
	// ServiceEntityID is the monitor entity of this programme (the input or output service) when it is known.
	ServiceEntityID string `json:"serviceEntityId,omitempty"`
	// OfThisService: the programme belongs to the service the window was opened from (?serviceId=), or the entity is
	// this one service itself.
	OfThisService bool     `json:"ofThisService"`
	PMT           *Point   `json:"pmt"`
	PCR           *Point   `json:"pcr"`
	Streams       []Stream `json:"streams"`
	ECM           []CA     `json:"ecm"`

	// serviceUUID is the device's id of the service, used to find the service entity; it is not part of the answer.
	serviceUUID string
}

// Custom is a configured extra service PID of an output TS ("passed through").
type Custom struct {
	OutputSID     *int     `json:"outputSid"`
	PID           *int     `json:"pid"`
	Hex           string   `json:"hex,omitempty"`
	Role          []string `json:"role"`
	StreamType    *int     `json:"streamType"`
	StreamTypeHex string   `json:"streamTypeHex,omitempty"`
	TypeText      string   `json:"typeText,omitempty"`
	Source        *Origin  `json:"source,omitempty"`
	AlarmIDs      []string `json:"alarmIds"`
}

// Alarm is an open alarm bound to the entity or to a service it contains (or to the TS it belongs to).
type Alarm struct {
	ID       string    `json:"id"`
	EntityID string    `json:"entityId,omitempty"`
	Name     string    `json:"name"`
	Severity string    `json:"severity"`
	State    string    `json:"state"`
	Since    time.Time `json:"since"`
	// PIDs are the PIDs the alarm names, as /alarms writes them ("481"); [] when it names none.
	PIDs []string `json:"pids"`
}

// Structure answers GET /entities/{id}/pids.
type Structure struct {
	EntityID string `json:"entityId"`
	Kind     string `json:"kind"`
	// Side is input or output.
	Side     string `json:"side"`
	Label    string `json:"label"`
	Protocol string `json:"protocol,omitempty"`
	// Endpoint is the real network endpoint of an SRT, RIST or Zixi input or output (internal/netendpoint); Label keeps
	// the internal port.
	Endpoint *netendpoint.Endpoint `json:"endpoint,omitempty"`
	VDCMID   string                `json:"vdcmId"`
	VDCMName string                `json:"vdcmName"`
	TS       *TSInfo               `json:"ts,omitempty"`
	// ReadAt is when the device was read. Cached: this answer was read earlier for another viewer. Stale: the read
	// just asked for failed and this is the last good one.
	ReadAt       time.Time `json:"readAt"`
	Cached       bool      `json:"cached"`
	Stale        bool      `json:"stale"`
	Programs     []Program `json:"programs"`
	Unreferenced []CA      `json:"unreferenced"`
	EMM          []CA      `json:"emm"`
	Custom       []Custom  `json:"custom"`
	Alarms       []Alarm   `json:"alarms"`
	Warnings     []string  `json:"warnings"`
}

// ---- the response of GET /entities/{id}/pids/bitrates ---------------------

// Rates are the four figures of the device, in Mbit/s, since its last reset. A figure the device did not send is
// absent.
type Rates struct {
	Current *float64 `json:"current,omitempty"`
	Avg     *float64 `json:"avg,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
}

// PIDRate is one row of the device's per-PID list. A PID can appear twice (PCR and the video stream on the same PID):
// both rows are given, told apart by name and esType.
type PIDRate struct {
	PID    int    `json:"pid"`
	Name   string `json:"name,omitempty"`
	ESType string `json:"esType,omitempty"`
	Rates
}

// Bitrates answers GET /entities/{id}/pids/bitrates.
type Bitrates struct {
	EntityID string `json:"entityId"`
	Kind     string `json:"kind"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	// ObservedAt is when the device was read (see Structure.ReadAt for Cached and Stale).
	ObservedAt time.Time `json:"observedAt"`
	Cached     bool      `json:"cached"`
	Stale      bool      `json:"stale"`
	// Unit is "Mbit/s"; Since says the statistics run from the last reset on the device, which the device does not
	// date and the monitor never causes.
	Unit  string    `json:"unit"`
	Since string    `json:"since"`
	PIDs  []PIDRate `json:"pids"`
	// Total, Payload and Stuffing are the figures of the TS (or of the service) itself, when the device sends them.
	Total    *Rates   `json:"total,omitempty"`
	Payload  *Rates   `json:"payload,omitempty"`
	Stuffing *Rates   `json:"stuffing,omitempty"`
	Warnings []string `json:"warnings"`
}

// Units of a Bitrates answer.
const (
	UnitMbit   = "Mbit/s"
	SinceReset = "device reset"
)

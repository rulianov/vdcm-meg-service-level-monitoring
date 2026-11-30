package vdcm

import (
	"context"
	"fmt"
	"strings"
)

// AlarmScope is one of the three alarm-settings families of a vDCM.
type AlarmScope string

// The families. The same alarm ID can exist in more than one family (Link Loss
// is in all three), so an alarm is always addressed by scope and ID.
const (
	ScopeNode   AlarmScope = "node"
	ScopeXgress AlarmScope = "xgress"
	ScopeVMFP   AlarmScope = "vmfp"
)

// AlarmScopes lists the families in the order they are read.
var AlarmScopes = []AlarmScope{ScopeNode, ScopeXgress, ScopeVMFP}

const (
	pathAlarmSettingsNode   = "/api/v2/AlarmSettings/Node"
	pathAlarmSettingsXgress = "/api/v2/AlarmSettings/Xgress"
	pathAlarmSettingsVMFP   = "/api/v2/AlarmSettings/vMFP"
)

// ParseAlarmScope reads a scope name, ignoring case.
func ParseAlarmScope(s string) (AlarmScope, bool) {
	sc := AlarmScope(strings.ToLower(strings.TrimSpace(s)))
	for _, k := range AlarmScopes {
		if k == sc {
			return sc, true
		}
	}
	return "", false
}

// Path returns the REST path of the family, or "" for an unknown scope.
func (s AlarmScope) Path() string {
	switch s {
	case ScopeNode:
		return pathAlarmSettingsNode
	case ScopeXgress:
		return pathAlarmSettingsXgress
	case ScopeVMFP:
		return pathAlarmSettingsVMFP
	}
	return ""
}

// AlarmSetting is one entry of AlarmSettings/{Node|Xgress|vMFP}.
type AlarmSetting struct {
	ID            int
	Name          string
	Enabled       bool // enable
	Northbound    bool // enableNorthbound: the alarm reaches the REST API
	Severity      string
	DebounceBegin int
	DebounceEnd   int
}

// XgressOptions are the settings next to the Xgress alarm list.
type XgressOptions struct {
	// GenerateAlarms is GroomedOnly on the lab devices: unrouted inputs raise
	// no alarms. Other values are kept verbatim.
	GenerateAlarms        string
	TSNotUsedAlarm        bool
	TSNotUsedDebounceTime int
	PATInterval           int
	PMTInterval           int
	VideoAudioPIDInterval int
	DataPIDInterval       int
}

// NodeAlarmOptions are the settings next to the Node alarm list.
type NodeAlarmOptions struct {
	// SendNorthbound is the node-level northbound switch.
	SendNorthbound bool
}

// AlarmSettings is everything the audit reads from one device. A family that
// could not be read is listed in Missing, never presented as an empty list.
type AlarmSettings struct {
	Node   []AlarmSetting
	Xgress []AlarmSetting
	VMFP   []AlarmSetting

	NodeOptions   *NodeAlarmOptions
	XgressOptions *XgressOptions
	// Thumbnail is nil when the thumbnail configuration could not be read.
	Thumbnail *ThumbnailConfig

	Missing  []AlarmScope
	Failures []EndpointFailure
	Warnings []string
}

// Family returns the alarms of a scope and whether the family was read.
func (s AlarmSettings) Family(sc AlarmScope) ([]AlarmSetting, bool) {
	for _, m := range s.Missing {
		if m == sc {
			return nil, false
		}
	}
	switch sc {
	case ScopeNode:
		return s.Node, true
	case ScopeXgress:
		return s.Xgress, true
	case ScopeVMFP:
		return s.VMFP, true
	}
	return nil, false
}

// ---- DTOs --------------------------------------------------------------------
//
// Every json tag below is a vDCM field the alarm-settings read uses; the
// package README lists them under "Alarm settings".

type alarmSettingDTO struct {
	AlarmID          num  `json:"alarmID"`
	AlarmName        str  `json:"alarmName"`
	Enable           flag `json:"enable"`
	EnableNorthbound flag `json:"enableNorthbound"`
	DebouncingBegin  num  `json:"debouncingBegin"`
	DebouncingEnd    num  `json:"debouncingEnd"`
	Severity         str  `json:"severity"`
}

type alarmSettingsOptionsDTO struct {
	SendNorthbound        flag `json:"sendNorthbound"`
	GenerateAlarms        str  `json:"generateAlarms"`
	TSNotUsedAlarm        flag `json:"tsNotUsedAlarm"`
	TSNotUsedDebounceTime num  `json:"tsNotUsedDebounceTime"`
	PATErrorInterval      num  `json:"patErrorInterval"`
	PMTErrorInterval      num  `json:"pmtErrorInterval"`
	VideoAudioPIDInterval num  `json:"videoAndAudioPidErrorInterval"`
	DataPIDInterval       num  `json:"dataPidErrorInterval"`
}

type alarmSettingsDTO struct {
	// Alarms is a pointer so that a payload without the member is told apart
	// from an empty list.
	Alarms        *[]alarmSettingDTO       `json:"alarms"`
	AlarmSettings *alarmSettingsOptionsDTO `json:"alarmSettings"`
}

func alarmSetting(d alarmSettingDTO) AlarmSetting {
	return AlarmSetting{
		ID: d.AlarmID.int(), Name: d.AlarmName.trimmed(), Enabled: bool(d.Enable), Northbound: bool(d.EnableNorthbound),
		Severity: d.Severity.trimmed(), DebounceBegin: d.DebouncingBegin.int(), DebounceEnd: d.DebouncingEnd.int(),
	}
}

// readAlarmFamily reads one family. The raw payload members are decoded
// tolerantly; a payload without an alarms member is ErrDecode.
func readAlarmFamily(ctx context.Context, c *Client, sc AlarmScope) ([]AlarmSetting, *alarmSettingsOptionsDTO, error) {
	dto, err := fetch[alarmSettingsDTO](ctx, c, sc.Path())
	if err != nil {
		return nil, nil, err
	}
	if dto.Alarms == nil {
		return nil, nil, fmt.Errorf("%w: %s has no alarms member", ErrDecode, sc.Path())
	}
	out := make([]AlarmSetting, 0, len(*dto.Alarms))
	for _, a := range *dto.Alarms {
		out = append(out, alarmSetting(a))
	}
	return out, dto.AlarmSettings, nil
}

// AlarmSettings reads the three alarm-settings families and the thumbnail
// configuration. Each call stands on its own: a family the device refuses
// (403), does not have (404, 410), fails on (5xx) or answers with something
// unreadable is reported in Missing and Failures and does not fail the others.
// Errors that mean the device cannot be read at all (unreachable, TLS,
// authentication, busy, cancelled) are returned.
func (c *Client) AlarmSettings(ctx context.Context) (AlarmSettings, error) {
	var out AlarmSettings
	for _, sc := range AlarmScopes {
		list, opts, err := readAlarmFamily(ctx, c, sc)
		if err != nil {
			if !isSoftError(err) {
				return AlarmSettings{}, fmt.Errorf("vdcm: GET %s: %w", sc.Path(), err)
			}
			out.Missing = append(out.Missing, sc)
			out.Failures = append(out.Failures, EndpointFailure{Path: sc.Path(), Err: err})
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: %v", sc.Path(), err))
			continue
		}
		switch sc {
		case ScopeNode:
			out.Node = list
			if opts != nil {
				out.NodeOptions = &NodeAlarmOptions{SendNorthbound: bool(opts.SendNorthbound)}
			}
		case ScopeXgress:
			out.Xgress = list
			if opts != nil {
				out.XgressOptions = &XgressOptions{
					GenerateAlarms: opts.GenerateAlarms.trimmed(), TSNotUsedAlarm: bool(opts.TSNotUsedAlarm),
					TSNotUsedDebounceTime: opts.TSNotUsedDebounceTime.int(), PATInterval: opts.PATErrorInterval.int(),
					PMTInterval: opts.PMTErrorInterval.int(), VideoAudioPIDInterval: opts.VideoAudioPIDInterval.int(),
					DataPIDInterval: opts.DataPIDInterval.int(),
				}
			}
		case ScopeVMFP:
			out.VMFP = list
		}
	}
	th, ok, err := optional[thumbnailEnvelopeDTO](ctx, c, pathThumbnailCfg, &out.Warnings)
	if err != nil {
		return AlarmSettings{}, err
	}
	if ok && th.Thumbnail != nil {
		out.Thumbnail = thumbnailConfig(*th.Thumbnail)
	}
	return out, nil
}

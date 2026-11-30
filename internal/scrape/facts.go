package scrape

import (
	"math"
	"strings"
	"time"
)

// Kind names a type of fact; it is also the first part of a fact's identity.
type Kind string

// The kinds of fact extracted from a scrape (docs/API_SPEC.md §8.2).
const (
	KindTSStatus     Kind = "ts_status"
	KindServiceState Kind = "service_status"
	KindActiveAlarm  Kind = "active_alarm"
	KindAlarmHistory Kind = "alarm_history"
	KindLinkState    Kind = "link_state"
	KindHeartbeat    Kind = "heartbeat"
	KindProduct      Kind = "product"
	KindServiceCount Kind = "service_count"
	KindPackager     Kind = "packager"
	KindHostTime     Kind = "host_time"
	KindInterface    Kind = "interface"
	KindBond         Kind = "bond"
	KindProcess      Kind = "process"
)

// IsEvent reports whether facts of this kind are events (a record that
// something happened) rather than state. The Differ never reports an event as
// removed when it rolls out of the device's buffer.
func (k Kind) IsEvent() bool { return k == KindAlarmHistory }

// Fact is one typed observation extracted from a scrape. A fact has a stable
// identity (Kind, Key) within one vDCM and source, and a State, the canonical
// text of everything that may change without changing the identity. The
// Differ reports a fact as changed when its State changes. Volatile values
// (the device clock, for example) are deliberately left out of State.
type Fact interface {
	Kind() Kind
	// Key is the identity of the fact; see the package README for the labels
	// each kind is built from.
	Key() string
	State() string
}

// key joins identity parts with '|', escaping '|' and '\' inside a part so
// that different part lists can never produce the same key.
func key(parts ...string) string {
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteByte('|')
		}
		for j := 0; j < len(p); j++ {
			if c := p[j]; c == '|' || c == '\\' {
				b.WriteByte('\\')
			}
			b.WriteByte(p[j])
		}
	}
	return b.String()
}

// state joins state parts; values are separated by U+001F, which does not
// occur in label values from a text exposition in practice, and never needs
// to be parsed back.
func state(parts ...string) string { return strings.Join(parts, "\x1f") }

// flagSet reports whether a gauge value means "raised": non-zero and not NaN.
func flagSet(v float64) bool { return v != 0 && !math.IsNaN(v) }

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// blank turns the device's placeholder for "no value" (a single space, or any
// all-blank string) into the empty string and leaves other values untouched.
func blank(v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	return v
}

// TSStatus is one vdcm_ts_status_gauge series: a status flag of an input or
// output transport stream. Value is 0 or 1 for the *Loss, InBackup and
// BULoss types (1 = the condition holds) and a small enumeration for
// Input_TSStatus (0 = normal in the captures; 3 was seen on a stream in loss).
type TSStatus struct {
	TS        string
	Direction string // "in" or "out"
	Port      string // "1", "local", ...
	ChannelID string
	Type      string // Input_TSLoss, Input_InBackup, Input_BULoss, Input_TSStatus, Output_TSLoss
	Board     string
	Value     float64
}

func (TSStatus) Kind() Kind { return KindTSStatus }
func (f TSStatus) Key() string {
	return key(f.TS, f.Direction, f.Port, f.ChannelID, f.Type)
}
func (f TSStatus) State() string { return fmtFloat(f.Value) }

// Set reports whether the flag is raised (any non-zero, non-NaN value).
func (f TSStatus) Set() bool { return flagSet(f.Value) }

// ServiceStatus is one vdcm_service_status_gauge series: a status flag of an
// input or output service.
type ServiceStatus struct {
	TS        string
	ServiceID string
	SvcName   string
	Direction string
	Type      string // Input_Svc_Present, Input_Svc_Loss, Output_Svc_Loss, Output_InBackup, Output_Svc_Scrambled
	Board     string
	Port      string
	ChannelID string
	Value     float64
}

func (ServiceStatus) Kind() Kind { return KindServiceState }
func (f ServiceStatus) Key() string {
	return key(f.TS, f.ServiceID, f.SvcName, f.Direction, f.Type)
}
func (f ServiceStatus) State() string { return fmtFloat(f.Value) }

// Set reports whether the flag is raised.
func (f ServiceStatus) Set() bool { return flagSet(f.Value) }

// AlarmLabels are the labels shared by alarms_active_gauge and
// alarm_history_total. Empty values arrive as a single space from the device
// and are normalised to "".
type AlarmLabels struct {
	Name          string // alarm_name
	Severity      string
	Subject       string
	TS            string
	ServiceID     string
	PID           string
	UserTag       string
	ProfileID     string
	GroupID       string
	Board         string
	Port          string
	ChannelID     string
	ClearanceType string
}

func alarmLabels(l map[string]string) AlarmLabels {
	return AlarmLabels{
		Name: l["alarm_name"], Severity: l["severity"], Subject: l["subject"],
		TS: blank(l["TS"]), ServiceID: blank(l["service_id"]), PID: blank(l["pid"]),
		UserTag: blank(l["usertag"]), ProfileID: blank(l["profile_id"]),
		GroupID: blank(l["group_id"]), Board: blank(l["board"]), Port: blank(l["port"]),
		ChannelID: blank(l["channel_id"]), ClearanceType: blank(l["clearance_type"]),
	}
}

// key is built from every label, so two series of the device are never
// merged and a severity change appears as one removal plus one addition.
func (a AlarmLabels) key() string {
	return key(a.Name, a.Severity, a.Subject, a.TS, a.ServiceID, a.PID, a.UserTag,
		a.ProfileID, a.GroupID, a.Board, a.Port, a.ChannelID, a.ClearanceType)
}

// ActiveAlarm is one alarms_active_gauge series. Active is true for value 1;
// value 0 is an alarm the device has cleared but still lists.
type ActiveAlarm struct {
	AlarmLabels
	Active bool
}

func (ActiveAlarm) Kind() Kind       { return KindActiveAlarm }
func (f ActiveAlarm) Key() string    { return f.key() }
func (f ActiveAlarm) State() string  { return boolStr(f.Active) }
func (f ActiveAlarm) String() string { return f.Name + " [" + f.Subject + "]" }

// AlarmHistoryEntry is one alarm_history_total series: a raise (Raised) or a
// clear, stamped by the device in milliseconds. It is an event.
type AlarmHistoryEntry struct {
	AlarmLabels
	Raised      bool // value 1 = raise, 0 = clear
	TimestampMs int64
}

func (AlarmHistoryEntry) Kind() Kind { return KindAlarmHistory }
func (f AlarmHistoryEntry) Key() string {
	return key(f.key(), fmtFloat(float64(f.TimestampMs)))
}
func (f AlarmHistoryEntry) State() string { return boolStr(f.Raised) }

// DeviceTime is the device's timestamp of the transition.
func (f AlarmHistoryEntry) DeviceTime() time.Time {
	if f.TimestampMs == 0 {
		return time.Time{}
	}
	return time.UnixMilli(f.TimestampMs).UTC()
}

// Link protocols of LinkState.
const (
	LinkSRT  = "srt"
	LinkRIST = "rist"
	LinkZixi = "zixi"
	LinkRTMP = "rtmp"
)

// LinkState is the up/down state of one SRT, RIST, Zixi or RTMP endpoint or
// client (the *_connected_gauge families).
type LinkState struct {
	Protocol  string // LinkSRT, LinkRIST, LinkZixi, LinkRTMP
	TS        string // ":26000" for the local UDP port of the endpoint
	Direction string // as exposed: "input", "output", "feeder", ...
	Config    string // srt_config / rist_config, e.g. "listener :55007"; "" for Zixi and RTMP
	ClientID  string // "" for endpoints without clients
	Peer      string // client_ip, client_name or Addr; informational
	Up        bool
}

func (LinkState) Kind() Kind { return KindLinkState }
func (f LinkState) Key() string {
	return key(f.Protocol, f.TS, f.Direction, f.Config, f.ClientID)
}
func (f LinkState) State() string { return state(boolStr(f.Up), f.Peer) }

// Heartbeat is vdcm_heartbeat{type="running"}.
type Heartbeat struct {
	Running bool
	MgmtIP  string
}

func (Heartbeat) Kind() Kind      { return KindHeartbeat }
func (Heartbeat) Key() string     { return "heartbeat" }
func (f Heartbeat) State() string { return state(boolStr(f.Running), f.MgmtIP) }

// Product is vn_product_info.
type Product struct {
	Product string
	Version string // for example "26.1.1-90"
}

func (Product) Kind() Kind      { return KindProduct }
func (Product) Key() string     { return "product" }
func (f Product) State() string { return state(f.Product, f.Version) }

// ServiceCount is vdcm_service_count_gauge: the number of services of a type
// ("output" in the captures). A change is the trigger for discovery.
type ServiceCount struct {
	Type  string
	Count int
}

func (ServiceCount) Kind() Kind      { return KindServiceCount }
func (f ServiceCount) Key() string   { return key(f.Type) }
func (f ServiceCount) State() string { return fmtFloat(float64(f.Count)) }

// PackagerState is vdcm_packager_status_gauge{type="Pkg_Alarmed"}.
type PackagerState struct {
	GroupID   string // the packager name
	ChannelID string // carries the same value as GroupID in the captures
	Board     string
	Port      string
	Alarmed   bool
}

func (PackagerState) Kind() Kind { return KindPackager }
func (f PackagerState) Key() string {
	return key(f.GroupID, f.ChannelID, f.Board, f.Port)
}
func (f PackagerState) State() string { return boolStr(f.Alarmed) }

// HostTime combines node_time_seconds, node_time_zone_offset_seconds and
// node_boot_time_seconds. Only the zone and the boot time are part of State;
// NodeTime and Skew change on every scrape.
type HostTime struct {
	NodeTime   time.Time // node_time_seconds; zero when absent
	Skew       time.Duration
	ZoneName   string // label time_zone, e.g. "EST"
	ZoneOffset int    // seconds east of UTC; valid when HasZone
	HasZone    bool
	BootTime   time.Time // zero when absent
}

func (HostTime) Kind() Kind  { return KindHostTime }
func (HostTime) Key() string { return "host_time" }
func (f HostTime) State() string {
	boot := int64(0)
	if !f.BootTime.IsZero() {
		boot = f.BootTime.Unix()
	}
	return state(f.ZoneName, fmtFloat(float64(f.ZoneOffset)), boolStr(f.HasZone), fmtFloat(float64(boot)))
}

// DeviceTime is the device clock at the time of the scrape.
func (f HostTime) DeviceTime() time.Time { return f.NodeTime }

// InterfaceState is node_network_up for one network device.
type InterfaceState struct {
	Device string
	Up     bool
}

func (InterfaceState) Kind() Kind      { return KindInterface }
func (f InterfaceState) Key() string   { return key(f.Device) }
func (f InterfaceState) State() string { return boolStr(f.Up) }

// BondState joins node_bonding_active and node_bonding_slaves of one bond.
type BondState struct {
	Master   string
	Active   int
	Slaves   int
	Degraded bool // fewer active than configured slaves
}

func (BondState) Kind() Kind    { return KindBond }
func (f BondState) Key() string { return key(f.Master) }
func (f BondState) State() string {
	return state(fmtFloat(float64(f.Active)), fmtFloat(float64(f.Slaves)))
}

// ProcessState is node_vn_processes_num_processes for one process name.
type ProcessState struct {
	Name  string
	Count int
}

func (ProcessState) Kind() Kind      { return KindProcess }
func (f ProcessState) Key() string   { return key(f.Name) }
func (f ProcessState) State() string { return fmtFloat(float64(f.Count)) }

package path

import (
	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/redgroup"
)

// Input is everything Build reads about one service. The loader (store.go)
// fills it from PostgreSQL; tests build it by hand.
type Input struct {
	ServiceID string
	// Functions are the functions of the service (service.functions).
	Functions []string
	// Members are the entities of the service (service_member).
	Members []Member
	// Edges are the in-device relations between members.
	Edges []DeviceEdge
	// Links are the links whose input side is a member, plus links between
	// two members.
	Links []Link
	// Outside describes entities at the far end of links that are not
	// members; it names the candidates of an unresolved marker.
	Outside []Member
	// Devices are the vDCMs of the members and of Outside.
	Devices []Device
	// Groups are the HA groups the devices belong to.
	Groups []Group
	// Alarms are the alarms that count (state open, flapping or clearing) bound to members.
	Alarms []Alarm
	// Flags are the latest status gauges by entity (entity_status), for
	// example {"Input_InBackup": 1}. Optional.
	Flags map[string]map[string]float64
	// Bitrate is the measured bit rate by output entity, in bit/s. Optional:
	// the loader leaves it empty today (the series live in the time-series
	// store, and a live value in a stored version would churn it).
	Bitrate map[string]float64
	// ReceiversOmitted is service.receivers_omitted.
	ReceiversOmitted int
	// Name is the service name; only the shadow record uses it. Optional.
	Name string
	// Model is the redundancy model the graph is built in (appsettings.ModelLegacy, ModelShadow, ModelGroups). Only
	// ModelGroups changes Build: the redundancy groups of RGroups replace the legs the in-device edges gave
	// (groups.go). Anything else, "" included, is the legacy model, whatever RGroups holds.
	Model string
	// RGroups are the redundancy groups whose owner is a member of the service, as the loader reads them
	// (redstore.Load; redgroup.FromEdges for an owner with none). Used only in model groups.
	RGroups []redgroup.Group
	// Loopbacks are the outputs of a device that the same device takes back in on one of its inputs, where one end is a member
	// (loopback.go). The loader fills them; Checked puts them on the graph.
	Loopbacks []LoopbackFact
}

// Member is an entity of the service.
type Member struct {
	ID       string
	VDCMID   string
	Kind     vdcm.Kind
	NativeID string
	Name     string
	SwRef    string
	Protocol string
	Attrs    map[string]any
	// Role is the service_member role.
	Role string
}

// DeviceEdge is a relation between two entities of one device.
type DeviceEdge struct {
	From, To string
	Kind     vdcm.EdgeKind
	// Active is the activeState of the leg; nil when the device does not say.
	Active *bool
	// Attrs are the edge attributes (mode, index, activation of a ts_backup edge). The loader fills them only for
	// the models that derive groups from edges (redgroup.FromEdges); Build never reads them.
	Attrs map[string]any
}

// Link is a row of table link: an output of one vDCM feeding an input of
// another.
type Link struct {
	ID       string
	From, To string // entity IDs: output side, input side
	// Status: auto, pinned, rejected or ambiguous.
	Status     string
	Confidence float64
	// Key is the strongest evidence key (for example "udp:233.31.1.11:50000"),
	// used to label the edge.
	Key         string
	Provisional bool // an ambiguous link the correlation uses for now
	// Label is true when no protocol key supports the link: only a channel ID (or another label) matched. Such a link says the
	// two ends carry the same programme, not that one feeds the other (docs/DESIGN_PATH_PAIR_ROBUST.md section 4).
	Label bool
}

// Device is a vDCM as far as the path is concerned.
type Device struct {
	ID        string
	Name      string
	Reachable bool
	// GroupID is the HA group, "" when none. Role is vdcm.ha_role (standalone,
	// main, backup, member, spare).
	GroupID string
	Role    string
	// NodeActive is node_active: whether the device reports itself active.
	NodeActive *bool
	// HARole is backup.role from ha_info: Main, Backup, LiveLive, ...
	HARole string
}

// Group is an HA group with its derived spare count.
type Group struct {
	ID, Name, Type     string
	Spares, SpareTotal int
	// Mode is ha_group.mode; "" is active_standby.
	Mode string
}

// Alarm is an open alarm bound to an entity.
type Alarm struct {
	EntityID string
	Category string
	Severity string
	// Role and RootEntityID come from the alarm engine's roll-up (internal/
	// incident): root, consequential or standalone, and for a consequential
	// alarm the entity its root cause sits on. Empty when the engine has not
	// looked at the alarm.
	Role         string
	RootEntityID string
	// ReceiveOnly is set by Build on the alarms of a member whose role is service.RoleReceiver: such an alarm
	// shows as a warning at most.
	ReceiveOnly bool
}

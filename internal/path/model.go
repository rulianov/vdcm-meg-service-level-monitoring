// Package path turns a correlated service into the diagram model the UI draws:
// stages, hops, legs, blocks, edges and active markers (docs/ARCHITECTURE.md
// §5.5, task M4-06).
//
// Build is a pure function of the service's members, the in-device edges, the
// links between its vDCMs, the redundancy facts of the devices and the open
// alarms. Everything else in the package (store.go, engine.go, http.go)
// reads those from PostgreSQL, versions the result and serves it.
//
// The JSON names follow docs/API_SPEC.md §2 (ServicePath). The additions
// are optional fields: Stage.haGroup, Block.rootCause/affectedBy/alarmCount
// and ServicePath.unresolved.
package path

import (
	"vdcm-monitor/internal/netendpoint"
	"vdcm-monitor/internal/redgroup"
)

// Health states, the same values as the rest of the API.
const (
	HealthOK      = "OK"
	HealthWarning = "WARNING"
	HealthAlarm   = "ALARM"
	HealthUnknown = "UNKNOWN"
)

// Legs and redundancy kinds.
const (
	LegMain   = "main"
	LegBackup = "backup"
	LegPool   = "pool"

	RedNone = "none"
	RedPair = "pair"
	RedPool = "pool"
)

// Roles of a path node (its leg inside a hop).
const (
	RoleMain      = "main"
	RoleBackup    = "backup"
	RoleAlternate = "alternate"
	RoleMerged    = "merged"
)

// Block types.
const (
	BlockPassthrough = "passthrough"
	BlockProtoConv   = "protocol_conversion"
	BlockDescramble  = "descrambling"
	BlockTranscode   = "transcode"
	BlockEncode      = "encode"
	BlockABR         = "abr"
	BlockPackager    = "packager"
	BlockDecode      = "decode"
)

// Reasons of an unresolved marker.
const (
	// ReasonUnmatched: a link feeds the input, but the upstream service could
	// not be matched into this service (no service of the stream matched by
	// service ID or name), so the path stops at the input.
	ReasonUnmatched = "unmatched_service"
	// ReasonAmbiguous: several unrelated devices could feed the input; the
	// path shows the provisional one and the case waits in the review queue.
	ReasonAmbiguous = "ambiguous"
)

// Graph is the stored path of a service: everything of ServicePath except the
// service ID, the version and the computation time, which belong to the row.
// Identical input gives an identical Graph, byte for byte once encoded.
type Graph struct {
	Stages     []Stage      `json:"stages"`
	Edges      []Edge       `json:"edges"`
	Unresolved []Unresolved `json:"unresolved"`
	// ReceiversOmitted counts the receive-only inputs the service has but the path does not list, because the
	// correlation caps them (service.receivers_omitted). Absent when none.
	ReceiversOmitted int `json:"receiversOmitted,omitempty"`
	// Schema is 3 when the graph was built in model "groups" and holds at least one RGroup (model_v3.go); absent
	// otherwise, so a legacy graph is byte-identical to what it was.
	Schema int `json:"schema,omitempty"`
	// Diagnostics are what the path check (check.go) found wrong with the inputs or the picture: links it left out of the
	// drawing, a pair split over two stages. Absent when the path is clean, so a clean path keeps its content hash.
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	// Loopbacks are the devices of the path that take one of their own outputs back in as an input (loopback.go). A loopback is no
	// link and no step of the path: it changes no stage, no edge and no health. Absent when there is none, so every other path keeps
	// its content hash.
	Loopbacks []Loopback `json:"loopbacks,omitempty"`
}

// Stage is one step from the origin to the delivery.
type Stage struct {
	Index      int    `json:"index"` // 1-based
	Redundancy string `json:"redundancy"`
	Hops       []Hop  `json:"hops"`
	// HAGroup is set when a hop of the stage runs on a member of an HA group;
	// it carries the pool's spare count ("pool: 2 spares available").
	HAGroup *GroupRef `json:"haGroup,omitempty"`
	// ReceiveOnly marks the end stage that holds the receive-only hops (every hop of the stage is one): devices
	// that get the stream but forward none of it. It is always the last stage, never the origin of a chain, and
	// it is left out of the redundancy and protection rules. Absent for every other stage.
	ReceiveOnly bool `json:"receiveOnly,omitempty"`
}

// HAModeActiveActive is the operating mode of an HA pair whose two devices both carry the service all the time
// (ha_group.mode). The other mode, active_standby, is the default and is never written to the graph.
const HAModeActiveActive = "active_active"

// GroupRef names the HA group of a stage.
type GroupRef struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	Spares     int    `json:"spares"`
	SpareTotal int    `json:"spareTotal"`
	// Mode is HAModeActiveActive for a pair whose two devices both carry the service; absent for every other
	// stage, so a path that has no such pair keeps its content hash. In such a stage "the backup leg is active" is
	// the normal state: no running_on_backup, no protected flag, no failover for a change of the active hop.
	Mode string `json:"mode,omitempty"`
	// Devices are the ids of the group's devices on this stage, set only when the stage also holds a device that is not in the group
	// (then Mode and the pair badge apply to those hops alone); absent when every hop of the stage is a member.
	Devices []string `json:"devices,omitempty"`
}

// Has reports whether the device (a vDCM id) is a member of the group as far as this stage goes: every hop when Devices is absent.
func (g *GroupRef) Has(vdcmID string) bool {
	if g == nil {
		return false
	}
	if len(g.Devices) == 0 {
		return true
	}
	for _, d := range g.Devices {
		if d == vdcmID {
			return true
		}
	}
	return false
}

// ActiveActive reports whether the stage is a 1:1 pair whose devices are both meant to carry the service.
func (s Stage) ActiveActive() bool { return s.HAGroup != nil && s.HAGroup.Mode == HAModeActiveActive }

// VDCMRef names the device of a hop.
type VDCMRef struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Reachable bool   `json:"reachable"`
}

// Hop is the part of the service that runs on one vDCM at one stage.
type Hop struct {
	VDCM    VDCMRef `json:"vdcm"`
	Leg     string  `json:"leg"`
	Active  bool    `json:"active"`
	Health  string  `json:"health"`
	Inputs  []Node  `json:"inputs"`
	Blocks  []Block `json:"blocks"`
	Outputs []Node  `json:"outputs"`
	// Lanes say where each output comes from (origin.go). Absent in paths
	// stored before lanes existed, and when no output of the hop could be
	// traced to its feeder (an old inventory): then Blocks is one flat chain.
	Lanes []Lane `json:"lanes,omitempty"`
	// Services names the services that own the hop in the path of a merged service (shared.go); empty in a stored path.
	Services []string `json:"services,omitempty"`
	// ReceiveOnly marks a hop that receives the service's stream and forwards none of it: inputs only, no blocks,
	// no outputs. Its health is at most WARNING (a receiver cannot put the service in ALARM).
	ReceiveOnly bool `json:"receiveOnly,omitempty"`
	// Groups are the redundancy groups of the hop (model "groups" only, model_v3.go).
	Groups []RGroup `json:"groups,omitempty"`
}

// EntityRef identifies an entity for display.
type EntityRef struct {
	EntityID string `json:"entityId"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Protocol string `json:"protocol,omitempty"`
	// Endpoint is the real network endpoint of an SRT, RIST or Zixi input or output (docs/DESIGN_STREAM_ENDPOINTS.md):
	// the port a listener waits on, or the host and port a caller sends to or pulls from. It is beside the label, never
	// in it: the label keeps the internal port. It is part of the stored graph and of its topology hash.
	Endpoint *netendpoint.Endpoint `json:"endpoint,omitempty"`
}

// Node is an input or an output of a hop.
type Node struct {
	Entity EntityRef `json:"entity"`
	Health string    `json:"health"`
	Role   string    `json:"role"`
	Active bool      `json:"active"`
	// RootCause and AffectedBy are provisional until M5-03 (see rootcause.go).
	RootCause  bool     `json:"rootCause"`
	AffectedBy string   `json:"affectedBy,omitempty"`
	Bitrate    *float64 `json:"bitrate,omitempty"`
	AlarmCount int      `json:"alarmCount"`
	// Origin is set on the outputs of a hop that has lanes.
	Origin *Origin `json:"origin,omitempty"`
	// Services: see Hop.Services.
	Services []string `json:"services,omitempty"`
	// Groups are the RGroup.IDs this node is a leg of (model "groups" only).
	Groups []string `json:"groups,omitempty"`
	// Splice is the live state of the splice channels of the output service this node is (an output service with DPI or
	// LSS configured). Live only: the serving store sets it, and TopologyHash zeroes it (it is state, not topology).
	Splice []redgroup.SpliceState `json:"splice,omitempty"`
}

// Block is a functional step inside a hop. ID is the ID of the entity behind
// it (a processing service, a packager) or a derived "blk:<type>:<entity>" for
// blocks that are a property of the routing (passthrough, protocol
// conversion, descrambling).
type Block struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	Label      string         `json:"label"`
	Health     string         `json:"health"`
	Detail     map[string]any `json:"detail"`
	RootCause  bool           `json:"rootCause"`
	AffectedBy string         `json:"affectedBy,omitempty"`
	AlarmCount int            `json:"alarmCount"`
	// Lane is the lane the block belongs to (a packager: the lane of the TS it packages).
	Lane string `json:"lane,omitempty"`
	// Services: see Hop.Services.
	Services []string `json:"services,omitempty"`
}

// Edge connects two nodes or blocks. Edges inside a hop have no LinkID; an
// edge between vDCMs has the ID of its link.
type Edge struct {
	ID         string   `json:"id"`
	FromEntity string   `json:"fromEntity"`
	ToEntity   string   `json:"toEntity"`
	Protocol   string   `json:"protocol"`
	Label      string   `json:"label"`
	Active     bool     `json:"active"`
	Health     string   `json:"health"`
	Bitrate    *float64 `json:"bitrate,omitempty"`
	LinkID     string   `json:"linkId,omitempty"`
	Ambiguous  bool     `json:"ambiguous"`
	// Origin (the lane's origin kind) and Lane are set on the edges inside a
	// hop that has lanes.
	Origin string `json:"origin,omitempty"`
	Lane   string `json:"lane,omitempty"`
	// Services: see Hop.Services.
	Services []string `json:"services,omitempty"`
}

// Unresolved marks an input whose upstream could not be placed in the path.
// The UI ends the path there with a dashed stub that leads to the correlation
// review queue.
type Unresolved struct {
	ID string `json:"id"`
	// Side is "upstream": the stub hangs on the left of Entity.
	Side string `json:"side"`
	// Stage is the stage of the hop that holds Entity.
	Stage int `json:"stage"`
	// Entity is the input (source) that is fed by something not in the path.
	Entity     string      `json:"entity"`
	Reason     string      `json:"reason"`
	Candidates []Candidate `json:"candidates"`
}

// Candidate is a device output that feeds the input but is not part of the
// path: the unmatched upstream, or one of the ambiguous alternatives.
type Candidate struct {
	LinkID     string  `json:"linkId"`
	EntityID   string  `json:"entityId"`
	VDCMID     string  `json:"vdcmId"`
	VDCMName   string  `json:"vdcmName"`
	Label      string  `json:"label"`
	Confidence float64 `json:"confidence"`
	// Endpoint: see EntityRef.Endpoint.
	Endpoint *netendpoint.Endpoint `json:"endpoint,omitempty"`
}

// Origin kinds: where the signal of an output comes from.
const (
	OriginPassthrough = "passthrough"
	OriginProcessed   = "processed"
	OriginDescrambled = "descrambled"
	OriginDecoded     = "decoded"
	// OriginMixed: the services of one output TS come from different lanes.
	OriginMixed = "mixed"
	// OriginUnknown: the feeder could not be traced (a routing is missing).
	OriginUnknown = "unknown"
)

// Origin says where one output comes from. It is derived from the main route
// of the output's services (origin.go).
type Origin struct {
	Kind string `json:"kind"`
	// Lane is the lane the output is listed in; for a mixed output the first
	// of the lanes that feed it.
	Lane string `json:"lane"`
	// Profile is the ABR/transcode profile (rung) behind the output, when one
	// profile feeds it.
	Profile *ProfileRef `json:"profile,omitempty"`
	// Converted: the transport differs between the input and the output
	// (a pass-through output only).
	Converted bool `json:"converted,omitempty"`
	// Alternates counts the other routes of the output's services (alternate,
	// backup and merge legs); only the main route decides the lane.
	Alternates int `json:"alternates,omitempty"`
	// Packagers are the packager blocks that package this output.
	Packagers []string `json:"packagers,omitempty"`
	// Feeders are the inputs (entity IDs) whose main routes carry the services of this output, set only when there
	// are two or more: the output TS is built from services of several inputs, which is a multiplex. Absent for an
	// output fed from one input.
	Feeders []string `json:"feeders,omitempty"`
}

// ProfileRef describes a profile (a rung of an ABR ladder) for display.
type ProfileRef struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Label     string `json:"label"` // "1080p29.97 @ 6 Mb/s"
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	FrameRate string `json:"frameRate,omitempty"`
	Kbps      int    `json:"kbps,omitempty"`
	Codec     string `json:"codec,omitempty"`
}

// Lane groups the outputs of a hop that share a feeder: the pass-through
// route of one input (or of the inputs one output shares), or one processing
// service. A hop that plays two inputs to two outputs has two pass-through
// lanes, "lane:passthrough:<entity id of the first input>", not one lane that
// joins both; a hop with a single pass-through lane names it
// "lane:passthrough". Lanes are ordered pass-through first, then descrambled,
// then processing services by name, and the lane of outputs that could not
// be traced last.
type Lane struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// Summary: "3 outputs · 2 rungs · 1 unrouted".
	Summary string `json:"summary"`
	// Inputs and Outputs are entity IDs, Blocks and Packagers block IDs.
	Inputs    []string `json:"inputs"`
	Blocks    []string `json:"blocks"`
	Outputs   []string `json:"outputs"`
	Packagers []string `json:"packagers"`
	// Unrouted lists the profiles of the processing service that feed no
	// output of the service: a configured rung that is not delivered.
	Unrouted []ProfileRef `json:"unrouted,omitempty"`
	// Services: see Hop.Services.
	Services []string `json:"services,omitempty"`
	// Groups are the RGroup.IDs shown in this lane (model "groups" only).
	Groups []string `json:"groups,omitempty"`
}

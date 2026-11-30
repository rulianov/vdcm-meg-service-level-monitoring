// Owner: WP4 (wave-0 stub by WP9). Path schema v3, docs/REDUNDANCY_REBUILD.md A.8. Every field is additive and
// omitempty: a graph built in the legacy model has none of them, and its stored form and hash do not change.
// Wave 0b (docs/REDUNDANCY_DELTAS.md 2.7): Node.Splice (model.go) is live state, so the TopologyHash projection that WP4
// implements must also zero it; RLeg.Role may be "virtual"; MaxBackupChains becomes 5 in backup_chain.go (WP4).
package path

import "vdcm-monitor/internal/redgroup"

// RGroup is a redundancy group in a served path (Hop.Groups). RGroup.State is the only place where
// redgroup.GroupState lives.
type RGroup struct {
	ID        string             `json:"id"` // redgroup.Group.ID
	Level     redgroup.Level     `json:"level"`
	Selection redgroup.Selection `json:"selection"`
	Policy    redgroup.Policy    `json:"policy"`
	Owner     string             `json:"owner"` // entity id of the node/block the group protects
	Lane      string             `json:"lane,omitempty"`
	// Legs keeps the order of redgroup.Group.Legs. The chain of a leg is derivable from Parent, so there is no chain field.
	Legs []RLeg `json:"legs"`
	// State is the live state; set by the serving store, never stored in a hash. Omitted in a stored version.
	State *redgroup.GroupState `json:"state,omitempty"`
}

// RLeg is a leg of an RGroup.
type RLeg struct {
	Entity     string      `json:"entity"`        // the node (a Source for input services) that draws the leg
	Via        string      `json:"via,omitempty"` // the leg endpoint entity when it differs from Entity (an input service)
	Sub        string      `json:"sub,omitempty"`
	Role       string      `json:"role"` // main|backup|alternate|merged|virtual (virtual: Entity is "" and WP4 sets Name "virtual alternate")
	Index      int         `json:"index"`
	Parent     *int        `json:"parent,omitempty"` // position in RGroup.Legs
	Active     bool        `json:"active"`           // the device says it carries, with Hop.Active applied; part of topology
	Upstream   string      `json:"upstream"`         // "in_service" | "external" | "none"
	Name       string      `json:"name,omitempty"`
	Candidates []Candidate `json:"candidates,omitempty"` // the sender when Upstream is "external"
}

// StateSnapshot is the live state of a graph (health, alarms, reachability, group states) taken at one moment, so an
// incident can show the picture it had even though state is not part of the stored topology.
type StateSnapshot struct {
	Version int                            `json:"version"`
	Hops    []HopState                     `json:"hops"`
	Nodes   map[string]NodeState           `json:"nodes"`  // entity id (inputs/outputs)
	Blocks  map[string]NodeState           `json:"blocks"` // block id
	Edges   map[string]string              `json:"edges"`  // edge id -> health
	Groups  map[string]redgroup.GroupState `json:"groups"`
}

// HopState is the state part of a Hop.
type HopState struct {
	VDCMID    string `json:"vdcmId"`
	Stage     int    `json:"stage"`
	Health    string `json:"health"`
	Reachable bool   `json:"reachable"`
}

// NodeState is the state part of a Node or a Block.
type NodeState struct {
	Health     string `json:"health"`
	AlarmCount int    `json:"alarmCount"`
	RootCause  bool   `json:"rootCause"`
	AffectedBy string `json:"affectedBy,omitempty"`
}

// ProtectionOpts changes how the protection rule reads a graph (ProtectionReasonsOpts, ProtectedJSONPathOpts).
type ProtectionOpts struct {
	SkipInputs bool // ignore backup-input reasons; the groups decide them
}

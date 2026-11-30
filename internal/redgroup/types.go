// Owner: WP9 (wave-0 contract, docs/REDUNDANCY_REBUILD.md A.2 and A.3 types). FROZEN: change only through the coordinator.
//
// Package redgroup holds the value types, the pure rules and the shadow record type of the redundancy groups. It
// imports only the Go standard library, so path, redundancy, service, redstore and the adapter can all use it.
package redgroup

import (
	"strings"
	"time"
)

// Level is the kind of redundancy a group describes.
type Level string

const (
	LevelInputTS      Level = "input_ts"
	LevelInputMerge   Level = "input_merge"
	LevelInputURL     Level = "input_url"
	LevelSvcAlternate Level = "svc_alternate"
	LevelOutAlternate Level = "out_alternate"
	LevelOutMerge     Level = "out_merge"
	// LevelDevice appears only in served paths (HA stages); it is never stored in redundancy_group.
	LevelDevice Level = "device"
)

// Valid reports whether l is one of the six stored levels.
func (l Level) Valid() bool {
	switch l {
	case LevelInputTS, LevelInputMerge, LevelInputURL, LevelSvcAlternate, LevelOutAlternate, LevelOutMerge:
		return true
	}
	return false
}

// Evaluated reports whether the groups of this level get a live state and raise alarms. An input_url group does not: the
// device states no active URL, and every URL leg points at the same Source, so the health of the legs is the health of one
// entity and no leg can be told carrying from standby. The monitor says nothing about it (no state, no on_backup,
// redundancy_lost, redundancy_degraded or redundancy_exhausted alarm); the service view only counts the configured URLs.
func (l Level) Evaluated() bool { return l != LevelInputURL }

// RelationKind is the kind of service relation this level can create: "ts_backup", "svc_alternate",
// "out_alternate"; "" for levels that never create one.
func (l Level) RelationKind() string {
	switch l {
	case LevelInputTS:
		return "ts_backup"
	case LevelSvcAlternate:
		return "svc_alternate"
	case LevelOutAlternate:
		return "out_alternate"
	}
	return ""
}

// Selection says how the legs of a group carry the stream.
type Selection string

const (
	SelectionSelect Selection = "select" // the device picks one leg
	SelectionMerge  Selection = "merge"  // all legs carry (hitless merge, dual streaming)
)

// Role is the role of a leg in its group.
type Role string

const (
	RoleMain      Role = "main"
	RoleBackup    Role = "backup"
	RoleAlternate Role = "alternate"
	RoleMerged    Role = "merged"
	// RoleVirtual is an alternate with no input (guide p.845): it has no entity, is never lost, and is only ever "on air" or not.
	RoleVirtual Role = "virtual"
)

// IdleStandbyIsNormalWhenAuto is the Q2 switch. [A: verify against reference/vdcm_api_doc.html that
// backupActivationMode "Auto" means the backup is not received until needed.] false makes an idle standby
// count as lost whatever the activation mode says.
const IdleStandbyIsNormalWhenAuto = true

// Policy is how the device switches. Zero value: everything unknown.
type Policy struct {
	Mode               string `json:"mode,omitempty"`       // Revertive | NonRevertive | Floating | Mixed, as the device says
	Activation         string `json:"activation,omitempty"` // Always | Auto
	DelayMainToBackupS *int   `json:"delayMainToBackupS,omitempty"`
	DelayBackupToMainS *int   `json:"delayBackupToMainS,omitempty"`
}

// OnBackupIsAbnormal is the owner rule, in one place. Revertive warns while on a backup. Floating and NonRevertive are
// normal on a backup. Mixed behaves like Floating on its regular legs and is abnormal only on its fallback leg
// (guide p.969, p.1003). A mode the device did not report is no judgement: the monitor never assumes a mode.
func (p Policy) OnBackupIsAbnormal(onFallback bool) bool {
	switch strings.ToLower(p.Mode) {
	case "revertive":
		return true
	case "mixed":
		return onFallback
	}
	return false
}

// NeedsManualRevert says the INFO note must tell the operator that only a manual "Revert to Main" returns the
// channel to its main (NonRevertive, guide p.1002-1003, p.123).
func (p Policy) NeedsManualRevert() bool { return strings.EqualFold(p.Mode, "NonRevertive") }

// StandbyMayBeIdle: Auto activation applies only to SRT, RIST and ABR2TS backups and is refused by the device with
// Revertive or Mixed (guide p.971, API doc backupActivationMode). false whatever the activation says when the
// master switch IdleStandbyIsNormalWhenAuto is off.
func (p Policy) StandbyMayBeIdle(legProtocol string) bool {
	if !IdleStandbyIsNormalWhenAuto || !strings.EqualFold(p.Activation, "Auto") {
		return false
	}
	if strings.EqualFold(p.Mode, "Revertive") || strings.EqualFold(p.Mode, "Mixed") {
		return false
	}
	return AutoCapable(legProtocol)
}

// AutoCapable: the transports whose backup can be inactive until needed.
func AutoCapable(protocol string) bool {
	switch strings.ToUpper(protocol) {
	case "SRT", "RIST", "HLS", "DASH", "HTTP":
		return true
	}
	return false
}

// FallbackPos is the position of the fallback leg of a Mixed group: the backup leg of the main chain with the
// highest Index (the lowest priority). -1 when the mode is not Mixed or the chain has fewer than two backups.
// The implementation is fallbackPos in rules.go (WP5).
func FallbackPos(g Group) int { return fallbackPos(g) }

// Leg is a leg of a stored group. Entities are entity IDs (uuid), not device native IDs.
type Leg struct {
	EntityID    string `json:"entityId"` // empty only for RoleVirtual
	RawID       string `json:"rawId,omitempty"`
	Sub         string `json:"sub,omitempty"`
	Role        Role   `json:"role"`
	Index       int    `json:"index"`
	Parent      *int   `json:"parent,omitempty"` // position in Group.Legs
	AlternateID *int   `json:"alternateId,omitempty"`
	Name        string `json:"name,omitempty"`
	Active      *bool  `json:"active,omitempty"`
	State       string `json:"state,omitempty"`
	// Programme is a hook for an operator declaration (Q3): "", "same" or "other". Nothing sets it today.
	Programme string `json:"programme,omitempty"`
}

// Group is a stored redundancy group (table redundancy_group + redundancy_leg).
type Group struct {
	ID            string    `json:"id"` // GroupID(OwnerEntityID, Level)
	VDCMID        string    `json:"vdcmId"`
	OwnerEntityID string    `json:"ownerEntityId"`
	Level         Level     `json:"level"`
	Selection     Selection `json:"selection"`
	Policy        Policy    `json:"policy"`
	Legs          []Leg     `json:"legs"` // main first
	ObservedAt    time.Time `json:"observedAt"`
}

// GroupID is the stored id of the group of an owner entity at a level.
func GroupID(ownerEntityID string, l Level) string { return ownerEntityID + ":" + string(l) }

// ActiveSet returns the positions whose Active is true, and whether any leg stated its activity.
func (g Group) ActiveSet() (pos []int, known bool) {
	for i, l := range g.Legs {
		if l.Active == nil {
			continue
		}
		known = true
		if *l.Active {
			pos = append(pos, i)
		}
	}
	return pos, known
}

// LegHealth is the health of one leg as the rules see it.
type LegHealth string

const (
	LegOK LegHealth = "ok"
	// LegDegraded: the leg's own input is fine but the chain that feeds it on the sender device is in WARNING
	// (LegFeed). It counts as not lost for the state selection and for switching; it never makes a group ALARM.
	LegDegraded LegHealth = "degraded"
	LegLost     LegHealth = "lost"
	LegUnknown  LegHealth = "unknown"
	// LegNA: not evaluated. A virtual alternate, an alternate (program-switching root) that is not on air, a leg whose
	// device is an inactive HA node. It is never lost and never counts as healthy or lost.
	LegNA LegHealth = "n/a"
)

// State is the state of a group.
type State string

const (
	StateOK             State = "ok"
	StateOnBackup       State = "on_backup"
	StateRedundancyLost State = "redundancy_lost"
	StateCarryingLost   State = "carrying_lost" // the carrying leg is lost, a healthy standby exists (a switch is due)
	StateBothLost       State = "both_lost"     // no leg is healthy
	StateUnknown        State = "unknown"
	// StateSwitched: a program-switching alternate is on air. Information only: never a warning, never protected.
	StateSwitched State = "switched"
)

// LegState is the evaluated state of one leg.
type LegState struct {
	Pos      int       `json:"pos"`
	EntityID string    `json:"entityId"`
	Sub      string    `json:"sub,omitempty"`
	Role     Role      `json:"role"`
	Health   LegHealth `json:"health"`
	Carrying bool      `json:"carrying"`
	Idle     bool      `json:"idle,omitempty"` // standby legitimately idle (StandbyMayBeIdle)
	Reasons  []string  `json:"reasons,omitempty"`
	Chain    int       `json:"chain"` // position of the root of the chain the leg belongs to (== Pos for a root)
	// Feed is the chain behind the sender of an external leg, with its live health. Set whenever the loader found it,
	// whatever the health of the leg is (the UI draws it); absent for a leg that is not fed from another device's service.
	Feed *LegFeed `json:"feed,omitempty"`
	// NodeStandby: the leg's device is the inactive node of a Main/Backup HA pair (LegFacts.NodeInactive). The leg is not
	// judged (Health n/a) and does not carry on air (Carrying false), whatever the device's own selector says.
	NodeStandby bool `json:"nodeStandby,omitempty"`
	// Selected: only with NodeStandby, the device's own selection (REST or gauge, ActiveKnown) uses this leg. It is what
	// the standby device would put on air if it became active; it never counts as carrying.
	Selected bool `json:"selected,omitempty"`
}

// LegFeedNode is one element of the chain that feeds an external leg: an input, a block or an output of the sender's
// service path, with its live health (OK, WARNING, ALARM or UNKNOWN). The JSON contract is web/src/api/path.ts LegFeedNode.
type LegFeedNode struct {
	Kind     string `json:"kind"` // input | block | output
	EntityID string `json:"entityId"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	Label    string `json:"label"`
	Sub      string `json:"sub,omitempty"`
	Health   string `json:"health"`
}

// LegFeed is the chain that feeds an external leg on the sender device (the backup service's own input, blocks and the
// output that feeds the leg), in signal order, ending at that output. Only the programme of the backup is in it, never the
// whole sender device. Health is the worst of the nodes (ALARM, WARNING, UNKNOWN, OK in that order); Reasons has one line
// per unhealthy node ("<node> alarm <name> (<severity>)", "<node> unknown ...", "<node> state WARNING").
// The JSON contract is web/src/api/path.ts LegFeed.
type LegFeed struct {
	Nodes   []LegFeedNode `json:"nodes"`
	Health  string        `json:"health"`
	Reasons []string      `json:"reasons,omitempty"`

	// Service and ServiceID name the backup service the chain belongs to. They are for the alarm texts and are not part
	// of the contract (not serialised).
	Service   string `json:"-"`
	ServiceID string `json:"-"`
}

// Feed health values (the words of the rest of the API).
const (
	FeedOK      = "OK"
	FeedWarning = "WARNING"
	FeedAlarm   = "ALARM"
	FeedUnknown = "UNKNOWN"
)

// FeedReasonPrefix starts the reason of a leg whose feed chain is not healthy.
const FeedReasonPrefix = "feed chain: "

// Values of GroupState.BackupIssue.
const (
	BackupIssueLost     = "lost"
	BackupIssueDegraded = "degraded"
)

// GroupState is the evaluated, live state of a group. It is derived, never stored in a version.
type GroupState struct {
	GroupID     string     `json:"groupId"`
	State       State      `json:"state"`
	Active      []int      `json:"active"` // carrying positions; empty with ActiveKnown=false when unknown
	ActiveKnown bool       `json:"activeKnown"`
	Basis       string     `json:"basis"` // "rest" | "gauge" | "inferred" | "merge"
	Conflict    bool       `json:"conflict,omitempty"`
	OnBackup    bool       `json:"onBackup"`       // a non-main leg carries (also when that is normal)
	Redundancy  bool       `json:"redundancyLost"` // fewer than 2 legs that are not lost
	Protected   bool       `json:"protected"`      // OnBackup && (policy abnormal || Redundancy): what service.protected counts
	Health      string     `json:"health"`         // OK | WARNING | ALARM | UNKNOWN, the group's advisory contribution
	Note        string     `json:"note,omitempty"` // e.g. "Floating: on the former backup, all legs healthy"
	Legs        []LegState `json:"legs"`
	Program     int        `json:"program"`            // position of the program root on air (the main root unless switched)
	Switched    bool       `json:"switched,omitempty"` // an alternate root is on air
	Fallback    bool       `json:"fallback,omitempty"` // Mixed: the fallback leg carries
	Cause       string     `json:"cause,omitempty"`    // "failure" | "other" | "unknown": set by the redundancy engine, never by Evaluate
	// BackupIssue says that a standby (non-carrying backup) leg is not healthy while the group is neither both_lost nor
	// carrying_lost: "lost" (no signal on the leg, or its feed chain is in ALARM) or "degraded" (its feed chain is in
	// WARNING and no leg is lost). The group health is then at least WARNING, never ALARM from this alone.
	BackupIssue string `json:"backupIssue,omitempty"`
}

// Leg returns the state of the leg at pos.
func (s GroupState) Leg(pos int) (LegState, bool) {
	for _, l := range s.Legs {
		if l.Pos == pos {
			return l, true
		}
	}
	return LegState{}, false
}

// LegFacts are the facts about one leg, filled by the loader (WP5 facts.go). All live, none from the stored path.
type LegFacts struct {
	Reachable bool      // the leg endpoint's device answers
	Alarms    []string  // texts of open loss-family/equipment alarms bound to the leg endpoint or its source/service parent
	Loss      *bool     // gauge verdict: Input_TSLoss==1 | Input_Svc_Loss==1 | Input_Svc_Present==0 -> true; all present and fine -> false; no gauge -> nil
	FlagsAt   time.Time // entity_status.observed_at; zero when no gauge

	Protocol     string // entity.Protocol of the leg endpoint: SRT, RIST, HLS, DASH, HTTP, UDP ...
	ReceiveState string // entity attr receiveState: "Active", "Inactive" or "" (not reported)
	ReceiveMode  string // entity attr receiveMode: "On", "Auto", "Off" or ""
	NodeInactive bool   // the endpoint's device reports itself Inactive in a Main/Backup pair (not Live-Live)

	// Feed is the live chain behind the sender of an external leg (the backup is another device's service); nil when the
	// leg has no resolved sender service. It is read from what is already loaded (no call to a device).
	Feed *LegFeed
}

// GroupFacts are the inputs of Evaluate.
type GroupFacts struct {
	Now        time.Time
	Group      Group
	Legs       []LegFacts // len == len(Group.Legs)
	InBackup   *bool      // Input_InBackup of the main source (input_ts) / Output_InBackup of the owner (out_alternate); nil none
	InBackupAt time.Time

	InBackupFreshFor time.Duration // 0 means GaugeFreshFor; ProcessingFreshFor for svc_alternate (the status is polled in turn)
	MergeLost        bool          // an open alarm 795, 1026 or 1028 is bound to the owner (a merge leg is not received)
}

const (
	RESTFreshFor       = 90 * time.Second // Group.ObservedAt older than this says nothing about now
	GaugeFreshFor      = 45 * time.Second
	ConflictAlarmAfter = 5 * time.Minute
)

const ProcessingFreshFor = 5 * time.Minute // processing status (serviceInBackup) is polled in turn, about every 2 minutes

// Active is the result of ActiveLegs.
type Active struct {
	Pos      []int
	Known    bool
	Basis    string
	Conflict bool
}

// Impact is what an alarm on a leg means for the service.
type Impact string

const (
	ImpactService    Impact = "service"
	ImpactRedundancy Impact = "redundancy"
	// ImpactNone: the alarm does not count for the service (an idle alternate, a virtual leg). Written to alarm_impact as 'none'.
	ImpactNone Impact = "none"
)

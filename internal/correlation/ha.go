package correlation

import (
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// HA group types and member roles (table ha_group, vdcm.ha_role).
const (
	HAPair = "pair"
	HAPool = "pool"
)

// Operating modes of an HA pair (ha_group.mode). In active_standby the backup is idle until the main fails; in
// active_active both devices carry the service all the time, so a backup leg that is active is the normal state.
// Only a pair can be active_active.
const (
	HAModeActiveStandby = "active_standby"
	HAModeActiveActive  = "active_active"
)

// ValidMode reports whether mode is a known operating mode.
func ValidMode(mode string) bool { return mode == HAModeActiveStandby || mode == HAModeActiveActive }

// Minimum overlap of output keys for a suggestion (docs/TASKS.md M4-01).
const (
	minSharedOutputs = 2
	// keyCap: an output key found on more devices than this does not say
	// that two devices are twins.
	keyCap = 8
)

// HAInfo is the redundancy configuration of a device, as discovery stores it
// in vdcm.ha_info.
type HAInfo struct {
	// Role is vDCM's backup.role: StandAlone, Main, Backup, Single, LiveLive,
	// Main_N_Over_1, Backup_N_Over_1.
	Role       string   `json:"role,omitempty"`
	Activation string   `json:"activation,omitempty"`
	Peers      []string `json:"peers,omitempty"`
	MainPeers  []string `json:"mainPeers,omitempty"`
}

// HAInfoOf converts the adapter's view of a device.
func HAInfoOf(ha vdcm.HA) HAInfo {
	out := HAInfo{Role: ha.Role, Activation: ha.CurrentActivation}
	for _, a := range ha.PeerAddrs {
		out.Peers = append(out.Peers, a)
	}
	if p := ha.SettingsSync.Peer; p != "" && ha.SettingsSync.Mode != "" && !strings.EqualFold(ha.SettingsSync.Mode, "off") {
		out.Peers = append(out.Peers, p)
	}
	for _, p := range ha.Peers {
		if p.IsMainPeer {
			out.MainPeers = append(out.MainPeers, p.Addr)
		}
	}
	out.Peers = canonAddrs(out.Peers)
	out.MainPeers = canonAddrs(out.MainPeers)
	return out
}

func (h HAInfo) redundant() bool {
	switch h.Role {
	case "Main", "Backup", "LiveLive", "Main_N_Over_1", "Backup_N_Over_1":
		return true
	}
	return false
}

// HADevice is a registered vDCM with what the HA logic needs.
type HADevice struct {
	Device
	Role      string // ha_role in the monitor: standalone, main, backup, member, spare
	Info      HAInfo
	Active    *bool // node_active
	Reachable bool
}

// HAMember is a vDCM in an HA group.
type HAMember struct {
	VDCMID    string `json:"vdcmId"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	Active    *bool  `json:"active"`
	Reachable bool   `json:"reachable"`
	// State is "active", "standby", "unreachable" or "unknown".
	State string `json:"state"`
	// DeviceRole is the backup.role the device reports (Main, Backup, LiveLive, ...); empty when unknown. It only
	// feeds the mode hint.
	DeviceRole string `json:"-"`
	// DevicePeers are the addresses the device names as its redundancy peers (heartbeat, settings sync); it only feeds
	// the warnings of the group.
	DevicePeers []string `json:"-"`
}

// HAGroupState is a group with the state derived from its members.
type HAGroupState struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	// Mode is the operating mode of a pair: active_standby (default) or active_active. A pool is always
	// active_standby.
	Mode     string     `json:"mode"`
	Detected bool       `json:"detected"`
	Members  []HAMember `json:"members"`
	// Spares counts the standby members that could take over now: a backup or
	// spare that is reachable and not already active. SpareTotal counts all
	// standby members.
	Spares     int `json:"spares"`
	SpareTotal int `json:"spareTotal"`
	// ActiveLegs lists the members that are active as a backup, that is, the
	// ones that have taken over.
	ActiveLegs []string `json:"activeLegs"`
	// Warning is set when a pool has no spare left or a pair has no active member.
	Warning string `json:"warning,omitempty"`
	// ModeHint is "active_active" when the devices of an active_standby pair look like an active/active pair, with
	// ModeHintReason saying what was seen. It is only a suggestion: the mode is never changed by itself.
	ModeHint       string `json:"modeHint,omitempty"`
	ModeHintReason string `json:"modeHintReason,omitempty"`
	// Warnings says where a device reports something else than the group says: another role (the group says main, the
	// device says Backup, or StandAlone) or a redundancy peer that is not in the group. Plain sentences, never an
	// error: the monitor only shows the disagreement and never changes a confirmed group by itself. Always present,
	// empty when the group agrees with its devices.
	Warnings []string `json:"warnings"`
}

func isStandby(role string) bool { return role == "backup" || role == "spare" }

// MemberState names the state of a member.
func MemberState(active *bool, reachable bool) string {
	switch {
	case !reachable:
		return "unreachable"
	case active == nil:
		return "unknown"
	case *active:
		return "active"
	}
	return "standby"
}

// Summarise derives spares and the active legs of a group.
func Summarise(g HAGroupState) HAGroupState {
	g.Spares, g.SpareTotal, g.ActiveLegs = 0, 0, []string{}
	if g.Warnings == nil {
		g.Warnings = []string{}
	}
	activeAny := false
	for i, m := range g.Members {
		g.Members[i].State = MemberState(m.Active, m.Reachable)
		if m.Reachable && m.Active != nil && *m.Active {
			activeAny = true
		}
		if !isStandby(m.Role) {
			continue
		}
		g.SpareTotal++
		if g.Members[i].State == "active" {
			g.ActiveLegs = append(g.ActiveLegs, m.VDCMID)
		}
		if m.Reachable && (m.Active == nil || !*m.Active) {
			g.Spares++
		}
	}
	switch {
	case g.Type == HAPool && g.SpareTotal > 0 && g.Spares == 0:
		g.Warning = "pool has no backup available"
	case g.Type == HAPair && len(g.Members) > 0 && !activeAny:
		g.Warning = "no member of the pair is active"
	}
	if g.Mode == "" {
		g.Mode = HAModeActiveStandby
	}
	if g.Mode == HAModeActiveActive {
		g.ActiveLegs = []string{} // both devices carry: no backup has "taken over"
	}
	g.ModeHint, g.ModeHintReason = ModeHintOf(g)
	return g
}

// ModeHintOf looks at an active_standby pair of two reachable devices and says whether they behave like an
// active/active pair: both configured Live/Live (backup.role LiveLive), or both reporting themselves active.
// The second can be seen for a moment during a switch-over, so it is a hint to the operator and nothing more.
func ModeHintOf(g HAGroupState) (hint, reason string) {
	if g.Type != HAPair || g.Mode != HAModeActiveStandby || len(g.Members) != 2 {
		return "", ""
	}
	liveLive, active := 0, 0
	for _, m := range g.Members {
		if !m.Reachable {
			return "", ""
		}
		if m.DeviceRole == "LiveLive" {
			liveLive++
		}
		if m.Active != nil && *m.Active {
			active++
		}
	}
	switch {
	case liveLive == 2:
		return HAModeActiveActive, "Both devices are configured as Live/Live."
	case active == 2:
		return HAModeActiveActive, "Both devices report themselves active."
	}
	return "", ""
}

// ValidateGroup checks a group definition.
func ValidateGroup(typ string, roles map[string]string) error {
	if typ != HAPair && typ != HAPool {
		return errString("type must be pair or pool")
	}
	valid := map[string]bool{"main": true, "backup": true, "member": true, "spare": true}
	mains, backups := 0, 0
	for id, r := range roles {
		if !valid[r] {
			return errString("member " + id + ": role must be main, backup, member or spare")
		}
		if r == "main" {
			mains++
		}
		if isStandby(r) {
			backups++
		}
	}
	if typ == HAPair {
		if len(roles) > 2 {
			return errString("a pair has at most two members")
		}
		if mains > 1 || backups > 1 {
			return errString("a pair has one main and one backup")
		}
		for id, r := range roles {
			if r == "member" || r == "spare" {
				return errString("member " + id + ": a pair uses the roles main and backup")
			}
		}
	}
	return nil
}

type errString string

func (e errString) Error() string { return string(e) }

// ---- suggestions -----------------------------------------------------------

// PeersOf returns the registered devices that are the redundancy partners of device id: the other members
// of its HA group, and the devices whose own redundancy configuration (backup.role Main, Backup, LiveLive
// or N-over-1) names an address of this device, or that this device names, in a heartbeat or settings-sync
// peer. Both sides must be configured for redundancy, as in Suggest. The result is sorted.
func PeersOf(devs []HADevice, id string) []string {
	var self *HADevice
	owner := map[string]string{}
	byID := make(map[string]*HADevice, len(devs))
	for i := range devs {
		d := &devs[i]
		byID[d.ID] = d
		if d.ID == id {
			self = d
		}
		for _, a := range d.Addrs {
			owner[a] = d.ID
		}
	}
	if self == nil {
		return nil
	}
	seen := map[string]bool{}
	if self.HAGroup != "" {
		for _, d := range devs {
			if d.ID != id && d.HAGroup == self.HAGroup {
				seen[d.ID] = true
			}
		}
	}
	for _, d := range devs {
		if d.ID == id || !d.Info.redundant() || !self.Info.redundant() {
			continue
		}
		for _, p := range self.Info.Peers {
			if owner[p] == d.ID {
				seen[d.ID] = true
			}
		}
		for _, p := range d.Info.Peers {
			if owner[p] == id {
				seen[d.ID] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for pid := range seen {
		out = append(out, pid)
	}
	sort.Strings(out)
	return out
}

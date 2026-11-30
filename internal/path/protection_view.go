package path

import (
	"fmt"
	"sort"
	"strings"

	"vdcm-monitor/internal/netendpoint"
	"vdcm-monitor/internal/redgroup"
)

// The protection view of a service (docs/ARCHITECTURE.md "Service protection view", docs/API_SPEC.md "Protection view"):
// what the service list and the service header say about redundancy, in three separate statements that are never
// collapsed into one word:
//
//   - is the service protected (does it have a backup that can take over: a redundancy group with a backup leg, or a
//     standby device in its HA stage), and how well (Status);
//   - is it on its main or on a backup now (OnAir), and by what (By);
//   - what each device that carries a leg says for itself (Devices): its role, whether it is on air or on standby, which
//     input it takes, its own health.
//
// An input_url group (an ABR2TS source with backup URLs) is not part of any of the three statements. The device does not
// say which URL is in use and every URL leg is the same Source, so the monitor claims nothing about carrying, standby or
// on air for it, and never alarms on it. The view only counts the URLs that are configured (ProtectionView.URLs); a service
// whose only layer is the URL group is "protected" when all four URL slots hold distinct URLs and "none" otherwise, and
// has no OnAir. A service with any other layer (an HA device layer, a TS, merge, service-alternate or output-alternate
// group) takes its chip, status and backups from those layers only.
//
// It is a pure function of the served (live) graph, so it says exactly what the Path tab draws, and it changes neither
// the health of the service nor any alarm: service.protected, the health rule and the impact of an alarm are untouched.

// Values of ProtectionView.Status.
const (
	// ProtectionProtected: every protection layer has a backup that can take over (no leg of a group is lost beyond the
	// carrying one, a standby device is reachable and not in ALARM). Being on a backup does not change it.
	ProtectionProtected = "protected"
	// ProtectionDegraded: a backup exists but cannot be relied on now: a standby leg is lost or degraded, the carrying leg
	// is lost (a switch is due), or the standby device is unreachable.
	ProtectionDegraded = "degraded"
	// ProtectionLost: no leg of a group is healthy.
	ProtectionLost = "lost"
	// ProtectionUnknown: the state of the groups could not be evaluated.
	ProtectionUnknown = "unknown"
	// ProtectionNone: the service has no backup: no group with a backup leg and no standby device. It is said, not left
	// out, so that a client knows the server looked (a row without a view is a server that does not say).
	ProtectionNone = "none"
)

// Values of ProtectionView.OnAir and ProtectionDevice.Input.
const (
	OnAirMain      = "main"
	OnAirBackup    = "backup"
	OnAirAlternate = "alternate" // a program-switching alternate is on air: another programme, not protection
	OnAirUnknown   = "unknown"
)

// Values of ProtectionLayer.Kind.
const (
	LayerDevice = "device" // the main and the standby device of an HA stage
	LayerGroup  = "group"  // a redundancy group with backup legs (input TS, input URL, service alternate, output alternate)
	LayerMerge  = "merge"  // a group whose legs all carry (hitless merge, dual streaming)
)

// URLSlots is the number of URL settings of an ABR2TS source: ABR_Url, backupUrl, secondaryMainUrl, secondaryBackupUrl.
const URLSlots = 4

// ProtectionURLs says how many distinct URLs an input_url group holds, of the URLSlots the source has.
type ProtectionURLs struct {
	Configured int `json:"configured"`
	Of         int `json:"of"`
}

// ProtectionLayer is one thing that protects the service. The layer of an input_url group is passive: Backups 0, Status
// none and OnAir unknown say "no statement" (the web type needs a value); it feeds no OnAir, status or backup count of the
// view, which counts the URLs apart (ProtectionView.URLs).
type ProtectionLayer struct {
	Kind    string `json:"kind"`
	Level   string `json:"level,omitempty"` // the redgroup.Level of a group
	Backups int    `json:"backups"`
	Status  string `json:"status"`
	OnAir   string `json:"onAir"`
	Mode    string `json:"mode,omitempty"` // the device's switch mode (Revertive, NonRevertive, Floating, Mixed), as it says
}

// ProtectionLeg is one leg of a group, in the words of the header: no entity ids, they are in the path.
type ProtectionLeg struct {
	Label    string `json:"label,omitempty"`
	Role     string `json:"role"`
	Index    int    `json:"index"`
	Health   string `json:"health"` // ok | degraded | lost | unknown | n/a (redgroup.LegHealth)
	Carrying bool   `json:"carrying"`
	// Endpoint is the real network endpoint of the input that draws the leg (EntityRef.Endpoint); absent for UDP.
	Endpoint *netendpoint.Endpoint `json:"endpoint,omitempty"`
}

// ProtectionDevice is one device of the service that holds a group or sits in an HA stage, with its own state. The legs
// of one device and the two devices of a pair do not share a state: each says its own.
type ProtectionDevice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Role in its HA stage: main or backup. A device that is not paired is main.
	Role string `json:"role"`
	// Carrying: the device carries the service now. False is standby (or a hot standby next to a carrying main).
	Carrying bool `json:"carrying"`
	// Input is the input the device takes: main, backup, alternate or unknown; "" for a device that holds no group.
	Input string `json:"input,omitempty"`
	// Health is the device's own health for this service (the hop health of the path).
	Health    string          `json:"health"`
	Reachable bool            `json:"reachable"`
	Status    string          `json:"status,omitempty"` // the protection status of the groups of this device
	Legs      []ProtectionLeg `json:"legs,omitempty"`
}

// ProtectionView is the protection of one service as the list and the header show it.
type ProtectionView struct {
	// Status: protected, degraded, lost, unknown or none; the worst of the layers.
	Status string `json:"status"`
	// Backups is the number of backups that stand behind the service: standby devices plus the backup legs of the deepest
	// group (the main device's chain; the standby device repeats the same legs, they are not counted twice). An input_url
	// group counts only when it is the whole protection of the service: 3 with four distinct URLs, else 0.
	Backups int `json:"backups"`
	// OnAir: main when every carrying device takes its main input and the main device carries; backup when a backup
	// carries (a backup leg of a carrying device, or the backup device); alternate for a program switch; unknown when
	// the device does not say. Absent for a service that has no backup (status none): it is on its only path, and for a
	// service whose only protection is its URL group (the device does not say which URL is in use).
	OnAir string `json:"onAir,omitempty"`
	// By says in a few words what carries when OnAir is backup ("MUX 01: backup input 233.33.1.2:50000").
	By []string `json:"by,omitempty"`
	// Mode is the switch mode of the group that is on a backup (Floating, NonRevertive, Revertive, Mixed), when known.
	Mode string `json:"mode,omitempty"`
	// URLs is set whenever the service has an input_url group (alone or next to other layers): how many distinct URLs it
	// holds, of four. It is a statement about configuration, not about which URL is in use or whether one works.
	URLs    *ProtectionURLs    `json:"urls,omitempty"`
	Layers  []ProtectionLayer  `json:"layers"`
	Devices []ProtectionDevice `json:"devices"`
}

func statusRank(s string) int {
	switch s {
	case ProtectionLost:
		return 3
	case ProtectionDegraded:
		return 2
	case ProtectionUnknown:
		return 1
	}
	return 0
}

func worseStatus(a, b string) string {
	if statusRank(b) > statusRank(a) {
		return b
	}
	return a
}

// protectsGroup reports how many backups the group stands for and whether it counts as protection at all: a select
// group with at least one backup leg; a merge group with at least two legs (the partner of the first); never a group of
// alternates only (a program switch is another programme, not protection).
func protectsGroup(g RGroup) (backups int, kind string, ok bool) {
	switch g.Selection {
	case redgroup.SelectionMerge:
		if n := len(g.Legs); n >= 2 {
			return n - 1, LayerMerge, true
		}
		return 0, "", false
	}
	for _, l := range g.Legs {
		if l.Role == string(redgroup.RoleBackup) {
			backups++
		}
	}
	return backups, LayerGroup, backups > 0
}

// urlLegCount is the number of distinct URLs of an input_url group: its legs with a url sub. The adapter makes a leg only
// of a URL that is set and not a duplicate of an earlier one, so the legs are the distinct URLs; the sub names are
// counted, not the legs, so that a stored group of an older build that repeats a sub is not counted twice.
func urlLegCount(g RGroup) int {
	seen := map[string]bool{}
	for _, l := range g.Legs {
		if strings.HasPrefix(l.Sub, "url:") {
			seen[l.Sub] = true
		}
	}
	return len(seen)
}

// groupStatus is the protection status one group's live state gives. No state says unknown, never protected.
func groupStatus(st *redgroup.GroupState) string {
	if st == nil {
		return ProtectionUnknown
	}
	switch st.State {
	case redgroup.StateBothLost:
		return ProtectionLost
	case redgroup.StateCarryingLost, redgroup.StateRedundancyLost:
		return ProtectionDegraded
	case redgroup.StateUnknown:
		return ProtectionUnknown
	}
	if st.BackupIssue != "" {
		return ProtectionDegraded
	}
	return ProtectionProtected
}

func groupOnAir(st *redgroup.GroupState) string {
	switch {
	case st == nil:
		return OnAirUnknown
	case st.Switched || st.State == redgroup.StateSwitched:
		return OnAirAlternate
	case st.OnBackup:
		return OnAirBackup
	case st.ActiveKnown:
		return OnAirMain
	}
	return OnAirUnknown
}

// nodeLabel finds the label of the node that draws a leg (an input of the hop).
func nodeLabel(h Hop, l RLeg) string {
	for _, n := range h.Inputs {
		if l.Entity != "" && n.Entity.EntityID == l.Entity {
			return strings.TrimPrefix(n.Entity.Label, "IN ")
		}
	}
	return l.Name
}

// nodeEndpoint finds the endpoint of the node that draws a leg.
func nodeEndpoint(h Hop, l RLeg) *netendpoint.Endpoint {
	for _, n := range h.Inputs {
		if l.Entity != "" && n.Entity.EntityID == l.Entity {
			return n.Entity.Endpoint
		}
	}
	return nil
}

// legHealthWord is the health word of a leg of a state.
func legStateOf(st *redgroup.GroupState, pos int) (health string, carrying bool) {
	if st == nil {
		return string(redgroup.LegUnknown), false
	}
	if l, ok := st.Leg(pos); ok {
		return string(l.Health), l.Carrying
	}
	return string(redgroup.LegUnknown), false
}

func ordinal(i int) string { return fmt.Sprintf("#%d", i) }

// Protection builds the protection view of a served graph (one whose groups carry their state). A graph that has neither
// a protecting group nor a standby device gives status none; a graph with no stage (a service that has no path yet)
// gives nil.
func Protection(g Graph) *ProtectionView {
	if len(g.Stages) == 0 {
		return nil
	}
	v := &ProtectionView{Status: ProtectionProtected, OnAir: OnAirMain, Layers: []ProtectionLayer{}, Devices: []ProtectionDevice{}}
	deviceBackups, groupBackups := 0, 0
	known := false               // some carrying element said where it is
	hasURL, urlCount := false, 0 // an input_url group: counted apart, never part of onAir, status, backups or the devices
	seen := map[string]int{}

	addDevice := func(d ProtectionDevice) *ProtectionDevice {
		if i, ok := seen[d.ID]; ok {
			return &v.Devices[i]
		}
		seen[d.ID] = len(v.Devices)
		v.Devices = append(v.Devices, d)
		return &v.Devices[len(v.Devices)-1]
	}

	for _, st := range g.Stages {
		if st.ReceiveOnly {
			continue
		}
		carrying := carryingHops(st, false)
		// When no hop of the stage carries (the device does not say, the stage is down) every hop speaks for the stage:
		// the verdict is then the groups' own.
		speaks := make([]bool, len(st.Hops))
		anyCarries := false
		for _, c := range carrying {
			anyCarries = anyCarries || c
		}
		for hi := range st.Hops {
			speaks[hi] = carrying[hi] || !anyCarries
		}
		// What each hop's own groups say, first: the device layer needs to know whether a standby device has anything left.
		type hopView struct {
			dev    ProtectionDevice
			holds  bool
			lost   bool
			layers []ProtectionLayer
		}
		views := make([]hopView, len(st.Hops))
		for hi, h := range st.Hops {
			dev := ProtectionDevice{ID: h.VDCM.ID, Name: h.VDCM.Name, Role: LegMain, Carrying: carrying[hi], Health: h.Health, Reachable: h.VDCM.Reachable}
			if h.Leg == LegBackup {
				dev.Role = LegBackup
			}
			hv := hopView{}
			devStatus := ""
			for _, rg := range h.Groups {
				if !rg.Level.Evaluated() {
					hasURL, urlCount = true, max(urlCount, urlLegCount(rg))
					continue
				}
				n, kind, ok := protectsGroup(rg)
				if !ok {
					continue
				}
				hv.holds = true
				status, onAir := groupStatus(rg.State), groupOnAir(rg.State)
				devStatus = worseStatus(devStatus, status)
				hv.lost = hv.lost || status == ProtectionLost
				if rg.State != nil {
					for pos, l := range rg.Legs {
						if l.Role == string(redgroup.RoleVirtual) {
							continue
						}
						health, carries := legStateOf(rg.State, pos)
						dev.Legs = append(dev.Legs, ProtectionLeg{Label: nodeLabel(h, l), Role: l.Role, Index: l.Index, Health: health, Carrying: carries,
							Endpoint: nodeEndpoint(h, l)})
					}
				}
				dev.Input = worseInput(dev.Input, onAir)
				if !speaks[hi] {
					continue // a standby device's own group is shown on its own chip: it does not say where the service is
				}
				v.Layers = append(v.Layers, ProtectionLayer{Kind: kind, Level: string(rg.Level), Backups: n, Status: status, OnAir: onAir, Mode: rg.Policy.Mode})
				v.Status = worseStatus(v.Status, status)
				groupBackups = max(groupBackups, n)
				known = known || onAir != OnAirUnknown
				switch onAir {
				case OnAirBackup:
					v.OnAir = OnAirBackup
					v.By = append(v.By, h.VDCM.Name+": "+carryingText(h, rg))
					if v.Mode == "" {
						v.Mode = rg.Policy.Mode
					}
				case OnAirAlternate:
					if v.OnAir != OnAirBackup {
						v.OnAir = OnAirAlternate
					}
				case OnAirUnknown:
					if v.OnAir == OnAirMain {
						v.OnAir = OnAirUnknown
					}
				}
			}
			if hv.holds {
				dev.Status = devStatus
			}
			hv.dev = dev
			views[hi] = hv
		}
		// The device layer: an HA stage that has a hop on the backup leg. The backup device is the protection, whether or
		// not it carries; it is no protection when it cannot be reached, is in ALARM or has lost every input of its groups.
		standby, usable, onBackupDevice := 0, 0, false
		aa := st.ActiveActive()
		for hi, h := range st.Hops {
			if h.Leg != LegBackup || aa {
				continue
			}
			standby++
			if h.VDCM.Reachable && h.Health != HealthAlarm && !views[hi].lost {
				usable++
			}
			if carrying[hi] {
				onBackupDevice = true
				v.By = append(v.By, "backup device "+h.VDCM.Name)
			}
		}
		if standby > 0 {
			ly := ProtectionLayer{Kind: LayerDevice, Backups: standby, Status: ProtectionProtected, OnAir: OnAirMain}
			if usable == 0 {
				ly.Status = ProtectionDegraded
			}
			if onBackupDevice {
				ly.OnAir = OnAirBackup
				v.OnAir = OnAirBackup
			}
			known = true
			v.Layers = append(v.Layers, ly)
			deviceBackups = max(deviceBackups, standby)
			v.Status = worseStatus(v.Status, ly.Status)
		}
		for _, hv := range views {
			if hv.holds || len(st.Hops) > 1 {
				addDevice(hv.dev)
			}
		}
	}
	v.Backups = deviceBackups + groupBackups
	var urlLayers []ProtectionLayer
	if hasURL {
		v.URLs = &ProtectionURLs{Configured: urlCount, Of: URLSlots}
		urlLayers = []ProtectionLayer{{Kind: LayerGroup, Level: string(redgroup.LevelInputURL), Status: ProtectionNone, OnAir: OnAirUnknown}}
	}
	if v.Backups == 0 {
		out := &ProtectionView{Status: ProtectionNone, URLs: v.URLs, Layers: append([]ProtectionLayer{}, urlLayers...), Devices: []ProtectionDevice{}}
		if hasURL && urlCount >= URLSlots { // the URL group is the whole protection: all four URLs are set
			out.Status, out.Backups = ProtectionProtected, URLSlots-1
		}
		return out
	}
	v.Layers = append(v.Layers, urlLayers...)
	if v.OnAir == OnAirMain && !known {
		v.OnAir = OnAirUnknown
	}
	sort.SliceStable(v.Devices, func(i, j int) bool {
		a, b := v.Devices[i], v.Devices[j]
		if a.Role != b.Role {
			return a.Role == LegMain
		}
		return a.Name < b.Name
	})
	return v
}

// worseInput says which of two inputs a device reports speaks for it: backup over alternate over main over unknown, so
// a device with one group on a backup input says so.
func worseInput(a, b string) string {
	rank := func(s string) int {
		switch s {
		case OnAirBackup:
			return 4
		case OnAirAlternate:
			return 3
		case OnAirMain:
			return 2
		case OnAirUnknown:
			return 1
		}
		return 0
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

// carryingText is "backup input 233.33.1.2:50000" or "backup #1": the leg that carries in a group that is on a backup.
func carryingText(h Hop, rg RGroup) string {
	if rg.State != nil {
		for pos, l := range rg.Legs {
			if ls, ok := rg.State.Leg(pos); ok && ls.Carrying && l.Role != string(redgroup.RoleMain) {
				what := "backup"
				if l.Role != string(redgroup.RoleBackup) {
					what = l.Role
				}
				if lbl := nodeLabel(h, l); lbl != "" {
					return what + " input " + lbl
				}
				if l.Index > 0 {
					return what + " " + ordinal(l.Index)
				}
				return what
			}
		}
	}
	return "backup"
}

// MergeProtection folds the views of the member services of a merged service into one: the worst status, a backup on air
// when any member is on one, the devices of every member (a device once, its worse state kept) and every layer. nil
// views are skipped; nil when there is none. A member with no OnAir (a service whose only protection is its URL group) takes
// the OnAir of the first member that has one. URLs are not summed or compared: the first member that has them keeps them.
func MergeProtection(views []*ProtectionView) *ProtectionView {
	var out *ProtectionView
	seen := map[string]int{}
	protecting := false
	for _, v := range views {
		protecting = protecting || (v != nil && v.Status != ProtectionNone)
	}
	for _, v := range views {
		// A member with no backup says nothing about the others: it is left out when any member has one.
		if v == nil || (protecting && v.Status == ProtectionNone) {
			continue
		}
		if out == nil {
			cp := *v
			cp.Layers = append([]ProtectionLayer{}, v.Layers...)
			cp.Devices = nil
			cp.By = append([]string(nil), v.By...)
			if v.URLs != nil {
				u := *v.URLs
				cp.URLs = &u
			}
			out = &cp
		} else {
			out.Status = worseStatus(out.Status, v.Status)
			out.Backups = max(out.Backups, v.Backups)
			out.Layers = append(out.Layers, v.Layers...)
			out.By = append(out.By, v.By...)
			if out.Mode == "" {
				out.Mode = v.Mode
			}
			if out.URLs == nil && v.URLs != nil {
				u := *v.URLs
				out.URLs = &u
			}
			switch {
			case out.OnAir == "" && v.OnAir != "":
				out.OnAir = v.OnAir // the first member said nothing (URL group only): this one speaks
			case v.OnAir == OnAirBackup:
				out.OnAir = OnAirBackup
			case v.OnAir == OnAirUnknown && out.OnAir == OnAirMain:
				out.OnAir = OnAirUnknown
			case v.OnAir == OnAirAlternate && out.OnAir == OnAirMain:
				out.OnAir = OnAirAlternate
			}
		}
		for _, d := range v.Devices {
			if i, ok := seen[d.ID]; ok {
				cur := &out.Devices[i]
				if statusRank(d.Status) > statusRank(cur.Status) {
					cur.Status = d.Status
				}
				continue
			}
			seen[d.ID] = len(out.Devices)
			out.Devices = append(out.Devices, d)
		}
	}
	if out != nil && out.Devices == nil {
		out.Devices = []ProtectionDevice{}
	}
	return out
}

package upgrade

import (
	"fmt"
	"sort"
	"strings"
)

// Device is what the planner knows about a device (from the registry; nothing is read live).
type Device struct {
	ID          string
	Name        string
	MgmtHost    string
	HAGroupID   string
	HAGroupName string
	// HAGroupMode is active_standby or active_active ("" for a standalone device).
	HAGroupMode string
	HARole      string // standalone, main, backup, member, spare
	// NodeActive is whether the device carries the services now (nil: not known).
	NodeActive *bool
	SWVersion  string
}

// Plan is the order in which the devices of a job are upgraded.
type Plan struct {
	Strategy Strategy `json:"strategy"`
	Targets  []Target `json:"targets"`
	Waves    int      `json:"waves"`
	// Warnings are things the operator must read before starting (shown in the preview).
	Warnings []string `json:"warnings"`
}

// legRank orders the devices of a pair: the one that is not active first, then by role (backup and
// spare before main), so that a pair with an unknown state still starts with its backup.
func legRank(d Device) int {
	r := 0
	switch {
	case d.NodeActive != nil && !*d.NodeActive:
		r = 0
	case d.NodeActive == nil:
		r = 10
	default:
		r = 20
	}
	switch d.HARole {
	case "backup", "spare":
	case "member":
		r++
	default: // main, standalone
		r += 2
	}
	return r
}

func label(d Device) string {
	if d.Name != "" {
		return d.Name
	}
	return d.MgmtHost
}

// BuildPlan orders the devices for a strategy. It does not check reachability or versions (that is
// the pre-flight); it only decides the waves and says what the operator must know.
func BuildPlan(devices []Device, o Options) (Plan, error) {
	o = o.withDefaults()
	p := Plan{Strategy: o.Strategy, Targets: []Target{}, Warnings: []string{}}
	if !o.Strategy.valid() {
		return p, &InvalidError{"strategy", "choose single, ha_rolling, rolling or bulk"}
	}
	if len(devices) == 0 {
		return p, &InvalidError{"vdcmIds", "choose at least one device"}
	}
	if len(devices) > MaxDevices {
		return p, &InvalidError{"vdcmIds", fmt.Sprintf("at most %d devices per job", MaxDevices)}
	}
	seen := map[string]bool{}
	for _, d := range devices {
		if seen[d.ID] {
			return p, &InvalidError{"vdcmIds", "a device is listed twice"}
		}
		seen[d.ID] = true
	}
	if o.Strategy == StrategySingle && len(devices) != 1 {
		return p, &InvalidError{"vdcmIds", "the single strategy upgrades exactly one device"}
	}
	if (o.Strategy == StrategyBulk || o.Switchover == SwitchoverFailover) && !o.AcknowledgeOnAir {
		return p, &InvalidError{"acknowledgeOnAir", "this upgrade takes services off air or through a failover; confirm that you accept it"}
	}

	// Members of each pair that are in the job.
	groups := map[string][]Device{}
	for _, d := range devices {
		if d.HAGroupID != "" {
			groups[d.HAGroupID] = append(groups[d.HAGroupID], d)
		}
	}
	// stage: 0 for the first leg of a pair (and standalone devices), 1 for the second, and so on.
	stage := map[string]int{}
	for _, members := range groups {
		sort.SliceStable(members, func(i, j int) bool {
			if a, b := legRank(members[i]), legRank(members[j]); a != b {
				return a < b
			}
			return label(members[i]) < label(members[j])
		})
		for i, m := range members {
			stage[m.ID] = i
		}
	}

	ordered := append([]Device(nil), devices...)
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if stage[a.ID] != stage[b.ID] {
			return stage[a.ID] < stage[b.ID]
		}
		// Pairs before standalone devices within a stage, so the risky part comes first while
		// people watch; then by name for a stable order.
		if (a.HAGroupID == "") != (b.HAGroupID == "") {
			return a.HAGroupID != ""
		}
		return label(a) < label(b)
	})

	gated := o.Strategy != StrategyBulk && o.Switchover == SwitchoverGate
	needsSwitch := func(d Device) bool {
		if d.HAGroupID == "" || d.HAGroupMode == "active_active" {
			return false
		}
		return d.NodeActive == nil || *d.NodeActive
	}

	switch o.Strategy {
	case StrategySingle, StrategyBulk:
		for _, d := range ordered {
			p.Targets = append(p.Targets, newTarget(d, 0, gated && needsSwitch(d)))
		}
	default:
		// Batches of MaxUnavailable; a new batch starts when a stage ends (the second legs wait
		// for every first leg) and a pair never has two devices in one batch.
		wave, inWave := 0, 0
		groupsInWave := map[string]bool{}
		prevStage := -1
		for _, d := range ordered {
			s := stage[d.ID]
			full := inWave >= o.MaxUnavailable
			clash := d.HAGroupID != "" && groupsInWave[d.HAGroupID]
			if inWave > 0 && (full || clash || s != prevStage) {
				wave++
				inWave = 0
				groupsInWave = map[string]bool{}
			}
			prevStage = s
			gate := gated && needsSwitch(d) && o.Strategy == StrategyHARolling
			p.Targets = append(p.Targets, newTarget(d, wave, gate))
			inWave++
			if d.HAGroupID != "" {
				groupsInWave[d.HAGroupID] = true
			}
		}
	}
	for _, t := range p.Targets {
		if t.Wave+1 > p.Waves {
			p.Waves = t.Wave + 1
		}
	}
	p.Warnings = warnings(devices, groups, o, p)
	return p, nil
}

func newTarget(d Device, wave int, gate bool) Target {
	role := d.HARole
	if role == "" {
		role = "standalone"
	}
	return Target{
		VDCMID: d.ID, Name: label(d), MgmtHost: d.MgmtHost, Wave: wave,
		HAGroupID: d.HAGroupID, HAGroupName: d.HAGroupName, HARole: role, WasActive: d.NodeActive,
		NeedsSwitchover: gate, Phase: PhasePending, State: TargetWaiting, VersionBefore: d.SWVersion,
	}
}

func warnings(devices []Device, groups map[string][]Device, o Options, p Plan) []string {
	// Never nil: the preview sends it as JSON, and null is not a list (the page read null.length and crashed).
	w := []string{}
	if o.Strategy == StrategyBulk && len(devices) > 1 {
		w = append(w, fmt.Sprintf("Bulk: all %d devices restart at the same time. Every service on them goes off air until they are back.", len(devices)))
	}
	byWave := map[int]map[string]int{}
	for _, t := range p.Targets {
		if t.HAGroupID == "" {
			continue
		}
		if byWave[t.Wave] == nil {
			byWave[t.Wave] = map[string]int{}
		}
		byWave[t.Wave][t.HAGroupID]++
	}
	names := make([]string, 0, len(groups))
	for id := range groups {
		names = append(names, id)
	}
	sort.Strings(names)
	for _, id := range names {
		members := groups[id]
		gname := members[0].HAGroupName
		if gname == "" {
			gname = "an HA group"
		}
		for _, n := range byWave {
			if n[id] > 1 {
				w = append(w, fmt.Sprintf("Both devices of %s restart at the same time: the pair gives no protection during this upgrade.", gname))
				break
			}
		}
		if len(members) == 1 && members[0].HAGroupMode != "active_active" {
			d := members[0]
			if d.NodeActive == nil || *d.NodeActive {
				w = append(w, fmt.Sprintf("%s may be the active device of %s and its partner is not in this job: its services move to the partner (which keeps the old version) or go off air.", label(d), gname))
			}
		}
		for _, d := range members {
			if d.NodeActive == nil {
				w = append(w, fmt.Sprintf("Which device of %s is active is not known (%s); the backup role is upgraded first.", gname, label(d)))
				break
			}
		}
		if members[0].HAGroupMode == "active_active" {
			w = append(w, fmt.Sprintf("%s is active/active: both devices carry the services, so each upgrade halves the capacity until the device is back.", gname))
		}
	}
	if o.Strategy == StrategyRolling && o.MaxUnavailable > 1 {
		w = append(w, fmt.Sprintf("Up to %d devices restart at the same time.", o.MaxUnavailable))
	}
	if o.Switchover == SwitchoverFailover && len(groups) > 0 {
		w = append(w, "The active device of a pair is upgraded without waiting: the pair must fail over by itself when the device restarts.")
	}
	vers := map[string]bool{}
	for _, d := range devices {
		vers[strings.TrimSpace(d.SWVersion)] = true
	}
	if len(vers) > 1 {
		w = append(w, "The devices run different software versions now; check that the package upgrades from each of them.")
	}
	return w
}

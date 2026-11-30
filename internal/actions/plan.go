package actions

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
)

// Facts are the in-device facts of a service that the path graph does not
// carry: its entities and the edges between them (alternates, backups, TS
// backup), as discovery stored them.
type Facts struct {
	Members []path.Member
	Edges   []path.DeviceEdge
}

// DeviceStatus is what the registry knows about a vDCM and the action path needs.
type DeviceStatus struct {
	Enabled bool
	// RESTState is the monitor's view of the REST API ("up" when it answers).
	RESTState     string
	HasPrivileged bool
}

// PlanInput is everything Plan reads.
type PlanInput struct {
	Graph   path.Graph
	Facts   Facts
	Devices map[string]DeviceStatus
	// Carry is what the live state of the groups of the graph says about the carrying legs (path.LiveCarry), the same
	// state the header of the Path tab shows. Where it names the legs of a switch they decide which leg is active;
	// the edges of Facts (written by the inventory, up to its interval old) decide only where it is silent. nil: the
	// edges decide everywhere (the legacy model).
	Carry []path.CarryView
}

// Basis of the active leg of an action (Action.ActiveBasis): how the plan knows which leg carries.
const (
	// BasisEdge: the in-device edge the last inventory stored (docs: up to one inventory interval old).
	BasisEdge = "edge"
)

// Roles of a leg.
const (
	roleMain      = "main"
	roleBackup    = "backup"
	roleAlternate = "alternate"
)

type planner struct {
	carry    []path.CarryView
	in       PlanInput
	members  map[string]*path.Member
	out, in2 map[string][]path.DeviceEdge // by from / by to
	labels   map[string]string            // entity ID -> label shown in the path
	hops     []hopAt
	actions  []Action
}

type hopAt struct {
	stage int
	red   string
	hop   *path.Hop
	// aa: the stage is an active/active pair (path.Stage.ActiveActive).
	aa bool
}

// Plan computes the actions of a service from its path and facts. It is a
// pure function; the device is not consulted. Availability here is what the
// monitor knows (reachability, credentials, ambiguity); Execute checks the
// device itself again.
func Plan(in PlanInput) []Action {
	p := &planner{in: in, carry: in.Carry, members: map[string]*path.Member{}, out: map[string][]path.DeviceEdge{},
		in2: map[string][]path.DeviceEdge{}, labels: map[string]string{}}
	for i := range in.Facts.Members {
		m := &in.Facts.Members[i]
		p.members[m.ID] = m
	}
	for _, e := range in.Facts.Edges {
		p.out[e.From] = append(p.out[e.From], e)
		p.in2[e.To] = append(p.in2[e.To], e)
	}
	for si := range in.Graph.Stages {
		st := &in.Graph.Stages[si]
		if st.ReceiveOnly {
			continue // nothing to switch on a device that only receives
		}
		for hi := range st.Hops {
			h := &st.Hops[hi]
			p.hops = append(p.hops, hopAt{st.Index, st.Redundancy, h, st.ActiveActive()})
			for _, n := range h.Inputs {
				p.labels[n.Entity.EntityID] = n.Entity.Label
			}
			for _, n := range h.Outputs {
				p.labels[n.Entity.EntityID] = n.Entity.Label
			}
		}
	}
	p.tsGroups()
	p.ownerGroups()
	p.deviceSwitches()
	sort.SliceStable(p.actions, func(i, j int) bool {
		a, b := p.actions[i], p.actions[j]
		if a.VDCMName != b.VDCMName {
			return a.VDCMName < b.VDCMName
		}
		if a.Entity.Label != b.Entity.Label {
			return a.Entity.Label < b.Entity.Label
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Title < b.Title
	})
	if p.actions == nil {
		return []Action{}
	}
	return p.actions
}

func (p *planner) label(m *path.Member) string {
	if l := p.labels[m.ID]; l != "" {
		return l
	}
	if m.Name != "" {
		return m.Name
	}
	return m.NativeID
}

// hopOf finds the hop that holds an entity of a vDCM: by the input, output or
// block that shows it, else the first hop of the device.
func (p *planner) hopOf(vdcmID string, ids ...string) *hopAt {
	want := map[string]bool{}
	for _, id := range ids {
		if id != "" {
			want[id] = true
		}
	}
	var first *hopAt
	for i := range p.hops {
		h := &p.hops[i]
		if h.hop.VDCM.ID != vdcmID {
			continue
		}
		if first == nil {
			first = h
		}
		for _, n := range h.hop.Inputs {
			if want[n.Entity.EntityID] {
				return h
			}
		}
		for _, n := range h.hop.Outputs {
			if want[n.Entity.EntityID] {
				return h
			}
		}
		for _, b := range h.hop.Blocks {
			if want[b.ID] {
				return h
			}
		}
	}
	return first
}

// base fills what every action of a device shares and the device-level
// reason an action cannot run.
func (p *planner) base(vdcmID string, h *hopAt) (a Action, code, reason string) {
	a.VDCMID = vdcmID
	if h != nil {
		a.VDCMName, a.HopLeg, a.HopActive = h.hop.VDCM.Name, h.hop.Leg, h.hop.Active
		if h.aa {
			a.HAMode = path.HAModeActiveActive
		}
	}
	if a.VDCMName == "" {
		a.VDCMName = vdcmID
	}
	ds, known := p.in.Devices[vdcmID]
	switch {
	case !known:
		return a, ReasonDeviceUnreachable, "The monitor has no record of this device."
	case !ds.Enabled:
		return a, ReasonDeviceDisabled, a.VDCMName + " is disabled in the monitor."
	case h != nil && !h.hop.VDCM.Reachable, ds.RESTState != "up":
		return a, ReasonDeviceUnreachable, a.VDCMName + " cannot be reached over its REST API right now (state: " + stateWord(ds.RESTState) + ")."
	case !ds.HasPrivileged:
		return a, ReasonNoCredential, "No privileged (Rest user) credential is stored for " + a.VDCMName + "; the read-only account cannot switch."
	}
	return a, "", ""
}

func stateWord(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// liveLegs asks the live state of the groups which of the legs carry: the group of the level whose owner is the node or
// block owner, and a leg is found by any of its keys (the node that draws it, the input service or profile behind it).
// ok is false unless the group is known and every leg of the switch is named by it; the caller then keeps the edges.
func (p *planner) liveLegs(level redgroup.Level, owner string, legs [][]string) (carries []bool, basis string, ok bool) {
	for _, v := range p.carry {
		if v.Level != level || v.Owner != owner {
			continue
		}
		carries = make([]bool, len(legs))
		for i, keys := range legs {
			found := false
			for _, k := range keys {
				if c, in := v.Legs[k]; in {
					carries[i], found = c, true
					break
				}
			}
			if !found {
				return nil, "", false
			}
		}
		return carries, v.Basis, true
	}
	return nil, "", false
}

// finish applies the generic availability rules and stores the action.
func (p *planner) finish(a Action, code, reason string, ambiguous bool) {
	switch {
	case code != "":
		a.ReasonCode, a.Reason = code, reason
	case ambiguous:
		a.ReasonCode = ReasonAmbiguous
		a.Reason = "The same input is more than one leg of this service on the device; the target cannot be named unambiguously."
	case a.CurrentlyActive:
		a.ReasonCode, a.Reason = ReasonAlreadyActive, "This input already carries the service."
	default:
		a.Available = true
	}
	a.ID = actionID(a)
	p.actions = append(p.actions, a)
}

func actionID(a Action) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{a.Kind, a.plan.mechanism, a.VDCMID, a.plan.ownerNative, a.plan.targetNative}, "|")))
	return "act_" + hex.EncodeToString(sum[:8])
}

// ---- TS backup (input redundancy) ---------------------------------------------

func (p *planner) tsGroups() {
	for _, m := range p.in.Facts.Members {
		if m.Kind != vdcm.KindSource {
			continue
		}
		var backups []path.DeviceEdge
		for _, e := range p.out[m.ID] {
			if e.Kind == vdcm.EdgeTSBackup {
				backups = append(backups, e)
			}
		}
		if len(backups) == 0 {
			continue
		}
		main := p.members[m.ID]
		sort.SliceStable(backups, func(i, j int) bool {
			return backupIndex(p.members[backups[i].To]) < backupIndex(p.members[backups[j].To])
		})
		type tsLeg struct {
			m      *path.Member
			role   string
			active bool
		}
		legs := []tsLeg{{main, roleMain, false}}
		activeBackup := false
		for _, e := range backups {
			bm := p.members[e.To]
			if bm == nil {
				continue
			}
			act := e.Active != nil && *e.Active
			activeBackup = activeBackup || act
			legs = append(legs, tsLeg{bm, roleBackup, act})
		}
		legs[0].active = !activeBackup
		basis := BasisEdge
		keys := make([][]string, len(legs))
		for i, l := range legs {
			keys[i] = []string{l.m.ID}
		}
		if carries, b, ok := p.liveLegs(redgroup.LevelInputTS, main.ID, keys); ok {
			for i := range legs {
				legs[i].active = carries[i]
			}
			basis = b
		}
		var from Leg
		byNative := map[string]Leg{}
		for _, l := range legs {
			lg := Leg{Role: l.role, Label: p.label(l.m), EntityID: l.m.ID}
			byNative[l.m.NativeID] = lg
			if l.active {
				from = lg
			}
		}
		h := p.hopOf(main.VDCMID, main.ID)
		var warn []string
		if mode, _ := main.Attrs["tsBackupMode"].(string); mode != "" && !strings.EqualFold(mode, "NonRevertive") {
			warn = append(warn, fmt.Sprintf("The TS backup mode is %s: the device may switch back by itself after its configured delay.", mode))
		}
		for _, l := range legs {
			a, code, reason := p.base(main.VDCMID, h)
			a.Kind, a.Level = KindActivateInput, LevelInput
			a.Entity = EntityRef{EntityID: main.ID, Kind: string(main.Kind), Label: p.label(main)}
			a.From = from
			a.To = byNative[l.m.NativeID]
			a.CurrentlyActive, a.ActiveBasis = l.active, basis
			a.Warnings = warn
			a.Title = "Use input " + endpoint(p.label(l.m)) + " on " + a.VDCMName
			a.Description = fmt.Sprintf("On %s, input %s will carry the TS group of %s (%s input)%s.", a.VDCMName, p.label(l.m), p.label(main), l.role, instead(from))
			a.plan = execPlan{mechanism: mechTS, ownerNative: main.NativeID, targetNative: l.m.NativeID, legs: byNative}
			p.finish(a, code, reason, false)
		}
	}
}

func backupIndex(m *path.Member) int {
	if m == nil {
		return 1 << 20
	}
	switch v := m.Attrs["backupIndex"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, _ := strconv.Atoi(v)
		return n
	}
	return 1 << 20
}

func instead(from Leg) string {
	if from.Label == "" {
		return ""
	}
	return " instead of " + from.Label
}

// endpoint drops the "IN "/"OUT " prefix of a path label.
func endpoint(label string) string {
	for _, pre := range []string{"IN ", "OUT "} {
		if strings.HasPrefix(label, pre) {
			return strings.TrimPrefix(label, pre)
		}
	}
	return label
}

// ---- output and processing services -------------------------------------------

func (p *planner) ownerGroups() {
	for _, m := range p.in.Facts.Members {
		var kind, level, mech string
		switch m.Kind {
		case vdcm.KindOutputService:
			kind, level, mech = KindSwitchLeg, LevelOutput, mechOutput
		case vdcm.KindProcessingService:
			kind, level, mech = KindSwitchProcessing, LevelProcessing, mechProcessing
		default:
			continue
		}
		owner := p.members[m.ID]
		type svcLeg struct {
			up     *path.Member
			role   string
			edge   path.DeviceEdge
			active bool
		}
		var legs []svcLeg
		for _, e := range p.in2[owner.ID] {
			var role string
			switch e.Kind {
			case vdcm.EdgeRoutes, vdcm.EdgeProcesses:
				role = roleMain
			case vdcm.EdgeAlternate:
				role = roleAlternate
			case vdcm.EdgeBackup:
				role = roleBackup
			default:
				continue
			}
			up := p.members[e.From]
			if up == nil || up.VDCMID != owner.VDCMID {
				continue
			}
			legs = append(legs, svcLeg{up: up, role: role, edge: e})
		}
		if len(legs) < 2 {
			continue
		}
		sort.SliceStable(legs, func(i, j int) bool {
			ri, rj := rolePrec(legs[i].role), rolePrec(legs[j].role)
			if ri != rj {
				return ri < rj
			}
			return legs[i].up.ID < legs[j].up.ID
		})
		// A leg is active when the device says so; when it says nothing about
		// any leg, the main one is (the same rule as the path).
		anyTrue := false
		for i := range legs {
			if legs[i].edge.Active != nil && *legs[i].edge.Active {
				anyTrue = true
			}
		}
		natives := map[string]int{}
		for i := range legs {
			switch {
			case legs[i].edge.Active != nil:
				legs[i].active = *legs[i].edge.Active
			case legs[i].role == roleMain:
				legs[i].active = !anyTrue
			}
			natives[legs[i].up.NativeID]++
		}
		// The live state of the group decides when it names every leg: the edges are as old as the last inventory.
		basis := BasisEdge
		rgLevel, carrier := redgroup.LevelSvcAlternate, owner.ID
		if m.Kind == vdcm.KindOutputService {
			rgLevel, carrier = redgroup.LevelOutAlternate, p.parentOf(owner.ID, vdcm.KindOutputTS)
		}
		keys := make([][]string, len(legs))
		for i, l := range legs {
			keys[i] = p.legKeys(l.up)
		}
		if carries, b, ok := p.liveLegs(rgLevel, carrier, keys); ok {
			for i := range legs {
				legs[i].active = carries[i]
			}
			basis = b
		}
		byNative := map[string]Leg{}
		var from Leg
		for _, l := range legs {
			lg := Leg{Role: l.role, Label: p.legLabel(l.up), EntityID: p.inputEntity(l.up)}
			byNative[l.up.NativeID] = lg
			if l.active {
				from = lg
			}
		}
		ownerLabel := p.ownerLabel(owner)
		h := p.hopOf(owner.VDCMID, p.parentOf(owner.ID, vdcm.KindOutputTS), owner.ID)
		for _, l := range legs {
			a, code, reason := p.base(owner.VDCMID, h)
			a.Kind, a.Level = kind, level
			a.Entity = EntityRef{EntityID: owner.ID, Kind: string(owner.Kind), Label: ownerLabel}
			a.From, a.To = from, byNative[l.up.NativeID]
			a.CurrentlyActive, a.ActiveBasis = l.active, basis
			noun := "output " + endpoint(ownerLabel)
			if m.Kind == vdcm.KindProcessingService {
				noun = "processing " + ownerLabel
			}
			a.Title = fmt.Sprintf("Switch %s to %s input %s on %s", noun, l.role, endpoint(a.To.Label), a.VDCMName)
			a.Description = fmt.Sprintf("On %s, %s will take its %s input %s%s.", a.VDCMName, noun, l.role, a.To.Label, instead(from))
			a.plan = execPlan{mechanism: mech, ownerNative: owner.NativeID, targetNative: l.up.NativeID, legs: byNative}
			p.finish(a, code, reason, natives[l.up.NativeID] > 1)
		}
	}
}

func rolePrec(r string) int {
	switch r {
	case roleMain:
		return 0
	case roleAlternate:
		return 1
	}
	return 2
}

func (p *planner) parentOf(id string, kind vdcm.Kind) string {
	for _, e := range p.in2[id] {
		if e.Kind == vdcm.EdgeContains {
			if f := p.members[e.From]; f != nil && f.Kind == kind {
				return f.ID
			}
		}
	}
	return ""
}

// inputEntity is the entity that shows the leg in the path: the source of an
// input service, else the upstream entity itself.
func (p *planner) inputEntity(up *path.Member) string {
	if up.Kind == vdcm.KindInputService {
		if s := p.parentOf(up.ID, vdcm.KindSource); s != "" {
			return s
		}
	}
	return up.ID
}

// legKeys are the ids a leg's upstream entity may be drawn by in a group of the path: the entity itself (an input
// service is the Via of its source's leg), the source of an input service (the node), the processing service of a profile.
func (p *planner) legKeys(up *path.Member) []string {
	keys := []string{up.ID}
	if s := p.inputEntity(up); s != up.ID {
		keys = append(keys, s)
	}
	if up.Kind == vdcm.KindProfile {
		if pr := p.parentOf(up.ID, vdcm.KindProcessingService); pr != "" {
			keys = append(keys, pr)
		}
	}
	return keys
}

func (p *planner) legLabel(up *path.Member) string {
	if up.Kind == vdcm.KindInputService {
		if s := p.parentOf(up.ID, vdcm.KindSource); s != "" {
			if sm := p.members[s]; sm != nil {
				return p.label(sm)
			}
		}
	}
	if up.Name != "" {
		return up.Name
	}
	return up.NativeID
}

func (p *planner) ownerLabel(owner *path.Member) string {
	if owner.Kind == vdcm.KindOutputService {
		if ts := p.parentOf(owner.ID, vdcm.KindOutputTS); ts != "" {
			if tm := p.members[ts]; tm != nil {
				return p.label(tm)
			}
		}
	}
	if owner.Name != "" {
		return owner.Name
	}
	return owner.NativeID
}

// ---- device pairs ---------------------------------------------------------------

// deviceSwitches lists, for a stage that is a main/backup pair, the hand-over
// to the device that is not active. They are never available: the vDCM API
// documents backup.currentActivation (AppSettings/Node/Configuration/Backup) as
// a changeable field but not what writing it does to the pair (which device
// transmits, whether the peer takes over by itself), and a wrong guess takes a
// service off air.
func (p *planner) deviceSwitches() {
	for _, st := range p.in.Graph.Stages {
		if st.ReceiveOnly {
			continue
		}
		legs := map[string]bool{}
		for _, h := range st.Hops {
			legs[h.Leg] = true
		}
		if !legs[path.LegMain] || !legs[path.LegBackup] {
			continue
		}
		aa := st.ActiveActive()
		var from *path.Hop
		for i := range st.Hops {
			if st.Hops[i].Active {
				from = &st.Hops[i]
			}
		}
		for i := range st.Hops {
			h := &st.Hops[i]
			// In an active/active pair every device is listed, not only the one that does not carry: there is no
			// active leg to hand over, and the list says so instead of showing nothing.
			if (h.Active && !aa) || (h.Leg != path.LegMain && h.Leg != path.LegBackup) {
				continue
			}
			ha := &hopAt{st.Index, st.Redundancy, h, aa}
			a, _, _ := p.base(h.VDCM.ID, ha)
			a.Kind, a.Level = KindSwitchLeg, LevelDevice
			a.Entity = EntityRef{EntityID: h.VDCM.ID, Kind: "vdcm", Label: h.VDCM.Name}
			if from != nil {
				a.From = Leg{Role: from.Leg, Label: from.VDCM.Name}
			}
			a.To = Leg{Role: h.Leg, Label: h.VDCM.Name}
			a.Title = fmt.Sprintf("Switch output to %s (%s)", h.Leg, h.VDCM.Name)
			a.Description = fmt.Sprintf("Hand the service of stage %d over to %s, the %s device of the pair.", st.Index, h.VDCM.Name, h.Leg)
			a.plan = execPlan{mechanism: mechDevice, ownerNative: h.VDCM.ID, targetNative: h.VDCM.ID}
			if aa {
				p.finish(a, ReasonActiveActive, "Both devices are active in this pair: there is no active leg to switch, and handing the service over would take one of the two off the air.", false)
				continue
			}
			p.finish(a, ReasonNotSupported, "Switching a whole device of a main/backup pair is not offered: the vDCM API documentation names the field (backup.currentActivation) "+
				"but does not describe what writing it does to the pair, and a wrong guess takes the service off air. Switch the inputs or output services instead.", false)
		}
	}
}

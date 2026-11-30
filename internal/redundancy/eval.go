// Package redundancy raises the two monitor alarms that make the state of a
// service's protection visible (docs/ARCHITECTURE.md §7.4, §8.3, §9):
//
//   - redundancy_lost: a service has a configured standby (a backup or
//     alternate input, a backup device, a pool spare) and the standby is not
//     healthy, so a failure of the active path would take the service off air.
//     It is raised while the service still runs on its primary path; once the
//     service runs on the backup, the failed primary is reported by its own
//     alarms and by running_on_backup.
//   - running_on_backup: a backup leg or backup input carries the service, the
//     same condition as service.protected (incident.Engine.refreshProtected):
//     both follow path.ProtectionReasons under the protection mode (setting
//     "protection"). In mode failover a backup leg that is merely powered next
//     to an active main leg is a hot standby and raises nothing; in mode off
//     the alarm is not raised at all.
//
// A stage that is an active/active pair (path.Stage.ActiveActive, ha_group.mode) has no standby: both devices
// carry the service all the time. Its backup leg being active raises no running_on_backup, and redundancy_lost
// is raised for the device that does not carry the service (or is not healthy) while its partner does, worded
// for active/active ("one of the two active devices is not carrying the service"). When both fail there is no
// partner left to name: the alarms of the devices themselves and the service health say so.
//
// Both are monitor-origin alarms of category redundancy that go through
// alarm.Monitor, so debounce, masks, silences and notifications apply as for
// every other monitor alarm. Evaluate is a pure function of the stored service
// paths and a few facts about the standby entities; Engine reads those from
// PostgreSQL.
package redundancy

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
)

// Alarm names.
const (
	AlarmLost     = "redundancy_lost"
	AlarmOnBackup = "running_on_backup"
)

// Prefix is the identity prefix of the alarms raised here. It must not start
// with another prefix of alarm.Monitor scopes (status|, mon|, host|, audit|).
const Prefix = "red|"

// Keys below Prefix: one alarm per standby entity (redundancy_lost) and per
// active backup entity (running_on_backup), whatever number of services it
// carries. The services are listed in the alarm's detail.
const (
	KeyLost     = "lost|"
	KeyOnBackup = "backup|"
)

// Levels of a redundancy point, as they appear in the alarm detail.
const (
	LevelInput  = "input"  // a backup or alternate input of a device
	LevelDevice = "device" // a backup device of an HA pair or pool
	LevelPool   = "pool"   // an HA pool without a spare left
)

// maxServices caps the services listed in the detail of one alarm.
const maxServices = 25

// Service is a service with its stored path.
type Service struct {
	ID    string
	Name  string
	Graph path.Graph
}

// Facts are what Evaluate needs to know about entities beyond the path. The
// path's own node health is deliberately not used: it includes the alarms
// raised here, which would make a lost standby keep itself lost.
type Facts struct {
	// Alarms are the open device alarms and monitor alarms (other than ours)
	// that say an entity is not working, by entity ID: a short text each.
	Alarms map[string][]string
	// VDCMAlarms are the same for alarms bound to a vDCM as a whole.
	VDCMAlarms map[string][]string
	// Flags are the latest status gauges of an entity (entity_status.flags).
	Flags map[string]map[string]float64
	// Protection is the protection mode that decides running_on_backup; empty
	// means the default (failover).
	Protection string

	// The group model (groups.go, facts.go). All empty in the legacy model.
	//
	// GroupFacts are the live facts and the stored group of every group the services hold, by group id.
	GroupFacts map[string]redgroup.GroupFacts
	// ConflictFor says how long the device state and the gauge have disagreed about a group, by group id; only
	// groups in conflict have an entry.
	ConflictFor map[string]time.Duration
	// DuringSplice marks the groups whose carrying leg changed while a splice channel of their service was in
	// insertion (or changed state in the last 10 s): docs/REDUNDANCY_DELTAS.md section 3.
	DuringSplice map[string]bool
}

// ServiceRef names a service in an alarm detail.
type ServiceRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Finding is one alarm that should be open.
type Finding struct {
	Name     string // AlarmLost, AlarmOnBackup, AlarmExhausted or AlarmStateUnknown
	Key      string // below Prefix
	EntityID string
	VDCMID   string
	Level    string
	Severity alarm.Severity
	Subject  string
	Detail   map[string]any
	Services []ServiceRef
	// Category is the alarm category; empty means CatRedundancy (every legacy finding). redundancy_exhausted is loss.
	Category alarm.Category
}

// Condition turns the finding into a condition for alarm.Monitor.
func (f Finding) Condition() alarm.Condition {
	cat := f.Category
	if cat == "" {
		cat = alarm.CatRedundancy
	}
	return alarm.Condition{Key: f.Key, Name: f.Name, Severity: f.Severity, Category: cat,
		EntityID: f.EntityID, Subject: f.Subject, Detail: f.Detail}
}

// Candidates lists the entities Evaluate may ask Facts about and the vDCMs
// whose own alarms matter, so that the caller reads only those.
func Candidates(svcs []Service) (entities, vdcms []string) {
	seenE, seenV := map[string]bool{}, map[string]bool{}
	for _, s := range svcs {
		for _, st := range s.Graph.Stages {
			if st.ReceiveOnly {
				continue
			}
			for _, h := range st.Hops {
				if !seenV[h.VDCM.ID] {
					seenV[h.VDCM.ID] = true
					vdcms = append(vdcms, h.VDCM.ID)
				}
				for _, id := range hopEntities(h) {
					if !seenE[id] {
						seenE[id] = true
						entities = append(entities, id)
					}
				}
			}
		}
	}
	sort.Strings(entities)
	sort.Strings(vdcms)
	return entities, vdcms
}

// hopEntities are the entities of a hop that can be unhealthy: its inputs,
// outputs and the blocks that stand for an entity (derived blocks have IDs
// starting with "blk:").
func hopEntities(h path.Hop) []string {
	var out []string
	for _, n := range h.Inputs {
		out = append(out, n.Entity.EntityID)
	}
	for _, n := range h.Outputs {
		out = append(out, n.Entity.EntityID)
	}
	for _, b := range h.Blocks {
		if !strings.HasPrefix(b.ID, "blk:") {
			out = append(out, b.ID)
		}
	}
	return out
}

// collector gathers findings: those on the same key from several services are one finding listing them all.
type collector struct {
	byKey   map[string]*Finding
	reasons map[string]map[string]bool
}

func newCollector() *collector {
	return &collector{byKey: map[string]*Finding{}, reasons: map[string]map[string]bool{}}
}

func (c *collector) add(in Finding, svc Service, why []string) {
	cur := c.byKey[in.Key]
	if cur == nil {
		d := in
		d.Services = nil
		cur = &d
		c.byKey[in.Key] = cur
		c.reasons[in.Key] = map[string]bool{}
	}
	cur.Services = append(cur.Services, ServiceRef{ID: svc.ID, Name: svc.Name})
	for _, w := range why {
		c.reasons[in.Key][w] = true
	}
}

// findings returns what was added, sorted by key, with the detail and subject filled in.
func (c *collector) findings() []Finding {
	out := make([]Finding, 0, len(c.byKey))
	for key, fd := range c.byKey {
		fd.Services = uniqueServices(fd.Services)
		var why []string
		for r := range c.reasons[key] {
			why = append(why, r)
		}
		sort.Strings(why)
		fd.Detail = detailOf(*fd, why)
		fd.Subject = subjectOf(*fd, why)
		out = append(out, *fd)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Evaluate returns the alarms that should be open now, sorted by key. Findings
// on the same entity from several services are one finding listing them all.
func Evaluate(svcs []Service, f Facts) []Finding {
	c := newCollector()
	for _, s := range svcs {
		for _, st := range s.Graph.Stages {
			if st.ReceiveOnly {
				continue // receivers are not on the path: no standby to lose, nothing to run on a backup
			}
			evalStage(s, st, f, c.add)
		}
	}
	return c.findings()
}

func uniqueServices(in []ServiceRef) []ServiceRef {
	seen := map[string]bool{}
	var out []ServiceRef
	for _, s := range in {
		if !seen[s.ID] {
			seen[s.ID] = true
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// evalStage looks at the two redundancy points of one stage: the devices
// (HA pair or pool) and, in each active hop, the inputs.
func evalStage(s Service, st path.Stage, f Facts, add func(Finding, Service, []string)) {
	evalStageLevels(s, st, f, add, true)
}

// evalDevice is the device level of a stage alone: the HA pair or pool. The group model keeps it unchanged and
// replaces the input level by the groups.
func evalDevice(s Service, st path.Stage, f Facts, add func(Finding, Service, []string)) {
	evalStageLevels(s, st, f, add, false)
}

func evalStageLevels(s Service, st path.Stage, f Facts, add func(Finding, Service, []string), withInputs bool) {
	anyActive, activeBackup := false, false
	for _, h := range st.Hops {
		if h.Active {
			anyActive = true
			if h.Leg == path.LegBackup {
				activeBackup = true
			}
		}
	}

	// running_on_backup follows the protection rule: the hops (and inputs) that make the service protected.
	legOnBackup := map[int]bool{}
	inputOnBackup := map[int]map[int]bool{}
	for _, r := range path.ProtectionReasons(path.Graph{Stages: []path.Stage{st}}, f.Protection) {
		switch r.Kind {
		case path.ReasonBackupLeg:
			legOnBackup[r.Hop] = true
		case path.ReasonBackupInput:
			if inputOnBackup[r.Hop] == nil {
				inputOnBackup[r.Hop] = map[int]bool{}
			}
			inputOnBackup[r.Hop][r.Input] = true
		}
	}

	// Device level.
	if st.ActiveActive() {
		evalActiveActive(s, st, f, add)
	}
	for hi, h := range st.Hops {
		e := firstEntity(h)
		if e == nil || st.ActiveActive() {
			continue
		}
		switch {
		case legOnBackup[hi]:
			add(Finding{Name: AlarmOnBackup, Key: KeyOnBackup + e.EntityID, EntityID: e.EntityID, VDCMID: h.VDCM.ID,
				Level: LevelDevice, Severity: alarm.SevInfo, Detail: map[string]any{
					"activeHop": hopRef(h, e), "primary": primaryOf(st),
				}}, s, nil)
		case !h.Active && anyActive && !activeBackup:
			if why := hopWhy(h, f); len(why) > 0 {
				add(Finding{Name: AlarmLost, Key: KeyLost + e.EntityID, EntityID: e.EntityID, VDCMID: h.VDCM.ID,
					Level: LevelDevice, Severity: alarm.SevWarning, Detail: map[string]any{"standby": hopRef(h, e)}}, s, why)
			}
		}
	}
	// A pool whose spares are used up has no standby left for the active
	// members. The spare that took over is itself reported as running_on_backup.
	if g := st.HAGroup; g != nil && g.Type == "pool" && g.SpareTotal > 0 && g.Spares == 0 && anyActive && !activeBackup {
		for _, h := range st.Hops {
			if !h.Active {
				continue
			}
			if e := firstEntity(h); e != nil {
				add(Finding{Name: AlarmLost, Key: KeyLost + e.EntityID, EntityID: e.EntityID, VDCMID: h.VDCM.ID,
					Level: LevelPool, Severity: alarm.SevWarning, Detail: map[string]any{
						"standby": map[string]any{"haGroup": g.Name, "spares": g.Spares, "spareTotal": g.SpareTotal},
					}}, s, []string{fmt.Sprintf("pool %s has no spare available (0 of %d)", g.Name, g.SpareTotal)})
			}
		}
	}

	if !withInputs {
		return
	}
	// Input level: only in a hop that carries the service.
	for hi, h := range st.Hops {
		if !h.Active {
			continue
		}
		evalInputs(s, h, f, inputOnBackup[hi], add)
	}
}

// evalActiveActive raises redundancy_lost for a device of an active/active pair that does not carry the service
// or is not healthy, while the other device does and is healthy: one of the two active devices is lost. With both
// failing there is no such partner and nothing is raised here (the devices' own alarms and the service health
// show it); with both healthy nothing is lost.
func evalActiveActive(s Service, st path.Stage, f Facts, add func(Finding, Service, []string)) {
	why := make([][]string, len(st.Hops))
	healthy := make([]bool, len(st.Hops))
	for hi, h := range st.Hops {
		why[hi] = hopWhy(h, f)
		healthy[hi] = h.Active && len(why[hi]) == 0
	}
	for hi, h := range st.Hops {
		e := firstEntity(h)
		if e == nil || healthy[hi] {
			continue
		}
		partner := false
		for pi := range st.Hops {
			if pi != hi && healthy[pi] {
				partner = true
			}
		}
		if !partner {
			continue
		}
		reasons := why[hi]
		if len(reasons) == 0 { // not carrying without any other reason on record (for example it reports itself inactive)
			reasons = []string{fmt.Sprintf("Device %s is not carrying the service", h.VDCM.Name)}
		}
		add(Finding{Name: AlarmLost, Key: KeyLost + e.EntityID, EntityID: e.EntityID, VDCMID: h.VDCM.ID,
			Level: LevelDevice, Severity: alarm.SevWarning, Detail: map[string]any{"standby": hopRef(h, e), "activeActive": true}}, s, reasons)
	}
}

// evalInputs handles the backup and alternate inputs of one active hop. onBackup are the indexes of the
// inputs that make the service protected (running_on_backup); redundancy_lost does not depend on them.
func evalInputs(s Service, h path.Hop, f Facts, onBackup map[int]bool, add func(Finding, Service, []string)) {
	var standby []path.Node
	primaryActive, backupActive := false, false
	for i, n := range h.Inputs {
		switch {
		case n.Active && n.Role == path.RoleBackup:
			backupActive = true
			if !onBackup[i] {
				break
			}
			e := n.Entity
			add(Finding{Name: AlarmOnBackup, Key: KeyOnBackup + e.EntityID, EntityID: e.EntityID, VDCMID: e.VDCMID,
				Level: LevelInput, Severity: alarm.SevInfo, Detail: map[string]any{
					"activeHop": map[string]any{"vdcm": h.VDCM.Name, "vdcmId": h.VDCM.ID, "leg": h.Leg, "input": e.Label, "entityId": e.EntityID},
					"primary":   inputPrimary(h),
				}}, s, nil)
		case n.Active && (n.Role == path.RoleMain || n.Role == path.RoleMerged):
			primaryActive = true
		case !n.Active && (n.Role == path.RoleBackup || n.Role == path.RoleAlternate):
			standby = append(standby, n)
		}
	}
	if backupActive || !primaryActive || len(standby) == 0 {
		return
	}
	// Input_BULoss on the primary says that its backup is lost.
	buLoss := false
	for _, n := range h.Inputs {
		if f.Flags[n.Entity.EntityID]["Input_BULoss"] == 1 {
			buLoss = true
		}
	}
	for i, n := range standby {
		e := n.Entity
		var why []string
		if !h.VDCM.Reachable {
			why = append(why, fmt.Sprintf("Device %s is unreachable", h.VDCM.Name))
		}
		why = append(why, f.Alarms[e.EntityID]...)
		if f.Flags[e.EntityID]["Input_TSLoss"] == 1 {
			why = append(why, "no signal on the standby input (Input_TSLoss)")
		}
		if buLoss && i == 0 {
			why = append(why, "the device reports its backup input lost (Input_BULoss)")
		}
		if len(why) == 0 {
			continue
		}
		add(Finding{Name: AlarmLost, Key: KeyLost + e.EntityID, EntityID: e.EntityID, VDCMID: e.VDCMID,
			Level: LevelInput, Severity: alarm.SevWarning, Detail: map[string]any{
				"standby": map[string]any{"vdcm": h.VDCM.Name, "vdcmId": h.VDCM.ID, "input": e.Label, "entityId": e.EntityID, "role": n.Role},
			}}, s, why)
	}
}

// hopWhy says why the standby device of a hop is not healthy.
func hopWhy(h path.Hop, f Facts) []string {
	var why []string
	if !h.VDCM.Reachable {
		why = append(why, fmt.Sprintf("Device %s is unreachable", h.VDCM.Name))
	}
	why = append(why, f.VDCMAlarms[h.VDCM.ID]...)
	for _, id := range hopEntities(h) {
		why = append(why, f.Alarms[id]...)
		if f.Flags[id]["Input_TSLoss"] == 1 {
			why = append(why, "no signal on an input of the standby device (Input_TSLoss)")
		}
	}
	return why
}

// firstEntity is the entity an alarm about a hop is bound to: its first
// output, else its first input.
func firstEntity(h path.Hop) *path.EntityRef {
	if len(h.Outputs) > 0 {
		return &h.Outputs[0].Entity
	}
	if len(h.Inputs) > 0 {
		return &h.Inputs[0].Entity
	}
	return nil
}

func hopRef(h path.Hop, e *path.EntityRef) map[string]any {
	return map[string]any{"vdcm": h.VDCM.Name, "vdcmId": h.VDCM.ID, "leg": h.Leg, "entityId": e.EntityID, "entity": e.Label}
}

// primaryOf names the main hop(s) of a stage the service left, for the detail.
func primaryOf(st path.Stage) []map[string]any {
	var out []map[string]any
	for _, h := range st.Hops {
		if h.Leg == path.LegMain {
			out = append(out, map[string]any{"vdcm": h.VDCM.Name, "vdcmId": h.VDCM.ID, "active": h.Active})
		}
	}
	return out
}

func inputPrimary(h path.Hop) []map[string]any {
	var out []map[string]any
	for _, n := range h.Inputs {
		if n.Role == path.RoleMain || n.Role == path.RoleMerged {
			out = append(out, map[string]any{"input": n.Entity.Label, "entityId": n.Entity.EntityID, "active": n.Active})
		}
	}
	return out
}

func detailOf(f Finding, why []string) map[string]any {
	d := map[string]any{"level": f.Level}
	for k, v := range f.Detail {
		d[k] = v
	}
	if len(why) > 0 {
		d["reasons"] = why
	}
	listed := f.Services
	if len(listed) > maxServices {
		listed = listed[:maxServices]
	}
	d["services"] = listed
	d["serviceCount"] = len(f.Services)
	return d
}

func subjectOf(f Finding, why []string) string {
	if _, ok := f.Detail["groupId"]; ok {
		return groupSubject(f, why)
	}
	svc := serviceWords(f.Services)
	switch f.Name {
	case AlarmOnBackup:
		if ah, ok := f.Detail["activeHop"].(map[string]any); ok {
			if in, _ := ah["input"].(string); in != "" {
				return fmt.Sprintf("%s runs on its backup input %s on %v", svc, in, ah["vdcm"])
			}
			return fmt.Sprintf("%s runs on its backup leg %v", svc, ah["vdcm"])
		}
		return svc + " runs on its backup"
	}
	where := ""
	if sb, ok := f.Detail["standby"].(map[string]any); ok {
		switch f.Level {
		case LevelInput:
			where = fmt.Sprintf("backup input %v on %v", sb["input"], sb["vdcm"])
		case LevelDevice:
			where = fmt.Sprintf("backup device %v", sb["vdcm"])
		case LevelPool:
			where = fmt.Sprintf("the spares of pool %v", sb["haGroup"])
		}
	}
	if aa, _ := f.Detail["activeActive"].(bool); aa {
		sb, _ := f.Detail["standby"].(map[string]any)
		text := fmt.Sprintf("%s: one of the two active devices, %v, is not carrying the service; the other one still is", svc, sb["vdcm"])
		if len(why) > 0 {
			text += " (" + why[0] + ")"
		}
		return text
	}
	text := fmt.Sprintf("%s: %s is not healthy, a failure of the active path would take it off air", svc, where)
	if f.Level == LevelPool {
		text = fmt.Sprintf("%s: no spare left in the pool, a failure of the active device would take it off air", svc)
	}
	if len(why) > 0 {
		text += " (" + why[0] + ")"
	}
	return text
}

// serviceWords is "Service X" or "Service X and 3 more".
func serviceWords(s []ServiceRef) string {
	switch len(s) {
	case 0:
		return "A service"
	case 1:
		return "Service " + s[0].Name
	}
	return fmt.Sprintf("Service %s and %d more", s[0].Name, len(s)-1)
}

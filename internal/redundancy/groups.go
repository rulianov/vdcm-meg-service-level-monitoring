package redundancy

import (
	"fmt"
	"sort"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
)

// The group model (docs/REDUNDANCY_REBUILD.md WP5, docs/REDUNDANCY_DELTAS.md 2.2). One finding set per group, never per
// hop: a lane's group has its own carrying leg, so there is no shared "primary active" across lanes.
//
// Alarm contract (Key is below Prefix, so the full keys are red|lost|<groupID>|<legEntity>[|<sub>], red|backup|<groupID>,
// red|exhausted|<groupID> and red|unknown|<groupID>):
//
//	redundancy_lost            warning   redundancy  a leg that does not carry is lost while another leg of its chain is
//	                                                 healthy (so a standby that is lost, or the former main while a backup
//	                                                 carries), or a merge group that does not receive every stream. A
//	                                                 standby is also lost when the chain that feeds it on the sender device
//	                                                 is in ALARM (owner rule "backup chain health"): the reasons are
//	                                                 "feed chain: <node> <alarm>" and the subject says "Backup lost"
//	redundancy_degraded        warning   redundancy  a standby backup leg is degraded: its own input is fine but the chain that
//	                                                 feeds it on the sender device is in WARNING ("Backup degraded"); not for a
//	                                                 carrying leg (a note on the group only), not while the group is
//	                                                 carrying_lost or both_lost. Clears when the chain is OK again.
//	running_on_backup          info      redundancy  GroupState.Protected
//	redundancy_exhausted       critical  loss        both_lost and at least one leg lost on its own evidence (a loss
//	                                                 gauge or a loss-family alarm), not only by an unreachable device
//	redundancy_state_unknown   info      redundancy  the device and the gauge disagree about the carrying leg for more
//	                                                 than redgroup.ConflictAlarmAfter
const (
	AlarmExhausted    = "redundancy_exhausted"
	AlarmStateUnknown = "redundancy_state_unknown"
	AlarmDegraded     = "redundancy_degraded"
)

// Keys below Prefix of the group alarms (KeyLost and KeyOnBackup are shared with the legacy model).
const (
	KeyExhausted = "exhausted|"
	KeyUnknown   = "unknown|"
	// KeyDegraded: red|degraded|<groupID>|<legEntity>[|<sub>], the shape of KeyLost.
	KeyDegraded = "degraded|"
)

// SpliceNote is the INFO note of a backup transition during a splice (docs/REDUNDANCY_DELTAS.md section 3).
const SpliceNote = "A backup transition happened during a splice; the splice may have been interrupted."

// EvaluateGroups returns the alarms that should be open now for the group model, sorted by key. st holds the evaluated
// state of every group (with Cause set by the engine). Facts.GroupFacts holds the stored groups and their live facts;
// a group the facts do not know still gets its findings.
//
// An input_url group is not evaluated (redgroup.Level.Evaluated): the device states no active URL and every URL leg is the
// same Source, so no alarm is raised for it, whatever the state map holds. The alarms an earlier version raised for such a
// group (keys red|lost|, red|degraded|, red|backup|, red|exhausted| and red|unknown| + the group id) are no longer in
// the findings, so reconcile clears them: it runs over every vDCM that has a live alarm below Prefix.
//
// The device level (HA pair or pool) is evaluated as before and keeps its keys; the input level of the legacy model is
// replaced by the groups of the hops that carry the service.
func EvaluateGroups(svcs []Service, st map[string]redgroup.GroupState, f Facts) []Finding {
	c := newCollector()
	for _, s := range svcs {
		for _, stage := range s.Graph.Stages {
			if stage.ReceiveOnly {
				continue
			}
			evalDevice(s, stage, f, c.add)
			for _, h := range stage.Hops {
				if !h.Active {
					continue // a standby device does not carry the service: its groups say nothing about it
				}
				for _, rg := range h.Groups {
					gs, ok := st[rg.ID]
					if !ok {
						continue
					}
					evalGroup(s, h, rg, gs, f, c.add)
				}
			}
		}
	}
	return c.findings()
}

// groupCtx is what the findings of one group share.
type groupCtx struct {
	s     Service
	h     path.Hop
	rg    path.RGroup
	gs    redgroup.GroupState
	gf    redgroup.GroupFacts
	hasGF bool
	f     Facts
}

func (c groupCtx) vdcmID() string {
	if c.hasGF && c.gf.Group.VDCMID != "" {
		return c.gf.Group.VDCMID
	}
	return c.h.VDCM.ID
}

func (c groupCtx) ownerID() string {
	if c.hasGF && c.gf.Group.OwnerEntityID != "" {
		return c.gf.Group.OwnerEntityID
	}
	return c.rg.Owner
}

// label is the name of leg pos: the name the path gives, else the label of the node that draws it, else its entity id.
func (c groupCtx) label(pos int) string {
	if pos >= 0 && pos < len(c.rg.Legs) {
		if n := c.rg.Legs[pos].Name; n != "" {
			return n
		}
	}
	id := ""
	if l, ok := c.gs.Leg(pos); ok {
		id = l.EntityID
	}
	ids := []string{id}
	if pos >= 0 && pos < len(c.rg.Legs) {
		ids = append(ids, c.rg.Legs[pos].Via, c.rg.Legs[pos].Entity)
	}
	for _, want := range ids {
		if want == "" {
			continue
		}
		for _, n := range c.h.Inputs {
			if n.Entity.EntityID == want && n.Entity.Label != "" {
				return n.Entity.Label
			}
		}
		for _, n := range c.h.Outputs {
			if n.Entity.EntityID == want && n.Entity.Label != "" {
				return n.Entity.Label
			}
		}
		for _, b := range c.h.Blocks {
			if b.ID == want && b.Label != "" {
				return b.Label
			}
		}
	}
	if id != "" {
		return id
	}
	if pos >= 0 && pos < len(c.rg.Legs) && c.rg.Legs[pos].Role == string(redgroup.RoleVirtual) {
		return "virtual alternate"
	}
	return fmt.Sprintf("leg %d", pos)
}

func (c groupCtx) legsDetail() []map[string]any {
	out := make([]map[string]any, 0, len(c.gs.Legs))
	for _, l := range c.gs.Legs {
		d := map[string]any{"pos": l.Pos, "entityId": l.EntityID, "role": string(l.Role), "health": string(l.Health),
			"carrying": l.Carrying, "label": c.label(l.Pos)}
		if l.Sub != "" {
			d["sub"] = l.Sub
		}
		if l.Idle {
			d["idle"] = true
		}
		if c.hasGF && l.Pos < len(c.gf.Group.Legs) {
			d["index"] = c.gf.Group.Legs[l.Pos].Index
		}
		out = append(out, d)
	}
	return out
}

// base is the detail every finding of the group carries.
func (c groupCtx) base() map[string]any {
	d := map[string]any{
		"level":   string(c.rg.Level),
		"groupId": c.rg.ID,
		"mode":    c.rg.Policy.Mode,
		"state":   string(c.gs.State),
		"legs":    c.legsDetail(),
	}
	if c.rg.Policy.Activation != "" {
		d["activation"] = c.rg.Policy.Activation
	}
	if c.gs.Cause != "" {
		d["cause"] = c.gs.Cause
	}
	if c.gs.Note != "" {
		d["note"] = c.gs.Note
	}
	if c.f.DuringSplice[c.rg.ID] {
		d["duringSplice"] = true
		d["spliceNote"] = SpliceNote
	}
	return d
}

func (c groupCtx) finding(name, key, entity string, sev alarm.Severity, cat alarm.Category, detail map[string]any) Finding {
	return Finding{Name: name, Key: key, EntityID: entity, VDCMID: c.vdcmID(), Level: string(c.rg.Level),
		Severity: sev, Category: cat, Detail: detail}
}

func evalGroup(s Service, h path.Hop, rg path.RGroup, gs redgroup.GroupState, f Facts, add func(Finding, Service, []string)) {
	if !rg.Level.Evaluated() {
		return // an input_url group is never evaluated: it raises nothing, and an alarm it raised before clears (reconcile)
	}
	gf, has := f.GroupFacts[rg.ID]
	c := groupCtx{s: s, h: h, rg: rg, gs: gs, gf: gf, hasGF: has, f: f}
	merge := rg.Selection == redgroup.SelectionMerge || (has && gf.Group.Selection == redgroup.SelectionMerge)

	extra := func(why []string) []string {
		if f.DuringSplice[rg.ID] {
			return append(why, SpliceNote)
		}
		return why
	}

	// redundancy_exhausted: nothing healthy is left, and at least one leg is lost on its own evidence (a loss gauge or a
	// loss-family alarm bound to the leg). A leg that is lost only because its device is unreachable is no evidence: the
	// monitor's own vdcm_unreachable alarm covers that, so a device that is down never produces a flood of critical group
	// alarms. With one leg lost by evidence and another on an unreachable device the evidence is real: it is raised.
	if gs.State == redgroup.StateBothLost {
		var why []string
		evidence := false
		for _, l := range gs.Legs {
			if l.Health != redgroup.LegLost {
				continue
			}
			for _, r := range l.Reasons {
				if r != redgroup.ReasonUnreachable {
					evidence = true
				}
				why = append(why, fmt.Sprintf("%s: %s", c.label(l.Pos), r))
			}
		}
		if evidence {
			d := c.base()
			d["owner"] = c.ownerID()
			add(c.finding(AlarmExhausted, KeyExhausted+rg.ID, c.ownerID(), alarm.SevCritical, alarm.CatLoss, d), s, extra(why))
		}
		return
	}

	// redundancy_lost: a lost leg that does not carry, while another leg of its chain is healthy.
	if gs.State != redgroup.StateUnknown {
		lostFound := false
		for _, l := range gs.Legs {
			if l.Health != redgroup.LegLost || (l.Carrying && !merge) {
				continue
			}
			healthyOther := false
			for _, o := range gs.Legs {
				if o.Pos != l.Pos && (o.Health == redgroup.LegOK || o.Health == redgroup.LegDegraded) && (merge || o.Chain == l.Chain) {
					healthyOther = true // a degraded leg is not lost
				}
			}
			if !healthyOther {
				continue
			}
			lostFound = true
			endpoint := l.EntityID
			if endpoint == "" {
				endpoint = c.ownerID()
			}
			key := KeyLost + rg.ID + "|" + endpoint
			if l.Sub != "" {
				key += "|" + l.Sub
			}
			d := c.base()
			d["leg"] = l.Pos
			d["standby"] = standbyDetail(c, h, l, endpoint)
			add(c.finding(AlarmLost, key, endpoint, alarm.SevWarning, alarm.CatRedundancy, d), s, extra(append([]string(nil), l.Reasons...)))
		}
		// redundancy_degraded: a standby backup leg whose feed chain is in WARNING, while the group is not carrying_lost or
		// both_lost (BackupIssue says so). A carrying leg and a merge leg are not alarmed: the group's note says it.
		if !merge && gs.BackupIssue != "" {
			for _, l := range gs.Legs {
				if l.Health != redgroup.LegDegraded || l.Carrying || l.Role != redgroup.RoleBackup {
					continue
				}
				endpoint := l.EntityID
				if endpoint == "" {
					endpoint = c.ownerID()
				}
				key := KeyDegraded + rg.ID + "|" + endpoint
				if l.Sub != "" {
					key += "|" + l.Sub
				}
				d := c.base()
				d["leg"] = l.Pos
				d["standby"] = standbyDetail(c, h, l, endpoint)
				add(c.finding(AlarmDegraded, key, endpoint, alarm.SevWarning, alarm.CatRedundancy, d), s, extra(append([]string(nil), l.Reasons...)))
			}
		}
		// A merge group that does not receive every stream, with no leg of its own to blame (alarm 795, 1026, 1028).
		if merge && !lostFound && has && gf.MergeLost {
			d := c.base()
			d["standby"] = map[string]any{"vdcm": h.VDCM.Name, "vdcmId": h.VDCM.ID, "input": c.label(0), "entityId": c.ownerID(), "role": string(redgroup.RoleBackup)}
			why := []string{gs.Note}
			if gs.Note == "" {
				why = []string{"at least one stream not received (alarm 795)"}
			}
			add(c.finding(AlarmLost, KeyLost+rg.ID+"|"+c.ownerID()+"|merge", c.ownerID(), alarm.SevWarning, alarm.CatRedundancy, d), s, extra(why))
		}
	}

	// running_on_backup: the protection rule of the group.
	if gs.Protected {
		entity, pos := c.ownerID(), -1
		for _, p := range gs.Active {
			if l, ok := gs.Leg(p); ok && l.Role == redgroup.RoleBackup && l.EntityID != "" {
				entity, pos = l.EntityID, p
				break
			}
		}
		d := c.base()
		d["fallback"] = gs.Fallback
		hop := map[string]any{"vdcm": h.VDCM.Name, "vdcmId": h.VDCM.ID, "leg": h.Leg}
		if pos >= 0 {
			hop["input"], hop["entityId"] = c.label(pos), entity
		} else {
			hop["legUnknown"] = true
		}
		d["activeHop"] = hop
		var primary []map[string]any
		for _, l := range gs.Legs {
			if l.Role == redgroup.RoleMain || l.Role == redgroup.RoleMerged {
				primary = append(primary, map[string]any{"input": c.label(l.Pos), "entityId": l.EntityID, "active": l.Carrying})
			}
		}
		d["primary"] = primary
		add(c.finding(AlarmOnBackup, KeyOnBackup+rg.ID, entity, alarm.SevInfo, alarm.CatRedundancy, d), s, extra(nil))
	}

	// redundancy_state_unknown: the device and the gauge have disagreed for too long.
	if gs.Conflict && f.ConflictFor[rg.ID] > redgroup.ConflictAlarmAfter {
		d := c.base()
		d["conflictFor"] = f.ConflictFor[rg.ID].Round(1e9).String()
		add(c.finding(AlarmStateUnknown, KeyUnknown+rg.ID, c.ownerID(), alarm.SevInfo, alarm.CatRedundancy, d), s, nil)
	}
}

// standbyDetail is the "standby" part of the detail of a redundancy_lost or redundancy_degraded alarm. A leg that is fed
// from another device's service carries the chain and the programme of that service.
func standbyDetail(c groupCtx, h path.Hop, l redgroup.LegState, endpoint string) map[string]any {
	d := map[string]any{"vdcm": h.VDCM.Name, "vdcmId": h.VDCM.ID, "input": c.label(l.Pos), "entityId": endpoint, "role": string(l.Role)}
	if l.Feed != nil {
		d["feed"] = l.Feed
		if l.Feed.Service != "" {
			d["programme"] = l.Feed.Service
		}
	}
	return d
}

// backupWho is "<input> on <device>", with the programme of the backup when it is another device's service.
func backupWho(sb map[string]any) string {
	text := fmt.Sprintf("%v on %v", sb["input"], sb["vdcm"])
	if p, _ := sb["programme"].(string); p != "" {
		text += fmt.Sprintf(" (programme %q)", p)
	}
	return text
}

// levelWord is how the subject names a group level.
func levelWord(level string) string {
	switch redgroup.Level(level) {
	case redgroup.LevelInputTS:
		return "input backup"
	case redgroup.LevelInputMerge:
		return "input hitless merge"
	case redgroup.LevelInputURL:
		return "input URL backup"
	case redgroup.LevelSvcAlternate:
		return "processing-service backup"
	case redgroup.LevelOutAlternate:
		return "output-service backup"
	case redgroup.LevelOutMerge:
		return "output dual streaming"
	}
	return level
}

// groupSubject is the subject of a finding of the group model.
func groupSubject(f Finding, why []string) string {
	svc := serviceWords(f.Services)
	level, _ := f.Detail["level"].(string)
	mode, _ := f.Detail["mode"].(string)
	var text string
	switch f.Name {
	case AlarmOnBackup:
		ah, _ := f.Detail["activeHop"].(map[string]any)
		in, _ := ah["input"].(string)
		switch {
		case in != "":
			text = fmt.Sprintf("%s runs on its backup %s on %v", svc, in, ah["vdcm"])
		default:
			text = fmt.Sprintf("%s runs on a backup (the %s leg is not known) on %v", svc, levelWord(level), ah["vdcm"])
		}
		if mode != "" {
			text += " (" + mode + ")"
		}
		if d, _ := f.Detail["duringSplice"].(bool); d {
			text += "; " + SpliceNote
		}
		return text
	case AlarmExhausted:
		text = fmt.Sprintf("%s: every leg of its %s is lost", svc, levelWord(level))
	case AlarmStateUnknown:
		text = fmt.Sprintf("%s: the device and the status gauge disagree about which leg of its %s carries", svc, levelWord(level))
	case AlarmDegraded:
		sb, _ := f.Detail["standby"].(map[string]any)
		text = fmt.Sprintf("%s: Backup degraded: %s has a degraded feed chain, it may not deliver when it is needed", svc, backupWho(sb))
	default:
		sb, _ := f.Detail["standby"].(map[string]any)
		role, _ := sb["role"].(string)
		switch role {
		case string(redgroup.RoleMain):
			text = fmt.Sprintf("%s: main %v on %v is not healthy, the service runs on a backup", svc, sb["input"], sb["vdcm"])
		default:
			word := "backup"
			switch {
			case role == string(redgroup.RoleMerged) || level == string(redgroup.LevelInputMerge) || level == string(redgroup.LevelOutMerge):
				word = "merge leg"
			case role == string(redgroup.RoleBackup):
				word = "Backup lost:" // the words of the notification
			}
			text = fmt.Sprintf("%s: %s %s is not healthy, a failure of the active leg would take it off air", svc, word, backupWho(sb))
		}
	}
	if len(why) > 0 {
		text += " (" + why[0] + ")"
	}
	return text
}

// groupIDs lists the group ids the services' paths hold, sorted, for the loader. A group of a stage that is receive-only
// or of a hop that does not carry the service is not evaluated, so it is not listed.
func groupIDs(svcs []Service) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range svcs {
		for _, st := range s.Graph.Stages {
			if st.ReceiveOnly {
				continue
			}
			for _, h := range st.Hops {
				if !h.Active {
					continue
				}
				for _, g := range h.Groups {
					if !seen[g.ID] {
						seen[g.ID] = true
						out = append(out, g.ID)
					}
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

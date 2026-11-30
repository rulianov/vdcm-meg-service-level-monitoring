// Package incident computes what the active alarms mean for the services
// (impact), which of them explain others (root-cause roll-up) and which
// incidents result, and serves the incident API (docs/ARCHITECTURE.md §8.3,
// §8.4; docs/TASKS.md M5-02, M5-03, M5-05).
//
// compute.go is a pure function of a snapshot: the alarms that count, the
// upstream neighbourhood of the entities they sit on, the services each entity
// belongs to and the incidents that exist. store.go reads the snapshot from
// PostgreSQL and writes the result back; engine.go runs it periodically.
package incident

import (
	"sort"
	"time"
)

// Impact of an alarm on a service.
const (
	ImpactService    = "service"
	ImpactRedundancy = "redundancy"
	// ImpactReceiver: the alarm sits on a receive-only input of the service (an input that gets the service's
	// stream and forwards none of it). Like ImpactRedundancy it caps the alarm at a warning for the service, but
	// it never opens an incident by itself: it joins one only when an upstream alarm explains it.
	ImpactReceiver = "receiver"
	ImpactNone     = "none"
)

// Roles of an alarm in an incident.
const (
	RoleRoot          = "root"
	RoleConsequential = "consequential"
	RoleStandalone    = "standalone"
)

// DefaultWindow is how much later than a downstream alarm an upstream alarm
// may have opened and still explain it (docs/ARCHITECTURE.md §8.4).
const DefaultWindow = 10 * time.Second

// DefaultConnectivityThreshold is the number of vDCMs that must be
// unreachable at once for them to roll up into one incident on the monitor's
// connectivity instead of one incident each.
const DefaultConnectivityThreshold = 3

// Alarm is an alarm as the roll-up sees it: one that counts (open, flapping or
// clearing), or a Ghost, one that cleared a moment ago and holds its place in
// its incident while the alarms it explained get time to follow.
type Alarm struct {
	ID, VDCMID, EntityID string // EntityID is empty for an alarm on the device itself
	Name, Category       string
	Severity, State      string
	Origin               string
	OpenedAt             time.Time
	Ghost                bool
	// IncidentID is the incident the alarm belongs to now, "" for none.
	IncidentID string
}

// Position is where an entity sits in the path of one service.
type Position struct {
	ServiceID string
	// Active is false for an entity on a standby leg or a standby input.
	Active bool
	// Receiver is true for a receive-only input of the service (service_member.role).
	Receiver bool
	// Impact, when set, is the impact the redundancy group of the service gives an alarm on this entity (model groups:
	// redgroup.LegImpact for a leg endpoint of a group the service holds); it replaces the rule of Active. "" is no
	// group: the rule of Active applies, as before the redundancy rebuild. ImpactNone says the alarm does not count for
	// the service (an idle alternate): the row is written to alarm_impact and never to incident_service.
	Impact string
}

// Upstream is an entity upstream of another, Depth steps away (1 = adjacent).
type Upstream struct {
	EntityID, VDCMID string
	Depth            int
}

// Existing is an incident that is not resolved.
type Existing struct {
	ID           string
	RootAlarmID  string
	Kind         string
	OpenedAt     time.Time
	PeakSeverity string
	ServiceCount int
	Acknowledged bool
	AckStale     bool
	Title        string
	Severity     string
	Flapping     bool
}

// Input is the snapshot Compute works on.
type Input struct {
	Window                time.Duration
	ConnectivityThreshold int
	Alarms                []Alarm
	// Upstream lists, by entity, the entities upstream of it, nearest first.
	Upstream map[string][]Upstream
	// Positions lists, by entity, the services it is a member of.
	Positions map[string][]Position
	// VDCMServices lists, by vDCM, the services with a member on it: what an
	// alarm on the vDCM itself affects.
	VDCMServices map[string][]string
	// VDCMReceivers lists, by vDCM, the services that have only receive-only inputs on it: an alarm on the vDCM
	// itself has the impact ImpactReceiver there.
	VDCMReceivers map[string][]string
	Incidents     []Existing
}

// AlarmResult is what the roll-up decided for one alarm.
type AlarmResult struct {
	Impact string
	Role   string
	// RootID is the root alarm of the incident the alarm is in ("" when it is
	// standalone); for the root itself it is its own ID.
	RootID string
	// Services is the impact per service.
	Services map[string]string
}

// Planned is an incident that should exist after this cycle.
type Planned struct {
	// ID is the existing incident that continues, "" for a new one.
	ID          string
	RootAlarmID string
	Members     []string // alarm IDs, root first
	Kind        string   // alarm or connectivity
	Title       string
	Severity    string
	Services    map[string]string
	Flapping    bool
	// Escalated: the severity rose above the peak, or services were added.
	Escalated bool
	VDCMID    string
}

// Resolved is an existing incident that ends.
type Resolved struct {
	ID string
	// MergedInto is the incident that took over its alarms, if any.
	MergedInto string
}

// Result is the outcome of one roll-up.
type Result struct {
	Alarms    map[string]AlarmResult
	Incidents []Planned
	Resolved  []Resolved
}

func sevRank(s string) int {
	switch s {
	case "critical":
		return 5
	case "major":
		return 4
	case "minor":
		return 3
	case "warning":
		return 2
	case "info":
		return 1
	}
	return 0
}

// effective is the severity an alarm has for a service: redundancy impact
// caps it at warning (docs/ARCHITECTURE.md §8.3), and so does the impact of a
// receive-only input.
func effective(sev, impact string) string {
	if (impact == ImpactRedundancy || impact == ImpactReceiver) && sevRank(sev) > sevRank("warning") {
		return "warning"
	}
	return sev
}

func maxImpact(a, b string) string {
	rank := func(s string) int {
		switch s {
		case ImpactService:
			return 3
		case ImpactRedundancy:
			return 2
		case ImpactReceiver:
			return 1
		}
		return 0
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

// rollsUp reports whether alarms of the category take part in the roll-up:
// loss, audio/video and equipment alarms. Quality alarms (P2, P3, CA,
// licence, redundancy) are never roots of loss alarms and are never rolled up
// themselves.
func rollsUp(category string) bool {
	switch category {
	case "loss", "av", "equipment":
		return true
	}
	return false
}

// vdcmLevelName reports whether a monitor alarm without an entity makes an
// incident of its own: the vDCM cannot be reached or reports it is not ready.
func vdcmLevelName(name string) bool { return name == "vdcm_unreachable" || name == "vdcm_not_ready" }

// isStateNote reports whether an alarm only records a state the service is in
// and never opens an incident of its own: running_on_backup (internal/redundancy)
// says the service is on its backup, and whatever made it switch has its own
// incident. The alarm still gets its impact, so alarm_impact and the service
// views see it.
func isStateNote(a *Alarm) bool { return a.Origin == "monitor" && a.Name == "running_on_backup" }

func isUnreachable(a *Alarm) bool { return a.Name == "vdcm_unreachable" }

func before(a, b *Alarm) bool {
	if !a.OpenedAt.Equal(b.OpenedAt) {
		return a.OpenedAt.Before(b.OpenedAt)
	}
	return a.ID < b.ID
}

// Compute works out impact, roles and incidents.
func Compute(in Input) Result {
	window := in.Window
	if window <= 0 {
		window = DefaultWindow
	}
	threshold := in.ConnectivityThreshold
	if threshold <= 0 {
		threshold = DefaultConnectivityThreshold
	}
	alarms := make([]*Alarm, len(in.Alarms))
	byID := map[string]*Alarm{}
	byEntity := map[string][]*Alarm{}
	unreach := map[string]*Alarm{} // by device: the earliest unreachable alarm
	for i := range in.Alarms {
		a := &in.Alarms[i]
		alarms[i], byID[a.ID] = a, a
		if a.EntityID != "" {
			byEntity[a.EntityID] = append(byEntity[a.EntityID], a)
		} else if isUnreachable(a) && (unreach[a.VDCMID] == nil || before(a, unreach[a.VDCMID])) {
			unreach[a.VDCMID] = a
		}
	}

	// Impact per alarm and service.
	svc := map[string]map[string]string{}
	impact := map[string]string{}
	for _, a := range alarms {
		m := map[string]string{}
		switch {
		case a.EntityID != "":
			for _, p := range in.Positions[a.EntityID] {
				im := ImpactService
				switch {
				case p.Receiver:
					im = ImpactReceiver
				case p.Impact == ImpactNone:
					im = ImpactNone
				case a.Category == "redundancy":
					im = ImpactRedundancy
				case p.Impact != "":
					im = p.Impact
				case !p.Active:
					im = ImpactRedundancy
				}
				if cur, ok := m[p.ServiceID]; ok {
					im = maxImpact(cur, im)
				}
				m[p.ServiceID] = im
			}
		case a.Origin == "monitor" && vdcmLevelName(a.Name):
			for _, id := range in.VDCMReceivers[a.VDCMID] {
				m[id] = ImpactReceiver
			}
			for _, id := range in.VDCMServices[a.VDCMID] {
				m[id] = ImpactService
			}
		}
		svc[a.ID] = m
		im := ImpactNone
		for _, v := range m {
			im = maxImpact(im, v)
		}
		impact[a.ID] = im
	}

	// Parent: the alarm that explains this one.
	parent := map[string]string{}
	for _, a := range alarms {
		if !rollsUp(a.Category) && !(a.EntityID == "" && vdcmLevelName(a.Name)) {
			continue
		}
		type cand struct {
			a     *Alarm
			score int
		}
		var best *cand
		consider := func(b *Alarm, score int) {
			if b.ID == a.ID || !rollsUp(b.Category) && !(b.EntityID == "" && vdcmLevelName(b.Name)) {
				return
			}
			if best == nil || score > best.score || score == best.score && before(b, best.a) {
				best = &cand{b, score}
			}
		}
		// Same entity: the one that came first explains the later ones.
		for _, b := range byEntity[a.EntityID] {
			if a.EntityID != "" && before(b, a) && rollsUp(b.Category) {
				consider(b, 0)
			}
		}
		// Upstream, within the window.
		for _, up := range in.Upstream[a.EntityID] {
			for _, b := range byEntity[up.EntityID] {
				if rollsUp(b.Category) && !b.OpenedAt.After(a.OpenedAt.Add(window)) {
					consider(b, up.Depth*2)
				}
			}
			if u := unreach[up.VDCMID]; u != nil && u.VDCMID != a.VDCMID && !u.OpenedAt.After(a.OpenedAt.Add(window)) {
				consider(u, up.Depth*2+1)
			}
		}
		// The vDCM itself is unreachable: its alarms are unknown, not new.
		if u := unreach[a.VDCMID]; u != nil && u.ID != a.ID && a.EntityID != "" && !u.OpenedAt.After(a.OpenedAt.Add(window)) {
			consider(u, 1)
		}
		if best != nil {
			parent[a.ID] = best.a.ID
		}
	}

	// Siblings: the same alarm on the same entity, differing only in what it is
	// about (a PID, a port), has one cause, so it is one incident however many
	// services share the entity. The earliest one leads; it keeps the parent it
	// has, if any, and the others follow it.
	type siblingKey struct{ entity, name string }
	lead := map[siblingKey]*Alarm{}
	for _, a := range alarms {
		if a.EntityID == "" {
			continue
		}
		k := siblingKey{a.EntityID, a.Name}
		if l := lead[k]; l == nil || before(a, l) {
			lead[k] = a
		}
	}
	for _, a := range alarms {
		if a.EntityID == "" || parent[a.ID] != "" {
			continue
		}
		if l := lead[siblingKey{a.EntityID, a.Name}]; l != a {
			parent[a.ID] = l.ID
		}
	}

	// Many vDCMs unreachable at once: one incident on the monitor's connectivity.
	var us []*Alarm
	for _, a := range alarms {
		if isUnreachable(a) && a.EntityID == "" && parent[a.ID] == "" && !a.Ghost {
			us = append(us, a)
		}
	}
	sort.Slice(us, func(i, j int) bool { return before(us[i], us[j]) })
	connectivity := ""
	if len(us) >= threshold {
		connectivity = us[0].ID
		for _, u := range us[1:] {
			parent[u.ID] = connectivity
		}
	}

	root := func(id string) string {
		seen := map[string]bool{}
		for parent[id] != "" && !seen[id] {
			seen[id] = true
			id = parent[id]
		}
		return id
	}

	groups := map[string][]*Alarm{}
	for _, a := range alarms {
		r := root(a.ID)
		groups[r] = append(groups[r], a)
	}

	res := Result{Alarms: map[string]AlarmResult{}}
	for _, a := range alarms {
		res.Alarms[a.ID] = AlarmResult{Impact: impact[a.ID], Role: RoleStandalone, Services: svc[a.ID]}
	}

	roots := make([]string, 0, len(groups))
	for r := range groups {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	var planned []Planned
	for _, r := range roots {
		members := groups[r]
		rootAlarm := byID[r]
		participates := rootAlarm.EntityID == "" && vdcmLevelName(rootAlarm.Name)
		for _, m := range members {
			// An alarm on a receive-only input alone opens no incident: it stays a standalone alarm that warns
			// the service. It is part of one when an upstream alarm explains it.
			if impact[m.ID] != ImpactNone && impact[m.ID] != ImpactReceiver && !isStateNote(m) {
				participates = true
			}
		}
		if !participates {
			continue
		}
		sort.Slice(members, func(i, j int) bool {
			if members[i].ID == r || members[j].ID == r {
				return members[i].ID == r
			}
			return before(members[i], members[j])
		})
		p := Planned{RootAlarmID: r, Kind: "alarm", Title: rootAlarm.Name, Services: map[string]string{}, VDCMID: rootAlarm.VDCMID}
		sev := ""
		var anyLive bool
		for _, m := range members {
			p.Members = append(p.Members, m.ID)
			ar := res.Alarms[m.ID]
			ar.RootID = r
			ar.Role = RoleConsequential
			if m.ID == r {
				ar.Role = RoleRoot
			}
			res.Alarms[m.ID] = ar
			if m.Ghost {
				continue
			}
			anyLive = true
			if m.State == "flapping" {
				p.Flapping = true
			}
			for sid, im := range svc[m.ID] {
				if im == ImpactNone { // an idle alternate: nothing for the service, nothing in incident_service
					continue
				}
				p.Services[sid] = maxImpact(p.Services[sid], im)
				if e := effective(m.Severity, im); sevRank(e) > sevRank(sev) {
					sev = e
				}
			}
		}
		if sev == "" { // nothing affects a service: the incident carries the root's own severity
			sev = rootAlarm.Severity
			if rootAlarm.Ghost {
				sev = "info"
			}
		}
		p.Severity = sev
		if r == connectivity {
			p.Kind, p.Title = "connectivity", itoa(len(us))+" devices unreachable"
		}
		if !anyLive { // only ghosts left: the incident is over
			continue
		}
		planned = append(planned, p)
	}

	// Match the planned incidents to the existing ones.
	existing := map[string]*Existing{}
	for i := range in.Incidents {
		existing[in.Incidents[i].ID] = &in.Incidents[i]
	}
	claimed := map[string]string{} // existing ID -> root of the planned incident that continues it
	sort.SliceStable(planned, func(i, j int) bool { return planned[i].RootAlarmID < planned[j].RootAlarmID })
	for pi := range planned {
		p := &planned[pi]
		var pick *Existing
		member := map[string]bool{}
		for _, id := range p.Members {
			member[id] = true
		}
		// The incident continues if its root is still in the group: the root
		// itself, or an upstream alarm that turned up late and took over.
		better := func(e, than *Existing) bool {
			if than == nil {
				return true
			}
			if (e.RootAlarmID == p.RootAlarmID) != (than.RootAlarmID == p.RootAlarmID) {
				return e.RootAlarmID == p.RootAlarmID
			}
			return e.OpenedAt.Before(than.OpenedAt)
		}
		for _, id := range p.Members {
			e := existing[byID[id].IncidentID]
			if e != nil && claimed[e.ID] == "" && member[e.RootAlarmID] && better(e, pick) {
				pick = e
			}
		}
		if pick == nil {
			continue
		}
		claimed[pick.ID] = p.RootAlarmID
		p.ID = pick.ID
		if pick.Kind == "connectivity" && p.Kind == "alarm" {
			p.Kind = pick.Kind
		}
		if sevRank(p.Severity) > sevRank(pick.PeakSeverity) || len(p.Services) > pick.ServiceCount {
			p.Escalated = true
		}
	}
	for i := range in.Incidents {
		e := &in.Incidents[i]
		if claimed[e.ID] != "" {
			continue
		}
		r := Resolved{ID: e.ID}
		// An incident whose alarms moved wholesale into another existing
		// incident was merged into it.
		for pi := range planned {
			p := planned[pi]
			if p.ID == "" {
				continue
			}
			for _, id := range p.Members {
				if byID[id].IncidentID == e.ID {
					r.MergedInto = p.ID
				}
			}
		}
		res.Resolved = append(res.Resolved, r)
	}
	res.Incidents = planned
	return res
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

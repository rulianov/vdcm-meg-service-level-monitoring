package correlation

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Detection of HA pairs and pools from what the devices themselves report.
//
// The monitor reads each device's own redundancy configuration (backup.role, the peer addresses of its heartbeat and
// settings sync, node_active) and proposes groups: a suggestion says which devices, in which roles, and WHICH FACTS
// it rests on (Evidence). Two devices are proposed together only when both agree: both report a redundancy role that
// belongs together (Main and Backup, LiveLive and LiveLive, Main_N_Over_1 and Backup_N_Over_1) and at least one of
// them names the other's address as its peer. A device that names a peer which reports something else is not
// proposed. Declared roles (vdcm.ha_role without a group) propose on their own. Shared output keys never do: two
// independent setups (other sites, other operators) that are fed by the same sources emit the same output streams, so
// sharing outputs is no proof of redundancy. It is shown as supporting evidence of a suggestion that stands on a
// device-reported or declared reason, and it ties together the candidates of several declared mains and backups.
//
// A pair that an engineer dismissed ("Not a pair", ha_suggestion_dismissal) is never proposed again, whatever its
// evidence says, until the dismissal is restored; HAStore.Suggestions drops it (DropDismissed).
//
// The monitor never creates a group from a suggestion: an operator confirms it (POST /ha-groups/suggestions/{id}/confirm),
// which creates the group with detected = true. A suggestion never touches a device that is in a group, and a
// confirmed group is never changed by the monitor; where a device disagrees with its group, GroupWarnings says so.

// Kinds of evidence.
const (
	EvDeclaredRole  = "declared_role"  // the operator declared the role on the device (vdcm.ha_role), no group
	EvDeviceRole    = "device_role"    // backup.role the device reports
	EvPeer          = "peer"           // a peer address the device names (heartbeat, settings sync)
	EvNodeActive    = "node_active"    // whether the device reports itself active
	EvSharedOutputs = "shared_outputs" // output keys both devices have
)

// HAEvidence is one fact a suggestion rests on.
type HAEvidence struct {
	Kind   string `json:"kind"`
	VDCMID string `json:"vdcmId,omitempty"`
	Name   string `json:"name,omitempty"`
	// Fact says it in words ("reports backup.role Main").
	Fact string `json:"fact"`
}

// SuggestedMember is a device in a suggestion.
type SuggestedMember struct {
	VDCMID string `json:"vdcmId"`
	Name   string `json:"name"`
	// Role is the monitor role for the device: the declared one, else the one its own configuration implies; ""
	// when nothing says (two Live/Live devices do not say which is the main).
	Role string `json:"role,omitempty"`
}

// HASuggestion proposes an HA group ("detected, not confirmed"); the operator accepts it by confirming it.
type HASuggestion struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	// Reasons: backup_role and declared_roles each justify a suggestion; shared_outputs is only ever listed next to one
	// of them (it is supporting evidence, never a reason on its own).
	Reasons []string          `json:"reasons"` // backup_role, declared_roles, shared_outputs
	Members []SuggestedMember `json:"members"`
	// Detail explains each reason in words.
	Detail []string `json:"detail"`
	// SharedOutputs, when shared_outputs is among the reasons, counts the output keys
	// both devices have and the size of the smaller set ("39 of 39").
	SharedOutputs int `json:"sharedOutputs,omitempty"`
	OfOutputs     int `json:"ofOutputs,omitempty"`

	// Name is the proposed group name ("MUX 01 + MUX 02"); the confirmation may change it.
	Name string `json:"name"`
	// Mode is the proposed mode of a pair: active_active when both devices report Live/Live, else active_standby. The
	// confirmation may change it; a group's mode is never changed by the monitor afterwards.
	Mode string `json:"mode"`
	// Agreed is true when the devices' own reports agree (both report a matching redundancy role and one names the
	// other as its peer): the detection of the devices alone, without the declared roles.
	Agreed bool `json:"agreed"`
	// Evidence lists the facts, per device.
	Evidence []HAEvidence `json:"evidence"`
	// Warnings are disagreements between what the operator declared and what a device reports.
	Warnings []string `json:"warnings"`
	// Confirmable is true when every member has a role and the group would be valid; NeedsRoles when the roles must be
	// chosen with the confirmation (members[].role of the confirm request).
	Confirmable bool `json:"confirmable"`
	NeedsRoles  bool `json:"needsRoles"`
}

func suggestionID(ids []string) string {
	s := append([]string(nil), ids...)
	sort.Strings(s)
	sum := sha1.Sum([]byte(strings.Join(s, ",")))
	return hex.EncodeToString(sum[:6])
}

// complementaryRoles: the backup.role values that belong in one group.
func complementaryRoles(a, b string) bool {
	switch {
	case a == "Main" && b == "Backup", a == "Backup" && b == "Main":
		return true
	case a == "LiveLive" && b == "LiveLive":
		return true
	case a == "Main_N_Over_1" && b == "Backup_N_Over_1", a == "Backup_N_Over_1" && b == "Main_N_Over_1":
		return true
	}
	return false
}

// roleFromConfig is the monitor role a backup.role implies in a group of the given type; "" when it does not say.
func roleFromConfig(typ, r string) string {
	if typ == HAPool {
		switch r {
		case "Main", "Main_N_Over_1", "LiveLive":
			return "member"
		case "Backup", "Backup_N_Over_1":
			return "spare"
		}
		return ""
	}
	switch r {
	case "Main", "Main_N_Over_1":
		return "main"
	case "Backup", "Backup_N_Over_1":
		return "backup"
	}
	return ""
}

type suggAcc struct {
	HASuggestion
	declared map[string]string
	reported map[string]string
	liveLive bool
}

func pairKey(a, b string) [2]string {
	if a > b {
		a, b = b, a
	}
	return [2]string{a, b}
}

// Suggest proposes HA groups from the devices' own redundancy configuration and from the roles the operator declared
// without a group; overlapping outputs are added to those as evidence only. outKeys is OutputKeys of the inventory. A device that is in a group
// is never proposed (see GroupWarnings for a group that disagrees with its devices).
func Suggest(devs []HADevice, outKeys map[string]map[string]bool) []HASuggestion {
	byID := make(map[string]*HADevice, len(devs))
	owner := map[string]string{}
	for i := range devs {
		byID[devs[i].ID] = &devs[i]
		for _, a := range devs[i].Addrs {
			owner[a] = devs[i].ID
		}
	}
	acc := map[string]*suggAcc{}
	get := func(ids []string, typ string) *suggAcc {
		for _, id := range ids {
			if byID[id].HAGroup != "" {
				return nil // a confirmed group is never proposed again, and never merged by a suggestion
			}
		}
		sorted := append([]string(nil), ids...)
		sort.Strings(sorted)
		key := suggestionID(sorted)
		s := acc[key]
		if s == nil {
			s = &suggAcc{declared: map[string]string{}, reported: map[string]string{}}
			s.ID, s.Type = key, typ
			for _, id := range sorted {
				s.Members = append(s.Members, SuggestedMember{VDCMID: id, Name: byID[id].Name})
			}
			acc[key] = s
		}
		if typ == HAPool {
			s.Type = HAPool
		}
		return s
	}
	reason := func(s *suggAcc, r, detail string) {
		if !contains(s.Reasons, r) {
			s.Reasons = append(s.Reasons, r)
			sort.Strings(s.Reasons)
		}
		s.Detail = append(s.Detail, detail)
	}
	ev := func(s *suggAcc, kind string, d *HADevice, fact string) {
		e := HAEvidence{Kind: kind, Fact: fact}
		if d != nil {
			e.VDCMID, e.Name = d.ID, d.Name
		}
		s.Evidence = append(s.Evidence, e)
	}

	// 1. What the devices say: matching backup.role on both sides and a peer address of one naming the other.
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	why := map[string][]string{}
	peerFacts := map[string][]string{}
	linked := map[[2]string]bool{}
	for _, d := range devs {
		if !d.Info.redundant() {
			continue
		}
		for _, p := range d.Info.Peers {
			o, ok := owner[p]
			if !ok || o == d.ID || !byID[o].Info.redundant() || !complementaryRoles(d.Info.Role, byID[o].Info.Role) {
				continue
			}
			for _, x := range []string{d.ID, o} {
				if _, has := parent[x]; !has {
					parent[x] = x
				}
			}
			parent[find(d.ID)] = find(o)
			linked[pairKey(d.ID, o)] = true
			why[d.ID] = append(why[d.ID], d.Name+" ("+d.Info.Role+") names "+p+", the address of "+byID[o].Name)
			peerFacts[d.ID] = append(peerFacts[d.ID], "names "+p+", the address of "+byID[o].Name+", as its redundancy peer")
		}
	}
	comps := map[string][]string{}
	for id := range parent {
		comps[find(id)] = append(comps[find(id)], id)
	}
	for _, ids := range comps {
		sort.Strings(ids)
		typ := HAPair
		for _, id := range ids {
			if strings.HasSuffix(byID[id].Info.Role, "N_Over_1") {
				typ = HAPool
			}
		}
		if len(ids) > 2 {
			typ = HAPool
		}
		s := get(ids, typ)
		if s == nil {
			continue
		}
		var detail []string
		liveLive := 0
		for _, id := range ids {
			d := byID[id]
			s.reported[id] = roleFromConfig(s.Type, d.Info.Role)
			detail = append(detail, why[id]...)
			ev(s, EvDeviceRole, d, "reports backup.role "+d.Info.Role)
			for _, f := range peerFacts[id] {
				ev(s, EvPeer, d, f)
			}
			if d.Info.Role == "LiveLive" {
				liveLive++
			}
			if d.Reachable && d.Active != nil {
				if *d.Active {
					ev(s, EvNodeActive, d, "reports itself active")
				} else {
					ev(s, EvNodeActive, d, "reports itself inactive (standby)")
				}
			}
		}
		s.liveLive = s.Type == HAPair && liveLive == 2
		s.Agreed = true
		sort.Strings(detail)
		reason(s, "backup_role", strings.Join(detail, "; "))
	}

	// 2. Two devices that share at least 80 % of their output keys. This is evidence only (see the top of the file):
	// it never creates a suggestion, it is attached below to one that a device report or a declaration created.
	holders := map[string][]string{}
	for dev, set := range outKeys {
		if _, ok := byID[dev]; !ok {
			continue
		}
		for k := range set {
			holders[k] = append(holders[k], dev)
		}
	}
	type pair struct{ a, b string }
	shared := map[pair]int{}
	for _, h := range holders {
		if len(h) < 2 || len(h) > keyCap {
			continue
		}
		sort.Strings(h)
		for i := 0; i < len(h); i++ {
			for j := i + 1; j < len(h); j++ {
				shared[pair{h[i], h[j]}]++
			}
		}
	}
	var pairs []pair
	for p := range shared {
		pairs = append(pairs, p)
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].a != pairs[j].a {
			return pairs[i].a < pairs[j].a
		}
		return pairs[i].b < pairs[j].b
	})
	sharedLink := map[[2]string]bool{}
	type sharedEv struct {
		p       pair
		n, of   int
		message string
	}
	var sharedEvs []sharedEv
	for _, p := range pairs {
		n := shared[p]
		of := len(outKeys[p.a])
		if l := len(outKeys[p.b]); l < of {
			of = l
		}
		if n < minSharedOutputs || of == 0 || float64(n)/float64(of) < haSuggestionRatio {
			continue
		}
		sharedLink[pairKey(p.a, p.b)] = true
		sharedEvs = append(sharedEvs, sharedEv{p, n, of, byID[p.a].Name + " and " + byID[p.b].Name + " have " + itoa(n) + " of " + itoa(of) + " output keys in common"})
	}

	// 3. Roles declared on the devices (vdcm.ha_role) that no group confirms: the implicit pairs.
	var mains, backs, members, spares []string
	ids := make([]string, 0, len(devs))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		d := byID[id]
		if d.HAGroup != "" {
			continue
		}
		switch d.Role {
		case "main":
			mains = append(mains, id)
		case "backup":
			backs = append(backs, id)
		case "spare":
			backs = append(backs, id)
			spares = append(spares, id)
		case "member":
			members = append(members, id)
		}
	}
	declare := func(s *suggAcc, id, role string) {
		d := byID[id]
		s.declared[id] = role
		ev(s, EvDeclaredRole, d, "is declared "+d.Role+" (HA role of the device, no HA group)")
	}
	for _, m := range mains {
		for _, b := range backs {
			if !(len(mains) == 1 && len(backs) == 1) && !linked[pairKey(m, b)] && !sharedLink[pairKey(m, b)] {
				continue // several candidates: only the pair that the devices or their outputs tie together
			}
			s := get([]string{m, b}, HAPair)
			if s == nil {
				continue
			}
			declare(s, m, "main")
			declare(s, b, "backup")
			reason(s, "declared_roles", byID[m].Name+" is declared main and "+byID[b].Name+" is declared "+byID[b].Role+", but they are in no HA group")
		}
	}
	if len(mains) == 0 && len(members) > 0 && len(spares) > 0 {
		all := append(append([]string(nil), members...), spares...)
		if s := get(all, HAPool); s != nil {
			for _, id := range members {
				declare(s, id, "member")
			}
			for _, id := range spares {
				declare(s, id, "spare")
			}
			reason(s, "declared_roles", fmt.Sprintf("%d devices are declared pool member or spare, but are in no HA group", len(all)))
		}
	}

	// Shared outputs are supporting evidence: only a suggestion that stands on a device-reported or a declared reason
	// carries them.
	for _, e := range sharedEvs {
		s := acc[suggestionID([]string{e.p.a, e.p.b})]
		if s == nil || len(s.Members) != 2 {
			continue
		}
		reason(s, "shared_outputs", e.message)
		s.SharedOutputs, s.OfOutputs = e.n, e.of
		ev(s, EvSharedOutputs, nil, e.message)
	}

	out := make([]HASuggestion, 0, len(acc))
	for _, s := range acc {
		out = append(out, finishSuggestion(s, byID))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func finishSuggestion(s *suggAcc, byID map[string]*HADevice) HASuggestion {
	roles := map[string]string{}
	for i := range s.Members {
		id := s.Members[i].VDCMID
		role := s.declared[id]
		if s.Type == HAPair && role == "spare" {
			role = "backup"
		}
		if role == "" {
			role = s.reported[id]
		}
		if rep := s.reported[id]; s.declared[id] != "" && rep != "" && role != rep {
			d := byID[id]
			s.Warnings = append(s.Warnings, fmt.Sprintf("%s is declared %s, but reports backup.role %s. The declared role is proposed: the device may be configured the other way round.", d.Name, d.Role, d.Info.Role))
		}
		s.Members[i].Role = role
		if role != "" {
			roles[id] = role
		}
	}
	// main first, the way a pair reads
	sort.SliceStable(s.Members, func(i, j int) bool { return roleRank(s.Members[i].Role) < roleRank(s.Members[j].Role) })
	names := make([]string, len(s.Members))
	for i, m := range s.Members {
		names[i] = m.Name
	}
	s.Name = strings.Join(names, " + ")
	if r := []rune(s.Name); len(r) > 120 {
		s.Name = string(r[:120])
	}
	s.Mode = HAModeActiveStandby
	if s.liveLive {
		s.Mode = HAModeActiveActive
	}
	s.NeedsRoles = len(roles) != len(s.Members)
	s.Confirmable = !s.NeedsRoles && len(s.Members) >= 2 && ValidateGroup(s.Type, roles) == nil
	if s.Evidence == nil {
		s.Evidence = []HAEvidence{}
	}
	sort.SliceStable(s.Evidence, func(i, j int) bool {
		a, b := s.Evidence[i], s.Evidence[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return evRank(a.Kind) < evRank(b.Kind)
	})
	if s.Warnings == nil {
		s.Warnings = []string{}
	}
	return s.HASuggestion
}

func roleRank(r string) int {
	switch r {
	case "main":
		return 0
	case "member":
		return 1
	case "backup", "spare":
		return 2
	}
	return 3
}

func evRank(k string) int {
	switch k {
	case EvDeclaredRole:
		return 0
	case EvDeviceRole:
		return 1
	case EvPeer:
		return 2
	case EvNodeActive:
		return 3
	}
	return 4
}

// DropDismissed removes the suggestions an engineer dismissed. dismissed is the set of suggestion ids (the id of a
// suggestion is the hash of its sorted device ids, so it is the same for the same devices whatever the evidence).
func DropDismissed(sugg []HASuggestion, dismissed map[string]bool) []HASuggestion {
	if len(dismissed) == 0 {
		return sugg
	}
	out := make([]HASuggestion, 0, len(sugg))
	for _, s := range sugg {
		if !dismissed[s.ID] {
			out = append(out, s)
		}
	}
	return out
}

// ---- warnings of a confirmed group ----------------------------------------------------

// reportedFits: whether a device whose own configuration says reported can be the member role of a group of the type.
// "" (not discovered yet) fits everything: the monitor says nothing it does not know.
func reportedFits(typ, role, reported string) bool {
	switch reported {
	case "":
		return true
	case "LiveLive":
		return true // Live/Live is a property of the pair (its mode); ModeHint speaks about it
	}
	switch role {
	case "main":
		return reported == "Main" || reported == "Main_N_Over_1"
	case "backup":
		return reported == "Backup" || reported == "Backup_N_Over_1"
	case "member":
		return reported == "Main" || reported == "Main_N_Over_1"
	case "spare":
		return reported == "Backup" || reported == "Backup_N_Over_1"
	}
	return true
}

// GroupWarnings lists where the devices of a group report something else than the group says: another role than the
// group gives them (or StandAlone), and redundancy peers that are registered devices outside the group. devs are all
// registered devices (the peers are looked up among them). It only reads: nothing is changed by it.
func GroupWarnings(g HAGroupState, devs []HADevice) []string {
	byID := make(map[string]*HADevice, len(devs))
	owner := map[string]string{}
	for i := range devs {
		byID[devs[i].ID] = &devs[i]
		for _, a := range devs[i].Addrs {
			owner[a] = devs[i].ID
		}
	}
	in := map[string]bool{}
	for _, m := range g.Members {
		in[m.VDCMID] = true
	}
	out := []string{}
	for _, m := range g.Members {
		d := byID[m.VDCMID]
		if d == nil {
			continue
		}
		name := m.Name
		if rep := d.Info.Role; rep != "" && !reportedFits(g.Type, m.Role, rep) {
			switch rep {
			case "StandAlone", "Single":
				out = append(out, fmt.Sprintf("%s is %s in this group, but the device itself is configured as %s (no redundancy).", name, m.Role, rep))
			default:
				out = append(out, fmt.Sprintf("%s is %s in this group, but the device reports backup.role %s.", name, m.Role, rep))
			}
		}
		var outside []string
		seen := map[string]bool{}
		for _, p := range d.Info.Peers {
			o, ok := owner[p]
			if !ok || o == m.VDCMID || in[o] || seen[o] {
				continue
			}
			seen[o] = true
			outside = append(outside, byID[o].Name)
		}
		sort.Strings(outside)
		for _, o := range outside {
			out = append(out, fmt.Sprintf("%s names %s as its redundancy peer, but %s is not in this group.", name, o, o))
		}
	}
	return out
}

// Owner: WP13 (docs/REDUNDANCY_DELTAS.md section 5, rules 1-3). Programme identity, ProgrammeBase and the packager
// warning (Component.Warnings).
package service

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Programme is the identity of one programme (docs/REDUNDANCY_DELTAS.md section 5): its service ID, the output TS it
// leaves through and its name. A service ID alone is not an identity: in the lab The Gold Plaza, Nova Tournament and
// Jackpot all have serviceId 1, and every output TS numbers its services from 1.
type Programme struct {
	SID      int    // serviceId (an input service) or sid (an output service); 0 when the device does not say
	OutputTS string // native ID of the output TS the programme leaves through; "" when unknown
	Name     string // folded name: trimmed and lower case
}

// FoldName is the name form every identity comparison uses.
func FoldName(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// Key is a string that is equal for equal programmes.
func (p Programme) Key() string { return strconv.Itoa(p.SID) + "|" + p.OutputTS + "|" + p.Name }

// ProgrammeOfInput is the identity of an input service (attribute serviceId) that leaves through outTS.
func ProgrammeOfInput(e vdcm.Entity, outTS vdcm.Ref) Programme {
	return Programme{SID: intAttr(e, "serviceId"), OutputTS: outTS.NativeID, Name: FoldName(e.Name)}
}

// ProgrammeOfOutput is the identity of an output service (attribute sid) on outTS.
func ProgrammeOfOutput(e vdcm.Entity, outTS vdcm.Ref) Programme {
	return Programme{SID: intAttr(e, "sid"), OutputTS: outTS.NativeID, Name: FoldName(e.Name)}
}

// SameProgramme is the strict identity: the same service ID, the same output TS and the same name. A name or an SID
// alone never decides it.
func SameProgramme(a, b Programme) bool {
	return a.SID == b.SID && a.OutputTS == b.OutputTS && a.Name == b.Name
}

// SameProgrammeSticky is SameProgramme made sticky across an upstream failover: the outgoing service takes the
// active service's name after a switch (guide p.1003), so a programme that is already a member of the stored service
// stays the same while its SID and its output TS are unchanged, whatever its name is now. A programme that is not yet
// a member needs the normal match: an equal name (or, when neither side has a name, an equal SID). SID equality alone
// never joins.
func SameProgrammeSticky(a, b Programme, alreadyMember bool) bool {
	if a.SID != b.SID || a.OutputTS != b.OutputTS {
		return false
	}
	if a.Name != "" || b.Name != "" {
		return a.Name == b.Name || (alreadyMember && a.SID > 0)
	}
	return a.SID > 0
}

// DistinctProgrammes returns the programmes without repeats, in key order.
func DistinctProgrammes(ps []Programme) []Programme {
	seen := map[string]bool{}
	var out []Programme
	for _, p := range ps {
		if k := p.Key(); !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}

// ProgrammeBase is the name of a programme without its trailing qualifiers: every trailing "[...]" and "(...)" group
// is stripped and the rest is folded, so "AP_Bot [Video-1] (HLS)" and "AP_Bot [Video-2] (HLS)" have the base
// "ap_bot". Stripping stops before it would leave nothing, so a name that is nothing but qualifiers keeps its first
// group.
func ProgrammeBase(name string) string {
	s := strings.TrimSpace(name)
	for {
		t := stripTrailingGroup(s)
		if t == s || t == "" {
			break
		}
		s = t
	}
	return strings.ToLower(s)
}

// stripTrailingGroup removes one trailing bracketed group (and the blanks before it), nesting respected; s is
// returned unchanged when it does not end in a closed group.
func stripTrailingGroup(s string) string {
	if s == "" {
		return s
	}
	var open byte
	switch s[len(s)-1] {
	case ')':
		open = '('
	case ']':
		open = '['
	default:
		return s
	}
	closer := s[len(s)-1]
	depth := 0
	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case closer:
			depth++
		case open:
			depth--
			if depth == 0 {
				return strings.TrimSpace(s[:i])
			}
		}
	}
	return s
}

func intAttr(e vdcm.Entity, key string) int {
	switch v := e.Attrs[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

// annotatePackagers adds the packager warning to every component of the groups model (Options.CarryOnly or
// Options.SplitLoopThrough): a packager takes the output services of every TS it packages and nothing says they are
// one programme, so a packager whose output services have more than one ProgrammeBase is reported
// ("packager unions N programmes: a, b"). It is a warning only: ABR ladders carry different names (AP_Bot [Video-1..3],
// hbx+) and are one programme, so no name veto is applied to the union. With the zero Options nothing is added, so
// the legacy model is byte-identical.
func annotatePackagers(cs []Component, byRef map[vdcm.Ref]vdcm.Entity, edges []vdcm.Edge, opt Options) {
	if !opt.CarryOnly && !opt.SplitLoopThrough {
		return
	}
	servicesOf := map[vdcm.Ref][]vdcm.Ref{}
	packaged := map[vdcm.Ref][]vdcm.Ref{}
	for _, e := range edges {
		switch {
		case e.Kind == vdcm.EdgeContains && e.From.Kind == vdcm.KindOutputTS && e.To.Kind == vdcm.KindOutputService:
			servicesOf[e.From] = append(servicesOf[e.From], e.To)
		case e.Kind == vdcm.EdgePackages && e.From.Kind == vdcm.KindPackager:
			packaged[e.From] = append(packaged[e.From], e.To)
		}
	}
	if len(packaged) == 0 {
		return
	}
	for i := range cs {
		var pks []vdcm.Ref
		for r, role := range cs[i].Members {
			if r.Kind == vdcm.KindPackager && role == RolePackager {
				pks = append(pks, r)
			}
		}
		sort.Slice(pks, func(a, b int) bool { return pks[a].NativeID < pks[b].NativeID })
		for _, pk := range pks {
			bases := map[string]bool{}
			for _, ts := range packaged[pk] {
				for _, svc := range servicesOf[ts] {
					if e, ok := byRef[svc]; ok {
						bases[ProgrammeBase(e.Name)] = true
					}
				}
			}
			if len(bases) < 2 {
				continue
			}
			names := make([]string, 0, len(bases))
			for b := range bases {
				names = append(names, b)
			}
			sort.Strings(names)
			w := fmt.Sprintf("packager unions %d programmes: %s", len(names), strings.Join(names, ", "))
			if n := strings.TrimSpace(byRef[pk].Name); n != "" {
				w += " (packager " + n + ")"
			}
			cs[i].Warnings = append(cs[i].Warnings, w)
		}
	}
}

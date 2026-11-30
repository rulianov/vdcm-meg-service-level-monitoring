package service

import (
	"errors"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Operator overrides of the programme split (docs/DESIGN_PROGRAMME_LEVEL.md section 8, P4).
//
// The automatic split (programmes.go) is a narrow rule. Where it leaves two programmes merged, or splits what the operator knows to be one,
// the operator says so with an override over entities of one vDCM:
//
//   - OverrideDifferent ("different programme"): the entities are separate services. The builder splits the component at an input service
//     they do not share (the input service stays a member of every branch, exactly as in the automatic split), whatever the automatic rule
//     says about the fan-out;
//   - OverrideOne ("one programme"): the entities are one service. The programmes of a fan-out that hold them are one, and components that
//     are separate are joined.
//
// An override is decided BEFORE the automatic rule: the automatic rule only sees what the overrides left alone. Two overrides that
// contradict each other (A and B are one programme, A and B are different) are not both honoured: the newer one wins, the older one is
// reported as overridden, and removing the newer one brings it back. Nothing is guessed: an override that cannot be honoured (the entities
// are joined by an output service or a packager, there is no input service to split at) changes nothing and says why.

// Kinds of programme override (correlation_override.type).
const (
	OverrideDifferent = "different_programme"
	OverrideOne       = "one_programme"
)

// Released kinds: what a DELETE of a programme override leaves for one engine run (migration 00033). The row says "these entities were an
// operator decision a moment ago": the services that merge back or split because of the removal are forwarded like any operator-driven change
// (correlation.operatorJoins), and the engine deletes the row in the transaction that applied it. The builder ignores them.
const (
	OverrideDifferentReleased = "different_programme_released"
	OverrideOneReleased       = "one_programme_released"
)

// ReleasedOf is the released kind of a programme override kind ("" for any other).
func ReleasedOf(kind string) string {
	switch kind {
	case OverrideDifferent:
		return OverrideDifferentReleased
	case OverrideOne:
		return OverrideOneReleased
	}
	return ""
}

// IsReleasedOverride reports whether t is a released kind.
func IsReleasedOverride(t string) bool {
	return t == OverrideDifferentReleased || t == OverrideOneReleased
}

// JoinKinds are the override types whose entities an operator has put in one programme (or has just taken out of one): the entities of such a
// set are "the same programme" for the veto of the reconcile and for the Syncer, which leaves the retirement of a merged service to the engine.
func JoinKinds() []string {
	return []string{OverrideOne, "same_service", OverrideDifferentReleased, OverrideOneReleased}
}

// IsProgrammeOverride reports whether t is one of the two kinds the builder decides.
func IsProgrammeOverride(t string) bool { return t == OverrideDifferent || t == OverrideOne }

// ProgrammeOverride is one override over the entities of the inventory being built.
type ProgrammeOverride struct {
	ID   string
	Kind string
	Refs []vdcm.Ref
	// Name is the name the operator gave to the service of a one-programme override ("" for none, and always for the other kind). The
	// builder does not read it (the automatic names stay what the twin and pairing rules compare); NameComponents and the correlation
	// engine put it on the service that holds the entities, see AssignOverrideNames.
	Name string
}

// MaxServiceNameLen is the longest name an operator can give to a service (characters).
const MaxServiceNameLen = 120

// CleanServiceName trims the name an operator typed and checks it: 1 to MaxServiceNameLen characters, no control character (a line break
// or a tab in a service name breaks every table and CSV it appears in). The error text is for the operator.
func CleanServiceName(s string) (string, error) {
	n := strings.TrimSpace(s)
	switch {
	case n == "":
		return "", errors.New("the name is empty")
	case !utf8.ValidString(n):
		return "", errors.New("the name is not valid text")
	case utf8.RuneCountInString(n) > MaxServiceNameLen:
		return "", errors.New("the name is longer than 120 characters")
	}
	for _, r := range n {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return "", errors.New("the name has a control character (a line break or a tab)")
		}
	}
	return n, nil
}

// Results of an override (OverrideVerdict.Result).
const (
	VerdictApplied     = "applied"      // it changed the automatic result
	VerdictAlready     = "already"      // the automatic rule gives the same result
	VerdictOverridden  = "overridden"   // a newer override contradicts it and wins
	VerdictNotPossible = "not_possible" // it cannot be honoured; nothing was changed
	VerdictNoEntities  = "no_entities"  // fewer than two of its entities exist in this inventory
)

// OverrideVerdict says what the builder made of one override.
type OverrideVerdict struct {
	ID     string
	Kind   string
	Result string
	// Reason is one sentence for the operator (no entity names: the caller adds them).
	Reason string
	// By is the override that wins over this one (VerdictOverridden).
	By string
	// SplitAt is the native ID of the input service the component was split at (OverrideDifferent, VerdictApplied).
	SplitAt string
}

type resolvedOverride struct {
	ProgrammeOverride
	nodes []vdcm.Ref
}

// resolveOverrides turns the refs of the overrides into service-level nodes and drops the ones a newer override contradicts. The list is
// oldest first; the accepted ones are returned newest first. verdicts has an entry for every override.
func resolveOverrides(list []ProgrammeOverride, nodesOf func(vdcm.Ref) []vdcm.Ref) (accepted []*resolvedOverride, verdicts map[string]*OverrideVerdict) {
	verdicts = map[string]*OverrideVerdict{}
	for i := len(list) - 1; i >= 0; i-- {
		o := list[i]
		if !IsProgrammeOverride(o.Kind) {
			continue
		}
		v := &OverrideVerdict{ID: o.ID, Kind: o.Kind}
		verdicts[o.ID] = v
		seen := map[vdcm.Ref]bool{}
		var nodes []vdcm.Ref
		for _, r := range o.Refs {
			for _, n := range nodesOf(r) {
				if !seen[n] {
					seen[n] = true
					nodes = append(nodes, n)
				}
			}
		}
		sort.Slice(nodes, func(a, b int) bool {
			if nodes[a].Kind != nodes[b].Kind {
				return nodes[a].Kind < nodes[b].Kind
			}
			return nodes[a].NativeID < nodes[b].NativeID
		})
		if len(nodes) < 2 {
			v.Result, v.Reason = VerdictNoEntities, "fewer than two of its entities exist in this inventory"
			continue
		}
		r := &resolvedOverride{ProgrammeOverride: o, nodes: nodes}
		if by := contradicts(accepted, r); by != nil {
			v.Result, v.By = VerdictOverridden, by.ID
			v.Reason = "a newer override says the opposite for the same entities; it wins"
			continue
		}
		accepted = append(accepted, r)
	}
	return accepted, verdicts
}

// contradicts returns the accepted override that the candidate contradicts: a one-programme closure that puts two entities of a different
// override together.
func contradicts(accepted []*resolvedOverride, c *resolvedOverride) *resolvedOverride {
	all := append(append([]*resolvedOverride(nil), accepted...), c)
	parent := map[vdcm.Ref]vdcm.Ref{}
	var find func(vdcm.Ref) vdcm.Ref
	find = func(x vdcm.Ref) vdcm.Ref {
		if _, ok := parent[x]; !ok {
			parent[x] = x
		}
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	for _, o := range all {
		if o.Kind != OverrideOne {
			continue
		}
		for _, n := range o.nodes[1:] {
			if a, b := find(o.nodes[0]), find(n); a != b {
				parent[a] = b
			}
		}
	}
	for _, o := range all {
		if o.Kind != OverrideDifferent {
			continue
		}
		seen := map[vdcm.Ref]bool{}
		for _, n := range o.nodes {
			root := find(n)
			if seen[root] {
				// o is violated by the closure. Say which accepted override it is in conflict with: the candidate's opposite, or the
				// candidate itself when it is the one-programme override.
				if o == c {
					for _, a := range accepted {
						if a.Kind == OverrideOne && sharesNode(a, c) {
							return a
						}
					}
					for _, a := range accepted {
						if a.Kind == OverrideOne {
							return a
						}
					}
					return nil
				}
				return o
			}
			seen[root] = true
		}
	}
	return nil
}

func sharesNode(a, b *resolvedOverride) bool {
	in := map[vdcm.Ref]bool{}
	for _, n := range a.nodes {
		in[n] = true
	}
	for _, n := range b.nodes {
		if in[n] {
			return true
		}
	}
	return false
}

// mergeFanoutGroups applies the one-programme overrides to the automatic fan-outs: the groups (programmes) of a fan-out that hold entities of
// one override become one group. A fan-out left with one group is not a fan-out any more. dAuto is the result of the automatic rule (it says
// which component an entity is in).
func mergeFanoutGroups(fos []fanout, ones []*resolvedOverride, dAuto *dsu) []fanout {
	var out []fanout
	for _, f := range fos {
		n := len(f.groups)
		parent := make([]int, n)
		for i := range parent {
			parent[i] = i
		}
		var find func(int) int
		find = func(x int) int {
			for parent[x] != x {
				parent[x] = parent[parent[x]]
				x = parent[x]
			}
			return x
		}
		for _, o := range ones {
			first := -1
			for _, nd := range o.nodes {
				if _, ok := dAuto.parent[nd]; !ok {
					continue
				}
				for gi, g := range f.groups {
					if dAuto.find(nd) == dAuto.find(g[0]) {
						if first < 0 {
							first = gi
						} else if a, b := find(first), find(gi); a != b {
							parent[b] = a
						}
					}
				}
			}
		}
		byRoot := map[int][]vdcm.Ref{}
		var roots []int
		for gi, g := range f.groups {
			r := find(gi)
			if _, ok := byRoot[r]; !ok {
				roots = append(roots, r)
			}
			byRoot[r] = append(byRoot[r], g...)
		}
		if len(roots) < 2 {
			continue
		}
		nf := fanout{input: f.input}
		for _, r := range roots {
			nf.groups = append(nf.groups, uniqueRefs(byRoot[r]))
		}
		sort.Slice(nf.groups, func(i, j int) bool { return nf.groups[i][0].NativeID < nf.groups[j][0].NativeID })
		out = append(out, nf)
	}
	return out
}

// fanoutSkips are the edges of the fan-outs that must not join the input service to its processing services.
func fanoutSkips(fos []fanout) map[[2]vdcm.Ref]bool {
	skip := map[[2]vdcm.Ref]bool{}
	for _, f := range fos {
		for _, g := range f.groups {
			for _, p := range g {
				skip[[2]vdcm.Ref{f.input, p}] = true
			}
		}
	}
	return skip
}

// splitAt is the fan-out an override makes at one input service: every processing service it feeds is a group of its own (the ones that
// share an output service are one component all the same, the union sees to that).
func splitAt(in vdcm.Ref, edges []vdcm.Edge, byRef map[vdcm.Ref]vdcm.Entity) (fanout, bool) {
	f := fanout{input: in}
	seen := map[vdcm.Ref]bool{}
	for _, e := range edges {
		if e.From != in || (e.Kind != vdcm.EdgeProcesses && e.Kind != vdcm.EdgeRoutes) {
			continue
		}
		if _, ok := byRef[e.To]; !ok || seen[e.To] {
			continue
		}
		seen[e.To] = true
		f.groups = append(f.groups, []vdcm.Ref{e.To})
	}
	sort.Slice(f.groups, func(i, j int) bool { return f.groups[i][0].NativeID < f.groups[j][0].NativeID })
	return f, len(f.groups) >= 2
}

// applyOverrides decides the operator's overrides before the automatic rule has its say: dAuto and fos are the automatic result. It returns the
// components to use, the fan-outs (the input service of each is a member of every one of its programmes), and a verdict per override.
func applyOverrides(list []ProgrammeOverride, byRef map[vdcm.Ref]vdcm.Entity, edges []vdcm.Edge, fos []fanout, dAuto *dsu,
	connect func([]fanout, map[[2]vdcm.Ref]bool, [][]vdcm.Ref) *dsu, nodesOf func(vdcm.Ref) []vdcm.Ref) (*dsu, []fanout, []OverrideVerdict) {
	accepted, vm := resolveOverrides(list, nodesOf)
	if len(accepted) == 0 {
		return dAuto, fos, sortedVerdicts(vm)
	}
	var ones, diffs []*resolvedOverride
	for _, o := range accepted {
		if o.Kind == OverrideOne {
			ones = append(ones, o)
		} else {
			diffs = append(diffs, o)
		}
	}
	// One programme first: the programmes of a fan-out that hold the entities become one, other components are joined.
	fos = mergeFanoutGroups(fos, ones, dAuto)
	var joins [][]vdcm.Ref
	for _, o := range ones {
		joins = append(joins, o.nodes)
	}
	d := connect(fos, fanoutSkips(fos), joins)

	// Different programmes: split at an input service that the entities do not share. The first input service (by native ID) that separates
	// the pair does it; the one-programme joins stay.
	var inputs []vdcm.Ref
	for r, e := range byRef {
		if e.Kind == vdcm.KindInputService {
			inputs = append(inputs, r)
		}
	}
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].NativeID < inputs[j].NativeID })
	splitAtOf := map[string]string{}
	failed := map[string]string{}
	for _, o := range diffs {
		for i := 0; i < len(o.nodes); i++ {
			for j := i + 1; j < len(o.nodes); j++ {
				a, b := o.nodes[i], o.nodes[j]
				if d.find(a) != d.find(b) {
					continue
				}
				done := false
				for _, in := range inputs {
					f, ok := splitAt(in, edges, byRef)
					if !ok {
						continue
					}
					trial := append(append([]fanout(nil), fos...), f)
					td := connect(trial, fanoutSkips(trial), joins)
					if td.find(a) != td.find(b) {
						fos, d, done = trial, td, true
						if splitAtOf[o.ID] == "" {
							splitAtOf[o.ID] = in.NativeID
						}
						break
					}
				}
				if !done {
					failed[o.ID] = "the two are connected without an input service that feeds both (they share an output service or a packager, or one chain): there is nothing to split at"
				}
			}
		}
	}

	// Verdicts, against the automatic result.
	for _, o := range accepted {
		v := vm[o.ID]
		switch o.Kind {
		case OverrideOne:
			v.Result, v.Reason = VerdictAlready, "the automatic rule already makes them one service"
			for _, n := range o.nodes[1:] {
				if dAuto.find(o.nodes[0]) != dAuto.find(n) {
					v.Result, v.Reason = VerdictApplied, "joined into one service although the automatic rule keeps them apart"
					break
				}
			}
		case OverrideDifferent:
			v.Result, v.Reason = VerdictAlready, "the automatic rule already keeps them apart"
			for i := 0; i < len(o.nodes); i++ {
				for j := i + 1; j < len(o.nodes); j++ {
					if dAuto.find(o.nodes[i]) == dAuto.find(o.nodes[j]) && d.find(o.nodes[i]) != d.find(o.nodes[j]) {
						v.Result, v.Reason, v.SplitAt = VerdictApplied, "split into separate services at an input service that feeds them both", splitAtOf[o.ID]
					}
				}
			}
			if msg, bad := failed[o.ID]; bad {
				v.Result, v.Reason, v.SplitAt = VerdictNotPossible, msg, ""
			}
		}
	}
	return d, fos, sortedVerdicts(vm)
}

func sortedVerdicts(vm map[string]*OverrideVerdict) []OverrideVerdict {
	out := make([]OverrideVerdict, 0, len(vm))
	for _, v := range vm {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// NameCandidate is a one-programme override that names its service, as the naming rule reads it.
type NameCandidate struct {
	ID   string
	Name string
	// Keys identify the override's entities in the member sets of the services (AssignOverrideNames' targets).
	Keys []string
	// Result and By are the verdict of the builder on the override (Verdict*; "" when there is none).
	Result, By string
}

// NameOutcome is what became of the name of one override.
type NameOutcome struct {
	Name  string
	Named bool
	// Reason says, for a name that is not used although the override is applied, why (one sentence for the operator, no entity names).
	// Empty when the override itself is not applied: its result says why.
	Reason string
	// By is the newer override that names the same service instead (Named false for that reason).
	By string
}

// AssignOverrideNames decides which service each named one-programme override names. cands are the overrides, oldest first; targets are the
// member sets of the services (carry members only: a leg or a receiver does not make a service the override's). It returns the name to give to
// the service at each index of targets, and an outcome per candidate.
//
// An override names the service that holds all its entities. It names nothing when the override itself is not applied (a newer override says
// the opposite, its entities are gone), when its entities are in different services, or when several services hold all of them (a shared
// input service of a programme split). An entity that is in no service is not held against the override. When two overrides name the same
// service the newer one wins, as for contradicting overrides: the older one says so. Both writers of the services (the Syncer, the
// correlation engine) call this with the same candidates, so that they agree on every name.
func AssignOverrideNames(cands []NameCandidate, targets []map[string]bool) (names map[int]string, outcomes map[string]NameOutcome) {
	outcomes = map[string]NameOutcome{}
	names = map[int]string{}
	owner := map[int]string{}
	for _, c := range cands {
		oc := NameOutcome{Name: c.Name}
		switch {
		case c.Result == VerdictApplied || c.Result == VerdictAlready:
			var holders []int
			first := true
			for _, k := range c.Keys {
				var with []int
				for i, t := range targets {
					if t[k] {
						with = append(with, i)
					}
				}
				if len(with) == 0 {
					continue
				}
				if first {
					holders, first = with, false
					continue
				}
				holders = intersectInts(holders, with)
			}
			switch {
			case first:
				oc.Reason = "none of its entities is in a service"
			case len(holders) == 0:
				oc.Reason = "its entities are in different services"
			case len(holders) > 1:
				oc.Reason = "its entities are in several services at once"
			default:
				i := holders[0]
				if prev, ok := owner[i]; ok {
					p := outcomes[prev]
					p.Named, p.Reason, p.By = false, "a newer override names the same service", c.ID
					outcomes[prev] = p
				}
				owner[i], names[i] = c.ID, c.Name
				oc.Named = true
			}
		default:
			// The override itself is not applied (overridden by a newer one, its entities are gone, the programme level is off): its
			// result says so, and its name is not used. No reason of its own.
		}
		outcomes[c.ID] = oc
	}
	return names, outcomes
}

func intersectInts(a, b []int) []int {
	in := make(map[int]bool, len(b))
	for _, x := range b {
		in[x] = true
	}
	var out []int
	for _, x := range a {
		if in[x] {
			out = append(out, x)
		}
	}
	return out
}

func refKey(r vdcm.Ref) string { return string(r.Kind) + "\x00" + r.NativeID }

// NameComponents gives the components of one device the names of the one-programme overrides that name their services (the Syncer's side of
// AssignOverrideNames; the correlation engine does the same on the services it forms across devices). verdicts are those of BuildDetailed.
// comps are changed in place.
func NameComponents(comps []Component, ovs []ProgrammeOverride, verdicts []OverrideVerdict) map[string]NameOutcome {
	var cands []NameCandidate
	for _, o := range ovs {
		if o.Kind != OverrideOne || o.Name == "" {
			continue
		}
		c := NameCandidate{ID: o.ID, Name: o.Name}
		for _, r := range o.Refs {
			c.Keys = append(c.Keys, refKey(r))
		}
		for _, v := range verdicts {
			if v.ID == o.ID {
				c.Result, c.By = v.Result, v.By
			}
		}
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		return nil
	}
	targets := make([]map[string]bool, len(comps))
	for i, c := range comps {
		t := make(map[string]bool, len(c.Members))
		for r, role := range c.Members {
			if role != RoleLeg && role != RoleReceiver {
				t[refKey(r)] = true
			}
		}
		targets[i] = t
	}
	names, out := AssignOverrideNames(cands, targets)
	for i, n := range names {
		comps[i].Name = n
	}
	return out
}

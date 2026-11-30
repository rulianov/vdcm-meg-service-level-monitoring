// Owner: WP5. The pure rules of the redundancy groups: the rule text of docs/REDUNDANCY_DELTAS.md 2.2 (also in
// docs/REDUNDANCY_REBUILD.md A.3). Pure: no DB, no clock other than GroupFacts.Now.
//
// Definitions. A root is a leg with Parent == nil and a role in {main, alternate, virtual, merged}. The chain of a root
// is the root plus every leg of role backup whose Parent path ends at it. A TS group (input_ts) is one chain: the main
// root with every backup's Parent = 0 (WP1 sets that). An input_url group has the same shape but is never evaluated
// (Level.Evaluated). A merge-selection group (input_merge,
// out_merge) has no chains: all legs carry.
//
// Reading of the definitions where the data is not what WP1 promises (all documented in the report of WP5):
//   - every leg whose role is not "backup" is a root, even with a Parent set (a merged leg "belongs to" something);
//   - a backup whose Parent is nil, out of range or part of a cycle backs up the main root.
package redgroup

import (
	"fmt"
	"sort"
	"strings"
)

// ReasonUnreachable is the reason of a leg that is lost only because its device does not answer (the leg's own
// evidence, a loss gauge or an alarm, is not known). Consumers use it to tell such a leg from one lost on its own evidence.
const ReasonUnreachable = "device is unreachable"

// chainLayout is the root/chain structure of a group.
type chainLayout struct {
	root     []int         // root[i]: position of the root of leg i
	depth    []int         // depth[i]: number of Parent steps from leg i to its root
	roots    []int         // positions of the roots, ascending
	members  map[int][]int // root -> positions of its chain, ascending (the root included)
	mainRoot int           // the root of the main chain (-1 for an empty group)
}

func isChild(l Leg) bool { return l.Role == RoleBackup }

func isProgramRole(r Role) bool { return r == RoleMain || r == RoleAlternate || r == RoleVirtual }

func layoutOf(g Group) chainLayout {
	n := len(g.Legs)
	lay := chainLayout{root: make([]int, n), depth: make([]int, n), members: map[int][]int{}, mainRoot: -1}
	if n == 0 {
		return lay
	}
	for i, l := range g.Legs {
		if !isChild(l) {
			lay.roots = append(lay.roots, i)
			if l.Role == RoleMain && lay.mainRoot < 0 {
				lay.mainRoot = i
			}
		}
	}
	if lay.mainRoot < 0 {
		for _, i := range lay.roots {
			if isProgramRole(g.Legs[i].Role) {
				lay.mainRoot = i
				break
			}
		}
	}
	if lay.mainRoot < 0 && len(lay.roots) > 0 {
		lay.mainRoot = lay.roots[0]
	}
	if lay.mainRoot < 0 { // only backups: the first leg is the root, whatever its role says
		lay.mainRoot = 0
		lay.roots = []int{0}
	}
	rootSet := map[int]bool{}
	for _, r := range lay.roots {
		rootSet[r] = true
	}
	for i := range g.Legs {
		if rootSet[i] {
			lay.root[i], lay.depth[i] = i, 0
			continue
		}
		p, d := i, 0
		ok := false
		for step := 0; step <= n; step++ {
			if rootSet[p] {
				ok = true
				break
			}
			par := g.Legs[p].Parent
			if par == nil || *par < 0 || *par >= n || *par == p {
				break
			}
			p = *par
			d++
		}
		if !ok {
			p, d = lay.mainRoot, 1
		}
		lay.root[i], lay.depth[i] = p, d
	}
	for i := range g.Legs {
		r := lay.root[i]
		lay.members[r] = append(lay.members[r], i)
	}
	return lay
}

// carryOf is the carrying leg of a chain: its deepest leg in active, else its root. Ties go to the highest position.
func (lay chainLayout) carryOf(root int, active map[int]bool) int {
	best := -1
	for _, i := range lay.members[root] {
		if !active[i] {
			continue
		}
		if best < 0 || lay.depth[i] >= lay.depth[best] {
			best = i
		}
	}
	if best < 0 {
		return root
	}
	return best
}

// activeInfo is ActiveLegs with what Evaluate also needs.
type activeInfo struct {
	act Active
	// p is the position of the program root (-1 for an empty group).
	p int
	// leg is the carrying leg of chain(p), -1 when it is not known (the gauge says "in backup" and several backups exist).
	leg int
	// legUnknown: chain(p) is in backup but the leg is not known.
	legUnknown bool
}

func resolveActive(g Group, f GroupFacts, lay chainLayout) activeInfo {
	n := len(g.Legs)
	if n == 0 {
		return activeInfo{act: Active{Pos: []int{}, Basis: "inferred"}, p: -1, leg: -1}
	}
	if g.Selection == SelectionMerge {
		pos := make([]int, n)
		for i := range pos {
			pos[i] = i
		}
		return activeInfo{act: Active{Pos: pos, Known: true, Basis: "merge"}, p: lay.mainRoot, leg: lay.mainRoot}
	}

	// REST statement.
	active := map[int]bool{}
	restFresh := !g.ObservedAt.IsZero() && f.Now.Sub(g.ObservedAt) <= RESTFreshFor
	var activePos []int
	if restFresh {
		activePos, _ = g.ActiveSet()
		for _, i := range activePos {
			active[i] = true
		}
	}
	// The program root: the root of the highest-position active leg whose root is a main, alternate or virtual leg.
	p, restP := lay.mainRoot, false
	best := -1
	for _, i := range activePos {
		if isProgramRole(g.Legs[lay.root[i]].Role) && i > best {
			best = i
		}
	}
	if best >= 0 {
		p, restP = lay.root[best], true
	}

	// Merged roots are always on air.
	var merged []int
	for _, r := range lay.roots {
		if g.Legs[r].Role == RoleMerged {
			merged = append(merged, lay.carryOf(r, active))
		}
	}
	finish := func(leg int, known bool, basis string, conflict bool) activeInfo {
		pos := append([]int{}, merged...)
		if leg >= 0 {
			pos = append(pos, leg)
		}
		sort.Ints(pos)
		return activeInfo{act: Active{Pos: pos, Known: known, Basis: basis, Conflict: conflict}, p: p, leg: leg, legUnknown: leg < 0}
	}

	backups := 0
	for _, i := range lay.members[p] {
		if i != p {
			backups++
		}
	}
	freshFor := f.InBackupFreshFor
	if freshFor <= 0 {
		freshFor = GaugeFreshFor
	}
	gaugeFresh := f.InBackup != nil && !f.InBackupAt.IsZero() && f.Now.Sub(f.InBackupAt) <= freshFor && backups > 0

	if restP {
		restCarry := lay.carryOf(p, active)
		restIn := restCarry != p
		if !gaugeFresh || *f.InBackup == restIn {
			return finish(restCarry, true, "rest", false)
		}
		// REST and the gauge disagree about whether chain(p) is in backup: the newer sample gives the boolean.
		if !f.InBackupAt.After(g.ObservedAt) {
			return finish(restCarry, true, "rest", true)
		}
		if !*f.InBackup {
			return finish(p, true, "gauge", true)
		}
		if backups == 1 {
			return finish(onlyBackup(lay, p), true, "gauge", true)
		}
		return finish(-1, false, "gauge", true)
	}

	// No usable REST statement: the main root carries unless the gauge says otherwise.
	if !gaugeFresh {
		return finish(p, false, "inferred", false)
	}
	if !*f.InBackup {
		return finish(p, true, "gauge", false)
	}
	if backups == 1 {
		return finish(onlyBackup(lay, p), true, "gauge", false)
	}
	return finish(-1, false, "gauge", false)
}

func onlyBackup(lay chainLayout, root int) int {
	for _, i := range lay.members[root] {
		if i != root {
			return i
		}
	}
	return root
}

// ActiveLegs says which positions of g carry the stream.
//
// Rules:
//  1. merge: all positions, Known, basis "merge".
//  2. Otherwise compute the REST active set S (g.ActiveSet()), freshness as before (RESTFreshFor), and the gauge boolean
//     InBackup with freshness InBackupFreshFor (default GaugeFreshFor).
//  3. The program root P is the root of the highest-position leg in S among roots of role main, alternate or virtual. If
//     both a root and one of its backups are marked Active, the deepest leg carries. If S is empty or stale: P = the
//     main root, Known=false, basis "inferred".
//  4. Merged roots are always on air.
//  5. The gauge decides only whether chain(P) is in backup, with the conflict rule of A.3 applied inside chain(P): the
//     boolean comes from the newer sample; REST names the leg; if the boolean is true and chain(P) has exactly one
//     backup, that backup; otherwise Known=false.
//  6. Active.Pos = the carrying leg of chain(P) plus the carrying leg of every merged chain. The carrying leg of a chain
//     is its deepest Active leg, else its root.
//
// When the gauge says "in backup" and the leg cannot be named (several backups), Pos holds only the merged carriers,
// Known is false and Basis is "gauge": that combination is "on backup, leg unknown". Basis "inferred" with Known
// false is "the main carries, nothing says otherwise".
func ActiveLegs(g Group, f GroupFacts) Active {
	return resolveActive(g, f, layoutOf(g)).act
}

// LegHealthOf is the health of the leg at pos.
//
// Rules:
//   - Virtual leg, or an alternate chain not on air: LegNA.
//   - lf.NodeInactive: LegNA ("device is an inactive HA node").
//   - Not reachable: lost.
//   - Any lf.Alarms: lost.
//   - lf.Loss == true: if the leg is not carrying, reachable, has no alarms, and either lf.ReceiveState=="Inactive" and
//     (g.Policy.Activation=="Auto" or lf.ReceiveMode=="Auto") or (g.Policy.StandbyMayBeIdle(lf.Protocol) and
//     lf.ReceiveState==""): health ok, idle=true, reason "standby idle (activation Auto)". The switch
//     IdleStandbyIsNormalWhenAuto governs both clauses. Otherwise lost.
//   - lf.Loss == false and no alarms: ok.
//   - No gauge, no alarms: unknown when FlagsAt is zero, else ok.
//   - lf.Feed (an external leg whose sender chain is known) is then applied on top, see applyFeed: chain ALARM is lost
//     ("feed chain: <node> <alarm>"), chain WARNING is degraded, chain UNKNOWN changes nothing but the reasons.
//
// This function only knows carrying: a leg of an alternate chain that is not carrying is taken as "not on air". Evaluate
// knows which chains are on air and uses the same rules through legHealth.
func LegHealthOf(g Group, pos int, lf LegFacts, carrying bool) (h LegHealth, idle bool, reasons []string) {
	if pos < 0 || pos >= len(g.Legs) {
		return LegUnknown, false, nil
	}
	onAir := true
	if g.Selection != SelectionMerge {
		lay := layoutOf(g)
		if g.Legs[lay.root[pos]].Role == RoleAlternate && !carrying {
			onAir = false
		}
	}
	return legHealth(g, pos, lf, carrying, onAir)
}

// legHealth is the health of a leg: its own input (ownLegHealth) with the chain that feeds it applied on top.
func legHealth(g Group, pos int, lf LegFacts, carrying, onAir bool) (LegHealth, bool, []string) {
	h, idle, why := ownLegHealth(g, pos, lf, carrying, onAir)
	return applyFeed(h, idle, why, carrying, lf)
}

// feedLines are the reason lines a feed chain adds to a leg: one per unhealthy node, each with FeedReasonPrefix.
func feedLines(f *LegFeed) []string {
	out := make([]string, 0, len(f.Reasons))
	for _, r := range f.Reasons {
		out = append(out, FeedReasonPrefix+r)
	}
	if len(out) == 0 {
		out = append(out, FeedReasonPrefix+"chain health is "+strings.ToUpper(f.Health))
	}
	return out
}

// applyFeed puts the chain that feeds an external leg on the health of the leg (the owner rule "backup chain health").
//
//   - No feed, or a leg that is not evaluated (n/a): nothing changes.
//   - Feed ALARM: the leg is lost, with the feed reasons ("feed chain: <node> <alarm>"); a leg that is lost on its own
//     input stays lost and gets the feed reasons added. Exception: a CARRYING leg whose own gauge says the signal is
//     there (Loss == false) is degraded, not lost: the stream arrives, and a loss that is real is raised by the service's
//     own alarms; a leg that carries must never become lost (both_lost is an ALARM) on the word of another device's chain.
//   - Feed WARNING: the leg is degraded (counts as not lost, never switches anything); lost stays lost.
//   - Feed UNKNOWN (a device of the chain does not answer): the health does not change, the reason says unknown.
func applyFeed(h LegHealth, idle bool, why []string, carrying bool, lf LegFacts) (LegHealth, bool, []string) {
	f := lf.Feed
	if f == nil || h == LegNA {
		return h, idle, why
	}
	lines := feedLines(f)
	join := func() []string { return append(append([]string(nil), why...), lines...) }
	switch strings.ToUpper(f.Health) {
	case FeedAlarm:
		switch {
		case h == LegLost:
			return h, idle, join()
		case carrying && lf.Loss != nil && !*lf.Loss:
			return LegDegraded, idle, join()
		}
		return LegLost, false, lines
	case FeedWarning:
		if h == LegLost {
			return h, idle, join()
		}
		return LegDegraded, idle, join()
	case FeedUnknown:
		return h, idle, join()
	}
	return h, idle, why
}

func ownLegHealth(g Group, pos int, lf LegFacts, carrying, onAir bool) (LegHealth, bool, []string) {
	if g.Legs[pos].Role == RoleVirtual {
		return LegNA, false, []string{"virtual alternate: it has no input"}
	}
	if !onAir {
		return LegNA, false, []string{"alternate not on air"}
	}
	if lf.NodeInactive {
		return LegNA, false, []string{"device is an inactive HA node"}
	}
	if !lf.Reachable {
		return LegLost, false, []string{ReasonUnreachable}
	}
	if len(lf.Alarms) > 0 {
		return LegLost, false, append([]string(nil), lf.Alarms...)
	}
	switch {
	case lf.Loss != nil && *lf.Loss:
		if !carrying && IdleStandbyIsNormalWhenAuto &&
			((strings.EqualFold(lf.ReceiveState, "Inactive") && (strings.EqualFold(g.Policy.Activation, "Auto") || strings.EqualFold(lf.ReceiveMode, "Auto"))) ||
				(g.Policy.StandbyMayBeIdle(lf.Protocol) && lf.ReceiveState == "")) {
			return LegOK, true, []string{"standby idle (activation Auto)"}
		}
		return LegLost, false, []string{"no signal on the leg (status gauge)"}
	case lf.Loss != nil:
		return LegOK, false, nil
	case lf.FlagsAt.IsZero():
		return LegUnknown, false, []string{"no status gauge for the leg"}
	}
	return LegOK, false, nil
}

// fallbackPos is FallbackPos (types.go calls it): the position of the fallback leg of a Mixed group, the backup leg of
// the main chain with the highest Index (ties: the highest position); -1 when the mode is not Mixed or the chain has
// fewer than two backups.
func fallbackPos(g Group) int {
	if !strings.EqualFold(g.Policy.Mode, "Mixed") {
		return -1
	}
	lay := layoutOf(g)
	if lay.mainRoot < 0 {
		return -1
	}
	best, count := -1, 0
	for _, i := range lay.members[lay.mainRoot] {
		if i == lay.mainRoot {
			continue
		}
		count++
		if best < 0 || g.Legs[i].Index >= g.Legs[best].Index {
			best = i
		}
	}
	if count < 2 {
		return -1
	}
	return best
}

// rank orders the states of a chain or a group: the worst has the highest rank.
func rank(s State) int {
	switch s {
	case StateBothLost:
		return 6
	case StateCarryingLost:
		return 5
	case StateRedundancyLost:
		return 4
	case StateOnBackup:
		return 3
	case StateSwitched:
		return 2
	case StateUnknown:
		return 1
	}
	return 0
}

// Evaluate is the state of the group.
//
// Rules:
//  1. Compute Active and the chain set E = chain(P) plus the merged chains. Chains of non-program alternates are not
//     evaluated (all legs LegNA).
//  2. For each chain in E with at least 2 legs run the select rules, with notLost = legs with health ok, degraded or
//     unknown: both_lost (every leg lost); carrying_lost (the carrying leg is lost and not both_lost); on_backup (the
//     carrying leg is not the chain root); redundancy_lost (notLost < 2 and at least one lost); else ok; unknown if
//     every leg is unknown.
//  3. A chain with a single leg is not a redundancy statement: it contributes ok and is never part of both_lost or
//     redundancy_exhausted. A loss on it is the service's own loss and is raised by the leg's own alarm.
//  4. Group state = the worst of the chain states by precedence both_lost > carrying_lost > redundancy_lost > on_backup >
//     switched > unknown > ok. switched applies when P is not the main root.
//  5. OnBackup = chain(P) carries a non-root leg (or Known=false in backup). Fallback = the carrying leg is FallbackPos.
//     Redundancy = any evaluated chain with at least 2 legs has notLost < 2.
//  6. Protected = OnBackup && (policy.OnBackupIsAbnormal(Fallback) || Redundancy). Switched is never protected.
//  7. Health: both_lost ALARM; carrying_lost and redundancy_lost WARNING; on_backup WARNING iff Protected, else OK with
//     Note; switched OK with Note "program switched to alternate #n; a deliberate switch"; unknown UNKNOWN.
//  8. Note texts (exact):
//     Floating: "Floating: running on backup #<i>; that is how this mode works."
//     NonRevertive: "NonRevertive: running on backup #<i>; it returns to the main only by a manual 'Revert to Main' (the
//     DCM itself marks this state with an exclamation mark)."
//     Mixed regular: "Mixed: running on regular backup #<i>."
//     Mode not reported: "Redundancy mode not reported by the device: running on backup #<i>."
//     carrying_lost: "The carrying leg is lost; the device switches unless it is configured not to switch to a lost
//     backup."
//  9. Backup chain health (owner rule 2026-11-11): the health of a leg that has a Feed (LegFacts.Feed, the chain behind
//     the sender of an external leg) is its own health with applyFeed on top (chain ALARM lost, WARNING degraded). A
//     non-carrying backup leg that is lost or degraded sets GroupState.BackupIssue ("lost", else "degraded") unless the
//     group is carrying_lost or both_lost, and makes Health at least WARNING (never ALARM from this alone); the state
//     kind is unchanged (redundancy_lost by rule 2 still applies). The note says which backup: "Backup #<index> lost:
//     <reason>" or "... degraded: <reason>" (not added to redundancy_lost, which says it already). A degraded carrying
//     leg adds the note "The carrying leg #<index> is degraded: <reason>" and nothing else.
//
// An input_url group is not evaluated (Level.Evaluated): Evaluate returns a state with no State, no legs and no health,
// and callers do not put it on a path or raise alarms from it.
//
// Merge groups (input_merge, out_merge) have no chains: every leg carries, both_lost when every leg is lost,
// redundancy_lost when one is lost or f.MergeLost says at least one stream is not received (alarm 795, 1026, 1028). A
// degraded merge leg (feed chain WARNING) counts as not lost; the note "A merge leg is degraded: <reason>" says so, and
// BackupIssue is not set.
//
// Where the rules say "OnBackup = chain(P) ...", every evaluated chain with at least 2 legs counts (a merged chain whose
// backup carries is on backup too); for a group without merged chains this is the same thing. Legs that are LegNA are
// neither lost nor healthy: a chain made only of them says nothing (ok, no Redundancy flag).
func Evaluate(f GroupFacts) GroupState {
	g := f.Group
	n := len(g.Legs)
	st := GroupState{GroupID: g.ID, Active: []int{}, Legs: make([]LegState, 0, n)}
	if !g.Level.Evaluated() {
		st.Legs = []LegState{}
		return st
	}
	if n == 0 {
		st.State, st.Health, st.Basis = StateUnknown, "UNKNOWN", "inferred"
		return st
	}
	lay := layoutOf(g)
	ai := resolveActive(g, f, lay)
	st.Active, st.ActiveKnown, st.Basis, st.Conflict, st.Program = ai.act.Pos, ai.act.Known, ai.act.Basis, ai.act.Conflict, ai.p

	carrying := map[int]bool{}
	for _, p := range ai.act.Pos {
		carrying[p] = true
	}
	legFacts := func(i int) (LegFacts, bool) {
		if i < len(f.Legs) {
			return f.Legs[i], true
		}
		return LegFacts{}, false
	}
	mkLeg := func(i int, h LegHealth, idle bool, why []string, carry bool) LegState {
		l := g.Legs[i]
		ls := LegState{Pos: i, EntityID: l.EntityID, Sub: l.Sub, Role: l.Role, Health: h, Carrying: carry, Idle: idle, Reasons: why, Chain: lay.root[i]}
		if lf, ok := legFacts(i); ok {
			ls.Feed = lf.Feed
		}
		return ls
	}

	if g.Selection == SelectionMerge {
		return evaluateMerge(f, lay, st, legFacts, mkLeg)
	}

	// The chains that are evaluated: chain(P) and the merged chains.
	eval := map[int]bool{}
	if ai.p >= 0 {
		eval[ai.p] = true
	}
	for _, r := range lay.roots {
		if g.Legs[r].Role == RoleMerged {
			eval[r] = true
		}
	}
	health := make([]LegHealth, n)
	for i := 0; i < n; i++ {
		root := lay.root[i]
		var h LegHealth
		var idle bool
		var why []string
		if !eval[root] {
			h, why = LegNA, []string{"alternate not on air"}
			if g.Legs[i].Role == RoleVirtual {
				why = []string{"virtual alternate: it has no input"}
			}
		} else if lf, ok := legFacts(i); ok {
			h, idle, why = legHealth(g, i, lf, carrying[i], true)
		} else {
			h, why = LegUnknown, []string{"no facts for the leg"}
		}
		health[i] = h
		carry := carrying[i]
		standby := false
		if lf, ok := legFacts(i); ok && lf.NodeInactive {
			carry = false // an inactive HA node carries nothing, whatever the inference says
			standby = true
		}
		ls := mkLeg(i, h, idle, why, carry)
		if standby {
			// what the standby device's own selector uses, when the device said it (never an inference)
			ls.NodeStandby, ls.Selected = true, carrying[i] && ai.act.Known
		}
		st.Legs = append(st.Legs, ls)
	}

	groupState := StateOK
	onBackup, redundancy := false, false
	carryP := -1
	noteCarry, noteUnknown := -1, false
	for _, root := range lay.roots {
		if !eval[root] {
			continue
		}
		members := lay.members[root]
		carry := ai.leg
		if root != ai.p {
			carry = -1
			for _, i := range members {
				if carrying[i] {
					carry = i
				}
			}
			if carry < 0 {
				carry = root
			}
		}
		if root == ai.p {
			carryP = carry
		}
		state := StateOK
		if len(members) >= 2 {
			lost, notLost, na, unknown := 0, 0, 0, 0
			for _, i := range members {
				switch health[i] {
				case LegLost:
					lost++
				case LegNA:
					na++
				case LegUnknown:
					unknown++
					notLost++
				default:
					notLost++
				}
			}
			liveLegs := len(members) - na
			bothLost := lost == len(members)
			carryLost := carry >= 0 && health[carry] == LegLost
			inBackup := (carry >= 0 && carry != root) || (root == ai.p && ai.legUnknown)
			switch {
			case bothLost:
				state = StateBothLost
			case carryLost:
				state = StateCarryingLost
			case notLost < 2 && lost >= 1:
				state = StateRedundancyLost
			case inBackup:
				state = StateOnBackup
			case liveLegs > 0 && unknown == liveLegs:
				state = StateUnknown
			}
			if inBackup {
				if !onBackup {
					noteCarry, noteUnknown = carry, carry < 0
				}
				onBackup = true
			}
			if liveLegs > 0 && notLost < 2 {
				redundancy = true
			}
		}
		if rank(state) > rank(groupState) {
			groupState = state
		}
	}
	st.Switched = ai.p >= 0 && ai.p != lay.mainRoot
	if st.Switched && rank(StateSwitched) > rank(groupState) {
		groupState = StateSwitched
	}
	st.State = groupState
	st.OnBackup, st.Redundancy = onBackup, redundancy
	st.Fallback = carryP >= 0 && carryP == fallbackPos(g)
	st.Protected = st.OnBackup && (g.Policy.OnBackupIsAbnormal(st.Fallback) || st.Redundancy)

	// The owner rule "backup chain health": a standby backup leg that is lost (no signal, or its feed chain in ALARM) or
	// degraded (its feed chain in WARNING) makes the group WARNING, whatever the state kind says. Not when the group is
	// already carrying_lost or both_lost: those say more.
	issue, issueLeg := "", -1
	if st.State != StateBothLost && st.State != StateCarryingLost {
		for i, ls := range st.Legs {
			if g.Legs[i].Role != RoleBackup || !eval[lay.root[i]] || ls.Carrying {
				continue
			}
			switch {
			case ls.Health == LegLost && issue != BackupIssueLost:
				issue, issueLeg = BackupIssueLost, i
			case ls.Health == LegDegraded && issue == "":
				issue, issueLeg = BackupIssueDegraded, i
			}
		}
	}

	switch st.State {
	case StateBothLost:
		st.Health = "ALARM"
	case StateCarryingLost:
		st.Health = "WARNING"
		st.Note = "The carrying leg is lost; the device switches unless it is configured not to switch to a lost backup."
	case StateRedundancyLost:
		st.Health = "WARNING"
	case StateOnBackup:
		if st.Protected {
			st.Health = "WARNING"
		} else {
			st.Health = "OK"
			st.Note = backupNote(g, noteCarry, noteUnknown)
		}
	case StateSwitched:
		st.Health = "OK"
		st.Note = fmt.Sprintf("program switched to alternate #%d; a deliberate switch", g.Legs[ai.p].Index)
	case StateUnknown:
		st.Health = "UNKNOWN"
	default:
		st.Health = "OK"
	}
	if issue != "" {
		st.BackupIssue = issue
		if st.Health == "OK" || st.Health == "UNKNOWN" {
			st.Health = "WARNING"
		}
		// redundancy_lost already says why a lost standby matters; the other cases say it in a note.
		if issue == BackupIssueDegraded || st.State != StateRedundancyLost {
			st.Note = joinNotes(st.Note, issueNote(g, issueLeg, issue, st.Legs[issueLeg].Reasons))
		}
	}
	// A degraded carrying leg is a note only: the service's own alarms say the rest.
	for i, ls := range st.Legs {
		if ls.Carrying && ls.Health == LegDegraded && eval[lay.root[i]] {
			st.Note = joinNotes(st.Note, fmt.Sprintf("The carrying leg #%d is degraded: %s", g.Legs[i].Index, firstReason(ls.Reasons)))
			break
		}
	}
	return st
}

// issueNote is the note of a BackupIssue: "Backup #2 lost: feed chain: ..." or "Backup #2 degraded: ...".
func issueNote(g Group, pos int, issue string, reasons []string) string {
	word := "lost"
	if issue == BackupIssueDegraded {
		word = "degraded"
	}
	return fmt.Sprintf("Backup #%d %s: %s", g.Legs[pos].Index, word, firstReason(reasons))
}

func firstReason(reasons []string) string {
	if len(reasons) == 0 {
		return "no reason given"
	}
	return reasons[0]
}

func joinNotes(a, b string) string {
	if a == "" {
		return b
	}
	return a + " " + b
}

// backupNote is the INFO note of a group that runs on a backup and is in order by its configured mode.
func backupNote(g Group, carry int, unknownLeg bool) string {
	which := "(leg unknown)"
	if !unknownLeg && carry >= 0 {
		which = fmt.Sprintf("#%d", g.Legs[carry].Index)
	}
	switch strings.ToLower(g.Policy.Mode) {
	case "floating":
		return fmt.Sprintf("Floating: running on backup %s; that is how this mode works.", which)
	case "nonrevertive":
		return fmt.Sprintf("NonRevertive: running on backup %s; it returns to the main only by a manual 'Revert to Main' (the DCM itself marks this state with an exclamation mark).", which)
	case "mixed":
		return fmt.Sprintf("Mixed: running on regular backup %s.", which)
	case "":
		return fmt.Sprintf("Redundancy mode not reported by the device: running on backup %s.", which)
	}
	return fmt.Sprintf("Redundancy mode %q is not known to the monitor: running on backup %s.", g.Policy.Mode, which)
}

func evaluateMerge(f GroupFacts, lay chainLayout, st GroupState, legFacts func(int) (LegFacts, bool),
	mkLeg func(int, LegHealth, bool, []string, bool) LegState) GroupState {
	g := f.Group
	n := len(g.Legs)
	lost, notLost, unknown := 0, 0, 0
	for i := 0; i < n; i++ {
		var h LegHealth
		var idle bool
		var why []string
		if lf, ok := legFacts(i); ok {
			h, idle, why = legHealth(g, i, lf, true, true)
		} else {
			h, why = LegUnknown, []string{"no facts for the leg"}
		}
		switch h {
		case LegLost:
			lost++
		case LegUnknown:
			unknown++
			notLost++
		case LegNA:
		default:
			notLost++
		}
		st.Legs = append(st.Legs, mkLeg(i, h, idle, why, true))
	}
	degraded := -1
	for i := range st.Legs {
		if st.Legs[i].Health == LegDegraded {
			degraded = i
			break
		}
	}
	switch {
	case lost == n && n > 0:
		st.State, st.Health = StateBothLost, "ALARM"
	case f.MergeLost || (lost >= 1 && notLost < 2):
		st.State, st.Health, st.Redundancy = StateRedundancyLost, "WARNING", true
		if f.MergeLost {
			st.Note = "at least one stream not received (alarm 795)"
		}
	case unknown > 0 && unknown == n:
		st.State, st.Health = StateUnknown, "UNKNOWN"
	default:
		st.State, st.Health = StateOK, "OK"
	}
	// A degraded merge leg counts as not lost (the merge rules above are unchanged); the group says so in a note.
	if degraded >= 0 && st.State != StateBothLost {
		st.Note = joinNotes(st.Note, fmt.Sprintf("A merge leg is degraded: %s", firstReason(st.Legs[degraded].Reasons)))
	}
	return st
}

// LegImpact is the impact of an alarm on the endpoint of leg pos.
//
// Rules:
//  1. ImpactNone if the leg is LegNA and not carrying (idle alternate, virtual, inactive node).
//  2. ImpactService if the leg carries.
//  3. ImpactService if the leg is in a merged chain and has no other healthy leg in the chain.
//  4. Select: ImpactService if no other leg of its chain is ok, else ImpactRedundancy. Merge selection: the same test
//     over all legs.
//  5. A leg not found: ImpactService.
//
// In a merge-selection group every leg carries, so rule 2 does not apply there (it would make the merge sentence of rule
// 4 unreachable): the test of rule 4 over all legs decides.
func LegImpact(g Group, st GroupState, pos int) Impact {
	me, ok := st.Leg(pos)
	if !ok {
		return ImpactService
	}
	if me.Health == LegNA && !me.Carrying {
		return ImpactNone
	}
	merge := g.Selection == SelectionMerge
	if me.Carrying && !merge {
		return ImpactService
	}
	for _, l := range st.Legs {
		if l.Pos == pos || l.Health != LegOK {
			continue
		}
		if merge || l.Chain == me.Chain {
			return ImpactRedundancy
		}
	}
	return ImpactService
}

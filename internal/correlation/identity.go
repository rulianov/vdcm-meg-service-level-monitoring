package correlation

import (
	"sort"
	"time"

	"vdcm-monitor/internal/service"
)

// ExistingService is an active row of table service with its members.
type ExistingService struct {
	ID         string
	Anchor     string
	Name       string
	NameSource string // "derived" or "operator"
	ChannelID  string
	Functions  []string
	CreatedAt  time.Time
	// Members maps entity ID to role.
	Members map[string]string
	// ReceiversOmitted is service.receivers_omitted.
	ReceiversOmitted int
	// IdentitySet is true when the engine has stored the identity of the service (service.identity_basis is not NULL); IdentityBasis,
	// IdentityConfidence and IdentityReason are what it stored (ServiceIdentity, docs/DESIGN_PROGRAMME_LEVEL.md section 8, P5).
	IdentitySet        bool
	IdentityBasis      string
	IdentityConfidence float32
	IdentityReason     string
}

// Update is an existing service that stays, with what it becomes.
type Update struct {
	Existing ExistingService
	Want     XService
}

// Retirement ends an existing service; ForwardTo is the service that took
// its place ("" when none did).
type Retirement struct {
	ID        string
	ForwardTo string
}

// PlanEvent is a correlation_change event on a service. Services are named by
// ID, or "new:<anchor>" for one that is created in the same run.
type PlanEvent struct {
	ServiceID string
	Change    string // "merged", "split", "created"
	Other     string
	Detail    map[string]any
}

// ServicePlan is the difference between the computed services and the stored
// ones.
type ServicePlan struct {
	Keep   []Update
	Create []XService
	Retire []Retirement
	Events []PlanEvent
}

// isDeliveryRole reports whether a member role is a delivery member of a service: an output service, a decode
// output, or the output transport stream of a loop-through service.
func isDeliveryRole(role string) bool {
	switch role {
	case service.RoleOutput, service.RoleDecodeOut, service.RoleOutputTS:
		return true
	}
	return false
}

// legacyAnchorsOf lists, in the order of want, the legacy anchor of each computed service ("" when it has none).
// WP8 contract: XService.LegacyAnchor, set by the caller (WP3b), is the old formula and Reconcile matches either
// anchor. The field lives in services.go, which WP8 does not own; until it is there this returns nil and only
// Anchor is matched.
func legacyAnchorsOf(want []XService) []string {
	out := make([]string, len(want))
	for i := range want {
		out[i] = want[i].LegacyAnchor
	}
	return out
}

// Reconcile matches the computed services to the stored ones so that a
// service keeps its ID, and with it its history, when its members change
// (docs/ARCHITECTURE.md §7.5). This is the original logic and the behaviour of every model but groups
// (ReconcileModel).
//
// Every stored service votes for the computed service that holds most of its
// members. A computed service with votes keeps the oldest voter; the other
// voters were merged into it and are retired with a forward reference. A
// computed service without votes is a new service, except that a stored
// service nobody voted for and with the same anchor is taken over. A stored
// service whose members are gone is retired.
func Reconcile(want []XService, have []ExistingService) ServicePlan {
	var plan ServicePlan
	// Inverted index: entity -> stored services.
	owners := map[string][]int{}
	for j, h := range have {
		for id := range h.Members {
			owners[id] = append(owners[id], j)
		}
	}
	// overlap[i][j]
	overlap := make([]map[int]int, len(want))
	for i, w := range want {
		overlap[i] = map[int]int{}
		for id := range w.Members {
			for _, j := range owners[id] {
				overlap[i][j]++
			}
		}
	}
	// Each stored service votes for its best computed service. Only the computed services that hold one of its
	// members can get a vote, so those are listed once (in ascending order, as the scan over all of them visited
	// them) instead of looking every stored service up in every computed one, which is quadratic in the number of
	// services.
	holders := make([][]int, len(have))
	for i := range want {
		for j := range overlap[i] {
			holders[j] = append(holders[j], i)
		}
	}
	votes := make([][]int, len(want))
	voted := make([]int, len(have))
	for j := range have {
		best, bestN := -1, 0
		for _, i := range holders[j] {
			n := overlap[i][j]
			better := n > bestN
			if n == bestN && best >= 0 {
				// Tie: the anchor decides, then the anchor order.
				ba, ca := want[best].Anchor == have[j].Anchor, want[i].Anchor == have[j].Anchor
				better = (ca && !ba) || (ca == ba && want[i].Anchor < want[best].Anchor)
			}
			if better {
				best, bestN = i, n
			}
		}
		voted[j] = best
		if best >= 0 {
			votes[best] = append(votes[best], j)
		}
	}
	assigned := make([]int, len(want))
	taken := make([]bool, len(have))
	for i := range want {
		assigned[i] = -1
		if len(votes[i]) == 0 {
			continue
		}
		sort.Slice(votes[i], func(a, b int) bool {
			x, y := have[votes[i][a]], have[votes[i][b]]
			if !x.CreatedAt.Equal(y.CreatedAt) {
				return x.CreatedAt.Before(y.CreatedAt)
			}
			return x.ID < y.ID
		})
		assigned[i] = votes[i][0]
		taken[votes[i][0]] = true
	}
	// A computed service nobody voted for takes over an unclaimed stored
	// service with the same anchor.
	for i := range want {
		if assigned[i] >= 0 {
			continue
		}
		for j := range have {
			if !taken[j] && voted[j] < 0 && have[j].Anchor == want[i].Anchor {
				assigned[i], taken[j] = j, true
				break
			}
		}
	}
	forward := make([]string, len(have)) // retired service -> service that took over
	for i := range want {
		if assigned[i] < 0 {
			continue
		}
		keeper := have[assigned[i]]
		for _, j := range votes[i] {
			if j == assigned[i] {
				continue
			}
			forward[j] = keeper.ID
			plan.Events = append(plan.Events,
				PlanEvent{ServiceID: keeper.ID, Change: "merged", Other: have[j].ID, Detail: map[string]any{"absorbed": have[j].ID, "name": have[j].Name}},
				PlanEvent{ServiceID: have[j].ID, Change: "merged", Other: keeper.ID, Detail: map[string]any{"into": keeper.ID, "name": keeper.Name}})
		}
	}
	for i, w := range want {
		if assigned[i] >= 0 {
			plan.Keep = append(plan.Keep, Update{Existing: have[assigned[i]], Want: w})
			continue
		}
		plan.Create = append(plan.Create, w)
		// A computed service that holds members of stored services that went
		// elsewhere is the split-off part of them.
		var from []int
		for j := range overlap[i] {
			from = append(from, j)
		}
		sort.Ints(from)
		for _, j := range from {
			if taken[j] {
				plan.Events = append(plan.Events,
					PlanEvent{ServiceID: have[j].ID, Change: "split", Other: "new:" + w.Anchor, Detail: map[string]any{"into": w.Anchor}},
					PlanEvent{ServiceID: "new:" + w.Anchor, Change: "split", Other: have[j].ID, Detail: map[string]any{"from": have[j].ID, "name": have[j].Name}})
			}
		}
	}
	for j, h := range have {
		if !taken[j] {
			plan.Retire = append(plan.Retire, Retirement{ID: h.ID, ForwardTo: forward[j]})
		}
	}
	return plan
}

// ReconcileModel is Reconcile under the redundancy model. Only "groups" selects the rules below; "", "legacy",
// "shadow" and anything unknown run Reconcile, the original logic, unchanged.
//
// Groups model: every stored service votes for one computed service. A stored service that has delivery members (roles output,
// decode_output, output_ts) votes for the computed service that holds most of them; a tie goes to the one with the
// same name as the stored service, then to the one with the same anchor (either anchor of the computed service),
// then to the lower anchor. Delivery is what a service is for, so a wide computed service cannot swallow a narrow
// stored one by holding more of its non-delivery members. A stored service without any delivery member votes by the
// overlap of members (the largest overlap, a tie going to the anchor), as before; so does any stored service when
// no role says what delivers, which keeps the old behaviour when there is no delivery information.
//
// A computed service with votes keeps the oldest voter; the other voters were merged into it and are retired with
// a forward reference, except that a voter with delivery members is not forwarded into a keeper with delivery
// members of another name (two programmes): it is retired without forward. A computed service without votes is a
// new service, except that a stored service nobody voted for and with the same anchor is taken over. A stored
// service whose members are gone is retired.
func ReconcileModel(model string, want []XService, have []ExistingService) ServicePlan {
	return ReconcileModelWith(model, want, have, nil)
}

// ReconcileModelWith is ReconcileModel that knows the entity sets the operator has put in one programme (operatorJoins): a merge across such a
// set is the same programme for the veto, so the absorbed service is forwarded. With nil it is ReconcileModel.
func ReconcileModelWith(model string, want []XService, have []ExistingService, joins [][]string) ServicePlan {
	if model == anchorModelGroups {
		return reconcileWith(want, legacyAnchorsOf(want), have, joins)
	}
	return Reconcile(want, have)
}

// operatorJoins lists the entity sets of the operator's overrides that mean "one programme": one_programme and same_service, and the
// programme overrides that were just removed (the services that merge back or split because of the removal follow the operator, not the
// automatic rule). Overrides that keep services apart (different_programme, never_merge) are not in it.
func operatorJoins(overrides []Override) [][]string {
	var out [][]string
	for _, o := range overrides {
		for _, k := range service.JoinKinds() {
			if o.Type == k && len(o.EntityIDs) > 1 {
				out = append(out, o.EntityIDs)
				break
			}
		}
	}
	return out
}

// joinedByOperator says whether the voter and the keeper each hold an entity of one operator set.
func joinedByOperator(voter, keeper ExistingService, joins [][]string) bool {
	holds := func(s ExistingService, set []string) bool {
		for _, id := range set {
			if _, ok := s.Members[id]; ok {
				return true
			}
		}
		return false
	}
	for _, set := range joins {
		if holds(voter, set) && holds(keeper, set) {
			return true
		}
	}
	return false
}

// keeperName is the name the keeper of a merge carries once the run is applied: a derived name is the computed one
// (apply refreshes it at every run), any other is the stored one. The veto of reconcile compares with it, not
// with a derived name that is about to change: the service the lab kept under the name of its backup (Jackpot) would
// otherwise veto the forward of the FIESTA rows merged into it a moment before the name went back to FIESTA.
func keeperName(keeper ExistingService, want XService) string {
	if keeper.NameSource == "derived" {
		return want.Name
	}
	return keeper.Name
}

// sameForwardProgramme says whether a voter that is merged into the keeper is the same programme, which decides the veto of reconcile: the
// names are equal (folded: the name twin compares folded names, so "TSX" and "tsx" are one programme), or the merge comes from a name
// twin (want.NameTwins > 0: the two devices of a pair, joined by name and input) and one of the two names is an operator's, which no
// derived name could equal.
func sameForwardProgramme(voter, keeper ExistingService, want XService) bool {
	if service.FoldName(withoutSource(voter.Name)) == service.FoldName(withoutSource(keeperName(keeper, want))) {
		return true
	}
	return want.NameTwins > 0 && (voter.NameSource == "operator" || keeper.NameSource == "operator")
}

// withoutSource drops the " @ <source>" of a fallback name (service.GeneratedBase): two services that both say "Program 5" are the same
// programme whichever file or group they read ("Program 5 @ fileA", "Program 5 @ fileB"), so the veto must not tell them apart, and a
// forwardable merge must not become a vetoed one because the names carry their source.
func withoutSource(n string) string {
	b, _ := service.GeneratedBase(n)
	return b
}

// reconcile is the groups-model Reconcile with the legacy anchors of the computed services given (nil, or one per
// computed service).
func reconcile(want []XService, legacy []string, have []ExistingService) ServicePlan {
	return reconcileWith(want, legacy, have, nil)
}

// reconcileWith is reconcile with the operator's join sets (nil: none).
func reconcileWith(want []XService, legacy []string, have []ExistingService, joins [][]string) ServicePlan {
	var plan ServicePlan
	legacyOf := func(i int) string {
		if i < len(legacy) {
			return legacy[i]
		}
		return ""
	}
	// anchored: the computed service has the stored service's anchor, new or legacy formula.
	anchored := func(i, j int) bool {
		return want[i].Anchor == have[j].Anchor || (legacyOf(i) != "" && legacyOf(i) == have[j].Anchor)
	}
	// Inverted index: entity -> stored services.
	owners := map[string][]int{}
	for j, h := range have {
		for id := range h.Members {
			owners[id] = append(owners[id], j)
		}
	}
	// overlap[i][j] counts the members of stored service j that computed service i holds; delivered[i][j] counts
	// those that are delivery members of the stored service. nDelivery[j] is the number of delivery members of j.
	overlap := make([]map[int]int, len(want))
	delivered := make([]map[int]int, len(want))
	for i, w := range want {
		overlap[i] = map[int]int{}
		delivered[i] = map[int]int{}
		for id := range w.Members {
			for _, j := range owners[id] {
				overlap[i][j]++
				if isDeliveryRole(have[j].Members[id]) {
					delivered[i][j]++
				}
			}
		}
	}
	nDelivery := make([]int, len(have))
	for j, h := range have {
		for _, role := range h.Members {
			if isDeliveryRole(role) {
				nDelivery[j]++
			}
		}
	}
	// Each stored service votes for its best computed service. Only the computed services that hold one of its
	// members can get a vote, so those are listed once (in ascending order, as the scan over all of them visited
	// them) instead of looking every stored service up in every computed one, which is quadratic in the number of
	// services.
	holders := make([][]int, len(have))
	for i := range want {
		for j := range overlap[i] {
			holders[j] = append(holders[j], i)
		}
	}
	votes := make([][]int, len(want))
	voted := make([]int, len(have))
	for j := range have {
		best, bestN := -1, 0
		if nDelivery[j] > 0 {
			// Delivery votes: most delivery members, then the same name, then the same anchor, then the lower anchor.
			for _, i := range holders[j] {
				n := delivered[i][j]
				if n == 0 {
					continue
				}
				better := n > bestN
				if n == bestN && best >= 0 {
					bn, cn := want[best].Name == have[j].Name, want[i].Name == have[j].Name
					ba, ca := anchored(best, j), anchored(i, j)
					switch {
					case cn != bn:
						better = cn
					case ca != ba:
						better = ca
					default:
						better = want[i].Anchor < want[best].Anchor
					}
				}
				if better {
					best, bestN = i, n
				}
			}
		} else {
			for _, i := range holders[j] {
				n := overlap[i][j]
				better := n > bestN
				if n == bestN && best >= 0 {
					// Tie: the anchor decides, then the anchor order.
					ba, ca := anchored(best, j), anchored(i, j)
					better = (ca && !ba) || (ca == ba && want[i].Anchor < want[best].Anchor)
				}
				if better {
					best, bestN = i, n
				}
			}
		}
		voted[j] = best
		if best >= 0 {
			votes[best] = append(votes[best], j)
		}
	}
	assigned := make([]int, len(want))
	taken := make([]bool, len(have))
	for i := range want {
		assigned[i] = -1
		if len(votes[i]) == 0 {
			continue
		}
		sort.Slice(votes[i], func(a, b int) bool {
			x, y := have[votes[i][a]], have[votes[i][b]]
			if !x.CreatedAt.Equal(y.CreatedAt) {
				return x.CreatedAt.Before(y.CreatedAt)
			}
			return x.ID < y.ID
		})
		assigned[i] = votes[i][0]
		taken[votes[i][0]] = true
	}
	// A computed service nobody voted for takes over an unclaimed stored
	// service with the same anchor.
	for i := range want {
		if assigned[i] >= 0 {
			continue
		}
		for j := range have {
			if !taken[j] && voted[j] < 0 && anchored(i, j) {
				assigned[i], taken[j] = j, true
				break
			}
		}
	}
	forward := make([]string, len(have)) // retired service -> service that took over
	for i := range want {
		if assigned[i] < 0 {
			continue
		}
		keeper := have[assigned[i]]
		for _, j := range votes[i] {
			if j == assigned[i] {
				continue
			}
			if nDelivery[j] > 0 && nDelivery[assigned[i]] > 0 && !sameForwardProgramme(have[j], keeper, want[i]) && !joinedByOperator(have[j], keeper, joins) {
				// Veto: each holds delivery members and they are not the same programme. The service is retired
				// without a forward; it must not be merged into the keeper.
				continue
			}
			forward[j] = keeper.ID
			plan.Events = append(plan.Events,
				PlanEvent{ServiceID: keeper.ID, Change: "merged", Other: have[j].ID, Detail: map[string]any{"absorbed": have[j].ID, "name": have[j].Name}},
				PlanEvent{ServiceID: have[j].ID, Change: "merged", Other: keeper.ID, Detail: map[string]any{"into": keeper.ID, "name": keeper.Name}})
		}
	}
	for i, w := range want {
		if assigned[i] >= 0 {
			plan.Keep = append(plan.Keep, Update{Existing: have[assigned[i]], Want: w})
			continue
		}
		plan.Create = append(plan.Create, w)
		// A computed service that holds members of stored services that went
		// elsewhere is the split-off part of them.
		var from []int
		for j := range overlap[i] {
			from = append(from, j)
		}
		sort.Ints(from)
		for _, j := range from {
			if taken[j] {
				plan.Events = append(plan.Events,
					PlanEvent{ServiceID: have[j].ID, Change: "split", Other: "new:" + w.Anchor, Detail: map[string]any{"into": w.Anchor}},
					PlanEvent{ServiceID: "new:" + w.Anchor, Change: "split", Other: have[j].ID, Detail: map[string]any{"from": have[j].ID, "name": have[j].Name}})
			}
		}
	}
	for j, h := range have {
		if !taken[j] {
			plan.Retire = append(plan.Retire, Retirement{ID: h.ID, ForwardTo: forward[j]})
		}
	}
	return plan
}

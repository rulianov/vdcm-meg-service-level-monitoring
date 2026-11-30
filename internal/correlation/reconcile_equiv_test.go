package correlation

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"time"
)

// reconcileRef is Reconcile as it was before the votes looked only at the computed services that hold a member of
// the stored one: every stored service against every computed one. The test below checks that both plan the same.
func reconcileRef(want []XService, have []ExistingService) ServicePlan {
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
	// Each stored service votes for its best computed service.
	votes := make([][]int, len(want))
	voted := make([]int, len(have))
	for j := range have {
		best, bestN := -1, 0
		for i := range want {
			n := overlap[i][j]
			if n == 0 {
				continue
			}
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

func TestReconcileSameAsFullScan(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	changed := 0
	for seed := int64(1); seed <= 60; seed++ {
		r := rand.New(rand.NewSource(seed))
		nEnt := 40 + r.Intn(120)
		// The stored services partition a random part of the entities; the computed ones re-draw the partition, so
		// that services merge, split, appear and vanish.
		draw := func(n int, prefix string) []map[string]string {
			perm := r.Perm(nEnt)
			var out []map[string]string
			for len(perm) > 0 && len(out) < n {
				k := 1 + r.Intn(6)
				if k > len(perm) {
					k = len(perm)
				}
				m := map[string]string{}
				for _, e := range perm[:k] {
					m[fmt.Sprintf("e%03d", e)] = "member"
				}
				perm = perm[k:]
				out = append(out, m)
			}
			return out
		}
		var have []ExistingService
		for i, m := range draw(10+r.Intn(30), "h") {
			have = append(have, ExistingService{ID: fmt.Sprintf("s%03d", i), Anchor: fmt.Sprintf("a%02d", r.Intn(25)), Name: fmt.Sprintf("old %d", i),
				CreatedAt: t0.Add(time.Duration(r.Intn(5)) * time.Hour), Members: m})
		}
		var want []XService
		for i, m := range draw(10+r.Intn(30), "w") {
			want = append(want, XService{Anchor: fmt.Sprintf("a%02d", r.Intn(25)), Name: fmt.Sprintf("new %d", i), Members: m})
		}
		sort.Slice(want, func(i, j int) bool { return want[i].Anchor < want[j].Anchor })
		got, ref := Reconcile(want, have), reconcileRef(want, have)
		if !reflect.DeepEqual(got, ref) {
			t.Fatalf("seed %d: plans differ\n got %+v\nwant %+v", seed, got, ref)
		}
		if len(got.Create)+len(got.Retire)+len(got.Events) > 0 {
			changed++
		}
	}
	if changed < 30 {
		t.Fatalf("only %d of 60 scenarios merged, split, created or retired anything: the test checks too little", changed)
	}
}

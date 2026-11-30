package correlation

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"time"

	"vdcm-monitor/internal/service"
)

// mem builds a member map: n members of role "input" with the given prefix, plus the delivery members given.
func mem(prefix string, n int, delivery map[string]string) map[string]string {
	m := map[string]string{}
	for i := 0; i < n; i++ {
		m[fmt.Sprintf("%s%02d", prefix, i)] = service.RoleInput
	}
	for id, r := range delivery {
		m[id] = r
	}
	return m
}

func union(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func wantSvc(anchor, name string, members map[string]string) XService {
	return XService{Anchor: anchor, Name: name, Members: members, Segments: []string{anchor}}
}

func haveSvc(id, anchor, name string, age int, members map[string]string) ExistingService {
	return ExistingService{ID: id, Anchor: anchor, Name: name, NameSource: "derived", CreatedAt: time.Date(2026, 1, 1+age, 0, 0, 0, 0, time.UTC), Members: members}
}

func createdAnchors(p ServicePlan) []string {
	var out []string
	for _, c := range p.Create {
		out = append(out, c.Anchor)
	}
	sort.Strings(out)
	return out
}

func mergedEvents(p ServicePlan) int {
	n := 0
	for _, e := range p.Events {
		if e.Change == "merged" {
			n++
		}
	}
	return n
}

// labShape is the lab service 4a56567f: one stored service of 31 members that holds the delivery members of
// three programmes, and the three services the groups model computes for it. Jackpot is the widest computed one,
// so the old voting by overlap gave the stored service to it (and The Gold Plaza was recreated, history lost).
func labShape() ([]XService, ExistingService) {
	dTGP := map[string]string{"out-tgp": service.RoleOutput}
	dJeo := map[string]string{"out-jeo": service.RoleOutput}
	dSoc := map[string]string{"out-soc": service.RoleOutput}
	tgp := mem("tgp", 6, dTGP)     // 7 members
	jeo := mem("jeo", 14, dJeo)    // 15 members, the widest
	soc := mem("soc", 5, dSoc)     // 7 members
	stored := union(tgp, jeo, soc) // 29
	stored["extra-1"], stored["extra-2"], stored["extra-3"] = service.RoleInput, service.RoleInput, service.RoleInput
	old := haveSvc("4a56567f", "xd:old-first-segment", "The Gold Plaza", 0, stored)
	want := []XService{
		wantSvc("xd:vdcm1:soccer", "Soccer", soc),
		wantSvc("xd:vdcm1:jackpot", "Jackpot", jeo),
		wantSvc("xd:vdcm1:tgp", "The Gold Plaza", tgp),
	}
	// The stored service has three delivery members and each computed service holds one, so the delivery counts tie
	// and the name decides.
	return want, old
}

func TestReconcileLabShape(t *testing.T) {
	want, old := labShape()
	if len(old.Members) != 31 {
		t.Fatalf("fixture has %d members, want 31", len(old.Members))
	}
	p := ReconcileModel("groups", want, []ExistingService{old})
	if got := keptIDs(p); !reflect.DeepEqual(got, map[string]string{"xd:vdcm1:tgp": "4a56567f"}) {
		t.Fatalf("kept %v", got)
	}
	if got := createdAnchors(p); !reflect.DeepEqual(got, []string{"xd:vdcm1:jackpot", "xd:vdcm1:soccer"}) {
		t.Errorf("created %v", got)
	}
	if len(p.Retire) != 0 {
		t.Errorf("retired %v", p.Retire)
	}
	// The old voting for comparison: with no delivery information the widest wins, which is the defect.
	legacy := old
	legacy.Members = map[string]string{}
	for id := range old.Members {
		legacy.Members[id] = "r"
	}
	if got := keptIDs(ReconcileModel("groups", want, []ExistingService{legacy})); got["xd:vdcm1:jackpot"] != "4a56567f" {
		t.Errorf("without delivery information the overlap voting must apply, got %v", got)
	}
}

func TestReconcileDeliveryCountBeatsName(t *testing.T) {
	a := mem("a", 3, map[string]string{"d1": service.RoleOutput})
	b := mem("b", 1, map[string]string{"d2": service.RoleOutput, "d3": service.RoleDecodeOut})
	stored := haveSvc("S", "xd:x", "Alpha", 0, union(a, b))
	p := ReconcileModel("groups", []XService{wantSvc("xd:a", "Alpha", a), wantSvc("xd:b", "Beta", b)}, []ExistingService{stored})
	if got := keptIDs(p); got["xd:b"] != "S" || got["xd:a"] != "" {
		t.Errorf("most delivery members must win over the name: %v", got)
	}
}

func TestReconcileTieOrder(t *testing.T) {
	d := func(id string) map[string]string { return map[string]string{id: service.RoleOutput} }
	// One delivery member in each of three computed services.
	members := []map[string]string{d("d1"), d("d2"), d("d3")}
	stored := haveSvc("S", "xd:b", "Named", 0, union(members...))
	t.Run("name first", func(t *testing.T) {
		p := ReconcileModel("groups", []XService{wantSvc("xd:a", "Other", members[0]), wantSvc("xd:b", "Other2", members[1]), wantSvc("xd:z", "Named", members[2])}, []ExistingService{stored})
		if keptIDs(p)["xd:z"] != "S" {
			t.Errorf("%v", keptIDs(p))
		}
	})
	t.Run("then anchor equality", func(t *testing.T) {
		p := ReconcileModel("groups", []XService{wantSvc("xd:a", "Other", members[0]), wantSvc("xd:b", "Other2", members[1]), wantSvc("xd:z", "Other3", members[2])}, []ExistingService{stored})
		if keptIDs(p)["xd:b"] != "S" {
			t.Errorf("%v", keptIDs(p))
		}
	})
	t.Run("then the legacy anchor of the computed service", func(t *testing.T) {
		want := []XService{wantSvc("xd:a", "Other", members[0]), wantSvc("xd:y", "Other2", members[1]), wantSvc("xd:z", "Other3", members[2])}
		p := reconcile(want, []string{"", "xd:b", ""}, []ExistingService{stored})
		if keptIDs(p)["xd:y"] != "S" {
			t.Errorf("%v", keptIDs(p))
		}
	})
	t.Run("then anchor order", func(t *testing.T) {
		p := ReconcileModel("groups", []XService{wantSvc("xd:q", "Other", members[0]), wantSvc("xd:m", "Other2", members[1]), wantSvc("xd:z", "Other3", members[2])}, []ExistingService{stored})
		if keptIDs(p)["xd:m"] != "S" {
			t.Errorf("%v", keptIDs(p))
		}
	})
}

func TestReconcileFallsBackToOverlapWithoutDelivery(t *testing.T) {
	// Roles that are not delivery roles: the old voting by overlap, with the anchor breaking ties.
	stored := haveSvc("S", "xd:b", "n", 0, mem("m", 6, nil))
	big := mem("m", 4, nil)
	small := map[string]string{"m04": service.RoleInput, "m05": service.RoleInput}
	p := ReconcileModel("groups", []XService{wantSvc("xd:a", "n", big), wantSvc("xd:b", "n", small)}, []ExistingService{stored})
	if keptIDs(p)["xd:a"] != "S" {
		t.Errorf("%v", keptIDs(p))
	}
}

func TestReconcileNoVotesSameAnchorTakesOver(t *testing.T) {
	stored := haveSvc("S", "xd:old", "n", 0, mem("gone", 3, map[string]string{"gone-out": service.RoleOutput}))
	w := wantSvc("xd:new", "n", mem("new", 2, map[string]string{"new-out": service.RoleOutput}))
	t.Run("new anchor", func(t *testing.T) {
		w := w
		w.Anchor = "xd:old"
		if keptIDs(ReconcileModel("groups", []XService{w}, []ExistingService{stored}))["xd:old"] != "S" {
			t.Error("same anchor must take over")
		}
	})
	t.Run("legacy anchor", func(t *testing.T) {
		p := reconcile([]XService{w}, []string{"xd:old"}, []ExistingService{stored})
		if keptIDs(p)["xd:new"] != "S" || len(p.Create) != 0 || len(p.Retire) != 0 {
			t.Errorf("%+v", p)
		}
	})
	t.Run("different anchor creates and retires", func(t *testing.T) {
		p := ReconcileModel("groups", []XService{w}, []ExistingService{stored})
		if len(p.Create) != 1 || len(p.Retire) != 1 {
			t.Errorf("%+v", p)
		}
	})
}

// A stored service is not forwarded into a service that holds delivery members of another programme.
func TestReconcileVetoForward(t *testing.T) {
	d1 := map[string]string{"d1": service.RoleOutput}
	d2 := map[string]string{"d2": service.RoleOutput}
	wide := wantSvc("xd:w", "Alpha", union(mem("a", 3, d1), mem("b", 2, d2)))
	t.Run("different programmes are not merged", func(t *testing.T) {
		have := []ExistingService{
			haveSvc("A", "xd:a", "Alpha", 0, union(mem("a", 3, d1))),
			haveSvc("B", "xd:b", "Beta", 5, union(mem("b", 2, d2))),
		}
		p := ReconcileModel("groups", []XService{wide}, have)
		r := retired(p)
		if keptIDs(p)["xd:w"] != "A" {
			t.Fatalf("%+v", p)
		}
		if fwd, ok := r["B"]; !ok || fwd != "" {
			t.Errorf("B must be retired without a forward, got %v", r)
		}
		if mergedEvents(p) != 0 {
			t.Errorf("merge events %v", p.Events)
		}
	})
	t.Run("the same programme is merged and forwarded", func(t *testing.T) {
		have := []ExistingService{
			haveSvc("A", "xd:a", "Alpha", 0, union(mem("a", 3, d1))),
			haveSvc("B", "xd:b", "Alpha", 5, union(mem("b", 2, d2))),
		}
		p := ReconcileModel("groups", []XService{wide}, have)
		if retired(p)["B"] != "A" || mergedEvents(p) != 2 {
			t.Errorf("%+v", p)
		}
	})
	t.Run("the veto reads the name the keeper will carry, not a stale derived one", func(t *testing.T) {
		// The keeper was named after a backup programme (the lab: Jackpot); the run renames it to what it is (Alpha),
		// and the row of the same programme that is merged into it is forwarded. A name set by an operator is final.
		stale := haveSvc("A", "xd:a", "Gamma", 0, union(mem("a", 3, d1)))
		same := haveSvc("B", "xd:b", "Alpha", 5, union(mem("b", 2, d2)))
		p := ReconcileModel("groups", []XService{wide}, []ExistingService{stale, same})
		if retired(p)["B"] != "A" {
			t.Errorf("derived keeper: %+v", p)
		}
		stale.NameSource = "operator"
		p = ReconcileModel("groups", []XService{wide}, []ExistingService{stale, same})
		if fwd, ok := retired(p)["B"]; !ok || fwd != "" {
			t.Errorf("operator-named keeper: B must be retired without a forward, got %v", retired(p))
		}
	})
	t.Run("fallback names carry their source and must not veto a forwardable merge", func(t *testing.T) {
		// Two single-device services that both say "Program 5" are stored as "Program 5 @ fileA" and "Program 5 @ fileB"; one link joins them:
		// the same programme, so the retired row is forwarded (its masks, windows and history follow) as it was with the plain names.
		w := wantSvc("xd:w", "Program 5 @ fileA", union(mem("a", 3, d1), mem("b", 2, d2)))
		have := []ExistingService{
			haveSvc("A", "xd:a", "Program 5 @ fileA", 0, union(mem("a", 3, d1))),
			haveSvc("B", "xd:b", "Program 5 @ fileB", 5, union(mem("b", 2, d2))),
		}
		p := ReconcileModel("groups", []XService{w}, have)
		if retired(p)["B"] != "A" || mergedEvents(p) != 2 {
			t.Errorf("retire %v: %+v", retired(p), p)
		}
		// A real name that merely contains " @ " is not a fallback name: two different programmes stay vetoed.
		w = wantSvc("xd:w", "News @ 6", union(mem("a", 3, d1), mem("b", 2, d2)))
		have = []ExistingService{
			haveSvc("A", "xd:a", "News @ 6", 0, union(mem("a", 3, d1))),
			haveSvc("B", "xd:b", "News @ 9", 5, union(mem("b", 2, d2))),
		}
		p = ReconcileModel("groups", []XService{w}, have)
		if fwd, ok := retired(p)["B"]; !ok || fwd != "" {
			t.Errorf("different real names are different programmes: %v", retired(p))
		}
	})
	t.Run("a service without delivery members is forwarded as before", func(t *testing.T) {
		have := []ExistingService{
			haveSvc("A", "xd:a", "Alpha", 0, union(mem("a", 3, d1))),
			haveSvc("B", "xd:b", "Beta", 5, map[string]string{"b00": service.RoleInput}),
		}
		p := ReconcileModel("groups", []XService{wide}, have)
		if retired(p)["B"] != "A" {
			t.Errorf("%+v", p)
		}
	})
}

// plan applies a plan to the stored set the way the syncer does: kept services take the computed shape, created ones
// get a new id, retired ones go.
func applyPlan(p ServicePlan, have []ExistingService, round int) []ExistingService {
	var out []ExistingService
	for _, k := range p.Keep {
		e := k.Existing
		e.Anchor, e.Name, e.Members = k.Want.Anchor, k.Want.Name, k.Want.Members
		out = append(out, e)
	}
	for n, c := range p.Create {
		out = append(out, ExistingService{ID: fmt.Sprintf("N%d.%d", round, n), Anchor: c.Anchor, Name: c.Name,
			CreatedAt: time.Date(2027, 1, 1+round, 0, 0, 0, 0, time.UTC), Members: c.Members})
	}
	return out
}

// Members flapping between two shapes: inputs and legs come and go, the first segment (and with it the legacy anchor)
// moves, the width of each service changes, but the delivery members stay. No round after the first may create or
// retire a service, and the ids stay put.
func TestReconcileChurnReplay(t *testing.T) {
	dTGP := map[string]string{"out-tgp": service.RoleOutput}
	dJeo := map[string]string{"out-jeo": service.RoleOutput}
	dSoc := map[string]string{"out-soc": service.RoleOutput}
	shapeA := []XService{
		wantSvc("xd:a-tgp", "The Gold Plaza", union(mem("tgp", 9, dTGP), mem("shared", 4, nil))),
		wantSvc("xd:a-jeo", "Jackpot", union(mem("jeo", 2, dJeo))),
		wantSvc("xd:a-soc", "Soccer", union(mem("soc", 2, dSoc))),
	}
	shapeB := []XService{
		wantSvc("xd:b-tgp", "The Gold Plaza", union(mem("tgp", 2, dTGP))),
		wantSvc("xd:b-jeo", "Jackpot", union(mem("jeo", 12, dJeo), mem("shared", 4, nil), mem("tgp", 1, nil))),
		wantSvc("xd:b-soc", "Soccer", union(mem("soc", 6, dSoc))),
	}
	// Start from the lab: one stored service holding all three.
	have := []ExistingService{haveSvc("4a56567f", "xd:old", "The Gold Plaza", 0,
		union(mem("tgp", 9, dTGP), mem("jeo", 12, dJeo), mem("soc", 6, dSoc), mem("shared", 4, nil)))}
	p := ReconcileModel("groups", shapeA, have)
	if keptIDs(p)["xd:a-tgp"] != "4a56567f" || len(p.Create) != 2 || len(p.Retire) != 0 {
		t.Fatalf("first round: %+v", p)
	}
	have = applyPlan(p, have, 0)
	ids := map[string]string{}
	for _, h := range have {
		ids[h.Name] = h.ID
	}
	for round := 1; round <= 40; round++ {
		shape := shapeA
		if round%2 == 1 {
			shape = shapeB
		}
		p := ReconcileModel("groups", shape, have)
		if len(p.Create) != 0 || len(p.Retire) != 0 || mergedEvents(p) != 0 {
			t.Fatalf("round %d: create %v retire %v events %v", round, createdAnchors(p), p.Retire, p.Events)
		}
		have = applyPlan(p, have, round)
		for _, h := range have {
			if ids[h.Name] != h.ID {
				t.Fatalf("round %d: %s changed id %s -> %s", round, h.Name, ids[h.Name], h.ID)
			}
		}
	}
}

// Reconcile gives the same plan whatever the order of the computed and the stored services.
func TestReconcileOrderIndependent(t *testing.T) {
	want, old := labShape()
	narrow := haveSvc("N1", "xd:n1", "Jackpot", 3, mem("jeo", 3, map[string]string{"out-jeo": service.RoleOutput}))
	dupe := haveSvc("N2", "xd:n2", "Soccer", 4, map[string]string{"out-soc": service.RoleOutput})
	have := []ExistingService{old, narrow, dupe}
	norm := func(p ServicePlan) string {
		var ev []string
		for _, e := range p.Events {
			ev = append(ev, fmt.Sprintf("%s/%s/%s", e.ServiceID, e.Change, e.Other))
		}
		sort.Strings(ev)
		return fmt.Sprint(keptIDs(p), createdAnchors(p), retired(p), ev)
	}
	base := norm(ReconcileModel("groups", want, have))
	rng := rand.New(rand.NewSource(8))
	for n := 0; n < 100; n++ {
		w := append([]XService(nil), want...)
		h := append([]ExistingService(nil), have...)
		rng.Shuffle(len(w), func(i, j int) { w[i], w[j] = w[j], w[i] })
		rng.Shuffle(len(h), func(i, j int) { h[i], h[j] = h[j], h[i] })
		if got := norm(ReconcileModel("groups", w, h)); got != base {
			t.Fatalf("order changed the plan:\n%s\n%s", base, got)
		}
	}
	// And the plan is the expected one: the three stored services each keep their own programme.
	if k := keptIDs(ReconcileModel("groups", want, have)); k["xd:vdcm1:tgp"] != "4a56567f" || k["xd:vdcm1:jackpot"] != "N1" || k["xd:vdcm1:soccer"] != "N2" {
		t.Errorf("%v", k)
	}
}

// Every model but groups runs the original logic: same plan as the reference implementation of the original, also
// when the services carry delivery roles, on the lab shapes and on the chain whose name changes along the way.
func TestReconcileLegacyModelsKeepOriginalBehaviour(t *testing.T) {
	labWant, labOld := labShape()
	type scenario struct {
		name string
		want []XService
		have []ExistingService
	}
	out1 := map[string]string{"o1": service.RoleOutput}
	out2 := map[string]string{"o2": service.RoleOutput}
	scenarios := []scenario{
		{"lab shape", labWant, []ExistingService{labOld}},
		// A chain whose service name changes along the way (news, news hd, news packaged): the stored services of the
		// stages are merged into one computed service and the older one is forwarded to, whatever the names.
		{"chain with changing names", []XService{wantSvc("xd:chain", "news packaged", union(mem("a", 3, out1), mem("b", 2, out2)))},
			[]ExistingService{
				haveSvc("OLD", "xd:a", "news", 0, union(mem("a", 3, out1))),
				haveSvc("NEW", "xd:b", "news hd", 5, union(mem("b", 2, out2))),
			}},
		// A downstream device added later extends the service and keeps its id.
		{"downstream added later", []XService{wantSvc("xd:a", "news", union(mem("a", 3, out1), mem("d", 4, out2)))},
			[]ExistingService{haveSvc("S1", "xd:a", "news", 0, union(mem("a", 3, out1)))}},
		// A split where the part with the anchor is the smaller one: the larger part keeps the id.
		{"split by overlap", []XService{wantSvc("xd:a", "a", mem("a", 2, out1)), wantSvc("xd:b", "b", mem("b", 5, out2))},
			[]ExistingService{haveSvc("S1", "xd:a", "a", 0, union(mem("a", 2, out1), mem("b", 5, out2)))}},
	}
	for _, sc := range scenarios {
		for _, model := range []string{"", "legacy", "shadow", "unknown"} {
			if got, ref := ReconcileModel(model, sc.want, sc.have), reconcileRef(sc.want, sc.have); !reflect.DeepEqual(got, ref) {
				t.Errorf("%s, model %q differs from the original:\n got %+v\nwant %+v", sc.name, model, got, ref)
			}
		}
	}
	// The chain with changing names forwards under the legacy models and does not under groups.
	c := scenarios[1]
	if retired(ReconcileModel("legacy", c.want, c.have))["NEW"] != "OLD" {
		t.Error("legacy: the newer stage service must be forwarded to the older one")
	}
	if retired(ReconcileModel("groups", c.want, c.have))["NEW"] != "" {
		t.Error("groups: the veto must apply")
	}
}

//go:build integration

package servicegroup_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/mask"
	"vdcm-monitor/internal/notify"
	"vdcm-monitor/internal/sla"
)

// merged builds the shape every consumer test needs: Alpha A and Alpha B read one input service (one merged service
// of two), Solo reads an input of its own. It returns the service ids, their entities and the shared input.
type merged struct {
	a, b, solo          string
	in, outA, outB, own string
}

func (k *kit) merged() merged {
	m := merged{}
	m.in = k.entity("input_service", "Shared in")
	m.outA, m.outB = k.entity("output_service", "Out A"), k.entity("output_service", "Out B")
	m.own = k.entity("input_service", "Solo in")
	m.a = k.service("Alpha "+k.tag, map[string]string{m.in: "input", m.outA: "output"})
	m.b = k.service("Alpha "+k.tag, map[string]string{m.in: "input", m.outB: "output"})
	m.solo = k.service("Solo "+k.tag, map[string]string{m.own: "input"})
	return m
}

func alarmOn(vdcm, svc string) notify.AlarmFacts {
	return notify.AlarmFacts{ID: "alarm-" + svc, Name: "PID Error", VDCMID: vdcm, Services: []notify.ServiceRef{{ID: svc}}}
}

// A maintenance window and a silence that name one service cover both members of its merged service, follow the
// group when its membership changes, and cover nothing outside it. The stored scope stays the one id that was picked.
func TestWindowAndSilenceOnAMergedServiceCoverEveryMember(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	m := k.merged()
	now := time.Now().UTC().Truncate(time.Second)

	ws := &maintenance.Store{Pool: k.pool}
	win, err := ws.Create(ctx, maintenance.Window{Scope: maintenance.Scope{ServiceIDs: []string{m.b}}, Start: now.Add(-time.Hour), End: now.Add(time.Hour), TZ: "UTC", Reason: "mrg-" + k.tag, CreatedBy: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Delete(ctx, win.ID) })
	cfg := &notify.ConfigStore{Pool: k.pool}
	sl, err := cfg.CreateSilence(ctx, notify.Silence{Matcher: notify.SilenceMatcher{ServiceID: m.a}, Start: now.Add(-time.Minute), End: now.Add(time.Hour), Reason: "mrg-" + k.tag, CreatedBy: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = k.pool.Exec(ctx, `DELETE FROM silence WHERE id::text=$1`, sl.ID) })

	if got, _ := ws.Get(ctx, win.ID); !slices.Equal(got.Scope.ServiceIDs, []string{m.b}) {
		t.Fatalf("the stored scope is the id that was picked: %v", got.Scope.ServiceIDs)
	}

	// The notifier's view: Suppressors reads the groups at the time of the check.
	st := notify.NewPGStore(k.pool)
	check := func(svc string) string {
		t.Helper()
		sup, err := st.Suppressors(ctx, now)
		if err != nil {
			t.Fatal(err)
		}
		// Only this test's window and silence count.
		sup.Windows = slices.DeleteFunc(sup.Windows, func(w maintenance.Window) bool { return w.ID != win.ID })
		sup.Silences = slices.DeleteFunc(sup.Silences, func(s notify.Silence) bool { return s.ID != sl.ID })
		if got, ok := sup.Check(alarmOn(k.vid, svc), now); ok {
			return got.Kind
		}
		return ""
	}
	if got := check(m.a); got != "silence" { // the silence wins, and it names a
		t.Fatalf("member a: %q", got)
	}
	if got := check(m.b); got != "silence" { // b is in a's group
		t.Fatalf("member b: %q", got)
	}
	if got := check(m.solo); got != "" {
		t.Fatalf("a service outside the group is muted: %q", got)
	}
	_, _ = k.pool.Exec(ctx, `DELETE FROM silence WHERE id::text=$1`, sl.ID)
	if check(m.a) != "maintenance" || check(m.b) != "maintenance" || check(m.solo) != "" {
		t.Fatalf("window: a=%q b=%q solo=%q", check(m.a), check(m.b), check(m.solo))
	}

	// The health side: the services the active windows cover.
	covered, err := ws.CoveredServices(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if covered[m.a] != win.ID || covered[m.b] != win.ID {
		t.Fatalf("both members are in maintenance: %v", covered)
	}
	if _, ok := covered[m.solo]; ok {
		t.Fatal("a service outside the group is in maintenance")
	}

	// The SLA side uses the same scope rules.
	spans, err := (sla.PGMaintenance{Store: ws}).Spans(ctx, sla.KindService, []sla.Subject{{ID: m.a, Kind: sla.KindService}, {ID: m.b, Kind: sla.KindService}, {ID: m.solo, Kind: sla.KindService}}, sla.Span{From: now.Add(-2 * time.Hour), To: now.Add(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(spans[m.a]) != 1 || len(spans[m.b]) != 1 || len(spans[m.solo]) != 0 {
		t.Fatalf("sla spans: %v", spans)
	}

	// A member that left the group is no longer covered: a's membership of the shared input goes (a discovery changed it).
	k.exec(`DELETE FROM service_member WHERE service_id=$1::uuid AND entity_id=$2::uuid`, m.a, m.in)
	covered, _ = ws.CoveredServices(ctx, now)
	if _, ok := covered[m.a]; ok {
		t.Fatalf("a left the group but is still covered by a window that named b: %v", covered)
	}
	if covered[m.b] != win.ID {
		t.Fatal("the service that was named still covers itself")
	}
	if check(m.a) != "" {
		t.Fatal("the notifier still mutes a member that left the group")
	}

	// It joins again: covered again, with no change to the stored window.
	k.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'input')`, m.a, m.in)
	if covered, _ = ws.CoveredServices(ctx, now); covered[m.a] != win.ID {
		t.Fatalf("a joined the group again: %v", covered)
	}

	// A retired service resolves to itself: retire b (the named one) and the window covers b alone, a is free.
	k.exec(`UPDATE service SET retired_at=now() WHERE id=$1::uuid`, m.b)
	if check(m.a) != "" {
		t.Fatal("a window that named a retired service must not cover the members that stayed")
	}
	if check(m.b) != "maintenance" {
		t.Fatal("a retired id still stands for itself")
	}
}

// Labels show the merged name and how many services it is, and fall back to the own name when the group is gone.
func TestLabelsShowTheMergedServiceAndFallBack(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	m := k.merged()
	lb := notify.PGLabels{Pool: k.pool}

	got, err := lb.Lookup(ctx, []string{m.b, m.solo, k.vid})
	if err != nil {
		t.Fatal(err)
	}
	if r := got[m.b]; r.Kind != "service" || r.Name != "Alpha "+k.tag || r.MemberCount != 2 {
		t.Fatalf("merged: %+v", r)
	}
	if r := got[m.solo]; r.Kind != "service" || r.Name != "Solo "+k.tag || r.MemberCount != 1 {
		t.Fatalf("single: %+v", r)
	}
	if r := got[k.vid]; r.Kind != "vdcm" || r.MemberCount != 0 {
		t.Fatalf("a device is still a device: %+v", r)
	}
	// Rename one member: the name rule picks the most frequent, then the smallest; here 1 vs 1: the smaller key wins.
	k.exec(`UPDATE service SET name=$2 WHERE id=$1::uuid`, m.b, "Alpha "+k.tag+" zeta")
	if r, _ := lb.Lookup(ctx, []string{m.b}); r[m.b].Name != "Alpha "+k.tag || r[m.b].MemberCount != 2 {
		t.Fatalf("two names: %+v", r[m.b])
	}
	// Split the group: each is its own entry again.
	k.exec(`DELETE FROM service_member WHERE service_id=$1::uuid AND entity_id=$2::uuid`, m.b, m.in)
	r, _ := lb.Lookup(ctx, []string{m.a, m.b})
	if r[m.b].Name != "Alpha "+k.tag+" zeta" || r[m.b].MemberCount != 1 || r[m.a].MemberCount != 1 {
		t.Fatalf("after the split: %+v %+v", r[m.a], r[m.b])
	}
	// A retired service keeps its own name.
	k.exec(`UPDATE service SET retired_at=now() WHERE id=$1::uuid`, m.a)
	if r, _ := lb.Lookup(ctx, []string{m.a}); r[m.a].Name != "Alpha "+k.tag || r[m.a].MemberCount != 1 {
		t.Fatalf("retired: %+v", r[m.a])
	}
	// Not a service: absent.
	if r, _ := lb.Lookup(ctx, []string{"00000000-0000-4000-8000-0000000000ff"}); len(r) != 0 {
		t.Fatalf("unknown id: %v", r)
	}
}

// A mask on a merged service matches the alarms of the entities of every member and not those of a service outside
// the group; the entity of a source scope belongs to one member and is matched through the services it is in.
func TestMaskOnAMergedServiceCoversEveryMember(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	m := k.merged()
	now := time.Now().UTC()
	st := &mask.Store{Pool: k.pool}
	rule, err := st.Insert(ctx, mask.Input{Selector: mask.Selector{Name: "PID Error"}, Scope: mask.Target{Kind: mask.ScopeService, ServiceID: m.b}, Reason: "mrg-" + k.tag}, "test", now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Delete(ctx, rule.ID) })
	if rule.Scope.ServiceID != m.b {
		t.Fatalf("the stored scope is the id that was picked: %+v", rule.Scope)
	}
	obs := func(entity string) mask.Observation {
		return mask.Observation{Origin: mask.OriginVDCM, VDCMID: k.vid, EntityID: entity, Names: []string{"PID Error"}}
	}
	compile := func() *mask.Compiled {
		t.Helper()
		c, err := mask.Compile(ctx, mask.PGGraph{Q: k.pool}, rule)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := compile()
	for name, e := range map[string]string{"the shared input": m.in, "output of the named member": m.outB, "output of the other member": m.outA} {
		if !c.Matches(obs(e)) {
			t.Errorf("%s must match", name)
		}
	}
	if c.Matches(obs(m.own)) {
		t.Error("an entity of a service outside the group must not match")
	}

	// The list shows the merged name and the count; the dry run names the services it covers.
	refs, err := st.Refs(ctx, []mask.Rule{rule})
	if err != nil {
		t.Fatal(err)
	}
	if r := refs[rule.ID]; r.ServiceName != "Alpha "+k.tag || r.ServiceMembers != 2 {
		t.Fatalf("refs: %+v", r)
	}
	dr, err := (&mask.Service{Pool: k.pool}).DryRun(ctx, mask.Input{Selector: rule.Selector, Scope: rule.Scope})
	if err != nil {
		t.Fatal(err)
	}
	if len(dr.Scope.Services) != 2 || dr.Scope.EntityCount != 3 {
		t.Fatalf("dry run scope: %+v", dr.Scope)
	}

	// The cache expands the scope itself, so a change of membership is followed (here re-expanded at once).
	cache := &mask.Cache{Pool: k.pool, ExpandEvery: time.Nanosecond}
	if err := cache.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if id, ok := cache.Masked(obs(m.outA)); !ok || id != rule.ID {
		t.Fatalf("the cache must mask an alarm of the other member: %q %v", id, ok)
	}
	if _, ok := cache.Masked(obs(m.own)); ok {
		t.Fatal("the cache masked a service outside the group")
	}

	// a leaves the group: its own entity is no longer in the scope of a mask that named b. The shared input stays with b.
	k.exec(`DELETE FROM service_member WHERE service_id=$1::uuid AND entity_id=$2::uuid`, m.a, m.in)
	time.Sleep(2 * time.Millisecond)
	if err := cache.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.Masked(obs(m.outA)); ok {
		t.Fatal("a member that left the group is still masked")
	}
	if _, ok := cache.Masked(obs(m.outB)); !ok {
		t.Fatal("the named service is masked as before")
	}

	// A source scope names an entity; the entity of one member is matched through the services it belongs to.
	src, err := st.Insert(ctx, mask.Input{Selector: mask.Selector{Name: "PID Error"}, Scope: mask.Target{Kind: mask.ScopeSource, EntityID: m.outA}, Reason: "mrg-src-" + k.tag}, "test", now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Delete(ctx, src.ID) })
	k.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'input')`, m.a, m.in) // joined again
	sc, err := mask.Compile(ctx, mask.PGGraph{Q: k.pool}, src)
	if err != nil {
		t.Fatal(err)
	}
	if !sc.Matches(obs(m.outA)) || !sc.Matches(obs(m.in)) {
		t.Error("a source mask on a member's output covers the services it is in: that member's entities, the shared input included")
	}
	if sc.Matches(obs(m.outB)) {
		t.Error("the output of the other member is not reached from an entity that belongs to one member only")
	}
	if sc.Matches(obs(m.own)) {
		t.Error("a source mask must not reach a service outside the group")
	}
	// A source scope on the shared input belongs to both members: it covers both.
	shared, err := st.Insert(ctx, mask.Input{Selector: mask.Selector{Name: "PID Error"}, Scope: mask.Target{Kind: mask.ScopeSource, EntityID: m.in}, Reason: "mrg-shared-" + k.tag}, "test", now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Delete(ctx, shared.ID) })
	shc, err := mask.Compile(ctx, mask.PGGraph{Q: k.pool}, shared)
	if err != nil {
		t.Fatal(err)
	}
	if !shc.Matches(obs(m.outA)) || !shc.Matches(obs(m.outB)) {
		t.Error("a source mask on the shared input covers both members")
	}
}

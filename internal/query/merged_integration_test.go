//go:build integration

package query

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

type unitJSON struct {
	ID, Name, Health string
	Functions        []string
	AlarmCount       int
	MemberCount      int
	Names            []string
	HealthCounts     map[string]int
	Members          []struct {
		ID, Name, Health string
		Functions        []string
		AlarmCount       int
	}
	VDCMs []struct{ ID, Name string }
}

type unitList struct {
	Items      []unitJSON
	Total      int
	NextCursor string
}

// mergeKit builds the cases of a merged service on the device of the standard fixture (setup): extra entities and
// services written as the discovery would write them.
type mergeKit struct {
	t *testing.T
	e *env
	n int
}

func newKit(t *testing.T) *mergeKit { return &mergeKit{t: t, e: setup(t)} }

func (k *mergeKit) exec(sql string, args ...any) {
	k.t.Helper()
	if _, err := k.e.pool.Exec(context.Background(), sql, args...); err != nil {
		k.t.Fatalf("%s: %v", sql, err)
	}
}

func (k *mergeKit) str(sql string, args ...any) string {
	k.t.Helper()
	var v string
	if err := k.e.pool.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		k.t.Fatalf("%s: %v", sql, err)
	}
	return v
}

func (k *mergeKit) entity(kind, name string) string {
	k.n++
	return k.str(`INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,$2,$3,$4) RETURNING id::text`,
		k.e.id, kind, fmt.Sprintf("mk-%s-%d", k.e.tag, k.n), name)
}

// service creates a live service; members maps entity id to role ("" means input/processing/output as the test needs).
func (k *mergeKit) service(name, health string, functions []string, members map[string]string) string {
	k.n++
	if functions == nil {
		functions = []string{"passthrough"}
	}
	id := k.str(`INSERT INTO service (name, anchor_key, functions, health, health_since) VALUES ($1,$2,$3::text[],$4, now() - interval '1 hour') RETURNING id::text`,
		name, fmt.Sprintf("%s:mk-%d", k.e.id, k.n), functions, health)
	for ent, role := range members {
		k.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)`, id, ent, role)
	}
	return id
}

func (k *mergeKit) list(query string) unitList {
	k.t.Helper()
	var l unitList
	if code := k.e.get("/api/v1/services?vdcmId="+k.e.id+query, &l); code != 200 {
		k.t.Fatalf("list %s: %d", query, code)
	}
	return l
}

func (k *mergeKit) find(l unitList, id string) *unitJSON {
	for i := range l.Items {
		if l.Items[i].ID == id {
			return &l.Items[i]
		}
	}
	return nil
}

func minID(ids ...string) string {
	s := slices.Clone(ids)
	sort.Strings(s)
	return s[0]
}

// Two of the standard services (Channel 1 in ALARM, Channel 2 in WARNING) also read one input service: they are one
// merged service everywhere: one row with the worst health and a breakdown, one page for either id, the alarms of both.
func TestMergedServiceIsOneRowAndOnePage(t *testing.T) {
	k := newKit(t)
	e := k.e
	one := k.str(`SELECT id::text FROM service WHERE name='Channel 1' AND anchor_key LIKE $1`, e.id+":%")
	two := k.str(`SELECT id::text FROM service WHERE name='Channel 2' AND anchor_key LIKE $1`, e.id+":%")
	in1 := k.str(`SELECT en.id::text FROM service_member m JOIN entity en ON en.id=m.entity_id WHERE m.service_id=$1::uuid AND en.kind='input_service'`, one)
	k.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'input')`, two, in1)
	gid := minID(one, two)

	l := k.list("")
	if l.Total != 5 || len(l.Items) != 5 {
		t.Fatalf("six services, two of them merged: want 5 rows, got total %d items %d", l.Total, len(l.Items))
	}
	u := l.Items[0]
	if u.ID != gid || u.MemberCount != 2 || u.Health != "ALARM" || u.AlarmCount != 2 {
		t.Fatalf("the merged row speaks for both: %+v", u)
	}
	if u.Name != "Channel 1" || !slices.Equal(u.Names, []string{"Channel 2"}) {
		t.Fatalf("names differ: the smaller one wins and the other is listed: %q %v", u.Name, u.Names)
	}
	if len(u.Members) != 2 || u.Members[0].ID != one || u.Members[0].Health != "ALARM" || u.Members[1].ID != two || u.Members[1].Health != "WARNING" {
		t.Fatalf("breakdown, worst first: %+v", u.Members)
	}
	if u.HealthCounts["ALARM"] != 1 || u.HealthCounts["WARNING"] != 1 || u.HealthCounts["OK"] != 0 {
		t.Fatalf("health counts: %v", u.HealthCounts)
	}
	for _, id := range []string{one, two} {
		if k.find(l, id) != nil && id != gid {
			t.Fatalf("member %s must not be a row of its own", id)
		}
	}
	// A single service is a merged service of one: no breakdown, its own id.
	for _, x := range l.Items[1:] {
		if x.MemberCount != 1 || len(x.Members) != 0 || x.Names == nil {
			t.Fatalf("a single service: %+v", x)
		}
	}

	// The state filter looks at the worst health of the group: the group is ALARM, so WARNING finds nothing in it.
	if w := k.list("&state=WARNING"); w.Total != 0 {
		t.Fatalf("state=WARNING: %d, the group is ALARM", w.Total)
	}
	if a := k.list("&state=ALARM"); a.Total != 1 || a.Items[0].ID != gid {
		t.Fatalf("state=ALARM: %+v", a)
	}
	// Search by the name of the member that does not speak for the group, and by that member's id.
	for _, q := range []string{"channel%202", two} {
		if s := k.list("&q=" + q); s.Total != 1 || s.Items[0].ID != gid {
			t.Fatalf("search %q: %+v", q, s)
		}
	}
	// Device filter and function filter work on the group.
	if f := k.list("&function=passthrough"); f.Total != 5 {
		t.Fatalf("function filter: %d", f.Total)
	}

	// Paging is by group: no row twice, none missing, total right.
	var seen []string
	cursor := ""
	for pages := 0; pages < 10; pages++ {
		p := k.list("&limit=2&cursor=" + cursor)
		if p.Total != 5 {
			t.Fatalf("total on page %d: %d", pages, p.Total)
		}
		for _, x := range p.Items {
			seen = append(seen, x.ID)
		}
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}
	if len(seen) != 5 || seen[0] != gid {
		t.Fatalf("paged ids: %v", seen)
	}
	dup := map[string]bool{}
	for _, id := range seen {
		if dup[id] {
			t.Fatalf("a row on two pages: %s in %v", id, seen)
		}
		dup[id] = true
	}

	// merge=off is the old list, one row per service (the pickers need real service ids).
	if raw := k.list("&merge=off"); raw.Total != 6 || raw.Items[0].MemberCount != 1 {
		t.Fatalf("merge=off: %d", raw.Total)
	}

	// The channel grouping works on merged services.
	var ch struct {
		Items []struct {
			Name     string
			Count    int
			Services []unitJSON
		}
		Total int
	}
	if code := e.get("/api/v1/services?vdcmId="+e.id+"&group=channel", &ch); code != 200 || ch.Total != 5 {
		t.Fatalf("channel mode: %d %d", code, ch.Total)
	}
	merged := 0
	for _, g := range ch.Items {
		for _, s := range g.Services {
			if s.MemberCount == 2 {
				merged++
			}
		}
	}
	if merged != 1 {
		t.Fatalf("one merged service in the channel list, got %d", merged)
	}

	// Either id opens the same page: the canonical id, the same members, the entity of the shared input once.
	type detail struct {
		Service     unitJSON
		RequestedID string
		Members     []struct {
			EntityID   string
			ServiceIDs []string
		}
	}
	var d1, d2 detail
	if code := e.get("/api/v1/services/"+one, &d1); code != 200 {
		t.Fatalf("%d", code)
	}
	if code := e.get("/api/v1/services/"+two, &d2); code != 200 {
		t.Fatalf("%d", code)
	}
	if d1.Service.ID != gid || d2.Service.ID != gid || d1.RequestedID != one || d2.RequestedID != two {
		t.Fatalf("canonical id %s: %s (asked %s), %s (asked %s)", gid, d1.Service.ID, d1.RequestedID, d2.Service.ID, d2.RequestedID)
	}
	if len(d1.Members) != len(d2.Members) {
		t.Fatalf("member lists differ: %d %d", len(d1.Members), len(d2.Members))
	}
	count := map[string]int{}
	shared := 0
	for _, m := range d1.Members {
		count[m.EntityID]++
		if len(m.ServiceIDs) == 2 {
			shared++
		}
	}
	for ent, n := range count {
		if n != 1 {
			t.Fatalf("entity %s listed %d times", ent, n)
		}
	}
	if shared < 1 {
		t.Fatalf("the shared input service belongs to both services: %+v", d1.Members)
	}

	// The Issues tab: the open alarms of both services, once each.
	var issues struct {
		Items []struct{ AlarmID string }
		Total int
	}
	if code := e.get("/api/v1/services/"+two+"/issues", &issues); code != 200 || issues.Total != 2 {
		t.Fatalf("issues through a non-canonical id: %d %+v", code, issues)
	}
	// The alarm list filtered by service covers the group; alarms stay per member service.
	var al struct{ Total int }
	if code := e.get("/api/v1/alarms?serviceId="+two, &al); code != 200 || al.Total != 2 {
		t.Fatalf("alarms of the merged service: %d %+v", code, al)
	}

	// The overview counts and lists the merged service once.
	var ov struct {
		Unhealthy struct {
			Items  []struct{ ID string }
			Groups []struct {
				Lead    struct{ ID string }
				Members []struct{ ID string }
			}
		}
	}
	if code := e.get("/api/v1/overview", &ov); code != 200 {
		t.Fatalf("overview: %d", code)
	}
	for _, id := range []string{one, two} {
		hits := 0
		for _, it := range ov.Unhealthy.Items {
			if it.ID == id {
				hits++
			}
		}
		if id == gid && hits != 1 || id != gid && hits != 0 {
			t.Fatalf("overview items hold %s %d times (canonical %s)", id, hits, gid)
		}
	}
	inGroups := 0
	for _, g := range ov.Unhealthy.Groups {
		for _, id := range append([]string{g.Lead.ID}, idsOf(g.Members)...) {
			if id == one || id == two {
				inGroups++
			}
		}
	}
	if inGroups != 1 {
		t.Fatalf("the merged service is one entry of the overview groups, got %d", inGroups)
	}
}

func idsOf(ms []struct{ ID string }) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return out
}

// The cases that must NOT merge, and the ones that do transitively, with a retired member and a later split.
func TestMergeRules(t *testing.T) {
	k := newKit(t)
	e := k.e
	tag := e.tag
	in := func(name string) string { return k.entity("input_service", name+"-"+tag) }
	src := func(name string) string { return k.entity("source", name+"-"+tag) }

	// Transitive: A and B read input X, B and C read input Y.
	x, y := in("X"), in("Y")
	a := k.service("Mrg A "+tag, "OK", []string{"passthrough"}, map[string]string{x: "input"})
	b := k.service("Mrg A "+tag, "WARNING", []string{"decode"}, map[string]string{x: "input", y: "input"})
	c := k.service("Mrg C "+tag, "OK", []string{"transcode"}, map[string]string{y: "input"})
	// A receiver member does not link: R only receives input Z, S sends it.
	z := in("Z")
	s := k.service("Mrg S "+tag, "OK", nil, map[string]string{z: "input"})
	r := k.service("Mrg R "+tag, "OK", nil, map[string]string{z: "receiver"})
	// The same source TS, two different input services: no merge (a multiplex carries different programs).
	shared := src("MUX")
	p1, p2 := in("P1"), in("P2")
	m1 := k.service("Mrg P1 "+tag, "OK", nil, map[string]string{shared: "source", p1: "input"})
	m2 := k.service("Mrg P2 "+tag, "OK", nil, map[string]string{shared: "source", p2: "input"})

	l := k.list("&q=" + tag)
	// A+B+C are one, S, R, P1, P2 are alone: 1 + 4 rows.
	if l.Total != 5 {
		t.Fatalf("rows: %d, want 5", l.Total)
	}
	abc := minID(a, b, c)
	u := k.find(l, abc)
	if u == nil || u.MemberCount != 3 {
		t.Fatalf("transitive group of three: %+v", u)
	}
	if u.Name != "Mrg A "+tag || !slices.Equal(u.Names, []string{"Mrg C " + tag}) {
		t.Fatalf("the most frequent name wins (two A, one C): %q %v", u.Name, u.Names)
	}
	if u.Health != "WARNING" || u.HealthCounts["OK"] != 2 || u.HealthCounts["WARNING"] != 1 {
		t.Fatalf("worst of OK, WARNING, OK: %+v", u)
	}
	if !slices.Equal(u.Functions, []string{"passthrough", "decode", "transcode"}) {
		t.Fatalf("functions are the union in a fixed order: %v", u.Functions)
	}
	for _, id := range []string{s, r, m1, m2} {
		if got := k.find(l, id); got == nil || got.MemberCount != 1 {
			t.Fatalf("%s must stay a service of its own: %+v", id, got)
		}
	}

	// A retired member is not counted.
	k.exec(`UPDATE service SET retired_at=now() WHERE id=$1::uuid`, c)
	l = k.list("&q=" + tag)
	if l.Total != 5 {
		t.Fatalf("after retiring C: %d rows", l.Total)
	}
	if k.find(l, abc) != nil && abc != minID(a, b) {
		t.Fatalf("the group id follows the live members: %s", abc)
	}
	ab := minID(a, b)
	if u := k.find(l, ab); u == nil || u.MemberCount != 2 || u.Health != "WARNING" {
		t.Fatalf("A and B only: %+v", u)
	}
	// ...and the retired service, opened by an old link, still opens (alone).
	var det struct {
		Service     unitJSON
		RequestedID string
		RetiredAt   *time.Time
		Successor   *struct{ ID, Name string }
	}
	if code := e.get("/api/v1/services/"+c, &det); code != 200 || det.Service.ID != c || det.Service.MemberCount != 1 {
		t.Fatalf("retired service: %d %+v", code, det.Service)
	}
	if det.RetiredAt == nil { // it opens, but it says it is retired: a page must not show it as a live UNKNOWN service
		t.Fatalf("a retired service answers without retiredAt")
	}
	if det.Successor == nil || det.Successor.ID == c { // the group holds C's only member: a way on from the old link
		t.Fatalf("a retired service answers without a successor: %+v", det.Successor)
	}
	det.RetiredAt, det.Successor = nil, nil
	if code := e.get("/api/v1/services/"+ab, &det); code != 200 || det.RetiredAt != nil || det.Successor != nil {
		t.Fatalf("a live service answers retiredAt %v", det.RetiredAt)
	}
	det.RetiredAt = nil

	// A service that drops out of the group on the next discovery splits it again; its old id still resolves.
	k.exec(`DELETE FROM service_member WHERE service_id=$1::uuid AND entity_id=$2::uuid`, b, x)
	l = k.list("&q=" + tag)
	if l.Total != 6 {
		t.Fatalf("after B leaves X: %d rows (A, B, S, R, P1, P2)", l.Total)
	}
	if ua, ub := k.find(l, a), k.find(l, b); ua == nil || ub == nil || ua.MemberCount != 1 || ub.MemberCount != 1 {
		t.Fatalf("A and B are two services again: %+v %+v", ua, ub)
	}
	for _, id := range []string{a, b} {
		if code := e.get("/api/v1/services/"+id, &det); code != 200 || det.Service.ID != id {
			t.Fatalf("old id %s after the split: %d %+v", id, code, det.Service.ID)
		}
	}
	// A removed input service (entity removed_at) links nothing.
	k.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'input')`, b, x)
	k.exec(`UPDATE entity SET removed_at=now() WHERE id=$1::uuid`, x)
	if l = k.list("&q=" + tag); k.find(l, a) == nil || k.find(l, b) == nil {
		t.Fatalf("a removed input links nothing: %+v", l.Items)
	}
}

// Equal names stay as they are; with the same number of services under each name the alphabetically first name speaks.
func TestMergedNameRule(t *testing.T) {
	k := newKit(t)
	tag := k.e.tag
	in := k.entity("input_service", "N-"+tag)
	k.service("zeta "+tag, "OK", nil, map[string]string{in: "input"})
	k.service("Alpha "+tag, "OK", nil, map[string]string{in: "input"})
	l := k.list("&q=" + tag)
	if l.Total != 1 || l.Items[0].Name != "Alpha "+tag || !slices.Equal(l.Items[0].Names, []string{"zeta " + tag}) {
		t.Fatalf("%+v", l.Items)
	}

	in2 := k.entity("input_service", "M-"+tag)
	k.service("same "+tag, "OK", nil, map[string]string{in2: "input"})
	k.service("Same "+tag+" ", "OK", nil, map[string]string{in2: "input"})
	got := k.list("&q=same%20" + tag)
	if got.Total != 1 || len(got.Items[0].Names) != 0 {
		t.Fatalf("the same name without regard to case and trailing space is one name: %+v", got.Items)
	}
}

// A search or a filter by device matches a group when any member does; the rows stay complete (all members shown).
func TestMergedFiltersLookAtAnyMember(t *testing.T) {
	k := newKit(t)
	tag := k.e.tag
	in := k.entity("input_service", "F-"+tag)
	k.service("Left "+tag, "OK", []string{"passthrough"}, map[string]string{in: "input"})
	k.service("Right "+tag, "ALARM", []string{"decode"}, map[string]string{in: "input"})
	k.exec(`UPDATE service SET tags='{vip}' WHERE name=$1`, "Right "+tag)
	for _, c := range []struct {
		query string
		want  int
	}{
		{"&q=left%20" + tag, 1}, {"&q=right%20" + tag, 1}, {"&q=" + tag + "&function=decode", 1}, {"&q=" + tag + "&function=hls", 0},
		{"&q=" + tag + "&tag=VIP", 1}, {"&q=" + tag + "&tag=other", 0}, {"&q=" + tag + "&state=ALARM", 1}, {"&q=" + tag + "&state=OK", 0},
	} {
		l := k.list(c.query)
		if l.Total != c.want {
			t.Errorf("%s: total %d, want %d", c.query, l.Total, c.want)
			continue
		}
		if c.want == 1 && (l.Items[0].MemberCount != 2 || !strings.Contains(strings.Join(l.Items[0].Functions, ","), "decode")) {
			t.Errorf("%s: the row must be the whole group: %+v", c.query, l.Items[0])
		}
	}
}

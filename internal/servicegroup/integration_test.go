//go:build integration

package servicegroup_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarmtimeline"
	"vdcm-monitor/internal/metrics"
	"vdcm-monitor/internal/servicegroup"
	"vdcm-monitor/internal/sla"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/internal/timeline"
)

type kit struct {
	t    *testing.T
	pool *pgxpool.Pool
	vid  string
	tag  string
	n    int
}

func newKit(t *testing.T) *kit {
	t.Helper()
	url := os.Getenv("VDCM_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	k := &kit{t: t, pool: pool, tag: hex.EncodeToString(b)}
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "sg-"+k.tag, fmt.Sprintf("10.252.%d.9", b[0])).Scan(&k.vid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE anchor_key LIKE $1`, "sg-"+k.tag+":%")
		_, _ = pool.Exec(ctx, `DELETE FROM state_interval WHERE subject_id IN (SELECT id FROM service WHERE anchor_key LIKE $1)`, "sg-"+k.tag+":%")
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, k.vid)
	})
	return k
}

func (k *kit) one(q string, args ...any) string {
	k.t.Helper()
	var v string
	if err := k.pool.QueryRow(context.Background(), q, args...).Scan(&v); err != nil {
		k.t.Fatalf("%s: %v", q, err)
	}
	return v
}

func (k *kit) exec(q string, args ...any) {
	k.t.Helper()
	if _, err := k.pool.Exec(context.Background(), q, args...); err != nil {
		k.t.Fatalf("%s: %v", q, err)
	}
}

func (k *kit) entity(kind, name string) string {
	k.n++
	return k.one(`INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,$2,$3,$4) RETURNING id::text`, k.vid, kind, fmt.Sprintf("n%d", k.n), name)
}

func (k *kit) service(name string, members map[string]string) string {
	k.n++
	id := k.one(`INSERT INTO service (name, anchor_key) VALUES ($1,$2) RETURNING id::text`, name, fmt.Sprintf("sg-%s:%d", k.tag, k.n))
	for e, role := range members {
		k.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)`, id, e, role)
	}
	return id
}

func minOf(ids ...string) string {
	s := slices.Clone(ids)
	slices.Sort(s)
	return s[0]
}

// Load follows the rule against the real tables: input service shared (transitive), receiver does not link, a shared
// source does not link, retired and removed things do not count.
func TestLoadFollowsTheRule(t *testing.T) {
	k := newKit(t)
	x, y, z := k.entity("input_service", "X"), k.entity("input_service", "Y"), k.entity("input_service", "Z")
	src := k.entity("source", "S")
	a := k.service("A", map[string]string{x: "input", src: "source"})
	b := k.service("B", map[string]string{x: "input", y: "input"})
	c := k.service("C", map[string]string{y: "input", src: "source"})
	snd := k.service("Sender", map[string]string{z: "input"})
	rcv := k.service("Receiver", map[string]string{z: "receiver"})
	mm, err := servicegroup.Load(context.Background(), k.pool)
	if err != nil {
		t.Fatal(err)
	}
	abc := minOf(a, b, c)
	for _, id := range []string{a, b, c} {
		if mm.GroupOf(id) != abc || !slices.Equal(mm.Members(id), func() []string { s := []string{a, b, c}; slices.Sort(s); return s }()) {
			t.Fatalf("%s: group %s members %v", id, mm.GroupOf(id), mm.Members(id))
		}
	}
	if mm.GroupOf(snd) != snd || mm.GroupOf(rcv) != rcv {
		t.Fatal("a receiver member does not link")
	}
	// Retiring B leaves A and C unlinked (B was the bridge) and a retired service is its own id.
	k.exec(`UPDATE service SET retired_at=now() WHERE id=$1::uuid`, b)
	mm, _ = servicegroup.Load(context.Background(), k.pool)
	if mm.GroupOf(a) != a || mm.GroupOf(c) != c || mm.GroupOf(b) != b {
		t.Fatalf("after retiring the bridge: %s %s %s", mm.GroupOf(a), mm.GroupOf(b), mm.GroupOf(c))
	}
	// Source alone never links: A and C both read S.
	if mm.GroupOf(a) == mm.GroupOf(c) {
		t.Fatal("a shared source TS must not merge services")
	}
}

// The lab shape: xCoder 01's input service "Soccer" is carried by Soccer and is a leg of The Gold Plaza's output
// alternate. A leg links nothing, so the two stay services of their own, each named by itself; a carried input still links.
func TestALegDoesNotMergeTheAlternateWithItsMain(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	shared := k.entity("input_service", "Soccer")
	own := k.entity("input_service", "The Gold Plaza")
	gp := k.service("The Gold Plaza", map[string]string{own: "input", shared: "leg"})
	soccer := k.service("Soccer", map[string]string{shared: "input"})
	mm, err := servicegroup.Load(ctx, k.pool)
	if err != nil {
		t.Fatal(err)
	}
	if mm.GroupOf(gp) != gp || mm.GroupOf(soccer) != soccer {
		t.Fatalf("a leg must not merge: %s in %s, %s in %s", gp, mm.GroupOf(gp), soccer, mm.GroupOf(soccer))
	}
	labels, err := servicegroup.Labels(ctx, k.pool, mm, []string{gp, soccer})
	if err != nil || labels[gp].Name != "The Gold Plaza" || labels[gp].MemberCount != 1 || labels[soccer].Name != "Soccer" || labels[soccer].MemberCount != 1 {
		t.Fatalf("each service is named by itself: %+v %v", labels, err)
	}
	// The same input carried by both (a decoder and a gateway of one programme) still merges.
	k.exec(`UPDATE service_member SET role='input' WHERE service_id=$1::uuid AND entity_id=$2::uuid`, gp, shared)
	mm, _ = servicegroup.Load(ctx, k.pool)
	if mm.GroupOf(gp) != minOf(gp, soccer) || mm.GroupOf(soccer) != minOf(gp, soccer) {
		t.Fatalf("a carried shared input merges: %s %s", mm.GroupOf(gp), mm.GroupOf(soccer))
	}
}

// The per-service endpoints that read through a Grouper answer for the whole merged service.
func TestEndpointsAnswerForTheMergedService(t *testing.T) {
	k := newKit(t)
	ctx := context.Background()
	in := k.entity("input_service", "Shared in")
	outA, outB := k.entity("output_service", "Out A"), k.entity("output_service", "Out B")
	a := k.service("Alpha "+k.tag, map[string]string{in: "input", outA: "output"})
	b := k.service("Alpha "+k.tag, map[string]string{in: "input", outB: "output"})
	solo := k.service("Solo "+k.tag, map[string]string{k.entity("source", "Solo in"): "source"})
	g := &servicegroup.Resolver{Q: k.pool}

	// Metrics: the blocks of all members, the shared input once, from either id.
	inv := metrics.PGInventory{Pool: k.pool, Groups: g}
	for _, id := range []string{a, b} {
		es, name, err := inv.ServiceEntities(ctx, id)
		if err != nil || name != "Alpha "+k.tag || len(es) != 3 {
			t.Fatalf("metrics blocks via %s: %d %q %v", id, len(es), name, err)
		}
	}
	if es, _, err := (metrics.PGInventory{Pool: k.pool}).ServiceEntities(ctx, a); err != nil || len(es) != 2 {
		t.Fatalf("without a Grouper a service is alone: %d %v", len(es), err)
	}
	if es, _, err := inv.ServiceEntities(ctx, solo); err != nil || len(es) != 1 {
		t.Fatalf("a service of one: %d %v", len(es), err)
	}

	// Alarm timeline: the entities of all members once, the name by the rule.
	at := alarmtimeline.PGStore{Pool: k.pool, Groups: g}
	facts, err := at.Entities(ctx, alarmtimeline.ScopeService, b)
	if err != nil || len(facts) != 3 {
		t.Fatalf("alarm timeline entities: %d %v", len(facts), err)
	}
	if info, err := at.Scope(ctx, alarmtimeline.ScopeService, b); err != nil || info.Name != "Alpha "+k.tag {
		t.Fatalf("scope: %+v %v", info, err)
	}

	// Timeline: the health changes of both members, marked with the service, once each; the band is the worst of the two.
	now := time.Now().UTC().Truncate(time.Second)
	k.exec(`INSERT INTO state_interval (subject_type, subject_id, state, from_at, to_at) VALUES
		('service',$1::uuid,'OK',$3,$4),('service',$1::uuid,'ALARM',$4,NULL),
		('service',$2::uuid,'OK',$3,NULL)`, a, b, now.Add(-3*time.Hour), now.Add(-time.Hour))
	calc := &sla.Store{Pool: k.pool}
	builder := &timeline.Builder{Pool: k.pool, Store: calc, Groups: g}
	res, err := builder.Build(ctx, b, timeline.Query{From: now.Add(-4 * time.Hour), To: now.Add(time.Minute), Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	services := map[string]int{}
	for _, it := range res.Items {
		if it.Kind == timeline.KindState && it.Sub == "service" {
			services[it.ServiceID]++
			if it.Service == "" {
				t.Errorf("a health change of a merged service names its service: %+v", it)
			}
		}
	}
	if services[a] != 2 || services[b] != 1 {
		t.Fatalf("health changes by service: %v (want 2 for the first, 1 for the second)", services)
	}
	for _, band := range res.Bands {
		if band.Cat == "ALARM" && band.From.Before(now.Add(-time.Hour)) {
			t.Fatalf("the alarm started an hour ago: %+v", band)
		}
	}
	// A timeline asked for a service that is alone has no service marks.
	solo2, err := (&timeline.Builder{Pool: k.pool, Store: calc, Groups: g}).Build(ctx, solo, timeline.Query{From: now.Add(-4 * time.Hour), To: now, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range solo2.Items {
		if it.ServiceID != "" {
			t.Errorf("a single service has no service marks: %+v", it)
		}
	}
	if _, err := builder.Build(ctx, "00000000-0000-0000-0000-000000000000", timeline.Query{From: now.Add(-time.Hour), To: now}); err != timeline.ErrNotFound {
		t.Fatalf("unknown service: %v", err)
	}
}

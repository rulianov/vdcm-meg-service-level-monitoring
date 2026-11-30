//go:build integration

package redstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/store"
)

// Run with: VDCM_TEST_DATABASE_URL=postgres://.../scratch go test -tags=integration -p 1 ./internal/redstore
// TestMigrateUpDownUp rolls every migration back: point it at a scratch database.

func dsn(t *testing.T) string {
	t.Helper()
	d := os.Getenv("VDCM_TEST_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	return d
}

type env struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	vdcmID string
	ents   map[string]string // native id -> entity uuid
	kinds  map[string]vdcm.Kind
}

func newEnv(t *testing.T) *env {
	t.Helper()
	d := dsn(t)
	ctx := context.Background()
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	e := &env{t: t, ctx: ctx, pool: pool, ents: map[string]string{}, kinds: map[string]vdcm.Kind{}}
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ($1,$2,8443) RETURNING id::text`,
		"red-"+hex.EncodeToString(b), fmt.Sprintf("10.252.%d.%d", b[0], b[1])).Scan(&e.vdcmID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, e.vdcmID) })
	return e
}

func (e *env) entity(kind vdcm.Kind, native string) string {
	e.t.Helper()
	var id string
	if err := e.pool.QueryRow(e.ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,$2,$3,$3) RETURNING id::text`,
		e.vdcmID, string(kind), native).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	e.ents[native], e.kinds[native] = id, kind
	return id
}

// ids is the Ref -> uuid map discovery would hand to FromInventory.
func (e *env) ids() map[vdcm.Ref]string {
	m := map[vdcm.Ref]string{}
	for n, id := range e.ents {
		m[vdcm.Ref{Kind: e.kinds[n], NativeID: n}] = id
	}
	return m
}

// lab creates the entities the groups of labGroups point at, with the same native ids.
func (e *env) lab() {
	e.entity(vdcm.KindSource, "src-a")
	e.entity(vdcm.KindSource, "src-b")
	e.entity(vdcm.KindProcessingService, "proc-1")
	e.entity(vdcm.KindInputService, "in-good")
	e.entity(vdcm.KindInputService, "in-jackpot")
	e.entity(vdcm.KindOutputService, "out-1")
}

func (e *env) replace(groups []vdcm.Group, complete bool, now time.Time) bool {
	e.t.Helper()
	gs, skipped := FromInventory(e.vdcmID, groups, e.ids(), now)
	if skipped != 0 {
		e.t.Fatalf("skipped %d", skipped)
	}
	tx, err := e.pool.Begin(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	changed, err := ReplaceDevice(e.ctx, tx, e.vdcmID, gs, complete, now)
	if err != nil {
		_ = tx.Rollback(e.ctx)
		e.t.Fatal(err)
	}
	if err := tx.Commit(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	return changed
}

func (e *env) load() []redgroup.Group {
	e.t.Helper()
	gs, err := Load(e.ctx, e.pool, Filter{VDCMIDs: []string{e.vdcmID}})
	if err != nil {
		e.t.Fatal(err)
	}
	return gs
}

func (e *env) count(q string, args ...any) (n int) {
	e.t.Helper()
	if err := e.pool.QueryRow(e.ctx, q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return
}

func (e *env) gid(owner string, l redgroup.Level) string { return redgroup.GroupID(e.ents[owner], l) }

func TestMigrateUpDownUp(t *testing.T) {
	d := dsn(t)
	ctx := context.Background()
	tables := []string{"redundancy_group", "redundancy_leg", "incident_path_state", "redundancy_shadow"}
	exists := func(tb string) bool {
		pool, err := store.Open(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		var reg *string
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, tb).Scan(&reg); err != nil {
			t.Fatal(err)
		}
		return reg != nil
	}
	if err := store.Rollback(ctx, d); err != nil {
		t.Fatal(err)
	}
	for _, tb := range tables {
		if exists(tb) {
			t.Errorf("%s survives the down migration", tb)
		}
	}
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	for _, tb := range tables {
		if !exists(tb) {
			t.Errorf("%s missing after up", tb)
		}
	}
	// and again after a full cycle
	if err := store.Rollback(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if v, pending, err := store.Current(ctx, d); err != nil || v < 29 || pending {
		t.Fatalf("version %d pending %v err %v", v, pending, err)
	}
}

func TestApplyWithGroupsRoundTrip(t *testing.T) {
	e := newEnv(t)
	e.lab()
	if !e.replace(labGroups(), true, t0) {
		t.Fatal("first write is a change")
	}
	got := e.load()
	if len(got) != 2 {
		t.Fatalf("%d groups", len(got))
	}
	want, _ := FromInventory(e.vdcmID, labGroups(), e.ids(), t0)
	for i := range want {
		want[i].ObservedAt = got[i].ObservedAt
		if !got[i].ObservedAt.Equal(t0) {
			t.Fatalf("observed_at %v", got[i].ObservedAt)
		}
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("round trip differs\n got %+v\nwant %+v", got[i], want[i])
		}
	}
	// ordered by id, legs by pos; the policy keeps unknown as nil
	if got[0].ID > got[1].ID {
		t.Fatal("not ordered by id")
	}
	// the lab golden shape
	var ts redgroup.Group
	for _, g := range got {
		if g.Level == redgroup.LevelInputTS {
			ts = g
		}
	}
	if ts.Policy.Mode != "Floating" || ts.Policy.Activation != "Always" || *ts.Policy.DelayMainToBackupS != 0 || *ts.Policy.DelayBackupToMainS != 10 ||
		len(ts.Legs) != 2 || *ts.Legs[0].Active != true || *ts.Legs[1].Active != false || *ts.Legs[1].Parent != 0 {
		t.Fatalf("%+v", ts)
	}
	// a second apply with the same content writes no structure
	if e.replace(labGroups(), true, t0.Add(5*time.Minute)) {
		t.Fatal("unchanged content reported as changed")
	}
	if len(e.load()) != 2 {
		t.Fatal("rows lost")
	}
}

func TestVirtualLegRoundTrip(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	var sa redgroup.Group
	for _, g := range e.load() {
		if g.Level == redgroup.LevelSvcAlternate {
			sa = g
		}
	}
	if len(sa.Legs) != 3 {
		t.Fatalf("%+v", sa)
	}
	v := sa.Legs[2]
	if v.Role != redgroup.RoleVirtual || v.EntityID != "" || v.AlternateID == nil || *v.AlternateID != 7 || v.Name != "virtual" {
		t.Fatalf("%+v", v)
	}
	if n := e.count(`SELECT count(*) FROM redundancy_leg WHERE group_id=$1 AND entity_id IS NULL`, sa.ID); n != 1 {
		t.Fatalf("a virtual leg is stored with a NULL entity, got %d", n)
	}
	// filters over a virtual leg do not trip on the NULL
	byLeg, err := Load(e.ctx, e.pool, Filter{LegEntityIDs: []string{e.ents["in-good"]}})
	if err != nil || len(byLeg) != 1 || byLeg[0].ID != sa.ID || len(byLeg[0].Legs) != 3 {
		t.Fatalf("%v %+v", err, byLeg)
	}
	// it survives a rewrite of unchanged content and ApplyState
	e.replace(labGroups(), true, t0.Add(time.Minute))
	res, err := ApplyState(e.ctx, e.pool, e.vdcmID, labGroups(), true, t0.Add(2*time.Minute))
	if err != nil || len(res.Mismatched) != 0 || res.Updated != 2 {
		t.Fatalf("%v %+v: a virtual leg must match by its alternate id", err, res)
	}
}

func TestConstraintRefusesNullEntityOnNonVirtualLeg(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	gid := e.gid("src-a", redgroup.LevelInputTS)
	for _, role := range []string{"main", "backup", "alternate", "merged"} {
		_, err := e.pool.Exec(e.ctx, `INSERT INTO redundancy_leg (group_id, pos, entity_id, role) VALUES ($1, 9, NULL, $2)`, gid, role)
		if err == nil {
			t.Fatalf("a %s leg with a NULL entity was accepted", role)
		}
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO redundancy_leg (group_id, pos, entity_id, role) VALUES ($1, 9, NULL, 'virtual')`, gid); err != nil {
		t.Fatalf("a virtual leg may have a NULL entity: %v", err)
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO redundancy_leg (group_id, pos, entity_id, role) VALUES ($1, 10, $2::uuid, 'bogus')`, gid, e.ents["src-b"]); err == nil {
		t.Fatal("an unknown role was accepted")
	}
	// ReplaceDevice refuses it before the database does
	tx, _ := e.pool.Begin(e.ctx)
	defer tx.Rollback(e.ctx) //nolint:errcheck
	bad := redgroup.Group{OwnerEntityID: e.ents["src-a"], Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect,
		Legs: []redgroup.Leg{{EntityID: e.ents["src-a"], Role: redgroup.RoleMain}, {Role: redgroup.RoleBackup}}}
	if _, err := ReplaceDevice(e.ctx, tx, e.vdcmID, []redgroup.Group{bad}, true, t0); err == nil {
		t.Fatal("a non-virtual leg without an entity must be an error")
	}
}

func TestRewriteWithAChangedLeg(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	tsID := e.gid("src-a", redgroup.LevelInputTS)
	var hashBefore string
	_ = e.pool.QueryRow(e.ctx, `SELECT content_hash FROM redundancy_group WHERE id=$1`, tsID).Scan(&hashBefore)
	// verdicts on both legs of the TS group
	if err := SetProgramme(e.ctx, e.pool, tsID, 1, "other"); err != nil {
		t.Fatal(err)
	}
	if err := SetProgramme(e.ctx, e.pool, tsID, 0, "same"); err != nil {
		t.Fatal(err)
	}
	// a third source becomes backup 2; the first backup stays
	e.entity(vdcm.KindSource, "src-c")
	gs := labGroups()
	gs[0].Legs = append(gs[0].Legs, vdcm.GroupLeg{Entity: vdcm.Ref{Kind: vdcm.KindSource, NativeID: "src-c"}, RawID: "src-c",
		Role: redgroup.RoleBackup, Index: 2, Parent: 0, AlternateID: -1, Active: bp(false)})
	gs[0].Legs[0].Active, gs[0].Legs[1].Active = bp(false), bp(true) // and the traffic moved
	if !e.replace(gs, true, t0.Add(time.Minute)) {
		t.Fatal("a changed leg set is a change")
	}
	var g redgroup.Group
	for _, x := range e.load() {
		if x.ID == tsID {
			g = x
		}
	}
	if len(g.Legs) != 3 || g.Legs[2].EntityID != e.ents["src-c"] || g.Legs[2].Index != 2 || *g.Legs[1].Active != true || *g.Legs[0].Active != false {
		t.Fatalf("%+v", g.Legs)
	}
	var hashAfter string
	_ = e.pool.QueryRow(e.ctx, `SELECT content_hash FROM redundancy_group WHERE id=$1`, tsID).Scan(&hashAfter)
	if hashAfter == hashBefore || hashAfter != ContentHash(g) {
		t.Fatal("content hash not rewritten")
	}
	// legs that are still the same endpoint keep their verdict; the new one has none
	if g.Legs[0].Programme != "same" || g.Legs[1].Programme != "other" || g.Legs[2].Programme != "" {
		t.Fatalf("programmes carried over wrongly: %+v", g.Legs)
	}
	if !g.ObservedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("observed_at %v", g.ObservedAt)
	}
	// shrink back: removing a leg leaves no stale position
	if !e.replace(labGroups(), true, t0.Add(2*time.Minute)) {
		t.Fatal("change")
	}
	for _, x := range e.load() {
		if x.ID == tsID && len(x.Legs) != 2 {
			t.Fatalf("%+v", x.Legs)
		}
	}
	if n := e.count(`SELECT count(*) FROM redundancy_leg WHERE group_id=$1`, tsID); n != 2 {
		t.Fatalf("%d legs", n)
	}
}

func TestSetProgrammeSurvivesReplaceDeviceOfUnchangedContent(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	tsID := e.gid("src-a", redgroup.LevelInputTS)
	if err := SetProgramme(e.ctx, e.pool, tsID, 1, "other"); err != nil {
		t.Fatal(err)
	}
	// same structure, the flags moved
	gs := labGroups()
	gs[0].Legs[0].Active, gs[0].Legs[1].Active = bp(false), bp(true)
	gs[0].Legs[1].State = "Active"
	if e.replace(gs, true, t0.Add(time.Minute)) {
		t.Fatal("flags only: not a change")
	}
	for _, g := range e.load() {
		if g.ID != tsID {
			continue
		}
		if g.Legs[1].Programme != "other" {
			t.Fatalf("the programme verdict was lost: %+v", g.Legs[1])
		}
		if *g.Legs[0].Active || !*g.Legs[1].Active || g.Legs[1].State != "Active" || !g.ObservedAt.Equal(t0.Add(time.Minute)) {
			t.Fatalf("flags not refreshed: %+v", g)
		}
	}
	// validation and errors
	if err := SetProgramme(e.ctx, e.pool, tsID, 1, "maybe"); err == nil {
		t.Fatal("bad value accepted")
	}
	if err := SetProgramme(e.ctx, e.pool, tsID, 9, "same"); !errors.Is(err, ErrNoLeg) {
		t.Fatalf("%v", err)
	}
	if err := SetProgramme(e.ctx, e.pool, "nope:input_ts", 0, ""); !errors.Is(err, ErrNoLeg) {
		t.Fatalf("%v", err)
	}
	if err := SetProgramme(e.ctx, e.pool, tsID, 1, "other"); err != nil { // same value again is not an error
		t.Fatal(err)
	}
	if err := SetProgramme(e.ctx, e.pool, tsID, 1, ""); err != nil {
		t.Fatal(err)
	}
}

func TestIncompleteKeepsRowsAndCompleteDeletes(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	// a failed list: nothing deleted, nothing written, whatever the groups say
	if e.replace(nil, false, t0.Add(time.Minute)) {
		t.Fatal("incomplete must not change anything")
	}
	gs := labGroups()[:1]
	gs[0].Legs[0].Active = bp(false)
	if e.replace(gs, false, t0.Add(time.Minute)) {
		t.Fatal("incomplete must not change anything")
	}
	got := e.load()
	if len(got) != 2 || !got[0].ObservedAt.Equal(t0) || *got[0].Legs[0].Active == false && got[0].Level == redgroup.LevelInputTS {
		t.Fatalf("incomplete wrote: %+v", got)
	}
	// a complete list without the svc group deletes exactly that one (and its legs)
	if !e.replace(labGroups()[:1], true, t0.Add(2*time.Minute)) {
		t.Fatal("deletion is a change")
	}
	got = e.load()
	if len(got) != 1 || got[0].Level != redgroup.LevelInputTS {
		t.Fatalf("%+v", got)
	}
	if n := e.count(`SELECT count(*) FROM redundancy_leg l JOIN redundancy_group g ON g.id=l.group_id WHERE g.vdcm_id::text=$1`, e.vdcmID); n != 2 {
		t.Fatalf("%d legs", n)
	}
	if n := e.count(`SELECT count(*) FROM redundancy_leg WHERE group_id NOT IN (SELECT id FROM redundancy_group)`); n != 0 {
		t.Fatalf("%d orphan legs", n)
	}
	// an empty complete list deletes the rest
	e.replace(nil, true, t0.Add(3*time.Minute))
	if len(e.load()) != 0 {
		t.Fatal("not deleted")
	}
}

func TestReplaceDeviceOnlyTouchesItsOwnDevice(t *testing.T) {
	a, b := newEnv(t), newEnv(t)
	a.lab()
	b.lab()
	a.replace(labGroups(), true, t0)
	b.replace(labGroups(), true, t0)
	a.replace(nil, true, t0.Add(time.Minute))
	if len(a.load()) != 0 || len(b.load()) != 2 {
		t.Fatalf("a %d b %d", len(a.load()), len(b.load()))
	}
}

func TestEntityRemovalCascades(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	tsID := e.gid("src-a", redgroup.LevelInputTS)
	saID := e.gid("proc-1", redgroup.LevelSvcAlternate)
	// a leg entity goes: its leg row goes (the database cascade) ...
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM entity WHERE id=$1::uuid`, e.ents["src-b"]); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM redundancy_leg WHERE group_id=$1`, tsID); n != 1 {
		t.Fatalf("%d legs left", n)
	}
	// ... an owner goes: its group and legs go
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM entity WHERE id=$1::uuid`, e.ents["proc-1"]); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM redundancy_group WHERE id=$1`, saID); n != 0 {
		t.Fatal("group survives its owner")
	}
	if n := e.count(`SELECT count(*) FROM redundancy_leg WHERE group_id=$1`, saID); n != 0 {
		t.Fatal("legs survive their group")
	}
	// and the device goes with everything
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM vdcm WHERE id=$1::uuid`, e.vdcmID); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM redundancy_group WHERE vdcm_id=$1::uuid`, e.vdcmID); n != 0 {
		t.Fatal("groups survive their device")
	}
}

func TestDropForEntitiesRemovesWholeGroups(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	// a soft-removed leg entity takes its whole group (no hole in the positions)
	n, err := DropForEntities(e.ctx, e.pool, []string{e.ents["in-jackpot"]})
	if err != nil || n != 1 {
		t.Fatalf("%v %d", err, n)
	}
	got := e.load()
	if len(got) != 1 || got[0].Level != redgroup.LevelInputTS {
		t.Fatalf("%+v", got)
	}
	if n, err := DropForEntities(e.ctx, e.pool, nil); err != nil || n != 0 {
		t.Fatalf("%v %d", err, n)
	}
	if n, err := DropForEntities(e.ctx, e.pool, []string{e.ents["src-a"]}); err != nil || n != 1 {
		t.Fatalf("%v %d: owner", err, n)
	}
}

func TestLoadFilters(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	other := newEnv(t)
	other.lab()
	other.replace(labGroups(), true, t0)
	tsID, saID := e.gid("src-a", redgroup.LevelInputTS), e.gid("proc-1", redgroup.LevelSvcAlternate)
	check := func(name string, f Filter, want ...string) {
		t.Helper()
		gs, err := Load(e.ctx, e.pool, f)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, g := range gs {
			ids = append(ids, g.ID)
		}
		if !reflect.DeepEqual(ids, want) && !(len(ids) == 0 && len(want) == 0) {
			t.Errorf("%s: %v, want %v", name, ids, want)
		}
	}
	both := []string{tsID, saID}
	if both[0] > both[1] {
		both[0], both[1] = both[1], both[0]
	}
	check("vdcm", Filter{VDCMIDs: []string{e.vdcmID}}, both...)
	check("group", Filter{GroupIDs: []string{saID}}, saID)
	check("owner", Filter{OwnerEntityIDs: []string{e.ents["src-a"]}}, tsID)
	check("leg entity (backup)", Filter{LegEntityIDs: []string{e.ents["src-b"]}}, tsID)
	check("leg entity (main)", Filter{LegEntityIDs: []string{e.ents["in-good"]}}, saID)
	check("combined", Filter{VDCMIDs: []string{e.vdcmID}, LegEntityIDs: []string{e.ents["src-b"]}}, tsID)
	check("combined, no match", Filter{OwnerEntityIDs: []string{e.ents["src-a"]}, GroupIDs: []string{saID}})
	check("unknown", Filter{GroupIDs: []string{"nope"}})
	gs, _ := Load(e.ctx, e.pool, Filter{LegEntityIDs: []string{e.ents["src-b"]}})
	if len(gs[0].Legs) != 2 {
		t.Fatalf("a group is returned whole: %+v", gs[0].Legs)
	}
}

func (e *env) legActive(gid string) (act []*bool, state []string, obs time.Time) {
	e.t.Helper()
	for _, g := range e.load() {
		if g.ID != gid {
			continue
		}
		for _, l := range g.Legs {
			act, state = append(act, l.Active), append(state, l.State)
		}
		obs = g.ObservedAt
	}
	return
}

func TestApplyStateUpdatesFlags(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	tsID, saID := e.gid("src-a", redgroup.LevelInputTS), e.gid("proc-1", redgroup.LevelSvcAlternate)
	var hashBefore, hashSA string
	_ = e.pool.QueryRow(e.ctx, `SELECT content_hash FROM redundancy_group WHERE id=$1`, tsID).Scan(&hashBefore)
	_ = e.pool.QueryRow(e.ctx, `SELECT content_hash FROM redundancy_group WHERE id=$1`, saID).Scan(&hashSA)
	_ = SetProgramme(e.ctx, e.pool, tsID, 1, "other")

	// What the fast loop sees: Entity zero, RawID set, the traffic on the backup, in another leg order for the svc group.
	fast := labGroups()
	for i := range fast {
		for j := range fast[i].Legs {
			fast[i].Legs[j].Entity = vdcm.Ref{}
		}
	}
	fast[0].Legs[0].Active, fast[0].Legs[1].Active = bp(false), bp(true)
	fast[1].Legs[0].Active, fast[1].Legs[0].State = bp(false), "Inactive"
	fast[1].Legs[1].Active, fast[1].Legs[1].State = bp(true), "Active"
	fast[1].Legs[2].Active = nil
	now := t0.Add(30 * time.Second)
	res, err := ApplyState(e.ctx, e.pool, e.vdcmID, fast, true, now)
	if err != nil || res.Updated != 2 || len(res.Mismatched) != 0 {
		t.Fatalf("%v %+v", err, res)
	}
	if res.Changed == 0 { // the carrying leg moved: the caller starts the path engine
		t.Fatalf("a moved carrying leg is not reported: %+v", res)
	}
	act, _, obs := e.legActive(tsID)
	if *act[0] || !*act[1] || !obs.Equal(now) {
		t.Fatalf("%v %v", act, obs)
	}
	act, st, _ := e.legActive(saID)
	if *act[0] || !*act[1] || act[2] != nil || st[0] != "Inactive" || st[1] != "Active" {
		t.Fatalf("%v %v", act, st)
	}
	// structure, hash and programme are untouched
	var h1, h2 string
	_ = e.pool.QueryRow(e.ctx, `SELECT content_hash FROM redundancy_group WHERE id=$1`, tsID).Scan(&h1)
	_ = e.pool.QueryRow(e.ctx, `SELECT content_hash FROM redundancy_group WHERE id=$1`, saID).Scan(&h2)
	if h1 != hashBefore || h2 != hashSA {
		t.Fatal("ApplyState changed a content hash")
	}
	for _, g := range e.load() {
		if g.ID == tsID && g.Legs[1].Programme != "other" {
			t.Fatal("programme touched")
		}
	}
	// a steady state refreshes the time and writes no leg tuples
	var xminLegs string
	_ = e.pool.QueryRow(e.ctx, `SELECT string_agg(xmin::text, ',' ORDER BY group_id, pos) FROM redundancy_leg l JOIN redundancy_group g ON g.id=l.group_id WHERE g.vdcm_id::text=$1`, e.vdcmID).Scan(&xminLegs)
	now2 := now.Add(30 * time.Second)
	if res, err = ApplyState(e.ctx, e.pool, e.vdcmID, fast, true, now2); err != nil || res.Updated != 2 || res.Changed != 0 {
		t.Fatalf("%v %+v (a steady state changes no leg)", err, res)
	}
	var xminLegs2 string
	_ = e.pool.QueryRow(e.ctx, `SELECT string_agg(xmin::text, ',' ORDER BY group_id, pos) FROM redundancy_leg l JOIN redundancy_group g ON g.id=l.group_id WHERE g.vdcm_id::text=$1`, e.vdcmID).Scan(&xminLegs2)
	if xminLegs != xminLegs2 {
		t.Fatal("unchanged flags rewrote leg rows")
	}
	if _, _, obs = e.legActive(tsID); !obs.Equal(now2) {
		t.Fatalf("observed_at %v", obs)
	}
	// an older reading never overwrites a newer one
	back := labGroups() // main active again
	for i := range back {
		for j := range back[i].Legs {
			back[i].Legs[j].Entity = vdcm.Ref{}
		}
	}
	if res, err = ApplyState(e.ctx, e.pool, e.vdcmID, back, true, now2.Add(-time.Hour)); err != nil || res.Updated != 0 {
		t.Fatalf("%v %+v", err, res)
	}
	if act, _, obs = e.legActive(tsID); *act[0] || !*act[1] || !obs.Equal(now2) {
		t.Fatal("an older reading overwrote a newer one")
	}
	// a group missing from the state is untouched, and not reported
	only := fast[:1]
	if res, err = ApplyState(e.ctx, e.pool, e.vdcmID, only, false, now2.Add(time.Minute)); err != nil || res.Updated != 1 || len(res.Mismatched) != 0 {
		t.Fatalf("%v %+v", err, res)
	}
	if _, _, obs = e.legActive(saID); !obs.Equal(now2) {
		t.Fatalf("an absent group was touched: %v", obs)
	}
	// nothing at all: no write, no error
	if res, err = ApplyState(e.ctx, e.pool, e.vdcmID, nil, true, now2); err != nil || res.Updated != 0 {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestApplyStateReportsMismatchAndNeverRepairs(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	tsID := e.gid("src-a", redgroup.LevelInputTS)
	saID := e.gid("proc-1", redgroup.LevelSvcAlternate)
	rows := func() (g, l int) {
		return e.count(`SELECT count(*) FROM redundancy_group`), e.count(`SELECT count(*) FROM redundancy_leg`)
	}
	g0, l0 := rows()

	fast := labGroups()
	for i := range fast {
		for j := range fast[i].Legs {
			fast[i].Legs[j].Entity = vdcm.Ref{}
		}
	}
	// the device grew a backup (ts group), and the svc group is unchanged
	fast[0].Legs = append(fast[0].Legs, vdcm.GroupLeg{RawID: "src-new", Role: redgroup.RoleBackup, Index: 2, Parent: 0, AlternateID: -1, Active: bp(true)})
	fast[0].Legs[0].Active = bp(false)
	fast[1].Legs[0].Active = bp(false)
	now := t0.Add(time.Minute)
	res, err := ApplyState(e.ctx, e.pool, e.vdcmID, fast, true, now)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Mismatched, []string{tsID}) || res.Updated != 1 {
		t.Fatalf("%+v", res)
	}
	// the mismatched group is left exactly as it was (flags too), the other one is updated
	if act, _, obs := e.legActive(tsID); !*act[0] || !obs.Equal(t0) {
		t.Fatalf("a mismatched group was written: %v %v", act, obs)
	}
	if act, _, _ := e.legActive(saID); *act[0] {
		t.Fatal("the matching group was not updated")
	}
	// a backup replaced by another one: also a mismatch
	fast = labGroups()
	for i := range fast {
		for j := range fast[i].Legs {
			fast[i].Legs[j].Entity = vdcm.Ref{}
		}
	}
	fast[0].Legs[1].RawID = "src-other"
	if res, err = ApplyState(e.ctx, e.pool, e.vdcmID, fast[:1], true, now); err != nil || !reflect.DeepEqual(res.Mismatched, []string{tsID}) || res.Updated != 0 {
		t.Fatalf("%v %+v", err, res)
	}
	// a group the store does not have: reported by its stored id when the owner entity is known
	e.entity(vdcm.KindOutputService, "out-2")
	ghost := vdcm.Group{Owner: vdcm.Ref{Kind: vdcm.KindOutputService, NativeID: "out-2"}, Level: redgroup.LevelOutAlternate, Selection: redgroup.SelectionSelect,
		Legs: []vdcm.GroupLeg{{RawID: "x", Role: redgroup.RoleMain, Parent: -1, AlternateID: 0}, {RawID: "y", Role: redgroup.RoleBackup, Parent: 0, AlternateID: -1}}}
	unknown := ghost
	unknown.Owner = vdcm.Ref{Kind: vdcm.KindOutputService, NativeID: "not-an-entity"}
	res, err = ApplyState(e.ctx, e.pool, e.vdcmID, []vdcm.Group{ghost, unknown}, true, now)
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := []string{redgroup.GroupID(e.ents["out-2"], redgroup.LevelOutAlternate), "output_service/not-an-entity:out_alternate"}
	if wantIDs[0] > wantIDs[1] {
		wantIDs[0], wantIDs[1] = wantIDs[1], wantIDs[0]
	}
	if !reflect.DeepEqual(res.Mismatched, wantIDs) || res.Updated != 0 {
		t.Fatalf("%+v want %v", res, wantIDs)
	}
	// never creates or deletes
	if g1, l1 := rows(); g1 != g0 || l1 != l0 {
		t.Fatalf("rows changed: groups %d->%d legs %d->%d", g0, g1, l0, l1)
	}
	// a device with other groups is not matched
	other := newEnv(t)
	other.lab()
	if res, err = ApplyState(e.ctx, e.pool, other.vdcmID, labGroups(), true, now); err != nil || res.Updated != 0 || len(res.Mismatched) != 2 {
		t.Fatalf("a device must only see its own groups: %v %+v", err, res)
	}
}

func TestShadowWriteAndPrune(t *testing.T) {
	e := newEnv(t)
	ctx := e.ctx
	if _, err := e.pool.Exec(ctx, `DELETE FROM redundancy_shadow`); err != nil {
		t.Fatal(err)
	}
	var svc string
	if err := e.pool.QueryRow(ctx, `INSERT INTO service (name) VALUES ('shadow-svc') RETURNING id::text`).Scan(&svc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, svc) })
	now := time.Now().UTC().Truncate(time.Microsecond)
	recs := []redgroup.ShadowRecord{
		{RunAt: now.Add(-8 * 24 * time.Hour), Scope: "membership", ServiceID: svc, Subject: "old", Change: "keep", Detail: map[string]any{"membersBefore": 3, "devices": []string{"a", "b"}}},
		{RunAt: now.Add(-2 * time.Hour), Scope: "path", Subject: "recent", Change: "same"},
		{Scope: "alarm", Subject: "now", Change: "raise", Detail: map[string]any{"key": "red|lost|g|e"}},
		{RunAt: now.Add(-6 * 24 * time.Hour), Scope: "relation", Subject: "six days", Change: "add"},
	}
	if err := WriteShadow(ctx, e.pool, recs); err != nil {
		t.Fatal(err)
	}
	if err := WriteShadow(ctx, e.pool, nil); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM redundancy_shadow`).Scan(&n)
	if n != 4 {
		t.Fatalf("%d records", n)
	}
	var sid *string
	var detail string
	var runAt time.Time
	if err := e.pool.QueryRow(ctx, `SELECT service_id::text, detail::text, run_at FROM redundancy_shadow WHERE subject='old'`).Scan(&sid, &detail, &runAt); err != nil {
		t.Fatal(err)
	}
	if sid == nil || *sid != svc || !runAt.Equal(recs[0].RunAt) || detail != `{"devices": ["a", "b"], "membersBefore": 3}` {
		t.Fatalf("%v %q %v", sid, detail, runAt)
	}
	var nilSvc *string
	var emptyDetail string
	var dbNow time.Time
	_ = e.pool.QueryRow(ctx, `SELECT service_id::text, detail::text, run_at FROM redundancy_shadow WHERE subject='recent'`).Scan(&nilSvc, &emptyDetail, &runAt)
	_ = e.pool.QueryRow(ctx, `SELECT run_at FROM redundancy_shadow WHERE subject='now'`).Scan(&dbNow)
	if nilSvc != nil || emptyDetail != `{}` || time.Since(dbNow) > time.Minute || time.Since(dbNow) < -time.Minute {
		t.Fatalf("%v %q %v: an empty service is NULL, a zero RunAt is the database time", nilSvc, emptyDetail, dbNow)
	}
	// a bad scope is refused and nothing of that batch is written
	if err := WriteShadow(ctx, e.pool, []redgroup.ShadowRecord{{Scope: "x", Subject: "bad", Change: "same"}}); err == nil {
		t.Fatal("bad scope accepted")
	}
	// prune: 7 days
	pruned, err := PruneShadow(ctx, e.pool, 7*24*time.Hour)
	if err != nil || pruned != 1 {
		t.Fatalf("%v %d", err, pruned)
	}
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM redundancy_shadow`).Scan(&n)
	if n != 3 {
		t.Fatalf("%d left", n)
	}
	if pruned, err = PruneShadow(ctx, e.pool, 7*24*time.Hour); err != nil || pruned != 0 {
		t.Fatalf("%v %d", err, pruned)
	}
	if pruned, err = PruneShadow(ctx, e.pool, time.Hour); err != nil || pruned != 2 {
		t.Fatalf("%v %d", err, pruned)
	}
	// the service delete does not need the shadow rows gone first
	if _, err := e.pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, svc); err != nil {
		t.Fatal(err)
	}
}

// The loop against the real store: it writes flags, leaves the state alone on an error, and asks for a discovery on a mismatch.
func TestLoopWritesFlagsThroughApplyState(t *testing.T) {
	e := newEnv(t)
	e.lab()
	e.replace(labGroups(), true, t0)
	tsID := e.gid("src-a", redgroup.LevelInputTS)
	clk := clock.NewFake(t0.Add(time.Minute))
	fast := labGroups()
	for i := range fast {
		for j := range fast[i].Legs {
			fast[i].Legs[j].Entity = vdcm.Ref{}
		}
	}
	fast[0].Legs[0].Active, fast[0].Legs[1].Active = bp(false), bp(true)
	rd := &fakeReader{state: vdcm.RedundancyState{Groups: fast, GroupsComplete: true}}
	var triggers []string
	l := &Loops{
		Store:   &Store{Pool: e.pool, Clock: clk},
		Reader:  func(context.Context, string) (Reader, error) { return rd, nil },
		Trigger: func(id string) { triggers = append(triggers, id) },
		spread:  func(string, time.Duration) time.Duration { return 0 },
	}
	l.runOnce(e.ctx, e.vdcmID)
	act, _, obs := e.legActive(tsID)
	if *act[0] || !*act[1] || !obs.Equal(clk.Now()) {
		t.Fatalf("%v %v", act, obs)
	}
	// unreachable: the stored state stays
	rd.err = vdcm.ErrUnreachable
	rd.state.Groups = labGroups()
	clk.Advance(30 * time.Second)
	l.runOnce(e.ctx, e.vdcmID)
	act, _, obs2 := e.legActive(tsID)
	if *act[0] || !*act[1] || !obs2.Equal(obs) {
		t.Fatal("an unreachable device changed the stored state")
	}
	// a mismatch triggers a discovery once
	rd.err = nil
	rd.state.Groups = append([]vdcm.Group(nil), fast...)
	rd.state.Groups[0].Legs = append(append([]vdcm.GroupLeg(nil), fast[0].Legs...), vdcm.GroupLeg{RawID: "new", Role: redgroup.RoleBackup, Index: 2, Parent: 0, AlternateID: -1})
	clk.Advance(30 * time.Second)
	l.runOnce(e.ctx, e.vdcmID)
	if !reflect.DeepEqual(triggers, []string{e.vdcmID}) {
		t.Fatalf("%v", triggers)
	}
	clk.Advance(30 * time.Second)
	l.runOnce(e.ctx, e.vdcmID)
	if len(triggers) != 1 {
		t.Fatal("rate limit")
	}
}

// A stored out_alternate group that learns the output service's policy (first read of OutputServices after a deploy) is
// rewritten once: the policy column and the loaded group carry it, the leg programme verdicts survive, and the next
// identical apply writes nothing. A failed read must not erase it: ReplaceDevice with complete=false keeps the row.
func TestOutAlternatePolicyIsLearnedRewrittenAndKept(t *testing.T) {
	e := newEnv(t)
	e.lab()
	owner := e.gid("out-1", redgroup.LevelOutAlternate)
	if !e.replace([]vdcm.Group{outAlternateGroup(redgroup.Policy{})}, true, t0) {
		t.Fatal("first write is a change")
	}
	if err := SetProgramme(e.ctx, e.pool, owner, 1, "other"); err != nil {
		t.Fatal(err)
	}
	var before string
	_ = e.pool.QueryRow(e.ctx, `SELECT content_hash FROM redundancy_group WHERE id=$1`, owner).Scan(&before)

	learned := redgroup.Policy{Mode: "Revertive", DelayMainToBackupS: ip(3), DelayBackupToMainS: ip(45)}
	if !e.replace([]vdcm.Group{outAlternateGroup(learned)}, true, t0.Add(5*time.Minute)) {
		t.Fatal("learning the policy must rewrite the group")
	}
	var after string
	var raw []byte
	_ = e.pool.QueryRow(e.ctx, `SELECT content_hash, policy FROM redundancy_group WHERE id=$1`, owner).Scan(&after, &raw)
	if after == before {
		t.Error("content_hash unchanged")
	}
	for _, g := range e.load() {
		if g.ID != owner {
			continue
		}
		if g.Policy.Mode != "Revertive" || *g.Policy.DelayMainToBackupS != 3 || *g.Policy.DelayBackupToMainS != 45 || g.Policy.Activation != "" {
			t.Errorf("loaded policy %+v (column %s)", g.Policy, raw)
		}
		if g.Legs[1].Programme != "other" {
			t.Errorf("programme verdict lost: %+v", g.Legs[1])
		}
	}
	if e.replace([]vdcm.Group{outAlternateGroup(learned)}, true, t0.Add(10*time.Minute)) {
		t.Error("an identical apply must write no structure")
	}
	// A read that failed (GroupsComplete false) leaves the learned policy alone.
	if e.replace([]vdcm.Group{outAlternateGroup(redgroup.Policy{})}, false, t0.Add(15*time.Minute)) {
		t.Error("an incomplete read must write nothing")
	}
	for _, g := range e.load() {
		if g.ID == owner && g.Policy.Mode != "Revertive" {
			t.Errorf("policy erased by an incomplete read: %+v", g.Policy)
		}
	}
}

//go:build integration

package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

type rig struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	app  *discovery.Applier
	syn  *Syncer
	clk  *clock.Fake
	id   string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	d := os.Getenv("VDCM_TEST_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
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
	clk := clock.NewFake(time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC))
	r := &rig{t: t, ctx: ctx, pool: pool, clk: clk, app: &discovery.Applier{Pool: pool, Clock: clk}, syn: &Syncer{Pool: pool, Clock: clk}}
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ($1,$2,8443) RETURNING id::text`,
		"svc-"+hex.EncodeToString(b), fmt.Sprintf("10.253.%d.%d", b[0], b[1])).Scan(&r.id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE anchor_key LIKE $1`, r.id+":%")
		_, _ = pool.Exec(ctx, `DELETE FROM event WHERE vdcm_id::text=$1`, r.id)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, r.id)
	})
	return r
}

func (r *rig) discover(es []vdcm.Entity, ed []vdcm.Edge) {
	r.t.Helper()
	r.clk.Advance(time.Minute)
	if _, err := r.app.Apply(r.ctx, r.id, vdcm.Inventory{Entities: es, Edges: ed}, nil); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) sync() SyncResult {
	r.t.Helper()
	res, err := r.syn.Sync(r.ctx, r.id)
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *rig) services() map[string]string { // anchor -> name
	rows, err := r.pool.Query(r.ctx, `SELECT anchor_key, name FROM service WHERE anchor_key LIKE $1 AND retired_at IS NULL`, r.id+":%")
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var a, n string
		_ = rows.Scan(&a, &n)
		out[a[len(r.id)+1:]] = n
	}
	return out
}

func (r *rig) serviceID(anchor string) (id string) {
	_ = r.pool.QueryRow(r.ctx, `SELECT id::text FROM service WHERE anchor_key=$1 AND retired_at IS NULL`, r.id+":"+anchor).Scan(&id)
	return
}

func TestServiceIdentityAcrossDiscoveries(t *testing.T) {
	r := newRig(t)
	es, ed := gateway()
	r.discover(es, ed)

	res := r.sync()
	if res.Created != 2 || res.Retired != 0 {
		t.Fatalf("%+v", res)
	}
	if got := r.services(); got["o1"] != "Skiff Action" || got["o2"] != "Skiff Comedy" || len(got) != 2 {
		t.Fatalf("%v", got)
	}
	var members int
	_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FROM service_member m JOIN service s ON s.id=m.service_id WHERE s.anchor_key=$1`, r.id+":o1").Scan(&members)
	if members != 4 { // input service, output service, source, output TS
		t.Fatalf("members = %d", members)
	}

	// Nothing changed: nothing is written.
	var before string
	_ = r.pool.QueryRow(r.ctx, `SELECT string_agg(xmin::text, ',' ORDER BY anchor_key) FROM service WHERE anchor_key LIKE $1`, r.id+":%").Scan(&before)
	if res := r.sync(); res.Changed() || res.Unchanged != 2 {
		t.Fatalf("a second sync must change nothing: %+v", res)
	}
	var after string
	_ = r.pool.QueryRow(r.ctx, `SELECT string_agg(xmin::text, ',' ORDER BY anchor_key) FROM service WHERE anchor_key LIKE $1`, r.id+":%").Scan(&after)
	if before != after {
		t.Fatal("an unchanged sync rewrote service rows")
	}

	// A rename keeps the service id.
	id1 := r.serviceID("o1")
	es2, ed2 := gateway()
	es2[5].Name = "Skiff Action HD" // output service o1
	es2[1].Name = "Skiff Action HD"
	r.discover(es2, ed2)
	if res := r.sync(); res.Updated != 1 {
		t.Fatalf("%+v", res)
	}
	if r.serviceID("o1") != id1 {
		t.Fatal("a rename must keep the service id")
	}
	if got := r.services()["o1"]; got != "Skiff Action HD" {
		t.Fatalf("derived names follow the device: %q", got)
	}

	// An operator's name is not overwritten.
	if _, err := r.pool.Exec(r.ctx, `UPDATE service SET name='Premier Sport', name_source='operator' WHERE id::text=$1`, id1); err != nil {
		t.Fatal(err)
	}
	es2[5].Name = "Renamed again"
	r.discover(es2, ed2)
	r.sync()
	if got := r.services()["o1"]; got != "Premier Sport" {
		t.Fatalf("the operator's name must win: %q", got)
	}

	// A new smaller output id changes the anchor: the service is matched by member overlap and keeps its id.
	es3, ed3 := gateway()
	extra := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "o0", Name: "Skiff Action alt"}
	es3 = append(es3, extra)
	ed3 = append(ed3,
		vdcm.Edge{From: vdcm.Ref{Kind: vdcm.KindOutputTS, NativeID: "O"}, To: extra.Ref(), Kind: vdcm.EdgeContains},
		vdcm.Edge{From: vdcm.Ref{Kind: vdcm.KindInputService, NativeID: "i1"}, To: extra.Ref(), Kind: vdcm.EdgeRoutes})
	r.discover(es3, ed3)
	if res := r.sync(); res.Created != 0 || res.Retired != 0 {
		t.Fatalf("a changed anchor must not create a new service: %+v", res)
	}
	if r.serviceID("o0") != id1 {
		t.Fatal("the service must keep its id when its anchor moves")
	}

	// Removing everything retires the services after discovery drops the entities (two cycles).
	r.discover(nil, nil)
	r.discover(nil, nil)
	if res := r.sync(); res.Retired != 2 {
		t.Fatalf("%+v", res)
	}
	if len(r.services()) != 0 {
		t.Fatal("retired services must not be listed")
	}
	var retired int
	_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FROM service WHERE anchor_key LIKE $1 AND retired_at IS NOT NULL`, r.id+":%").Scan(&retired)
	if retired != 2 {
		t.Fatalf("history is kept: %d", retired)
	}
}

// roles returns the member roles of a service of the rig's device, by entity native id.
func (r *rig) roles(anchor string) map[string]string {
	r.t.Helper()
	rows, err := r.pool.Query(r.ctx, `SELECT e.native_id, m.role FROM service_member m JOIN service s ON s.id=m.service_id
		JOIN entity e ON e.id=m.entity_id WHERE s.anchor_key=$1 AND s.retired_at IS NULL`, r.id+":"+anchor)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var n, role string
		if err := rows.Scan(&n, &role); err != nil {
			r.t.Fatal(err)
		}
		out[n] = role
	}
	return out
}

func groupsModel(context.Context) string { return "groups" }

// goldPlazaStage returns the lab shape of "The Gold Plaza" (see goldPlaza in build_test.go) in stages: 0 the main chain
// only, 1 plus the TS backup and the Jackpot backup input, 2 plus Soccer (its own pass-through service, and the
// alternate feeder of the output service).
func goldPlazaStage(stage int) ([]vdcm.Entity, []vdcm.Edge) {
	es, ed := goldPlaza(false)
	var keepE = map[string]bool{"SG": true, "isGP": true, "pGP": true, "prGP": true, "o26007": true, "T26007": true}
	var keepEd = map[vdcm.EdgeKind]bool{vdcm.EdgeContains: true, vdcm.EdgeProcesses: true, vdcm.EdgeRoutes: true}
	if stage >= 1 {
		for _, id := range []string{"SGB", "SJ", "isJ"} {
			keepE[id] = true
		}
	}
	if stage >= 2 {
		for _, id := range []string{"SS", "isS", "oSoccer", "TSoccer"} {
			keepE[id] = true
		}
	}
	var oe []vdcm.Entity
	for _, x := range es {
		if keepE[x.NativeID] {
			oe = append(oe, x)
		}
	}
	var od []vdcm.Edge
	for _, x := range ed {
		if !keepE[x.From.NativeID] || !keepE[x.To.NativeID] {
			continue
		}
		if keepEd[x.Kind] || stage >= 1 && (x.Kind == vdcm.EdgeTSBackup || x.Kind == vdcm.EdgeBackup) || stage >= 2 && x.Kind == vdcm.EdgeAlternate {
			od = append(od, x)
		}
	}
	return oe, od
}

// Groups mode: adding a leg (a TS backup, a backup input service, an alternate feeder with a service of its own) keeps
// the id of the service it protects; legs are written as members with the role leg; a leg that is a service of its own
// is one, and the owner does not absorb it.
func TestGroupsModelKeepsIDsWhenALegIsAdded(t *testing.T) {
	r := newRig(t)
	r.syn.Model = groupsModel

	es, ed := goldPlazaStage(0)
	r.discover(es, ed)
	if res := r.sync(); res.Created != 1 {
		t.Fatalf("%+v", res)
	}
	gp := r.serviceID("o26007")
	if gp == "" {
		t.Fatalf("services: %v", r.services())
	}

	// A TS backup and the Jackpot backup input service: the same service, with three leg members.
	es, ed = goldPlazaStage(1)
	r.discover(es, ed)
	if res := r.sync(); res.Created != 0 || res.Retired != 0 || res.Updated != 1 {
		t.Fatalf("%+v", res)
	}
	if r.serviceID("o26007") != gp {
		t.Fatal("adding legs must keep the service id")
	}
	got := r.roles("o26007")
	for _, id := range []string{"SGB", "SJ", "isJ"} {
		if got[id] != RoleLeg {
			t.Errorf("%s is %q, want leg: %v", id, got[id], got)
		}
	}
	if got["SG"] != RoleSource || got["isGP"] != RoleInput || len(got) != 9 {
		t.Errorf("%v", got)
	}

	// Soccer: its own pass-through service and an alternate feeder of the output. Two services, the first keeps its id.
	es, ed = goldPlazaStage(2)
	r.discover(es, ed)
	if res := r.sync(); res.Created != 1 || res.Retired != 0 || res.Updated != 1 {
		t.Fatalf("%+v", res)
	}
	if r.serviceID("o26007") != gp {
		t.Fatal("adding a leg with a service of its own must keep the service id")
	}
	if want := (map[string]string{"o26007": "The Gold Plaza", "oSoccer": "Soccer"}); !equalMaps(r.services(), want) {
		t.Fatalf("services %v", r.services())
	}
	if got := r.roles("o26007"); got["isS"] != RoleLeg || got["SS"] != RoleLeg || got["oSoccer"] != "" || len(got) != 11 {
		t.Errorf("gold plaza members %v", got)
	}
	if got := r.roles("oSoccer"); got["isS"] != RoleInput || got["SS"] != RoleSource || len(got) != 4 {
		t.Errorf("soccer members %v", got)
	}

	// Nothing changed: nothing is written.
	if res := r.sync(); res.Changed() || res.Unchanged != 2 {
		t.Fatalf("%+v", res)
	}

	// Taking a leg away shrinks the members and keeps the id.
	es, ed = goldPlazaStage(1)
	r.discover(es, ed)
	r.discover(es, ed) // removal is confirmed by the second cycle
	if res := r.sync(); res.Created != 0 || res.Retired != 1 {
		t.Fatalf("Soccer's own service is retired, nothing is created: %+v", res)
	}
	if r.serviceID("o26007") != gp {
		t.Fatal("removing a leg must keep the service id")
	}
	if got := r.roles("o26007"); got["isS"] != "" || got["SS"] != "" || got["isJ"] != RoleLeg || len(got) != 9 {
		t.Errorf("members after the removal: %v", got)
	}
}

// The legacy model (no Model, or any answer but "groups") is untouched: the alternate feeders still join the service.
func TestLegacyModelStillJoinsAlternatesAndBackups(t *testing.T) {
	for name, model := range map[string]func(context.Context) string{
		"nil":    nil,
		"legacy": func(context.Context) string { return "legacy" },
		"shadow": func(context.Context) string { return "shadow" },
		"empty":  func(context.Context) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.syn.Model = model
			es, ed := goldPlazaStage(2)
			r.discover(es, ed)
			if res := r.sync(); res.Created != 1 {
				t.Fatalf("legacy forms one service out of the lab shape: %+v", res)
			}
			got := r.roles("o26007") // smallest delivery id of the joined service
			if got["isJ"] != RoleInput || got["isS"] != RoleInput || got["SGB"] != RoleSource || len(got) != 13 {
				t.Errorf("%v", got)
			}
		})
	}
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// renameNative gives the entity with native id old the new native id in a copy of the inventory.
func renameNative(es []vdcm.Entity, ed []vdcm.Edge, old, now string) ([]vdcm.Entity, []vdcm.Edge) {
	es2 := append([]vdcm.Entity(nil), es...)
	ed2 := append([]vdcm.Edge(nil), ed...)
	for i := range es2 {
		if es2[i].NativeID == old {
			es2[i].NativeID = now
		}
	}
	for i := range ed2 {
		if ed2[i].From.NativeID == old {
			ed2[i].From.NativeID = now
		}
		if ed2[i].To.NativeID == old {
			ed2[i].To.NativeID = now
		}
	}
	return es2, ed2
}

// The flip from legacy to groups. A legacy service holds The Gold Plaza, Jackpot and Soccer (alternates and backups
// unioned them). In groups mode the Syncer keeps that row for The Gold Plaza and creates Jackpot and Soccer: the
// joined-component pass does not absorb a component that delivers something else under another name. In the second
// variant Soccer's output has the smallest id, so the legacy anchor is Soccer's: the row still stays with The Good
// Place (delivery vote, then name), and its anchor moves.
func TestFlipFromLegacyToGroupsSplitsTheStoredService(t *testing.T) {
	for _, tc := range []struct{ name, soccerOut string }{{"anchor is The Gold Plaza's", "oSoccer"}, {"anchor is Soccer's", "o00Soccer"}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			es, ed := goldPlaza(true)
			es, ed = renameNative(es, ed, "oSoccer", tc.soccerOut)
			r.discover(es, ed)

			// Legacy: one service of 15 members.
			res := r.sync()
			if res.Created != 1 {
				t.Fatalf("legacy: %+v", res)
			}
			legacyAnchor := "o26007"
			if tc.soccerOut < legacyAnchor {
				legacyAnchor = tc.soccerOut
			}
			gp := r.serviceID(legacyAnchor)
			if gp == "" || len(r.roles(legacyAnchor)) != 15 {
				t.Fatalf("services %v members %v", r.services(), r.roles(legacyAnchor))
			}
			if res := r.sync(); res.Changed() {
				t.Fatalf("legacy second sync: %+v", res)
			}

			// Shadow keeps the legacy behaviour.
			r.syn.Model = func(context.Context) string { return "shadow" }
			if res := r.sync(); res.Changed() {
				t.Fatalf("shadow must change nothing: %+v", res)
			}

			// Flip: three services, The Gold Plaza keeps its id, the others are created.
			r.syn.Model = groupsModel
			res = r.sync()
			if res.Created != 2 || res.Retired != 0 || res.Updated != 1 {
				t.Fatalf("flip: %+v", res)
			}
			if want := (map[string]string{"o26007": "The Gold Plaza", tc.soccerOut: "Soccer", "oJackpot": "Jackpot"}); !equalMaps(r.services(), want) {
				t.Fatalf("services %v", r.services())
			}
			if r.serviceID("o26007") != gp {
				t.Fatal("the stored row must stay with The Gold Plaza")
			}
			got := r.roles("o26007")
			if len(got) != 11 || got["isJ"] != RoleLeg || got["isS"] != RoleLeg || got["SGB"] != RoleLeg || got["oSoccer"] != "" || got[tc.soccerOut] != "" || got["oJackpot"] != "" {
				t.Errorf("gold plaza members %v", got)
			}
			if got := r.roles(tc.soccerOut); len(got) != 4 || got["isS"] != RoleInput {
				t.Errorf("soccer members %v", got)
			}
			if got := r.roles("oJackpot"); len(got) != 4 || got["isJ"] != RoleInput {
				t.Errorf("jackpot members %v", got)
			}
			soccer, jeo := r.serviceID(tc.soccerOut), r.serviceID("oJackpot")

			// A second sync writes nothing.
			if res := r.sync(); res.Changed() || res.Unchanged != 3 {
				t.Fatalf("second sync after the flip: %+v", res)
			}

			// Switching back to legacy re-unions: one component again. It takes the stored service that has the
			// legacy anchor (the smallest delivery id), the other two are retired without a successor. So The Good
			// Place keeps its id when its output has the smallest id, and otherwise Soccer's service takes the
			// union and The Gold Plaza's id is retired.
			r.syn.Model = nil
			res = r.sync()
			if res.Created != 0 || res.Retired != 2 || len(r.services()) != 1 {
				t.Fatalf("back to legacy: %+v services %v", res, r.services())
			}
			wantID, retired := gp, []string{soccer, jeo}
			if tc.soccerOut < "o26007" {
				wantID, retired = soccer, []string{gp, jeo}
			}
			if r.serviceID(legacyAnchor) != wantID {
				t.Errorf("legacy anchor %s: service %s, want %s", legacyAnchor, r.serviceID(legacyAnchor), wantID)
			}
			for _, id := range retired {
				var n int
				_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FROM service WHERE id::text=$1 AND retired_at IS NOT NULL`, id).Scan(&n)
				if n != 1 {
					t.Errorf("service %s should be retired", id)
				}
			}
			if len(r.roles(legacyAnchor)) != 15 {
				t.Errorf("re-union members: %v", r.roles(legacyAnchor))
			}
		})
	}
}

// Regression (owner report, 2026-11): the stored name of a service with an output-alternate group does not follow the
// carrying leg. The device renames the output service to the name of the input that is on air (guide p.1003); the
// Syncer re-derives the name of a derived-name service at every sync, so the service used to be renamed to the backup's
// name at the switch and back at the return.
func TestServiceKeepsTheMainNameWhenTheCarryingLegSwitches(t *testing.T) {
	r := newRig(t)
	r.syn.Model = func(context.Context) string { return "groups" }
	for _, phase := range []struct{ what, outName string }{
		{"main on air", "HD MPEG4 02"},
		{"switched to the backup", "Wickmart"},
		{"back on the main", "HD MPEG4 02"},
	} {
		es, ed := outputAlternate(phase.outName)
		r.discover(es, ed)
		r.sync()
		got := r.services()
		if len(got) != 1 {
			t.Fatalf("%s: %v", phase.what, got)
		}
		for _, name := range got {
			if name != "HD MPEG4 02" {
				t.Errorf("%s: the service is named %q", phase.what, name)
			}
		}
	}
	// An operator-set name still wins over every derived one.
	id := r.serviceID("out")
	if id == "" {
		t.Fatalf("service not found: %v", r.services())
	}
	if _, err := r.pool.Exec(r.ctx, `UPDATE service SET name='Prime channel', name_source='operator' WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	es, ed := outputAlternate("Wickmart")
	r.discover(es, ed)
	r.sync()
	if got := r.services()["out"]; got != "Prime channel" {
		t.Errorf("operator name: %q", got)
	}
}

// Regression (lab, 2026-11-14): 134 services retired by the Syncer still had an open state_interval row. The Syncer ends
// the health history of a service it retires, as the correlation engine does (correlation/store.go): the open row is
// closed at the retirement time, and no other service's interval is touched.
func TestSyncerClosesTheStateIntervalOfARetiredService(t *testing.T) {
	r := newRig(t)
	es, ed := gateway()
	r.discover(es, ed)
	if res := r.sync(); res.Created != 2 {
		t.Fatalf("%+v", res)
	}
	gone, kept := r.serviceID("o2"), r.serviceID("o1")
	opened := r.clk.Now()
	for _, id := range []string{gone, kept} {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO state_interval (subject_type, subject_id, state, from_at) VALUES ('service', $1::uuid, 'OK', $2)`, id, opened); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM state_interval WHERE subject_type='service' AND subject_id = ANY($1::uuid[])`, []string{gone, kept})
	})

	// The second programme (input service i2, output service o2) leaves the inventory: removed after two absences, then retired.
	var es2 []vdcm.Entity
	for _, x := range es {
		if x.NativeID != "i2" && x.NativeID != "o2" {
			es2 = append(es2, x)
		}
	}
	var ed2 []vdcm.Edge
	for _, x := range ed {
		if x.From.NativeID != "i2" && x.To.NativeID != "i2" && x.From.NativeID != "o2" && x.To.NativeID != "o2" {
			ed2 = append(ed2, x)
		}
	}
	r.discover(es2, ed2)
	r.discover(es2, ed2)
	retiredAt := r.clk.Now()
	if res := r.sync(); res.Retired != 1 {
		t.Fatalf("%+v", res)
	}

	var open int
	var to *time.Time
	_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FILTER (WHERE to_at IS NULL), max(to_at) FROM state_interval WHERE subject_type='service' AND subject_id::text=$1`, gone).Scan(&open, &to)
	if open != 0 || to == nil || !to.Equal(retiredAt) {
		t.Fatalf("the retired service's interval must be closed at the retirement: open=%d to=%v want %v", open, to, retiredAt)
	}
	_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FILTER (WHERE to_at IS NULL) FROM state_interval WHERE subject_type='service' AND subject_id::text=$1`, kept).Scan(&open)
	if open != 1 {
		t.Fatalf("the interval of a service that stays must stay open: %d", open)
	}
}

// A health refresh that opened an interval after the Syncer took its time (the interval starts later than the retirement
// time) must not leave an interval that ends before it starts: the close uses GREATEST(retirement, from_at).
func TestSyncerStateIntervalCloseNeverEndsBeforeItStarts(t *testing.T) {
	r := newRig(t)
	es, ed := gateway()
	r.discover(es, ed)
	if res := r.sync(); res.Created != 2 {
		t.Fatalf("%+v", res)
	}
	gone := r.serviceID("o2")
	from := r.clk.Now().Add(time.Hour) // later than any retirement time of this test
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO state_interval (subject_type, subject_id, state, from_at) VALUES ('service', $1::uuid, 'OK', $2)`, gone, from); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM state_interval WHERE subject_type='service' AND subject_id=$1::uuid`, gone)
	})
	r.discover(nil, nil)
	r.discover(nil, nil)
	if res := r.sync(); res.Retired != 2 {
		t.Fatalf("%+v", res)
	}
	var to *time.Time
	if err := r.pool.QueryRow(r.ctx, `SELECT to_at FROM state_interval WHERE subject_type='service' AND subject_id=$1::uuid`, gone).Scan(&to); err != nil {
		t.Fatal(err)
	}
	if to == nil || to.Before(from) {
		t.Fatalf("to_at %v must not be before from_at %v", to, from)
	}
}

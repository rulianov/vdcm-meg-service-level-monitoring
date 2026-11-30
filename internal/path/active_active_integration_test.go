//go:build integration

package path

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/sla"
	"vdcm-monitor/internal/store"
)

// TestActiveActiveModeInTheStoredPath runs the real path store over a service on the two devices of an HA pair:
// the default mode writes nothing new, the mode active_active writes exactly one new version in which both hops
// are active and the stage carries the mode (and the hop rows too), and the SLA failover figures count a change of
// the active hop in the pair as nothing while the same change in an active/standby pair is a failover.
func TestActiveActiveModeInTheStoredPath(t *testing.T) {
	dsn := os.Getenv("VDCM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	tag := hex.EncodeToString(b)
	clk := clock.NewFake(time.Date(2026, 11, 9, 6, 0, 0, 0, time.UTC))
	st := &Store{Pool: pool, Clock: clk}

	id := func(sql string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return s
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	count := func(sql string, args ...any) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	group := id(`INSERT INTO ha_group (name, type) VALUES ($1,'pair') RETURNING id::text`, "aa-"+tag)
	main := id(`INSERT INTO vdcm (name, mgmt_host, rest_state, health, ha_group_id, ha_role, node_active) VALUES ($1,$2,'up','OK',$3::uuid,'main',true) RETURNING id::text`,
		"aa-main-"+tag, "10.251."+itoa(int(b[0]))+"."+itoa(int(b[1])), group)
	backup := id(`INSERT INTO vdcm (name, mgmt_host, rest_state, health, ha_group_id, ha_role, node_active) VALUES ($1,$2,'up','OK',$3::uuid,'backup',false) RETURNING id::text`,
		"aa-backup-"+tag, "10.250."+itoa(int(b[1]))+"."+itoa(int(b[2])), group)
	svc := id(`INSERT INTO service (name, anchor_key, functions, health) VALUES ($1,$2,'{passthrough}','OK') RETURNING id::text`, "aa-it-"+tag, "xd:aa-it-"+tag)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, svc)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text = ANY($1)`, []string{main, backup})
		_, _ = pool.Exec(ctx, `DELETE FROM ha_group WHERE id::text=$1`, group)
	})
	ent := func(v, kind, native, proto, attrs string) string {
		return id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,$2,$3,$4,$5,$6::jsonb) RETURNING id::text`, v, kind, native, "AA", proto, attrs)
	}
	gw := func(v, n string) {
		src := ent(v, "source", n+"-src", "UDP", `{"metricTS":"233.9.1.1:5000"}`)
		in := ent(v, "input_service", n+"-in", "", `{}`)
		out := ent(v, "output_service", n+"-svc", "", `{"blocks":["passthrough"]}`)
		ts := ent(v, "output_ts", n+"-ts", "UDP", `{"metricTS":"233.9.2.`+n+`:5000"}`)
		for _, e := range [][3]string{{src, in, "contains"}, {in, out, "routes"}, {ts, out, "contains"}} {
			exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,$3)`, e[0], e[1], e[2])
		}
		for _, m := range []string{src, in, out, ts} {
			exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, svc, m)
		}
	}
	gw(main, "1")
	gw(backup, "2")

	refresh := func() int {
		t.Helper()
		clk.Advance(time.Minute)
		res, err := st.Refresh(ctx, []string{svc})
		if err != nil {
			t.Fatal(err)
		}
		return res.Created
	}
	graphOf := func() Graph {
		t.Helper()
		sp, err := st.Get(ctx, svc, Selector{})
		if err != nil {
			t.Fatal(err)
		}
		return sp.Graph
	}
	versions := func() int { return count(`SELECT count(*) FROM service_path WHERE service_id::text=$1`, svc) }

	// 1. Active/standby (the default): the main carries, the backup is standby, nothing names a mode, and
	//    recomputing writes no new version.
	if refresh() != 1 || versions() != 1 {
		t.Fatalf("first computation: %d versions", versions())
	}
	g := graphOf()
	if len(g.Stages) != 1 || g.Stages[0].Redundancy != RedPair || g.Stages[0].HAGroup == nil || g.Stages[0].HAGroup.Mode != "" {
		t.Fatalf("%+v", g.Stages)
	}
	if h := g.Stages[0].Hops; !h[0].Active || h[1].Active {
		t.Fatalf("main active=%v backup active=%v", h[0].Active, h[1].Active)
	}
	if refresh() != 0 || versions() != 1 {
		t.Fatal("an unchanged pair churns the path")
	}
	if n := count(`SELECT count(*) FROM hop WHERE service_id::text=$1 AND ha_mode <> ''`, svc); n != 0 {
		t.Fatalf("hop rows with a mode: %d", n)
	}

	// 2. The operator sets the pair to active_active: one new version, both hops active, the mode stored.
	exec(`UPDATE ha_group SET mode='active_active' WHERE id::text=$1`, group)
	if refresh() != 1 || versions() != 2 {
		t.Fatalf("mode change: %d versions", versions())
	}
	g = graphOf()
	if st0 := g.Stages[0]; !st0.ActiveActive() || !st0.Hops[0].Active || !st0.Hops[1].Active {
		t.Fatalf("%+v %+v", st0.HAGroup, st0.Hops)
	}
	if Protected(g, "failover") || Protected(g, "any_backup") {
		t.Fatal("an active/active pair with both devices carrying is protected")
	}
	if n := count(`SELECT count(*) FROM hop WHERE service_id::text=$1 AND path_version=2 AND ha_mode='active_active'`, svc); n != 2 {
		t.Fatalf("hop rows with the mode: %d", n)
	}
	if refresh() != 0 || versions() != 2 {
		t.Fatal("an unchanged active/active pair churns the path")
	}

	// 3. The backup device drops out and comes back: the active hop changes, and the failover figures stay at
	//    nothing, while the version history shows the change.
	exec(`UPDATE vdcm SET rest_state='down', svc_metrics_state='down' WHERE id::text=$1`, backup)
	if refresh() != 1 {
		t.Fatal("a device dropping out must write a version")
	}
	if g := graphOf(); g.Stages[0].Hops[1].Active || !g.Stages[0].Hops[0].Active {
		t.Fatalf("%+v", g.Stages[0].Hops)
	}
	exec(`UPDATE vdcm SET rest_state='up', svc_metrics_state='up' WHERE id::text=$1`, backup)
	if refresh() != 1 {
		t.Fatal("a device coming back must write a version")
	}
	span := sla.Span{From: time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)}
	fs, err := (&sla.Store{Pool: pool}).Failovers(ctx, []string{svc}, span)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 0 {
		t.Fatalf("a partner of an active/active pair dropping out and returning is no failover: %+v", fs)
	}

	// 4. Back to active/standby; the main fails, the backup takes over: that is a failover again.
	//    (The version that turns the mode off is not one either: the old side was active/active.)
	exec(`UPDATE ha_group SET mode='active_standby' WHERE id::text=$1`, group)
	exec(`UPDATE vdcm SET node_active=true WHERE id::text=$1`, main)
	exec(`UPDATE vdcm SET node_active=false WHERE id::text=$1`, backup)
	refresh()
	if fs, err = (&sla.Store{Pool: pool}).Failovers(ctx, []string{svc}, span); err != nil || len(fs) != 0 {
		t.Fatalf("turning the mode off is no failover: %+v %v", fs, err)
	}
	exec(`UPDATE vdcm SET node_active=false WHERE id::text=$1`, main)
	exec(`UPDATE vdcm SET node_active=true WHERE id::text=$1`, backup)
	refresh()
	g = graphOf()
	if st0 := g.Stages[0]; st0.HAGroup.Mode != "" || st0.Hops[0].Active || !st0.Hops[1].Active {
		t.Fatalf("%+v %+v", st0.HAGroup, st0.Hops)
	}
	if !Protected(g, "failover") {
		t.Fatal("the same fixture as active/standby runs on its backup")
	}
	fs, err = (&sla.Store{Pool: pool}).Failovers(ctx, []string{svc}, span)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || fs[0].Kind != sla.KindFailover {
		t.Fatalf("%+v", fs)
	}
}

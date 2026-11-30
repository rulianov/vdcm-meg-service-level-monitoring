//go:build integration

package incident

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// An open alarm and its incident on a service that the pair name join retires (docs/DESIGN_PAIR_NAME_JOIN.md): the
// impact and the incident's service follow to the service that took over, in the next incident cycle; nothing stays on
// the retired row but the history of what it was.
func TestPairNameJoinMovesAlarmsAndIncidentsToTheKeeper(t *testing.T) {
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
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	tag := hex.EncodeToString(buf)
	clk := clock.NewFake(time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC))
	off := true
	app := &discovery.Applier{Pool: pool, Clock: clk}
	syn := &service.Syncer{Pool: pool, Clock: clk}
	cor := &correlation.Engine{Pool: pool, Clock: clk, NameJoinOff: func(context.Context) bool { return off }}
	ing := &alarm.Ingestor{Pool: pool, Clock: clk}
	inc := &Engine{Pool: pool, Clock: clk, Lifecycle: &alarm.Lifecycle{Pool: pool, Clock: clk}}
	hu := &service.HealthUpdater{Pool: pool, Clock: clk}

	var group string
	if err := pool.QueryRow(ctx, `INSERT INTO ha_group (name, type, mode) VALUES ($1,'pair','active_active') RETURNING id::text`, "pj-"+tag).Scan(&group); err != nil {
		t.Fatal(err)
	}
	dev := map[string]string{}
	for i, n := range []string{"a", "b"} {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, svc_metrics_state, health, ha_group_id, ha_role, node_active)
			VALUES ($1,$2,8443,'up','up','OK',$3::uuid,$4,true) RETURNING id::text`, "pj-"+n+"-"+tag, fmt.Sprintf("10.%d.%d.%d", 210+i, buf[0], buf[1]), group, []string{"main", "backup"}[i]).Scan(&id); err != nil {
			t.Fatal(err)
		}
		dev[n] = id
	}
	ids := []string{dev["a"], dev["b"]}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM incident WHERE root_vdcm_id::text = ANY($1)`, ids)
		_, _ = pool.Exec(bg, `DELETE FROM service WHERE id IN (SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text = ANY($1))`, ids)
		_, _ = pool.Exec(bg, `DELETE FROM alarm WHERE vdcm_id::text = ANY($1)`, ids)
		_, _ = pool.Exec(bg, `DELETE FROM event WHERE vdcm_id::text = ANY($1)`, ids)
		_, _ = pool.Exec(bg, `DELETE FROM vdcm WHERE id::text = ANY($1)`, ids)
		_, _ = pool.Exec(bg, `DELETE FROM ha_group WHERE id::text=$1`, group)
	})
	src := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S", SwRef: "1-65532-0--", Name: "SRT listener :10000", Protocol: "SRT",
		Attrs: map[string]any{"mode": "Listener", "receptionPort": 10000, "targetUdp": 25001}}
	in := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I", SwRef: "1-65532-0-1-", Name: "TSX", Attrs: map[string]any{"serviceId": 1, "sourceId": "S"}}
	pr := vdcm.Entity{Kind: vdcm.KindProcessingService, NativeID: "P", SwRef: "2-65534-0-1-", Name: "TSX", Attrs: map[string]any{"sid": 1}}
	out := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O1", SwRef: "1-65530-0-1-", Name: "TSX", Protocol: "SRT", Attrs: map[string]any{"sid": 1}}
	ts := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T1", Name: "SRT :26000", Protocol: "SRT", Attrs: map[string]any{}}
	e := func(f, to vdcm.Entity, k vdcm.EdgeKind) vdcm.Edge {
		return vdcm.Edge{From: f.Ref(), To: to.Ref(), Kind: k}
	}
	for _, d := range ids {
		clk.Advance(time.Minute)
		if _, err := app.Apply(ctx, d, vdcm.Inventory{Entities: []vdcm.Entity{src, in, pr, out, ts},
			Edges: []vdcm.Edge{e(src, in, vdcm.EdgeContains), e(in, pr, vdcm.EdgeProcesses), e(pr, out, vdcm.EdgeRoutes), e(ts, out, vdcm.EdgeContains)}}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := syn.Sync(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	run := func() correlation.ApplyResult {
		clk.Advance(time.Minute)
		r, err := cor.RunOnce(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	cycle := func() {
		clk.Advance(30 * time.Second)
		if _, err := inc.Cycle(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := hu.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	count := func(q string, args ...any) (n int) {
		if err := pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	holder := func(d string) (id string) {
		_ = pool.QueryRow(ctx, `SELECT s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
			WHERE s.retired_at IS NULL AND e.vdcm_id::text=$1 AND e.native_id='O1' LIMIT 1`, dev[d]).Scan(&id)
		return id
	}
	run()
	sa, sb := holder("a"), holder("b")
	if sa == "" || sb == "" || sa == sb {
		t.Fatalf("two services before the join: %q %q", sa, sb)
	}
	var older string
	_ = pool.QueryRow(ctx, `SELECT id::text FROM service WHERE id = ANY($1::uuid[]) ORDER BY created_at, id LIMIT 1`, []string{sa, sb}).Scan(&older)
	newer, newerDev := sa, "a"
	if older == sa {
		newer, newerDev = sb, "b"
	}

	// A Service Loss on the service that is going to be retired: an alarm, an incident, an impact on that row.
	clk.Advance(10 * time.Second)
	if _, err := ing.ApplyHistory(ctx, dev[newerDev], []vdcm.RawAlarm{
		{App: "XGRESS", Text: "Service Loss", TypeID: 28, Board: 1, Port: 65532, TSRef: 0, Sub1: 1, Sub2: 65535, Severity: "Critical", Status: "Open",
			DeviceTime: "2026/11/13 05:59:00", Subject: "TSX"}}); err != nil {
		t.Fatal(err)
	}
	cycle()
	cycle()
	if n := count(`SELECT count(*) FROM alarm_impact i JOIN alarm a ON a.id=i.alarm_id WHERE a.vdcm_id::text=$1 AND i.service_id::text=$2`, dev[newerDev], newer); n != 1 {
		t.Fatalf("the alarm must impact the service of its device before the join (%d)", n)
	}
	if n := count(`SELECT count(*) FROM incident_service s JOIN incident i ON i.id=s.incident_id WHERE i.root_vdcm_id::text=$1 AND s.service_id::text=$2 AND s.until IS NULL`, dev[newerDev], newer); n != 1 {
		t.Fatalf("the incident must hold the service before the join (%d)", n)
	}

	// The join: the newer row is retired into the older one.
	off = false
	if res := run(); res.ServicesRetired != 1 {
		t.Fatalf("join: %+v", res)
	}
	cycle()
	cycle()
	if n := count(`SELECT count(*) FROM alarm_impact i JOIN alarm a ON a.id=i.alarm_id WHERE a.vdcm_id::text=$1 AND i.service_id::text=$2`, dev[newerDev], older); n != 1 {
		t.Errorf("the alarm must impact the surviving service (%d)", n)
	}
	if n := count(`SELECT count(*) FROM alarm_impact i JOIN alarm a ON a.id=i.alarm_id WHERE a.vdcm_id::text=$1 AND i.service_id::text=$2`, dev[newerDev], newer); n != 0 {
		t.Errorf("the alarm still impacts the retired service (%d)", n)
	}
	if n := count(`SELECT count(*) FROM incident_service s JOIN incident i ON i.id=s.incident_id WHERE i.root_vdcm_id::text=$1 AND s.service_id::text=$2 AND s.until IS NULL`, dev[newerDev], older); n != 1 {
		t.Errorf("the open incident must hold the surviving service (%d)", n)
	}
	if n := count(`SELECT count(*) FROM incident_service s JOIN incident i ON i.id=s.incident_id WHERE i.root_vdcm_id::text=$1 AND s.service_id::text=$2 AND s.until IS NULL`, dev[newerDev], newer); n != 0 {
		t.Errorf("the open incident still holds the retired service (%d)", n)
	}
	var h string
	_ = pool.QueryRow(ctx, `SELECT health FROM service WHERE id::text=$1`, older).Scan(&h)
	if h == "OK" || h == "" {
		t.Errorf("the surviving service must show the alarm, health %q", h)
	}
}

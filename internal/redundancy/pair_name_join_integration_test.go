//go:build integration

package redundancy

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
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/incident"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// The pair name join through the whole chain (docs/DESIGN_PAIR_NAME_JOIN.md): the two TSX chains of an HA pair, each
// on its own device with the same names and the same SRT listener, are one service with a pair stage of both hops. In
// an active/active pair neither the active backup leg nor the main being down raises running_on_backup or protects the
// service; in an active/standby pair the usual backup rules hold.

func tsxChain(name string, port int) ([]vdcm.Entity, []vdcm.Edge) {
	src := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S", SwRef: "1-65532-0--", Name: fmt.Sprintf("SRT listener :%d", port), Protocol: "SRT",
		Attrs: map[string]any{"mode": "Listener", "receptionPort": port, "targetUdp": 25001, "inputType": "SRT"}}
	in := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I", SwRef: "1-65532-0-1-", Name: name, Attrs: map[string]any{"serviceId": 1, "sourceId": "S", "serviceSystemName": name}}
	pr := vdcm.Entity{Kind: vdcm.KindProcessingService, NativeID: "P", SwRef: "2-65534-0-1-", Name: name, Attrs: map[string]any{"sid": 1}}
	o1 := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O1", SwRef: "1-65530-0-1-", Name: name, Protocol: "HTTP", Attrs: map[string]any{"sid": 1}}
	o2 := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O2", SwRef: "1-0-0-1-", Name: name, Protocol: "SRT", Attrs: map[string]any{"sid": 1}}
	t1 := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T1", Name: "HTTP :0", Protocol: "HTTP", Attrs: map[string]any{}}
	t2 := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T2", Name: "SRT :26000", Protocol: "SRT", Attrs: map[string]any{"receptionPort": 26000}}
	e := func(from, to vdcm.Entity, k vdcm.EdgeKind) vdcm.Edge {
		return vdcm.Edge{From: from.Ref(), To: to.Ref(), Kind: k}
	}
	return []vdcm.Entity{src, in, pr, o1, o2, t1, t2}, []vdcm.Edge{
		e(src, in, vdcm.EdgeContains), e(in, pr, vdcm.EdgeProcesses), e(pr, o1, vdcm.EdgeRoutes), e(pr, o2, vdcm.EdgeRoutes),
		e(t1, o1, vdcm.EdgeContains), e(t2, o2, vdcm.EdgeContains)}
}

type pairChain struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	clk   *clock.Fake
	app   *discovery.Applier
	syn   *service.Syncer
	cor   *correlation.Engine
	ps    *path.Store
	red   *Engine
	inc   *incident.Engine
	hu    *service.HealthUpdater
	a, b  string
	group string
}

func newPairChain(t *testing.T, model, mode string, backupCarries bool) *pairChain {
	t.Helper()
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
	m := func(context.Context) string { return model }
	p := &pairChain{t: t, ctx: ctx, pool: pool, clk: clk,
		app: &discovery.Applier{Pool: pool, Clock: clk},
		syn: &service.Syncer{Pool: pool, Clock: clk, Model: m},
		cor: &correlation.Engine{Pool: pool, Clock: clk, Model: m},
		ps:  &path.Store{Pool: pool, Clock: clk, Model: m},
		hu:  &service.HealthUpdater{Pool: pool, Clock: clk}}
	p.red = &Engine{Pool: pool, Clock: clk, Model: m, Alarms: &alarm.Monitor{Pool: pool, Clock: clk}}
	p.inc = &incident.Engine{Pool: pool, Clock: clk, Model: m}
	mk := func(name string, n int, role string, active bool) string {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, svc_metrics_state, health, ha_role, node_active)
			VALUES ($1,$2,8443,'up','up','OK',$3,$4) RETURNING id::text`, name+"-"+tag, fmt.Sprintf("10.%d.%d.%d", 220+n, buf[0], buf[1]), role, active).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	p.a = mk("pj-a", 1, "main", !backupCarries)
	p.b = mk("pj-b", 2, "backup", mode == "active_active" || backupCarries)
	if err := pool.QueryRow(ctx, `INSERT INTO ha_group (name, type, mode) VALUES ($1,'pair',$2) RETURNING id::text`, "pj-"+tag, mode).Scan(&p.group); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{p.a, p.b} {
		if _, err := pool.Exec(ctx, `UPDATE vdcm SET ha_group_id=$2::uuid WHERE id::text=$1`, d, p.group); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM service WHERE id IN (SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text = ANY($1))`, []string{p.a, p.b})
		_, _ = pool.Exec(bg, `DELETE FROM alarm WHERE vdcm_id::text = ANY($1)`, []string{p.a, p.b})
		_, _ = pool.Exec(bg, `DELETE FROM event WHERE vdcm_id::text = ANY($1)`, []string{p.a, p.b})
		_, _ = pool.Exec(bg, `DELETE FROM vdcm WHERE id::text = ANY($1)`, []string{p.a, p.b})
		_, _ = pool.Exec(bg, `DELETE FROM ha_group WHERE id::text=$1`, p.group)
	})
	for _, d := range []string{p.a, p.b} {
		es, ed := tsxChain("TSX", 10000)
		clk.Advance(time.Minute)
		if _, err := p.app.Apply(ctx, d, vdcm.Inventory{Entities: es, Edges: ed}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := p.syn.Sync(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	clk.Advance(time.Minute)
	if _, err := p.cor.RunOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *pairChain) serviceID() string {
	p.t.Helper()
	var ids []string
	rows, err := p.pool.Query(p.ctx, `SELECT DISTINCT s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text = ANY($1) ORDER BY 1`, []string{p.a, p.b})
	if err != nil {
		p.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	if len(ids) != 1 {
		p.t.Fatalf("the pair must be one service, have %v", ids)
	}
	return ids[0]
}

func (p *pairChain) count(q string, args ...any) (n int) {
	p.t.Helper()
	if err := p.pool.QueryRow(p.ctx, q, args...).Scan(&n); err != nil {
		p.t.Fatal(err)
	}
	return n
}

// cycles refreshes the path, then runs the redundancy engine three times (a raise needs two evaluations), the
// incident engine and the health.
func (p *pairChain) cycles(svc string) path.Graph {
	p.t.Helper()
	p.clk.Advance(time.Minute)
	if _, err := p.ps.Refresh(p.ctx, []string{svc}); err != nil {
		p.t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		p.clk.Advance(15 * time.Second)
		if _, err := p.red.Cycle(p.ctx); err != nil {
			p.t.Fatal(err)
		}
	}
	if _, err := p.inc.Cycle(p.ctx); err != nil {
		p.t.Fatal(err)
	}
	if _, err := p.hu.Refresh(p.ctx); err != nil {
		p.t.Fatal(err)
	}
	st, err := p.ps.Get(p.ctx, svc, path.Selector{})
	if err != nil {
		p.t.Fatal(err)
	}
	return st.Graph
}

func (p *pairChain) live(name string) int {
	return p.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text = ANY($1) AND origin='monitor' AND starts_with(identity_key,$2) AND name=$3 AND state<>'cleared'`,
		[]string{p.a, p.b}, Prefix, name)
}

func (p *pairChain) protected(svc string) (b bool) {
	p.t.Helper()
	if err := p.pool.QueryRow(p.ctx, `SELECT protected FROM service WHERE id::text=$1`, svc).Scan(&b); err != nil {
		p.t.Fatal(err)
	}
	return b
}

func (p *pairChain) health(svc string) (h string) {
	if err := p.pool.QueryRow(p.ctx, `SELECT health FROM service WHERE id::text=$1`, svc).Scan(&h); err != nil {
		p.t.Fatal(err)
	}
	return h
}

func TestPairNameJoinPathAndRedundancy(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		model := model
		t.Run("active_active/"+model, func(t *testing.T) {
			// The lab case: both devices carry. One service, a pair stage with both hops, mode active_active,
			// no running_on_backup, no protected flag, no warning.
			p := newPairChain(t, model, "active_active", false)
			svc := p.serviceID()
			g := p.cycles(svc)
			if len(g.Stages) != 1 {
				t.Fatalf("stages %d, want 1", len(g.Stages))
			}
			st := g.Stages[0]
			if st.Redundancy != path.RedPair || len(st.Hops) != 2 || st.HAGroup == nil || st.HAGroup.Mode != path.HAModeActiveActive || !st.ActiveActive() {
				t.Fatalf("stage %+v group %+v hops %d", st.Redundancy, st.HAGroup, len(st.Hops))
			}
			if !st.Hops[0].Active || !st.Hops[1].Active || st.Hops[0].Leg != path.LegMain || st.Hops[1].Leg != path.LegBackup {
				t.Fatalf("hops %+v", st.Hops)
			}
			if p.live(AlarmOnBackup) != 0 || p.live(AlarmLost) != 0 || p.protected(svc) || path.Protected(g, "failover") || path.Protected(g, "any_backup") {
				t.Fatalf("running_on_backup %d, redundancy_lost %d, protected %v", p.live(AlarmOnBackup), p.live(AlarmLost), p.protected(svc))
			}
			if h := p.health(svc); h != "OK" {
				t.Fatalf("health %s, want OK (no warning for the backup leg being active)", h)
			}
			// The main device stops carrying (an active/active pair has no failover): still no running_on_backup.
			if _, err := p.pool.Exec(p.ctx, `UPDATE vdcm SET node_active=false WHERE id::text=$1`, p.a); err != nil {
				t.Fatal(err)
			}
			g = p.cycles(svc)
			if p.live(AlarmOnBackup) != 0 || p.protected(svc) || path.Protected(g, "failover") {
				t.Fatalf("main down in an active/active pair: running_on_backup %d protected %v", p.live(AlarmOnBackup), p.protected(svc))
			}
		})
		t.Run("active_standby/"+model, func(t *testing.T) {
			// The backup is standby: the stage is a pair, the backup hop is inactive, nothing is raised.
			p := newPairChain(t, model, "active_standby", false)
			svc := p.serviceID()
			g := p.cycles(svc)
			st := g.Stages[0]
			if len(g.Stages) != 1 || st.Redundancy != path.RedPair || len(st.Hops) != 2 || st.ActiveActive() || st.HAGroup.Mode != "" {
				t.Fatalf("stage %+v group %+v", st.Redundancy, st.HAGroup)
			}
			if !st.Hops[0].Active || st.Hops[1].Active {
				t.Fatalf("hops %+v", st.Hops)
			}
			if p.live(AlarmOnBackup) != 0 || p.protected(svc) {
				t.Fatalf("standby backup: running_on_backup %d protected %v", p.live(AlarmOnBackup), p.protected(svc))
			}
			// The main fails and the backup takes over: the usual backup rules, running_on_backup and protected.
			if _, err := p.pool.Exec(p.ctx, `UPDATE vdcm SET node_active=false WHERE id::text=$1`, p.a); err != nil {
				t.Fatal(err)
			}
			if _, err := p.pool.Exec(p.ctx, `UPDATE vdcm SET node_active=true WHERE id::text=$1`, p.b); err != nil {
				t.Fatal(err)
			}
			g = p.cycles(svc)
			if !path.Protected(g, "failover") || !p.protected(svc) {
				t.Fatalf("the backup carries in an active/standby pair: protected %v", p.protected(svc))
			}
			if p.live(AlarmOnBackup) == 0 && model == "" {
				t.Fatalf("an active/standby pair on its backup raises running_on_backup")
			}
		})
	}
}

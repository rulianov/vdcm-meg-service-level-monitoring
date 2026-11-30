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

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// egRig runs the whole pipeline as the monitor does after a discovery (Apply, Syncer, correlation engine, path store) and
// then the incident engine and the health updater, on two devices: the Source device sends a programme, xCoder 01 takes it
// and has two outputs, a stable SRT one and a UDP one.
type egRig struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	clk  *clock.Fake
	app  *discovery.Applier
	syn  *service.Syncer
	cor  *correlation.Engine
	pst  *path.Store
	inc  *Engine
	hu   *service.HealthUpdater
	ids  map[string]string // device name -> vDCM id
	tag  string
}

func newEGRig(t *testing.T) *egRig {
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
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	clk := clock.NewFake(time.Date(2026, 11, 14, 19, 0, 0, 0, time.UTC))
	model := func(context.Context) string { return appsettings.ModelGroups }
	r := &egRig{t: t, ctx: ctx, pool: pool, clk: clk, ids: map[string]string{}, tag: hex.EncodeToString(b),
		app: &discovery.Applier{Pool: pool, Clock: clk},
		syn: &service.Syncer{Pool: pool, Clock: clk, Model: model},
		cor: &correlation.Engine{Pool: pool, Clock: clk, Model: model},
		pst: &path.Store{Pool: pool, Clock: clk, Model: model},
		inc: &Engine{Pool: pool, Clock: clk, Lifecycle: &alarm.Lifecycle{Pool: pool, Clock: clk}, Model: model},
		hu:  &service.HealthUpdater{Pool: pool, Clock: clk}}
	var all []string
	for i, name := range []string{"src", "xc"} {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, svc_metrics_state, health) VALUES ($1,$2,8443,'up','up','OK') RETURNING id::text`,
			name+"-"+r.tag, fmt.Sprintf("10.%d.%d.%d", 230+i, b[0], b[1])).Scan(&id); err != nil {
			t.Fatal(err)
		}
		r.ids[name] = id
		all = append(all, id)
	}
	t.Cleanup(func() {
		bg := context.Background()
		for _, q := range []string{
			`DELETE FROM incident WHERE root_vdcm_id::text = ANY($1)`,
			`DELETE FROM service WHERE id IN (SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text = ANY($1))`,
			`DELETE FROM alarm WHERE vdcm_id::text = ANY($1)`,
			`DELETE FROM event WHERE vdcm_id::text = ANY($1)`,
			`DELETE FROM vdcm WHERE id::text = ANY($1)`,
		} {
			if _, err := pool.Exec(bg, q, all); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
	})
	return r
}

func (r *egRig) group(n int) string {
	b, _ := hex.DecodeString(r.tag)
	return fmt.Sprintf("233.%d.%d.%d", b[0], b[1], n)
}

func egKey(dir vdcm.Direction, group, sender string) []vdcm.Key {
	k := vdcm.Key{Type: vdcm.KeyUDP, Value: "udp:" + group + ":50000", Direction: dir}
	if sender != "" {
		k.Attrs = map[string]string{"sender": sender}
	}
	return []vdcm.Key{k}
}

type egInv struct {
	es []vdcm.Entity
	ed []vdcm.Edge
}

// egSource is the Source device: the programme WXYZ, sent on the group the xCoder takes.
func (r *egRig) egSource() egInv {
	src := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "SW", Name: "in WXYZ", Protocol: "UDP", Attrs: map[string]any{}}
	isvc := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "IW", Name: "WXYZ", Attrs: map[string]any{"serviceId": 1, "sourceId": "SW", "serviceSystemName": "WXYZ"}}
	osvc := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "OW", Name: "WXYZ", Attrs: map[string]any{"sid": 1}}
	ots := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "TW", Name: "out WXYZ", Protocol: "UDP", Keys: egKey(vdcm.DirOut, r.group(5), "172.16.1.1"), Attrs: map[string]any{}}
	return egInv{es: []vdcm.Entity{src, isvc, osvc, ots}, ed: []vdcm.Edge{
		{From: src.Ref(), To: isvc.Ref(), Kind: vdcm.EdgeContains},
		{From: ots.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeContains},
		{From: isvc.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeRoutes}}}
}

// egXCoder is xCoder 01: input TS XS feeds input service XI, a stable SRT output (OS, TS) and the UDP output of generation
// gen (the device re-creates it, under new native ids, when its interface is changed).
func (r *egRig) egXCoder(gen string) egInv {
	srcE := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "XS", Name: "in WXYZ", Protocol: "UDP", Attrs: map[string]any{}, Keys: egKey(vdcm.DirIn, r.group(5), "")}
	isvc := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "XI", Name: "WXYZ", Attrs: map[string]any{"serviceId": 1, "sourceId": "XS", "serviceSystemName": "WXYZ"}}
	oS := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "OS", Name: "WXYZ", Attrs: map[string]any{"sid": 1}}
	tS := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "TS", Name: "SRT :26000", Protocol: "SRT", Attrs: map[string]any{}}
	oU := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "OU" + gen, Name: "WXYZ", Attrs: map[string]any{"sid": 1, "interface": "Data" + gen}}
	tU := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "TU" + gen, Name: "UDP 192.168.1.9:49410", Protocol: "UDP", Attrs: map[string]any{"interface": "Data" + gen},
		Keys: egKey(vdcm.DirOut, "192.168.1.9", "10.0.0.2")}
	return egInv{es: []vdcm.Entity{srcE, isvc, oS, tS, oU, tU}, ed: []vdcm.Edge{
		{From: srcE.Ref(), To: isvc.Ref(), Kind: vdcm.EdgeContains},
		{From: isvc.Ref(), To: oS.Ref(), Kind: vdcm.EdgeRoutes}, {From: tS.Ref(), To: oS.Ref(), Kind: vdcm.EdgeContains},
		{From: isvc.Ref(), To: oU.Ref(), Kind: vdcm.EdgeRoutes}, {From: tU.Ref(), To: oU.Ref(), Kind: vdcm.EdgeContains}}}
}

// cycle is one inventory of both devices with the runs that follow it, and returns the services created and retired by the
// Syncers and the engine.
func (r *egRig) cycle(xc egInv) (created, retired int) {
	r.t.Helper()
	for _, d := range []struct {
		name string
		inv  egInv
	}{{"src", r.egSource()}, {"xc", xc}} {
		r.clk.Advance(time.Minute)
		if _, err := r.app.Apply(r.ctx, r.ids[d.name], vdcm.Inventory{Entities: d.inv.es, Edges: d.inv.ed}, &vdcm.DeviceInfo{Name: d.name}); err != nil {
			r.t.Fatal(err)
		}
		res, err := r.syn.Sync(r.ctx, r.ids[d.name])
		if err != nil {
			r.t.Fatal(err)
		}
		created, retired = created+res.Created, retired+res.Retired
	}
	r.clk.Advance(time.Minute)
	er, err := r.cor.RunOnce(r.ctx, true)
	if err != nil {
		r.t.Fatal(err)
	}
	created, retired = created+er.ServicesCreated, retired+er.ServicesRetired
	r.clk.Advance(30 * time.Second)
	if _, err := r.pst.Refresh(r.ctx, nil); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.inc.Cycle(r.ctx); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.hu.Refresh(r.ctx); err != nil {
		r.t.Fatal(err)
	}
	return created, retired
}

func (r *egRig) one(q string, args ...any) (s string) {
	r.t.Helper()
	_ = r.pool.QueryRow(r.ctx, q, args...).Scan(&s)
	return s
}

func (r *egRig) n(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// liveServices is the number of live services with a member on the two devices.
func (r *egRig) liveServices() int {
	return r.n(`SELECT count(DISTINCT s.id) FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text = ANY($1)`, []string{r.ids["src"], r.ids["xc"]})
}

// incidentServices lists the services of the incident of an alarm: id to whether the service is retired.
func (r *egRig) incidentServices(incidentID string) map[string]bool {
	r.t.Helper()
	rows, err := r.pool.Query(r.ctx, `SELECT x.service_id::text, s.retired_at IS NOT NULL FROM incident_service x JOIN service s ON s.id=x.service_id WHERE x.incident_id=$1::uuid`, incidentID)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		var retired bool
		if err := rows.Scan(&id, &retired); err != nil {
			r.t.Fatal(err)
		}
		out[id] = retired
	}
	return out
}

// Regression (lab, 2026-11-14 19:29): an alarm open on an output that the device replaces moved, for the life of the
// transient service the engine made of the isolated entity, from the programme's service to that one (the programme went
// OK, the transient ALARM, the incident got a row for a service that was then retired). With the grace of the edges the old
// output stays in its programme, so the alarm, its incident and the health stay where they were through the grace cycle;
// the incident ends with the removal of the output.
func TestAlarmOnASwappedOutputStaysOnTheProgrammeThroughTheGraceCycle(t *testing.T) {
	r := newEGRig(t)
	xc := r.egXCoder("3")
	r.cycle(xc)
	r.cycle(xc)
	parent := r.one(`SELECT s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id=$1::uuid AND e.native_id='XI'`, r.ids["xc"])
	if parent == "" || r.liveServices() != 1 {
		t.Fatalf("the programme is not one service: parent %q, %d live services", parent, r.liveServices())
	}

	// A critical loss alarm is open on the UDP output service.
	oldOut := r.one(`SELECT id::text FROM entity WHERE vdcm_id=$1::uuid AND native_id='OU3'`, r.ids["xc"])
	var alarmID string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm','loss|OU3','TS loss','critical','loss',$2::uuid,$3,'open') RETURNING id::text`, r.ids["xc"], oldOut, r.clk.Now().Add(-time.Minute)).Scan(&alarmID); err != nil {
		t.Fatal(err)
	}
	r.cycle(xc)
	incidentID := r.one(`SELECT incident_id::text FROM alarm WHERE id=$1::uuid`, alarmID)
	if incidentID == "" {
		t.Fatal("the alarm has no incident")
	}
	if got := r.incidentServices(incidentID); len(got) != 1 || got[parent] {
		t.Fatalf("before the swap the incident affects the programme only: %v (parent %s)", got, parent)
	}
	if h := r.one(`SELECT health FROM service WHERE id=$1::uuid`, parent); h != "ALARM" {
		t.Fatalf("before the swap the programme is %s", h)
	}

	// The device replaces the UDP output: the old one is absent once.
	swapped := r.egXCoder("2")
	if created, retired := r.cycle(swapped); created != 0 || retired != 0 {
		t.Fatalf("grace cycle created %d and retired %d services", created, retired)
	}
	if r.liveServices() != 1 {
		t.Fatalf("grace cycle: %d live services", r.liveServices())
	}
	if got := r.one(`SELECT incident_id::text FROM alarm WHERE id=$1::uuid`, alarmID); got != incidentID {
		t.Fatalf("grace cycle: the alarm moved to incident %q (was %s)", got, incidentID)
	}
	if st := r.one(`SELECT state FROM incident WHERE id=$1::uuid`, incidentID); st == "resolved" {
		t.Fatalf("grace cycle: the incident is %s while the alarm is open", st)
	}
	if got := r.incidentServices(incidentID); len(got) != 1 || got[parent] {
		t.Fatalf("grace cycle: the incident must still affect the programme only (no second service): %v (parent %s)", got, parent)
	}
	if h := r.one(`SELECT health FROM service WHERE id=$1::uuid`, parent); h != "ALARM" {
		t.Fatalf("grace cycle: the programme is %s, want ALARM", h)
	}

	// The old output is removed: the device never clears the alarm, but nothing binds it to a service any more.
	if created, retired := r.cycle(swapped); created != 0 || retired != 0 {
		t.Fatalf("removal cycle created %d and retired %d services", created, retired)
	}
	r.cycle(swapped)
	if r.liveServices() != 1 {
		t.Fatalf("after the removal: %d live services", r.liveServices())
	}
	if st := r.one(`SELECT state FROM incident WHERE id=$1::uuid`, incidentID); st != "resolved" {
		t.Fatalf("the incident is %q after the output is removed, want resolved", st)
	}
	if h := r.one(`SELECT health FROM service WHERE id=$1::uuid`, parent); h != "OK" {
		t.Fatalf("the programme is %s after the removal, want OK", h)
	}
	for id, retired := range r.incidentServices(incidentID) {
		if retired {
			t.Fatalf("the incident has a row for the retired service %s", id)
		}
	}
}

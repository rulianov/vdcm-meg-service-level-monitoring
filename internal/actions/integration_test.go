//go:build integration

package actions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/store"
)

// The facts come from the real tables and the path from the real path store:
// the plan is computed end to end, the device is a fake.
func TestPlanAndExecuteFromTheDatabase(t *testing.T) {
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
	vd := id(`INSERT INTO vdcm (name, mgmt_host, rest_state, health) VALUES ($1,$2,'up','OK') RETURNING id::text`,
		"MUX 01 "+tag, "10.251."+itoa(int(b[0]))+"."+itoa(int(b[1])))
	var service string
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, service)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, vd)
	})
	nat := func(n int) string { return "5" + tag + "0000-0000-0000-0000-00000000000" + itoa(n) }
	ent := func(kind string, n int, name, attrs string) string {
		return id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,$2,$3,$4,'UDP',$5::jsonb) RETURNING id::text`,
			vd, kind, nat(n), name, attrs)
	}
	edge := func(from, to, kind string, active *bool) {
		exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, active) VALUES ($1::uuid,$2::uuid,$3,$4)`, from, to, kind, active)
	}
	yes, no := true, false
	main := ent("source", 1, "main in", `{"metricTS":"233.32.1.8:50000","tsBackupMode":"NonRevertive","activeBackupTS":1}`)
	bk := ent("source", 2, "backup in", `{"metricTS":"233.33.1.2:50000","backupOf":"x","backupIndex":1}`)
	is := ent("input_service", 3, "svc", `{}`)
	ib := ent("input_service", 4, "svc bk", `{}`)
	os := ent("output_service", 5, "svc", `{}`)
	ots := ent("output_ts", 6, "ts", `{"metricTS":"235.10.1.1:50000"}`)
	edge(main, bk, "ts_backup", &yes)
	edge(main, is, "contains", nil)
	edge(bk, ib, "contains", nil)
	edge(ots, os, "contains", nil)
	edge(is, os, "routes", &no)
	edge(ib, os, "backup", &yes)
	service = id(`INSERT INTO service (name, anchor_key, functions, health) VALUES ($1,$2,'{passthrough}','OK') RETURNING id::text`, "actions-it-"+tag, "xd:actions-it-"+tag)
	for _, e := range []string{main, bk, is, ib, os, ots} {
		exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, service, e)
	}

	clk := clock.NewFake(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	ps := &path.Store{Pool: pool, Clock: clk}
	w := &fakeWriter{}
	var audited []string
	svc := &Service{
		Paths: ps, Facts: PGFacts{Pool: pool},
		Devices: fakeDevices{map[string]*registry.VDCM{vd: {ID: vd, Name: "MUX 01", Enabled: true, RESTState: "up", HasPrivPass: true}}},
		Writers: func(context.Context, *registry.VDCM) (DeviceWriter, error) { return w, nil },
		Audit: func(_ context.Context, _ *auth.Principal, action, target string, _, _ any) {
			audited = append(audited, action+" "+target)
		},
		Timeout: 10 * time.Second,
	}
	l, err := svc.List(ctx, service)
	if err != nil {
		t.Fatal(err)
	}
	if l.PathVersion < 1 {
		t.Fatalf("path version %d", l.PathVersion)
	}
	titles := map[string]Action{}
	for _, a := range l.Items {
		titles[a.Title] = a
	}
	useMain, ok := titles["Use input 233.32.1.8:50000 on MUX 01 "+tag]
	if !ok {
		t.Fatalf("actions: %v", keys(titles))
	}
	if !useMain.Available || useMain.From.Label != "IN 233.33.1.2:50000" || useMain.To.Role != "main" || useMain.plan.targetNative != nat(1) {
		t.Errorf("%+v", useMain)
	}
	if a := titles["Use input 233.33.1.2:50000 on MUX 01 "+tag]; a.Available || a.ReasonCode != ReasonAlreadyActive {
		t.Errorf("%+v", a)
	}
	leg := titles["Switch output 235.10.1.1:50000 to main input 233.32.1.8:50000 on MUX 01 "+tag]
	if leg.Title == "" || !leg.Available || leg.Kind != KindSwitchLeg || leg.From.Role != "backup" {
		t.Errorf("output leg action: %+v (all: %v)", leg, keys(titles))
	}

	w.ts = vdcm.InputSelect{Sent: true, Verified: true, Before: vdcm.TSBackupState{MainSource: nat(1), Active: 1, Backups: []string{nat(2)}},
		After: vdcm.TSBackupState{MainSource: nat(1), Active: 0, Backups: []string{nat(2)}}}
	out, err := svc.Execute(ctx, &auth.Principal{Username: "it", Role: auth.RoleEngineer}, service, useMain.ID, good("integration"))
	if err != nil || out.Status != StatusDone {
		t.Fatalf("%+v %v", out, err)
	}
	if len(audited) != 1 || audited[0] != AuditSwitch+" "+service {
		t.Errorf("audit: %v", audited)
	}
	if len(w.tsReq) != 1 || w.tsReq[0].Main != nat(1) || w.tsReq[0].Target != nat(1) {
		t.Errorf("request: %+v", w.tsReq)
	}
}

func keys(m map[string]Action) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func itoa(n int) string {
	const digits = "0123456789"
	if n == 0 {
		return "0"
	}
	var s []byte
	for n > 0 {
		s = append([]byte{digits[n%10]}, s...)
		n /= 10
	}
	return string(s)
}

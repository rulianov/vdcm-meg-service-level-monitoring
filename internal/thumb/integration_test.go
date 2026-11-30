//go:build integration

package thumb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strconv"
	"testing"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

// The positions of a real stored service: facts from the tables, the path from the path store, the
// global setting from app_setting. The device is not contacted (it is marked unreachable).
func TestPositionsFromTheDatabase(t *testing.T) {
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
	vd := id(`INSERT INTO vdcm (name, mgmt_host, rest_state, health) VALUES ($1,$2,'down','ALARM') RETURNING id::text`,
		"Gateway "+tag, "10.252."+strconv.Itoa(int(b[0]))+"."+strconv.Itoa(int(b[1])))
	var service string
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, service)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, vd)
		_, _ = pool.Exec(ctx, `DELETE FROM app_setting WHERE key='thumbnails'`)
	})
	ent := func(kind string, n int, name, attrs string) string {
		return id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,$2,$3,$4,'UDP',$5::jsonb) RETURNING id::text`,
			vd, kind, "6"+tag+"0000-0000-0000-0000-00000000000"+strconv.Itoa(n), name, attrs)
	}
	src := ent("source", 1, "in", `{"inputType":"XGRESS","interface":"Data1","targetIp":"233.1.1.1","targetUdp":5000}`)
	is := ent("input_service", 2, "svc", `{"serviceId":7}`)
	ots := ent("output_ts", 3, "out", `{"outputType":"XGRESS","interface":"Data2","targetIp":"234.1.1.1","targetUdp":6000}`)
	os := ent("output_service", 4, "svc", `{"sid":7}`)
	exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,'contains')`, src, is)
	exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,'contains')`, ots, os)
	exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,'routes')`, is, os)
	service = id(`INSERT INTO service (name, anchor_key, functions, health) VALUES ($1,$2,'{passthrough}','OK') RETURNING id::text`, "thumb-it-"+tag, "xd:thumb-it-"+tag)
	for _, e := range []string{src, is, os, ots} {
		exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, service, e)
	}

	facts, err := PGFacts{Pool: pool}.Facts(ctx, service)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Members) != 4 || len(facts.Edges) != 2 {
		t.Fatalf("facts: %d members, %d contains edges (the routes edge must not be read)", len(facts.Members), len(facts.Edges))
	}

	settings := &appsettings.Store{Pool: pool}
	if err := settings.SetThumbnails(ctx, appsettings.Thumbnails{Enabled: true, RefreshSeconds: 9, MaxPerDevice: 3}, "it"); err != nil {
		t.Fatal(err)
	}
	got, meta, err := settings.Thumbnails(ctx)
	if err != nil || got.RefreshSeconds != 9 || got.MaxPerDevice != 3 || !meta.Custom {
		t.Fatalf("setting round trip: %+v %+v %v", got, meta, err)
	}

	svc := &Service{
		Paths: &path.Store{Pool: pool, Clock: clock.Real{}}, Facts: PGFacts{Pool: pool},
		Settings: func(ctx context.Context) (appsettings.Thumbnails, error) {
			v, _, err := settings.Thumbnails(ctx)
			return v, err
		},
		Readers: func(context.Context, string) (Reader, error) {
			t.Error("a device was contacted")
			return nil, ErrNoCredential
		},
	}
	l, err := svc.Positions(ctx, service)
	if err != nil {
		t.Fatal(err)
	}
	if l.RefreshSeconds != 9 || len(l.Positions) != 2 {
		t.Fatalf("listing %+v", l)
	}
	for _, p := range l.Positions {
		if p.Supported || p.Reason != ReasonDeviceUnreachable || p.Scope != ScopeStream && p.Scope != ScopeService {
			t.Errorf("%+v", p)
		}
	}
}

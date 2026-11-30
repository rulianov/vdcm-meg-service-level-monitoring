//go:build integration

package pids

import (
	"context"
	"os"
	"testing"

	"vdcm-monitor/internal/store"
)

// PGEntities reads attrs.netEndpoint of the entity and gives the endpoint of the kind and protocol it has.
func TestPGEntitiesReadTheNetworkEndpoint(t *testing.T) {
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
	var vd, rist, udp string
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_state) VALUES ('xCoder ne', '10.9.8.7', 'up') RETURNING id::text`).Scan(&vd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id = $1::uuid`, vd) })
	if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,'output_ts','o1','RIST :26000','RIST',
		'{"netEndpoint":{"mode":"listener","port":34004,"bind":"192.0.2.101","iface":"Data2","profile":"Main"},"netAddress":"192.0.2.101:34004"}') RETURNING id::text`, vd).Scan(&rist); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,'source','s1','IN','UDP','{}') RETURNING id::text`, vd).Scan(&udp); err != nil {
		t.Fatal(err)
	}
	pe := PGEntities{Pool: pool}
	e, err := pe.Entity(ctx, rist)
	if err != nil || e.Endpoint == nil || e.Endpoint.Text != "192.0.2.101:34004" || e.Endpoint.Iface != "Data2" || e.Label != "RIST :26000" {
		t.Fatalf("%+v %v", e, err)
	}
	if e, err := pe.Entity(ctx, udp); err != nil || e.Endpoint != nil {
		t.Fatalf("%+v %v", e, err)
	}
}

//go:build integration

package metrics

import (
	"context"
	"os"
	"testing"

	"vdcm-monitor/internal/store"
)

// The entity of a metrics block carries the real network endpoint of an SRT or RIST end, next to the internal port that
// finds its series (MetricTS).
func TestInventoryEntityCarriesTheNetworkEndpoint(t *testing.T) {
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
	var vd, out, udp string
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host) VALUES ('gw ne', '10.9.8.6') RETURNING id::text`).Scan(&vd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id = $1::uuid`, vd) })
	if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,'output_ts','o1','RIST :26000','RIST',
		'{"metricTS":":26000","netEndpoint":{"mode":"listener","port":34004},"netAddress":":34004"}') RETURNING id::text`, vd).Scan(&out); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,'source','s1','IN','UDP','{"metricTS":"233.1.1.1:5000"}') RETURNING id::text`, vd).Scan(&udp); err != nil {
		t.Fatal(err)
	}
	inv := PGInventory{Pool: pool}
	e, err := inv.Entity(ctx, out)
	if err != nil || e.MetricTS != ":26000" || e.Endpoint == nil || e.Endpoint.Text != ":34004" || e.Endpoint.Port != 34004 {
		t.Fatalf("%+v %v", e, err)
	}
	if e, err := inv.Entity(ctx, udp); err != nil || e.Endpoint != nil || e.MetricTS != "233.1.1.1:5000" {
		t.Fatalf("%+v %v", e, err)
	}
}

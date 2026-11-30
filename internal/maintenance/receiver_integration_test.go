//go:build integration

package maintenance

import (
	"context"
	"os"
	"testing"
	"time"

	"vdcm-monitor/internal/store"
)

// A receive-only input (role 'receiver') on another device is not "a device the service runs on": a window on the
// sending device alone still covers the service, and one on the receiving device alone does not.
func TestReceiveOnlyDeviceDoesNotBlockCoverage(t *testing.T) {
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
	id := func(q string, args ...any) (s string) {
		t.Helper()
		if err := pool.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return
	}
	suffix := time.Now().Format("150405.000000")
	va := id(`INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "mnt-a-"+suffix, "10.249.1.1")
	vb := id(`INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "mnt-b-"+suffix, "10.249.1.2")
	svc := id(`INSERT INTO service (name) VALUES ($1) RETURNING id::text`, "mnt-"+suffix)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM maintenance_window WHERE reason=$1`, "t-"+suffix)
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE id::text=$1`, svc)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text = ANY($1)`, []string{va, vb})
	})
	ea := id(`INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'output_ts','t','t') RETURNING id::text`, va)
	eb := id(`INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'source','s','s') RETURNING id::text`, vb)
	if _, err := pool.Exec(ctx, `INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'output_ts'),($1::uuid,$3::uuid,'receiver')`, svc, ea, eb); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	s := &Store{Pool: pool}
	cover := func(vdcmID string) bool {
		t.Helper()
		w, err := s.Create(ctx, Window{Scope: Scope{VDCMIDs: []string{vdcmID}}, Start: now.Add(-time.Hour), End: now.Add(time.Hour), TZ: "UTC", Reason: "t-" + suffix, CreatedBy: "test"})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Delete(ctx, w.ID) }()
		got, err := s.CoveredServices(ctx, now)
		if err != nil {
			t.Fatal(err)
		}
		_, ok := got[svc]
		return ok
	}
	if !cover(va) {
		t.Error("a window on the sending device covers the service")
	}
	if cover(vb) {
		t.Error("a window on the receiving device alone covers the service")
	}
}

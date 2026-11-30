//go:build integration

package correlation

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"vdcm-monitor/internal/servicegroup"
	"vdcm-monitor/internal/store"
)

// A retired service forwards its masks, silences and maintenance windows to the live service it was merged into,
// through a chain, once, with an audit entry for every row.
func TestFollowForwardsMovesWhatNamesARetiredService(t *testing.T) {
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
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // the test never commits

	var live, mid, old, lone string
	mk := func(name string, retired bool, fwd *string) string {
		var id string
		ret := "NULL"
		if retired {
			ret = "now()"
		}
		if err := tx.QueryRow(ctx, `INSERT INTO service (name, retired_at, forwarded_to) VALUES ($1, `+ret+`, $2::uuid) RETURNING id::text`, name, fwd).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	live = mk("live", false, nil)
	mid = mk("mid", true, &live)
	old = mk("old", true, &mid) // old -> mid -> live
	lone = mk("lone", true, nil)

	var maskOld, maskLone, maskLive string
	mask := func(svc string) string {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO alarm_mask (scope_kind, service_id, alarm_name, reason, created_by) VALUES ('service', $1::uuid, 'x', 'r', 't') RETURNING id::text`, svc).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	maskOld, maskLone, maskLive = mask(old), mask(lone), mask(live)
	var silID, winID string
	if err := tx.QueryRow(ctx, `INSERT INTO silence (matcher, ends_at, created_by) VALUES (jsonb_build_object('serviceId', $1::text, 'alarmName', 'a'), now() + interval '1 day', 't') RETURNING id::text`, mid).Scan(&silID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO maintenance_window (scope, starts_at, ends_at, created_by) VALUES (jsonb_build_object('serviceIds', jsonb_build_array($1::text, $2::text, $3::text), 'tags', jsonb_build_array('t1')), now(), now() + interval '1 hour', 't') RETURNING id::text`, old, live, lone).Scan(&winID); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	res, err := FollowForwards(ctx, tx, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Masks != 1 || res.Silences != 1 || res.Windows != 1 {
		t.Fatalf("moved %+v, want one mask, one silence, one window", res)
	}
	svcOf := func(id string) string {
		var s string
		if err := tx.QueryRow(ctx, `SELECT service_id::text FROM alarm_mask WHERE id = $1::uuid`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got := svcOf(maskOld); got != live {
		t.Errorf("mask on old = %s, want the live service (through the chain)", got)
	}
	if got := svcOf(maskLone); got != lone {
		t.Errorf("a retired service without a forward keeps its mask, got %s", got)
	}
	if got := svcOf(maskLive); got != live {
		t.Errorf("mask on the live service moved to %s", got)
	}
	var sid string
	if err := tx.QueryRow(ctx, `SELECT matcher->>'serviceId' FROM silence WHERE id = $1::uuid`, silID).Scan(&sid); err != nil || sid != live {
		t.Errorf("silence serviceId = %q (%v), want %s", sid, err, live)
	}
	var scope []byte
	if err := tx.QueryRow(ctx, `SELECT scope FROM maintenance_window WHERE id = $1::uuid`, winID).Scan(&scope); err != nil {
		t.Fatal(err)
	}
	var sc struct {
		ServiceIDs []string `json:"serviceIds"`
		Tags       []string `json:"tags"`
	}
	_ = json.Unmarshal(scope, &sc)
	if len(sc.ServiceIDs) != 2 || sc.ServiceIDs[0] != live || sc.ServiceIDs[1] != lone || len(sc.Tags) != 1 {
		t.Errorf("window scope %+v, want [live lone] deduplicated with the tags kept", sc)
	}
	var n int
	var before, after string
	if err := tx.QueryRow(ctx, `SELECT count(*), coalesce(max(before::text),''), coalesce(max(after::text),'') FROM audit_log WHERE action = 'service.forward' AND at = $1`, now).Scan(&n, &before, &after); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("audit entries %d, want 3", n)
	}
	if before == "" || after == "" {
		t.Errorf("audit entry without before/after: %q %q", before, after)
	}
	again, err := FollowForwards(ctx, tx, now.Add(time.Second))
	if err != nil || again.Total() != 0 {
		t.Errorf("second run moved %+v (%v), want nothing", again, err)
	}
}

func servicegroupForwardedTo(r *rig, id string) (string, bool) {
	return servicegroup.ForwardedTo(r.ctx, r.pool, id)
}

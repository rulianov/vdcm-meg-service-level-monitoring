//go:build integration

package live

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/service/impactfixture"
	"vdcm-monitor/internal/store"
)

// oldAlarmDetailSQL is the live feed's alarm detail query before audit P-1: the derived rows were matched with
// d.alarm_id = a.id::text, which read all of alarm_impact for each alarm.
const oldAlarmDetailSQL = `
		SELECT ae.id, ae.alarm_id::text, ae.kind, a.vdcm_id::text, a.name, a.severity, a.state, a.category,
		       coalesce(a.entity_id::text, ''),
		       coalesce((SELECT array_agg(DISTINCT x.service_id) FROM (
		           SELECT sm.service_id::text AS service_id FROM service_member sm WHERE sm.entity_id = a.entity_id
		           UNION
		           SELECT d.service_id FROM (` + impactfixture.OldDerivedImpactSQL + `) d WHERE d.alarm_id = a.id::text) x), '{}'::text[])
		FROM alarm_event ae JOIN alarm a ON a.id = ae.alarm_id
		WHERE ae.id = ANY($1) ORDER BY ae.id`

// The feed's alarm detail (alarm columns and the sorted service ids) is the same before and after the rewrite, for the
// last 50 events of random data and for all of it (a failure prints the seed).
func TestAlarmDetailRewriteMatchesOldSQL(t *testing.T) {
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
	run := func(q string, ids []int64) []string {
		t.Helper()
		rows, err := pool.Query(ctx, q, ids)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id int64
			var alarm, kind, vdcm, name, sev, state, cat, entity string
			var services []string
			if err := rows.Scan(&id, &alarm, &kind, &vdcm, &name, &sev, &state, &cat, &entity, &services); err != nil {
				t.Fatal(err)
			}
			sort.Strings(services) // array_agg(DISTINCT) is sorted already; do not rely on it
			out = append(out, fmt.Sprintf("%d|%s|%s|%s|%s|%s|%s|%s|%s|%s", id, alarm, kind, vdcm, name, sev, state, cat, entity, strings.Join(services, ",")))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	withServices := 0
	for _, seed := range []int64{1, 2, 3, 4, time.Now().UnixNano() % 1_000_000} {
		fx, err := impactfixture.Seed(ctx, pool, seed)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fx.Remove(context.WithoutCancel(ctx), pool) })
		for _, ids := range [][]int64{fx.Events[len(fx.Events)-50:], fx.Events} {
			old, got := run(oldAlarmDetailSQL, ids), run(alarmDetailSQL, ids)
			if len(old) != len(ids) {
				t.Fatalf("seed %d: oracle returned %d rows for %d events", seed, len(old), len(ids))
			}
			if fmt.Sprint(old) != fmt.Sprint(got) {
				t.Fatalf("seed %d, %d events:\nold %v\nnew %v", seed, len(ids), old, got)
			}
			for _, r := range got {
				if !strings.HasSuffix(r, "|") {
					withServices++
				}
			}
		}
	}
	if withServices == 0 {
		t.Fatal("no alarm with services in the comparison")
	}
}

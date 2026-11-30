//go:build integration

package service

import (
	"context"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/service/impactfixture"
	"vdcm-monitor/internal/store"
)

// Audit P-1: DerivedImpactSQL used to expose alarm_id and service_id as text only, so every reader that joined them
// to a uuid column cast one side and the planner read all of alarm_impact. The readers now use the uuid columns. These
// constants are the queries as they were before the change; the test runs old and new on random data and demands
// identical answers.

// oldDerivedImpactSQL is DerivedImpactSQL before the change (text columns only).
const oldDerivedImpactSQL = `
SELECT ai.alarm_id::text AS alarm_id, a.entity_id::text AS entity_id, ai.service_id::text AS service_id
  FROM alarm_impact ai
  JOIN alarm a ON a.id = ai.alarm_id
 WHERE ai.impact = 'service'
   AND ((a.entity_id IS NOT NULL
         AND NOT EXISTS (SELECT 1 FROM service_member m WHERE m.service_id = ai.service_id AND m.entity_id = a.entity_id))
     OR (a.entity_id IS NULL
         AND NOT EXISTS (SELECT 1 FROM service_member m JOIN entity en ON en.id = m.entity_id
                          WHERE m.service_id = ai.service_id AND en.vdcm_id = a.vdcm_id)))`

// oldServicesSQL is servicesSQL before the change (it joined alarm_impact and the derived rows through casts).
const oldServicesSQL = `
WITH alarms AS (
  -- Only alarms that count: open, flapping and clearing (still held). A
  -- soaking alarm has not been confirmed yet. A flapping alarm warns, and only
  -- a critical service-affecting one alarms, so that a toggling quality or
  -- major alarm does not make the service flip between OK and ALARM. The
  -- impact computed by the alarm engine (alarm_impact) caps an alarm that
  -- sits on a standby leg to a warning, or drops it for the service; without
  -- a row (the engine has not looked yet) the alarm counts in full, except on a receive-only input
  -- (role 'receiver'), which can warn the service but never alarm it, with or without a row.
  -- The second branch is the alarms of the backup service's chain while the service is on air with it: alarm_impact
  -- rows with impact 'service' of an entity that is not a member of the service (service.DerivedImpactSQL). They
  -- count like a member's alarm; without the row nothing changes. The final bool_or counts nothing twice.
  SELECT service_id, bool_or(alarmed) AS alarmed, bool_or(warned) AS warned
  FROM (
    SELECT m.service_id,
           bool_or(a.category IN ('loss','etr290_p1','av','equipment','packager','timing') AND a.severity IN ('critical','major')
                 AND (a.state <> 'flapping' OR a.severity = 'critical')
                   AND m.role <> 'receiver'
                   AND coalesce(i.impact, 'service') = 'service') AS alarmed,
           bool_or(a.severity <> 'info' AND coalesce(i.impact, 'service') <> 'none') AS warned
    FROM service_member m
    JOIN alarm a ON a.entity_id = m.entity_id AND a.state IN ('open','flapping','clearing')
    LEFT JOIN alarm_impact i ON i.alarm_id = a.id AND i.service_id = m.service_id
    GROUP BY m.service_id
    UNION ALL
    SELECT d.service_id::uuid,
           bool_or(a.category IN ('loss','etr290_p1','av','equipment','packager','timing') AND a.severity IN ('critical','major')
                 AND (a.state <> 'flapping' OR a.severity = 'critical')),
           bool_or(a.severity <> 'info')
    FROM (
SELECT ai.alarm_id::text AS alarm_id, a.entity_id::text AS entity_id, ai.service_id::text AS service_id
  FROM alarm_impact ai
  JOIN alarm a ON a.id = ai.alarm_id
 WHERE ai.impact = 'service'
   AND ((a.entity_id IS NOT NULL
         AND NOT EXISTS (SELECT 1 FROM service_member m WHERE m.service_id = ai.service_id AND m.entity_id = a.entity_id))
     OR (a.entity_id IS NULL
         AND NOT EXISTS (SELECT 1 FROM service_member m JOIN entity en ON en.id = m.entity_id
                          WHERE m.service_id = ai.service_id AND en.vdcm_id = a.vdcm_id)))) d
    JOIN alarm a ON a.id = d.alarm_id::uuid AND a.state IN ('open','flapping','clearing')
    GROUP BY d.service_id::uuid
  ) u
  GROUP BY service_id
), reach AS (
  -- A service is only as known as the devices on its path. REST alone is not
  -- needed: the status gauges come over the service metrics, so a device whose
  -- REST interface is down but whose metrics answer (a partial outage) keeps
  -- the states of its services. A receive-only input (role 'receiver') is not on the path: a receiver
  -- that cannot be reached does not make the service unknown.
  SELECT m.service_id, bool_and(v.rest_state = 'up' OR v.svc_metrics_state = 'up') AS up
  FROM service_member m
  JOIN entity e ON e.id = m.entity_id
  JOIN vdcm v ON v.id = e.vdcm_id
  WHERE m.role <> 'receiver'
  GROUP BY m.service_id
)
SELECT s.id::text, s.health,
  CASE WHEN NOT coalesce(r.up, false) THEN 'UNKNOWN'
       WHEN coalesce(a.alarmed, false) THEN 'ALARM'
       WHEN coalesce(a.warned, false) THEN 'WARNING'
       WHEN s.protected THEN 'WARNING' -- running on the backup leg: at least a warning
       ELSE 'OK' END AS desired
FROM service s
LEFT JOIN reach r ON r.service_id = s.id
LEFT JOIN alarms a ON a.service_id = s.id
WHERE s.retired_at IS NULL`

// oldCauseAlarmSQL is causeAlarmSQL before the change.
const oldCauseAlarmSQL = `
SELECT a.id, a.incident_id FROM alarm a
WHERE a.state IN ('open','flapping','clearing')
  AND CASE $2::text
        WHEN 'ALARM' THEN a.category IN ('loss','etr290_p1','av','equipment','packager','timing') AND a.severity IN ('critical','major')
        ELSE a.severity <> 'info' END
  AND (CASE $1::text
         WHEN 'service' THEN a.entity_id IN (SELECT entity_id FROM service_member WHERE service_id = $3::uuid)
                             OR a.id IN (SELECT d.alarm_id::uuid FROM (SELECT ai.alarm_id::text AS alarm_id, a.entity_id::text AS entity_id, ai.service_id::text AS service_id
  FROM alarm_impact ai
  JOIN alarm a ON a.id = ai.alarm_id
 WHERE ai.impact = 'service'
   AND ((a.entity_id IS NOT NULL
         AND NOT EXISTS (SELECT 1 FROM service_member m WHERE m.service_id = ai.service_id AND m.entity_id = a.entity_id))
     OR (a.entity_id IS NULL
         AND NOT EXISTS (SELECT 1 FROM service_member m JOIN entity en ON en.id = m.entity_id
                          WHERE m.service_id = ai.service_id AND en.vdcm_id = a.vdcm_id)))) d WHERE d.service_id::uuid = $3::uuid)
         ELSE a.vdcm_id = $3::uuid END)
ORDER BY CASE a.severity WHEN 'critical' THEN 0 WHEN 'major' THEN 1 WHEN 'minor' THEN 2 WHEN 'warning' THEN 3 ELSE 4 END, a.opened_at, a.id
LIMIT 1`

func diffPool(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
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
	return ctx, pool
}

// diffRows runs q and returns one string per row (columns joined, NULL as <nil>), sorted.
func diffRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, q string, args ...any) []string {
	t.Helper()
	rows, err := pool.Query(ctx, q, args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			t.Fatal(err)
		}
		s := ""
		for _, v := range vals {
			if b, ok := v.([16]byte); ok {
				v = fmt.Sprintf("%x", b)
			}
			s += fmt.Sprintf("%v|", v)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func sameRows(t *testing.T, what string, seed int64, old, got []string) {
	t.Helper()
	if len(old) != len(got) {
		t.Errorf("seed %d, %s: old %d rows, new %d rows", seed, what, len(old), len(got))
		return
	}
	for i := range old {
		if old[i] != got[i] {
			t.Errorf("seed %d, %s: row %d differs: old %q new %q", seed, what, i, old[i], got[i])
			return
		}
	}
}

// The derived rows (all five columns), the service health and the cause alarm of every service and device give the
// same answers before and after the rewrite, on random data (fixed seeds plus one from the clock; a failure prints the seed).
func TestDerivedImpactRewriteMatchesOldSQL(t *testing.T) {
	ctx, pool := diffPool(t)
	seeds := []int64{1, 2, 3, 4, 5, 6, time.Now().UnixNano() % 1_000_000}
	if oldServicesSQL == servicesSQL || oldDerivedImpactSQL == DerivedImpactSQL || oldCauseAlarmSQL == causeAlarmSQL {
		t.Fatal("the oracle must differ from the code under test")
	}
	derivedLive := 0
	for _, seed := range seeds {
		fx, err := impactfixture.Seed(ctx, pool, seed)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fx.Remove(context.WithoutCancel(ctx), pool) })
		if fx.Derived == 0 {
			t.Fatalf("seed %d produced no derived impact rows: the comparison would prove nothing", seed)
		}

		// 1. the view: old text columns against the new text columns, and the uuid columns against the text ones.
		old := diffRows(t, ctx, pool, `SELECT alarm_id, entity_id, service_id FROM (`+oldDerivedImpactSQL+`) d`)
		sameRows(t, "derived (text columns)", seed, old, diffRows(t, ctx, pool, `SELECT alarm_id, entity_id, service_id FROM (`+DerivedImpactSQL+`) d`))
		sameRows(t, "derived (uuid columns)", seed, old, diffRows(t, ctx, pool,
			`SELECT alarm_uuid::text, entity_id, service_uuid::text FROM (`+DerivedImpactSQL+`) d`))
		// the restricted form health reads: the same rows for the alarms it holds
		sameRows(t, "derived over live relations", seed,
			diffRows(t, ctx, pool, `SELECT d.alarm_id, d.entity_id, d.service_id FROM (`+oldDerivedImpactSQL+`) d
				JOIN alarm a ON a.id = d.alarm_id::uuid AND a.state IN ('open','flapping','clearing')`),
			diffRows(t, ctx, pool, `WITH live_alarm AS MATERIALIZED (SELECT id, entity_id, vdcm_id FROM alarm WHERE state IN ('open','flapping','clearing')),
				live_impact AS MATERIALIZED (SELECT alarm_id, service_id, impact FROM alarm_impact WHERE alarm_id IN (SELECT id FROM live_alarm))
				SELECT d.alarm_id, d.entity_id, d.service_id FROM (`+DerivedImpactOver("live_alarm", "live_impact")+`) d`))
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM (`+DerivedImpactSQL+`) d JOIN alarm a ON a.id = d.alarm_uuid
			WHERE a.state IN ('open','flapping','clearing') AND a.identity_key LIKE $1`, fx.Tag+"-%").Scan(&n); err != nil {
			t.Fatal(err)
		}
		derivedLive += n

		// 2. the health refresh query, every service of the database
		oldH := diffRows(t, ctx, pool, oldServicesSQL)
		newH := diffRows(t, ctx, pool, servicesSQL)
		sameRows(t, "health", seed, oldH, newH)
		if len(oldH) == 0 {
			t.Fatalf("seed %d: the health query returned no row", seed)
		}

		// 3. the cause alarm of every service and every device, for both target states
		check := func(kind, id, to string) {
			t.Helper()
			var a, b []string
			for i, q := range []string{oldCauseAlarmSQL, causeAlarmSQL} {
				rows := diffRows(t, ctx, pool, `SELECT id::text, incident_id::text FROM (`+q+`) x`, kind, to, id)
				if i == 0 {
					a = rows
				} else {
					b = rows
				}
			}
			sameRows(t, fmt.Sprintf("cause %s %s %s", kind, id, to), seed, a, b)
		}
		for _, s := range fx.Services {
			check("service", s, "ALARM")
			check("service", s, "WARNING")
		}
		for _, v := range fx.VDCMs {
			check("vdcm", v, "ALARM")
			check("vdcm", v, "WARNING")
		}
	}
	if derivedLive == 0 {
		t.Fatal("no live derived alarm in any seed: the health comparison did not exercise the derived branch")
	}
}

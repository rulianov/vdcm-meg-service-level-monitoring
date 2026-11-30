//go:build integration

package query

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/service/impactfixture"
	"vdcm-monitor/internal/store"
)

// The readers of service.DerivedImpactSQL in this package as they were before audit P-1 (text comparisons with
// id::text and ::uuid[]::text[] casts). The test runs old and new on random data and demands identical answers.

const oldOpenServiceAlarmsSQL = `(
  SELECT a.id FROM service_member m JOIN alarm a ON a.entity_id = m.entity_id AND a.state IN ('open','flapping','clearing')
  WHERE m.service_id = s.id
  UNION
  SELECT a.id FROM (` + impactfixture.OldDerivedImpactSQL + `) d JOIN alarm a ON a.id::text = d.alarm_id AND a.state IN ('open','flapping','clearing')
  WHERE d.service_id = s.id::text)`

func oldAlarmInServicesSQL(ids string) string {
	return `(EXISTS (SELECT 1 FROM service_member m WHERE m.service_id = ANY(` + ids + `::uuid[]) AND m.entity_id = a.entity_id)
 OR EXISTS (SELECT 1 FROM (` + impactfixture.OldDerivedImpactSQL + `) dv WHERE dv.alarm_id = a.id::text AND dv.service_id = ANY(` + ids + `::uuid[]::text[])))`
}

const oldAlarmServicesSQL = `SELECT DISTINCT x.alarm_id, s.id::text, s.name, s.health
 FROM (SELECT a.id::text AS alarm_id, m.service_id::text AS service_id FROM alarm a JOIN service_member m ON m.entity_id = a.entity_id WHERE a.id = ANY($1::uuid[])
       UNION
       SELECT d.alarm_id, d.service_id FROM (` + impactfixture.OldDerivedImpactSQL + `) d WHERE d.alarm_id = ANY($1::uuid[]::text[])) x
 JOIN service s ON s.id::text = x.service_id AND s.retired_at IS NULL ORDER BY 1, 3`

// oldAlarmDerivedTermSQL is the last branch of alarmTermSQL before the change (the others did not read the derived rows).
const oldAlarmDerivedTermSQL = `a.id::text IN (SELECT d.alarm_id FROM (` + impactfixture.OldDerivedImpactSQL + `) d JOIN service s ON s.id::text = d.service_id
                   WHERE s.retired_at IS NULL AND strpos(lower(concat_ws(' ', s.name, s.channel_id)), lower($1::text)) > 0)`

func queryStrings(t *testing.T, ctx context.Context, pool *pgxpool.Pool, q string, args ...any) []string {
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
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = fmt.Sprint(v)
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func TestDerivedReadersRewriteMatchOldSQL(t *testing.T) {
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

	nonEmpty := map[string]int{}
	same := func(what string, seed int64, old, got []string) {
		t.Helper()
		if fmt.Sprint(old) != fmt.Sprint(got) {
			t.Errorf("seed %d, %s:\nold %v\nnew %v", seed, what, old, got)
		}
		nonEmpty[what] += len(got)
	}
	for _, seed := range []int64{1, 2, 3, 4, time.Now().UnixNano() % 1_000_000} {
		fx, err := impactfixture.Seed(ctx, pool, seed)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fx.Remove(context.WithoutCancel(ctx), pool) })

		// the open alarms of every service (count and ids), as the summary reads them
		same("open alarms of services", seed,
			queryStrings(t, ctx, pool, `SELECT s.id::text, (SELECT string_agg(u.id::text, ',' ORDER BY u.id) FROM `+oldOpenServiceAlarmsSQL+` u) FROM service s`),
			queryStrings(t, ctx, pool, `SELECT s.id::text, (SELECT string_agg(u.id::text, ',' ORDER BY u.id) FROM `+openServiceAlarmsSQL+` u) FROM service s`))

		// the alarm lists of a service filter: the whole fixture, single services, and groups of them
		sets := [][]string{fx.Services, fx.Services[:2], fx.Services[3:9]}
		for _, s := range fx.Services {
			sets = append(sets, []string{s})
		}
		for _, ids := range sets {
			same("alarms in services", seed,
				queryStrings(t, ctx, pool, `SELECT a.id::text FROM alarm a WHERE `+oldAlarmInServicesSQL("$1"), ids),
				queryStrings(t, ctx, pool, `SELECT a.id::text FROM alarm a WHERE `+alarmInServicesSQL("$1"), ids))
		}

		// the services of a page of alarms, and of each alarm alone
		batches := [][]string{fx.Alarms, fx.Alarms[:25]}
		for _, a := range fx.Alarms {
			batches = append(batches, []string{a})
		}
		for _, ids := range batches {
			same("services of alarms", seed,
				queryStrings(t, ctx, pool, oldAlarmServicesSQL, ids),
				queryStrings(t, ctx, pool, alarmServicesSQL, ids))
		}

		// the text search: the derived branch of the term, with words that match one service, several and all
		for _, word := range []string{"-s1", "-s10", "-s3", fx.Tag, "ch2", "nomatch"} {
			oldTerm := strings.ReplaceAll(strings.Replace(alarmTermSQL, `a.id IN (SELECT d.alarm_uuid FROM (`+service.DerivedImpactSQL+`) d JOIN service s ON s.id = d.service_uuid
                   WHERE s.retired_at IS NULL AND strpos(lower(concat_ws(' ', s.name, s.channel_id)), lower(?::text)) > 0)`, strings.Replace(oldAlarmDerivedTermSQL, "$1", "?", 1), 1), "?", "$1")
			if oldTerm == strings.ReplaceAll(alarmTermSQL, "?", "$1") {
				t.Fatal("the oracle term is the new term")
			}
			same("text search term", seed,
				queryStrings(t, ctx, pool, `SELECT a.id::text FROM alarm a WHERE `+oldTerm, word),
				queryStrings(t, ctx, pool, `SELECT a.id::text FROM alarm a WHERE `+strings.ReplaceAll(alarmTermSQL, "?", "$1"), word))
		}
	}
	for what, n := range nonEmpty {
		if n == 0 {
			t.Errorf("%s: every comparison was empty, it proved nothing", what)
		}
	}
}

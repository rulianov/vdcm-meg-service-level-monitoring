//go:build integration

package notify

import (
	"context"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"

	"vdcm-monitor/internal/service/impactfixture"
	"vdcm-monitor/internal/store"
)

// oldDerivedServicesSQL is the notifier's derived-services query before audit P-1: the derived rows matched by text
// (d.alarm_id = ANY(text[])) and the service by sv.id::text = d.service_id.
const oldDerivedServicesSQL = `SELECT d.alarm_id, sv.id::text, sv.name, sv.tags
		FROM (` + impactfixture.OldDerivedImpactSQL + `) d JOIN service sv ON sv.id::text = d.service_id
		WHERE d.alarm_id = ANY($1::text[]) AND sv.retired_at IS NULL ORDER BY sv.name`

func derivedRows(t *testing.T, ctx context.Context, p *PGStore, q string, ids []string) []string {
	t.Helper()
	rows, err := p.Pool.Query(ctx, q, ids)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var alarm, id, name string
		var tags []string
		if err := rows.Scan(&alarm, &id, &name, &tags); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|%v", alarm, id, name, tags))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// The services the notifier derives for a batch of alarms are the same before and after the rewrite, for batches of
// one alarm, of ten and of all alarms, on random data (a failure prints the seed). loadServices itself runs on the same
// facts and must carry them.
func TestDerivedServicesRewriteMatchesOldSQL(t *testing.T) {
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
	p := &PGStore{Pool: pool}
	total := 0
	for _, seed := range []int64{1, 2, 3, 4, time.Now().UnixNano() % 1_000_000} {
		fx, err := impactfixture.Seed(ctx, pool, seed)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fx.Remove(context.WithoutCancel(ctx), pool) })
		batches := [][]string{fx.Alarms[:1], fx.Alarms[5:15], fx.Alarms}
		for _, id := range fx.Alarms { // each alarm alone as well
			batches = append(batches, []string{id})
		}
		for _, ids := range batches {
			old := derivedRows(t, ctx, p, oldDerivedServicesSQL, ids)
			got := derivedRows(t, ctx, p, derivedServicesSQL, ids)
			if fmt.Sprint(old) != fmt.Sprint(got) {
				t.Fatalf("seed %d, %d alarms: old %v, new %v", seed, len(ids), old, got)
			}
			total += len(got)
		}
		facts := make([]*AlarmFacts, len(fx.Alarms))
		for i, id := range fx.Alarms {
			facts[i] = &AlarmFacts{ID: id, Services: []ServiceRef{}}
		}
		if err := p.loadServices(ctx, facts); err != nil {
			t.Fatal(err)
		}
	}
	if total == 0 {
		t.Fatal("no derived service in any batch: the comparison proved nothing")
	}
}

// oldAnnouncedSQL is Announced's query before audit P-1: the stored ids compared as text.
const oldAnnouncedSQL = `SELECT s.rule_id::text, s.alarm_id::text
		FROM notification_alarm_state s
		JOIN unnest($1::text[], $2::text[]) AS p(rule_id, alarm_id) ON s.rule_id::text = p.rule_id AND s.alarm_id::text = p.alarm_id
		WHERE s.announced`

// Announced answers the same before and after the rewrite: pairs that exist (announced and not), pairs that do not,
// duplicates and an empty list.
func TestAnnouncedRewriteMatchesOldSQL(t *testing.T) {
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
	run := func(q string, rules, alarms []string) []string {
		t.Helper()
		rows, err := pool.Query(ctx, q, rules, alarms)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var r, a string
			if err := rows.Scan(&r, &a); err != nil {
				t.Fatal(err)
			}
			out = append(out, r+"|"+a)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		sort.Strings(out)
		return out
	}
	hits := 0
	for _, seed := range []int64{1, 2, 3} {
		fx, err := impactfixture.Seed(ctx, pool, seed)
		if err != nil {
			t.Fatal(err)
		}
		var rules []string
		if err := pool.QueryRow(ctx, `SELECT array_agg(gen_random_uuid()::text) FROM generate_series(1,4)`).Scan(&rules); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.WithoutCancel(ctx), `DELETE FROM notification_alarm_state WHERE rule_id = ANY($1::text[]::uuid[])`, rules)
			_ = fx.Remove(context.WithoutCancel(ctx), pool)
		})
		// every other (rule, alarm) pair has a state row, a third of those not announced
		if _, err := pool.Exec(ctx, `INSERT INTO notification_alarm_state (rule_id, alarm_id, announced)
			SELECT r::uuid, a::uuid, (n % 3) <> 0 FROM unnest($1::text[]) r, unnest($2::text[]) WITH ORDINALITY AS x(a, n) WHERE n % 2 = (length(r) + n) % 2`, rules, fx.Alarms); err != nil {
			t.Fatal(err)
		}
		var rs, as []string
		for _, r := range rules {
			for _, a := range fx.Alarms {
				rs, as = append(rs, r), append(as, a)
			}
		}
		rs, as = append(rs, rs[0], rs[1]), append(as, as[0], as[1]) // duplicated pairs
		for _, n := range []int{0, 1, 7, len(rs)} {
			old, got := run(oldAnnouncedSQL, rs[:n], as[:n]), run(announcedSQL, rs[:n], as[:n])
			if fmt.Sprint(old) != fmt.Sprint(got) {
				t.Fatalf("seed %d, %d pairs:\nold %v\nnew %v", seed, n, old, got)
			}
			hits += len(got)
		}
	}
	if hits == 0 {
		t.Fatal("no announced pair in the comparison")
	}
}

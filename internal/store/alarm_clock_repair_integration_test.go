//go:build integration

package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

// Migration 00021 repairs the alarms whose clear is dated before their raise. The test runs the repair
// statements of the migration against rows built the way the old ingestion made them (the guard trigger of the
// same migration is dropped inside the transaction, which is rolled back), and runs them twice.
func TestAlarmClockRepairMigration(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	b, err := migrationsFS.ReadFile("migrations/00021_alarm_clock_repair.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(b), "-- +goose Down")
	_, repair, ok := strings.Cut(up, "-- 1. ")
	if !ok {
		t.Fatal("repair section not found")
	}
	repair, _, _ = strings.Cut(repair, "-- The vDCM's own sequence numbers")
	repair = "-- 1. " + repair

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	exec(`DROP TRIGGER alarm_clear_not_before_raise ON alarm`)
	exec(`INSERT INTO vdcm (id, name, mgmt_host) VALUES ('00000000-0000-0000-0000-0000000000b9','v','10.0.0.9')`)
	base := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	ins := func(key string, opened, cleared time.Time) {
		exec(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, opened_at, cleared_at, state)
			VALUES ('00000000-0000-0000-0000-0000000000b9','vdcm',$1,'x','info',$2,$3,'cleared')`, key, opened, cleared)
	}
	ins("fraction", base.Add(700*time.Millisecond), base)                       // 0.7 s negative: the sub-second observation
	ins("zero", base.Add(100*time.Millisecond), base.Add(100*time.Millisecond)) // equal: untouched
	ins("skew", base.Add(5*time.Second), base.Add(2*time.Second))               // still negative after the truncation
	ins("fine", base, base.Add(30*time.Second))                                 // a normal alarm
	for i := 0; i < 2; i++ {                                                    // the second run changes nothing
		exec(repair)
	}
	got := map[string][2]time.Time{}
	rows, err := tx.QueryContext(ctx, `SELECT identity_key, opened_at, cleared_at FROM alarm WHERE vdcm_id='00000000-0000-0000-0000-0000000000b9'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var k string
		var o, c time.Time
		if err := rows.Scan(&k, &o, &c); err != nil {
			t.Fatal(err)
		}
		got[k] = [2]time.Time{o.UTC(), c.UTC()}
	}
	rows.Close()
	want := map[string][2]time.Time{
		"fraction": {base, base},
		"zero":     {base.Add(100 * time.Millisecond), base.Add(100 * time.Millisecond)},
		"skew":     {base.Add(5 * time.Second), base.Add(5 * time.Second)},
		"fine":     {base, base.Add(30 * time.Second)},
	}
	for k, w := range want {
		if !got[k][0].Equal(w[0]) || !got[k][1].Equal(w[1]) {
			t.Errorf("%s: opened %v cleared %v, want %v %v", k, got[k][0], got[k][1], w[0], w[1])
		}
	}
	var neg int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM alarm WHERE cleared_at < opened_at`).Scan(&neg); err != nil || neg != 0 {
		t.Fatalf("%d negative alarms remain (%v)", neg, err)
	}
}

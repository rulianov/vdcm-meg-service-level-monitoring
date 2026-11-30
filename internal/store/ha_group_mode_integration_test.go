//go:build integration

package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// Migration 00027 adds ha_group.mode (default active_standby, only a pair may be active_active) and hop.ha_mode.
// Inside a transaction that is rolled back: existing groups read active_standby after Up, Down removes both
// columns, and Up again restores them with their checks.
func TestHAGroupModeMigrationUpAndDown(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	b, err := migrationsFS.ReadFile("migrations/00027_ha_group_mode.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(strings.TrimPrefix(string(b), "-- +goose Up"), "-- +goose Down")
	if !ok {
		t.Fatal("no Down section")
	}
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
	accepts := func(q string, args ...any) bool {
		t.Helper()
		exec(`SAVEPOINT s`)
		_, err := tx.ExecContext(ctx, q, args...)
		exec(`ROLLBACK TO SAVEPOINT s`)
		return err == nil
	}
	mode := func(id string) (m string) {
		t.Helper()
		if err := tx.QueryRowContext(ctx, `SELECT mode FROM ha_group WHERE id=$1`, id).Scan(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	const pair, pool = "00000000-0000-0000-0000-0000000000a1", "00000000-0000-0000-0000-0000000000a2"
	// Down, then data as the old binary wrote it, then Up: every group is active_standby.
	exec(down)
	if accepts(`SELECT mode FROM ha_group`) || accepts(`SELECT ha_mode FROM hop`) {
		t.Fatal("after down the columns should be gone")
	}
	exec(`INSERT INTO ha_group (id, name, type) VALUES ($1,'mig-pair','pair'), ($2,'mig-pool','pool')`, pair, pool)
	exec(up)
	if mode(pair) != "active_standby" || mode(pool) != "active_standby" {
		t.Fatalf("existing groups must read active_standby: %s %s", mode(pair), mode(pool))
	}
	if accepts(`UPDATE ha_group SET mode='bogus' WHERE id=$1`, pair) {
		t.Error("an unknown mode is accepted")
	}
	if accepts(`UPDATE ha_group SET mode='active_active' WHERE id=$1`, pool) {
		t.Error("a pool can be active_active")
	}
	if !accepts(`UPDATE ha_group SET mode='active_active' WHERE id=$1`, pair) {
		t.Error("a pair cannot be active_active")
	}
	if accepts(`UPDATE ha_group SET type='pool', mode='active_active' WHERE id=$1`, pair) {
		t.Error("a group cannot become an active_active pool")
	}
	// Down with data in the new columns, then the groups are still there.
	exec(`UPDATE ha_group SET mode='active_active' WHERE id=$1`, pair)
	exec(down)
	if accepts(`SELECT mode FROM ha_group`) || accepts(`SELECT ha_mode FROM hop`) {
		t.Error("down leaves a column behind")
	}
	if n := 0; tx.QueryRowContext(ctx, `SELECT count(*) FROM ha_group WHERE id IN ($1,$2)`, pair, pool).Scan(&n) != nil || n != 2 {
		t.Errorf("down must keep the groups: %d", n)
	}
	exec(up)
	if mode(pair) != "active_standby" {
		t.Error("up after down starts from the default again")
	}
}

//go:build integration

package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// Migration 00024 allows the impact 'receiver' and adds service.receivers_omitted. Inside a transaction that is
// rolled back: Down is run on data that uses both (the receive-only members go, the impact becomes 'redundancy'),
// the old constraints refuse the new value, then Up again accepts it.
func TestReceiveOnlyMigrationUpAndDown(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	b, err := migrationsFS.ReadFile("migrations/00024_receive_only.sql")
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
	count := func(q string, args ...any) (n int) {
		t.Helper()
		if err := tx.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	exec(`INSERT INTO vdcm (id, name, mgmt_host) VALUES ('00000000-0000-0000-0000-0000000000a1','mig-a','10.248.0.1')`)
	exec(`INSERT INTO entity (id, vdcm_id, kind, native_id, name) VALUES ('00000000-0000-0000-0000-0000000000e1','00000000-0000-0000-0000-0000000000a1','source','s','s')`)
	exec(`INSERT INTO service (id, name, receivers_omitted) VALUES ('00000000-0000-0000-0000-0000000000f1','mig',5)`)
	exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ('00000000-0000-0000-0000-0000000000f1','00000000-0000-0000-0000-0000000000e1','receiver')`)
	exec(`INSERT INTO alarm (id, vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state, impact)
		VALUES ('00000000-0000-0000-0000-0000000000b1','00000000-0000-0000-0000-0000000000a1','vdcm','k','x','major','loss','00000000-0000-0000-0000-0000000000e1',now(),'open','receiver')`)
	exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ('00000000-0000-0000-0000-0000000000b1','00000000-0000-0000-0000-0000000000f1','receiver')`)
	exec(`INSERT INTO incident (id, title, severity, state, opened_at) VALUES ('00000000-0000-0000-0000-0000000000c1','i','warning','open',now())`)
	exec(`INSERT INTO incident_service (incident_id, service_id, impact) VALUES ('00000000-0000-0000-0000-0000000000c1','00000000-0000-0000-0000-0000000000f1','receiver')`)

	exec(down)
	if n := count(`SELECT count(*) FROM service_member WHERE role='receiver'`); n != 0 {
		t.Errorf("down left %d receive-only members", n)
	}
	for _, q := range []string{
		`SELECT count(*) FROM alarm WHERE id='00000000-0000-0000-0000-0000000000b1' AND impact='redundancy'`,
		`SELECT count(*) FROM alarm_impact WHERE alarm_id='00000000-0000-0000-0000-0000000000b1' AND impact='redundancy'`,
		`SELECT count(*) FROM incident_service WHERE incident_id='00000000-0000-0000-0000-0000000000c1' AND impact='redundancy'`,
	} {
		if count(q) != 1 {
			t.Errorf("down did not turn the impact into 'redundancy': %s", q)
		}
	}
	if accepts(`UPDATE alarm SET impact='receiver' WHERE id='00000000-0000-0000-0000-0000000000b1'`) ||
		accepts(`UPDATE alarm_impact SET impact='receiver'`) || accepts(`UPDATE incident_service SET impact='receiver'`) {
		t.Error("after down the old constraints should refuse 'receiver'")
	}
	if accepts(`SELECT receivers_omitted FROM service`) {
		t.Error("after down the column should be gone")
	}

	exec(up)
	if !accepts(`UPDATE alarm SET impact='receiver' WHERE id='00000000-0000-0000-0000-0000000000b1'`) ||
		!accepts(`UPDATE alarm_impact SET impact='receiver'`) || !accepts(`UPDATE incident_service SET impact='receiver'`) {
		t.Error("after up the constraints should accept 'receiver'")
	}
	if accepts(`UPDATE alarm SET impact='bogus' WHERE id='00000000-0000-0000-0000-0000000000b1'`) {
		t.Error("after up the constraint still refuses other values")
	}
	if n := count(`SELECT receivers_omitted FROM service WHERE id='00000000-0000-0000-0000-0000000000f1'`); n != 0 {
		t.Errorf("the column is back with its default: %d", n)
	}
	// Up is repeatable (a second run over the same schema changes nothing).
	exec(up)
}

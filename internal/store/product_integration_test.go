//go:build integration

package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// Migration 00022 added vdcm.product and vdcm.node_type (its location table and column are replaced by device tags
// in 00023, see device_tags_integration_test.go). Everything runs in one transaction that is rolled back: the
// product constraint is exercised, then the Down section is run (the columns are gone), then the Up section again
// (it is idempotent and brings them back).
func TestProductMigration(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	b, err := migrationsFS.ReadFile("migrations/00022_location_product.sql")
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
	exists := func(q string, args ...any) bool {
		t.Helper()
		var n int
		if err := tx.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	hasColumn := func(col string) bool {
		return exists(`SELECT count(*) FROM information_schema.columns WHERE table_name='vdcm' AND column_name=$1`, col)
	}

	for _, c := range []string{"product", "node_type"} {
		if !hasColumn(c) {
			t.Fatalf("vdcm.%s is missing", c)
		}
	}
	if hasColumn("location_id") {
		t.Error("vdcm.location_id was dropped by 00023")
	}
	const id = `'00000000-0000-0000-0000-0000000000c1'`
	exec(`INSERT INTO vdcm (id, name, mgmt_host) VALUES (` + id + `,'a','10.0.0.1')`)
	var product string
	if err := tx.QueryRowContext(ctx, `SELECT product FROM vdcm WHERE id=`+id).Scan(&product); err != nil || product != "vdcm" {
		t.Errorf("default product %q %v, want vdcm", product, err)
	}
	exec(`UPDATE vdcm SET product='meg' WHERE id=` + id)
	exec(`SAVEPOINT s`)
	if _, err := tx.ExecContext(ctx, `UPDATE vdcm SET product='router' WHERE id=`+id); err == nil {
		t.Error("an unknown product was accepted")
	}
	exec(`ROLLBACK TO SAVEPOINT s`)

	// The Down section of 00022 also drops location_id and location, which 00023 already removed: it must cope.
	exec(down)
	for _, c := range []string{"product", "node_type"} {
		if hasColumn(c) {
			t.Errorf("vdcm.%s survived Down", c)
		}
	}
	exec(down)
	exec(up)
	exec(up)
	if err := tx.QueryRowContext(ctx, `SELECT product FROM vdcm WHERE id=`+id).Scan(&product); err != nil || product != "vdcm" {
		t.Errorf("after Up again: product %q %v, want the default", product, err)
	}
}

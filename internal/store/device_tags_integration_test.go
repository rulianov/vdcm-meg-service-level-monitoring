//go:build integration

package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// Migration 00023 folds the locations into the device tags and drops the location table and vdcm.location_id.
// Everything runs in one transaction that is rolled back: the Down section is run first to bring the old schema
// back (an empty location table and a nullable location_id), devices with locations and messy tags are inserted,
// then the Up section runs and the tags are checked, then Down again, then Up again.
func TestDeviceTagsMigrationUpAndDown(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	b, err := migrationsFS.ReadFile("migrations/00023_device_tags.sql")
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
	mustFail := func(what, q string, args ...any) {
		t.Helper()
		exec(`SAVEPOINT s`)
		if _, err := tx.ExecContext(ctx, q, args...); err == nil {
			t.Errorf("%s: the statement was accepted", what)
		}
		exec(`ROLLBACK TO SAVEPOINT s`)
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := tx.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	tags := func(id string) string {
		t.Helper()
		var s string
		if err := tx.QueryRowContext(ctx, `SELECT array_to_string(tags, '|') FROM vdcm WHERE id=$1::uuid`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	hasLocationColumn := func() bool {
		return count(`SELECT count(*) FROM information_schema.columns WHERE table_name='vdcm' AND column_name='location_id'`) > 0
	}
	hasLocationTable := func() bool {
		return count(`SELECT count(*) FROM information_schema.tables WHERE table_name='location' AND table_schema = current_schema()`) > 0
	}

	// Now (after 00023) there is no location anywhere.
	if hasLocationColumn() || hasLocationTable() || count(`SELECT count(*) FROM pg_indexes WHERE indexname='vdcm_location_idx'`) > 0 {
		t.Fatal("00023 should have dropped location_id, the location table and vdcm_location_idx")
	}

	// Down: the old schema is back, empty, with its constraints.
	exec(down)
	if !hasLocationColumn() || !hasLocationTable() {
		t.Fatal("Down must recreate the location table and vdcm.location_id")
	}
	if n := count(`SELECT count(*) FROM location`); n != 0 {
		t.Errorf("the recreated location table must be empty, has %d rows", n)
	}
	if count(`SELECT count(*) FROM pg_indexes WHERE indexname='vdcm_location_idx' AND indexdef LIKE '%removed_at IS NULL%'`) != 1 {
		t.Error("vdcm_location_idx should be a partial index on live devices")
	}
	if count(`SELECT count(*) FROM information_schema.columns WHERE table_name='vdcm' AND column_name='location_id' AND is_nullable='YES'`) != 1 {
		t.Error("location_id must be nullable")
	}
	exec(`INSERT INTO location (id, name) VALUES ('00000000-0000-0000-0000-0000000000d1','Dallas'), ('00000000-0000-0000-0000-0000000000d2','Austin'),
	      ('00000000-0000-0000-0000-0000000000d3','New   York'), ('00000000-0000-0000-0000-0000000000d4','Unused')`)
	mustFail("same name, other case", `INSERT INTO location (name) VALUES ('dallas')`)
	mustFail("same name, padded", `INSERT INTO location (name) VALUES ('  DALLAS ')`)
	mustFail("blank name", `INSERT INTO location (name) VALUES ('   ')`)

	const (
		d1 = "00000000-0000-0000-0000-0000000000a1" // Dallas, tags lab, premium
		d2 = "00000000-0000-0000-0000-0000000000a2" // Dallas, already tagged ' DALLAS ' in other case and spacing
		d3 = "00000000-0000-0000-0000-0000000000a3" // no location, messy tags
		d4 = "00000000-0000-0000-0000-0000000000a4" // REMOVED device in Austin, no tags
		d5 = "00000000-0000-0000-0000-0000000000a5" // nothing at all
		d6 = "00000000-0000-0000-0000-0000000000a6" // location with a double space in its name
	)
	dev := func(id, host, loc, tagsLit string) {
		exec(`INSERT INTO vdcm (id, name, mgmt_host, tags, location_id) VALUES ($1::uuid, $1, $2, $3::text[], NULLIF($4,'')::uuid)`, id, host, tagsLit, loc)
	}
	dev(d1, "10.9.0.1", "00000000-0000-0000-0000-0000000000d1", `{lab,premium}`)
	dev(d2, "10.9.0.2", "00000000-0000-0000-0000-0000000000d1", `{" DALLAS ",Lab}`)
	dev(d3, "10.9.0.3", "", `{"  a   b ","A B","  ",c,""," C"}`)
	dev(d4, "10.9.0.4", "00000000-0000-0000-0000-0000000000d2", `{}`)
	exec(`UPDATE vdcm SET removed_at = now(), enabled = false WHERE id = $1::uuid`, d4)
	dev(d5, "10.9.0.5", "", `{}`)
	dev(d6, "10.9.0.6", "00000000-0000-0000-0000-0000000000d3", `{x}`)
	var updatedBefore string
	if err := tx.QueryRowContext(ctx, `SELECT updated_at::text FROM vdcm WHERE id=$1::uuid`, d1).Scan(&updatedBefore); err != nil {
		t.Fatal(err)
	}
	// RESTRICT: a location in use cannot be deleted; an unused one can.
	mustFail("delete a location in use", `DELETE FROM location WHERE id='00000000-0000-0000-0000-0000000000d1'`)
	exec(`DELETE FROM location WHERE id='00000000-0000-0000-0000-0000000000d4'`)

	for round := 1; round <= 2; round++ {
		exec(up)
		if hasLocationColumn() || hasLocationTable() {
			t.Fatalf("round %d: Up must drop location_id and the location table", round)
		}
		if count(`SELECT count(*) FROM pg_indexes WHERE indexname IN ('vdcm_location_idx','location_name_uidx')`) != 0 {
			t.Errorf("round %d: the location indexes must be gone", round)
		}
		want := map[string]string{
			d1: "lab|premium|Dallas", // the location name is appended
			d2: "DALLAS|Lab",         // an equal tag exists (any case, padded): the existing spelling stays, nothing appended
			d3: "a b|c",              // trimmed, collapsed, empty dropped, case-insensitive duplicates dropped, first spelling kept
			d4: "Austin",             // a removed device gets its location too
			d5: "",                   // nothing to do
			d6: "x|New York",         // inner white space collapsed
		}
		if round == 2 {
			want[d5] = "Houston" // a location assigned between Down and Up is folded by the second Up as well
		}
		for id, want := range want {
			if got := tags(id); got != want {
				t.Errorf("round %d: tags of %s = %q, want %q", round, id[len(id)-2:], got, want)
			}
		}
		var updatedAfter string
		if err := tx.QueryRowContext(ctx, `SELECT updated_at::text FROM vdcm WHERE id=$1::uuid`, d1).Scan(&updatedAfter); err != nil || updatedAfter != updatedBefore {
			t.Errorf("round %d: updated_at must not change (collectors restart on it): %q -> %q %v", round, updatedBefore, updatedAfter, err)
		}
		if round == 1 {
			// Down again: the empty location table and the column are back; the tags stay.
			exec(down)
			if !hasLocationColumn() || !hasLocationTable() || count(`SELECT count(*) FROM location`) != 0 {
				t.Fatal("Down must bring back an empty location table and location_id")
			}
			if got := tags(d1); got != "lab|premium|Dallas" {
				t.Errorf("tags stay after Down: %q", got)
			}
			if n := count(`SELECT count(*) FROM vdcm WHERE location_id IS NOT NULL`); n != 0 {
				t.Errorf("no device is assigned a location by Down: %d", n)
			}
			// Down is idempotent, and a location assigned now is folded by the next Up as well.
			exec(down)
			exec(`INSERT INTO location (id, name) VALUES ('00000000-0000-0000-0000-0000000000d9','Houston')`)
			exec(`UPDATE vdcm SET location_id='00000000-0000-0000-0000-0000000000d9' WHERE id=$1::uuid`, d5)
		}
	}
}

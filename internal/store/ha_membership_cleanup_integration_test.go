//go:build integration

package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// Migration 00031 is a data-only clean-up of HA membership: removed devices lose their place in a group, a pair
// member that is "standalone" gets the slot its partner leaves free, a pool member becomes member. Nothing else is
// written: not the groups, not a declared pair, not a row that is consistent already, and a second run changes
// nothing. Inside a transaction that is rolled back.
func TestHAMembershipCleanupMigration(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	if err := Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	b, err := migrationsFS.ReadFile("migrations/00031_ha_membership_cleanup.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, ok := strings.Cut(strings.TrimPrefix(string(b), "-- +goose Up"), "-- +goose Down")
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
	const (
		pairA = "00000000-0000-0000-0000-00000000f0a1" // main + backup, consistent (a Pylon gateway pair)
		pairB = "00000000-0000-0000-0000-00000000f0a2" // main + standalone: fixable
		pairC = "00000000-0000-0000-0000-00000000f0a3" // both standalone: ambiguous, left alone
		pairD = "00000000-0000-0000-0000-00000000f0a4" // one member standalone and no partner: left alone
		poolE = "00000000-0000-0000-0000-00000000f0b1"
	)
	exec(`INSERT INTO ha_group (id, name, type, mode, detected) VALUES
		($1,'mig-A','pair','active_active',true), ($2,'mig-B','pair','active_standby',false), ($3,'mig-C','pair','active_standby',false),
		($4,'mig-D','pair','active_standby',false), ($5,'mig-E','pool','active_standby',false)`, pairA, pairB, pairC, pairD, poolE)
	dev := func(name, host, group, role string, removed bool) {
		var g any
		if group != "" {
			g = group
		}
		exec(`INSERT INTO vdcm (name, mgmt_host, ha_group_id, ha_role, removed_at) VALUES ($1,$2,$3::uuid,$4, CASE WHEN $5 THEN now() END)`,
			name, host, g, role, removed)
	}
	dev("a-main", "10.253.1.1", pairA, "main", false)
	dev("a-backup", "10.253.1.2", pairA, "backup", false)
	dev("b-main", "10.253.2.1", pairB, "main", false)
	dev("b-half", "10.253.2.2", pairB, "standalone", false)
	dev("c-1", "10.253.3.1", pairC, "standalone", false)
	dev("c-2", "10.253.3.2", pairC, "standalone", false)
	dev("d-only", "10.253.4.1", pairD, "standalone", false)
	dev("e-1", "10.253.5.1", poolE, "member", false)
	dev("e-2", "10.253.5.2", poolE, "standalone", false)
	dev("e-3", "10.253.5.3", poolE, "spare", false)
	dev("gone", "10.253.6.1", pairA, "main", true)       // removed, still holding a place (and a third main)
	dev("gone-pool", "10.253.6.2", poolE, "spare", true) // removed, in a pool
	dev("mux-01", "10.253.7.1", "", "main", false)       // declared, no group: the implicit pair of the lab
	dev("mux-02", "10.253.7.2", "", "backup", false)
	dev("plain", "10.253.8.1", "", "standalone", false)
	dev("gone-declared", "10.253.8.2", "", "main", true) // removed with a declared role and no group: not a membership

	type row struct{ ctid, group, role string }
	snap := func() map[string]row {
		t.Helper()
		rows, err := tx.QueryContext(ctx, `SELECT name, ctid::text, coalesce(ha_group_id::text,''), ha_role FROM vdcm WHERE mgmt_host LIKE '10.253.%'`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		m := map[string]row{}
		for rows.Next() {
			var n string
			var r row
			if err := rows.Scan(&n, &r.ctid, &r.group, &r.role); err != nil {
				t.Fatal(err)
			}
			m[n] = r
		}
		return m
	}
	groups := func() (out string) {
		rows, err := tx.QueryContext(ctx, `SELECT id::text, name, type, mode, detected, ctid::text FROM ha_group WHERE name LIKE 'mig-%' ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, n, ty, m, c string
			var d bool
			_ = rows.Scan(&id, &n, &ty, &m, &d, &c)
			out += id + n + ty + m + c + "|"
			if d {
				out += "d|"
			}
		}
		return out
	}
	before, groupsBefore := snap(), groups()
	exec(up)
	after := snap()

	want := map[string][2]string{ // name -> group, role after
		"a-main": {pairA, "main"}, "a-backup": {pairA, "backup"}, // consistent: not written
		"b-main": {pairB, "main"}, "b-half": {pairB, "backup"}, // the free slot
		"c-1": {pairC, "standalone"}, "c-2": {pairC, "standalone"}, // ambiguous: left for the owner
		"d-only": {pairD, "standalone"},
		"e-1":    {poolE, "member"}, "e-2": {poolE, "member"}, "e-3": {poolE, "spare"},
		"gone": {"", "standalone"}, "gone-pool": {"", "standalone"}, // removed devices hold nothing
		"mux-01": {"", "main"}, "mux-02": {"", "backup"}, // the implicit pair stays implicit
		"plain": {"", "standalone"}, "gone-declared": {"", "main"},
	}
	for name, w := range want {
		if a := after[name]; a.group != w[0] || a.role != w[1] {
			t.Errorf("%s: group %q role %q, want %q %q", name, a.group, a.role, w[0], w[1])
		}
	}
	// only the rows that had to change were written (their ctid moved); every other row is the very same tuple
	written := map[string]bool{"b-half": true, "e-2": true, "gone": true, "gone-pool": true}
	for name, b := range before {
		if moved := b.ctid != after[name].ctid; moved != written[name] {
			t.Errorf("%s: written=%v, want %v", name, moved, written[name])
		}
	}
	if g := groups(); g != groupsBefore {
		t.Errorf("a group row changed:\n%s\n%s", groupsBefore, g)
	}
	// idempotent
	exec(up)
	again := snap()
	for name, a := range after {
		if again[name] != a {
			t.Errorf("%s changed on the second run: %+v -> %+v", name, a, again[name])
		}
	}
}

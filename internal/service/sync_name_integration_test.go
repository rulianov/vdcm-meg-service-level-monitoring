//go:build integration

package service

import (
	"testing"
)

// The Syncer alone gives the service that holds a one-programme override's entities the override's name, does not take it back at later
// syncs (it must not write the automatic name over it), and gives the automatic name back when the name is cleared.
func TestSyncerKeepsTheNameOfAProgrammeOverride(t *testing.T) {
	r := newRig(t)
	es, ed := fanoutInventory(nil) // two programmes: "Soccer" and "OCI"
	r.discover(es, ed)
	r.sync()
	if got := r.services(); len(got) != 2 {
		t.Fatalf("setup: %v", got)
	}
	var a, b string
	for native, dst := range map[string]*string{"pSoccer": &a, "pOCI": &b} {
		if err := r.pool.QueryRow(r.ctx, `SELECT id::text FROM entity WHERE vdcm_id::text=$1 AND kind='processing_service' AND native_id=$2`, r.id, native).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	var ovID string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO correlation_override (type, entity_ids, created_by, service_name) VALUES ('one_programme', ARRAY[$1::uuid,$2::uuid], 'tester', 'ESPORT') RETURNING id::text`, a, b).Scan(&ovID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM correlation_override WHERE id::text=$1`, ovID) })

	named := func() (n int) {
		for _, name := range r.services() {
			if name == "ESPORT" {
				n++
			}
		}
		return n
	}
	r.sync()
	if named() != 1 {
		t.Fatalf("one service is called ESPORT: %v", r.services())
	}
	// Later syncs write nothing and keep the name, also after the devices are discovered again.
	for i := 0; i < 3; i++ {
		r.discover(es, ed)
		if res := r.sync(); res.Changed() {
			t.Errorf("sync %d writes again: %+v", i, res)
		}
	}
	if named() != 1 {
		t.Fatalf("still ESPORT: %v", r.services())
	}
	// Another name: the service is renamed in place (same id).
	var before string
	_ = r.pool.QueryRow(r.ctx, `SELECT id::text FROM service WHERE name='ESPORT' AND anchor_key LIKE $1`, r.id+":%").Scan(&before)
	if _, err := r.pool.Exec(r.ctx, `UPDATE correlation_override SET service_name='ESPORT 2' WHERE id::text=$1`, ovID); err != nil {
		t.Fatal(err)
	}
	r.sync()
	var after string
	_ = r.pool.QueryRow(r.ctx, `SELECT id::text FROM service WHERE name='ESPORT 2' AND anchor_key LIKE $1`, r.id+":%").Scan(&after)
	if before == "" || before != after {
		t.Errorf("renamed in place: %q -> %q", before, after)
	}
	// Cleared: the automatic name is back.
	if _, err := r.pool.Exec(r.ctx, `UPDATE correlation_override SET service_name=NULL WHERE id::text=$1`, ovID); err != nil {
		t.Fatal(err)
	}
	r.sync()
	for _, name := range r.services() {
		if name == "ESPORT" || name == "ESPORT 2" {
			t.Fatalf("the automatic name is back: %v", r.services())
		}
	}
	// The database refuses a name where it does not belong or that is not clean.
	for name, q := range map[string]string{
		"different programme": `INSERT INTO correlation_override (type, entity_ids, created_by, service_name) VALUES ('different_programme', ARRAY[$1::uuid,$2::uuid], 't', 'X')`,
		"never merge":         `INSERT INTO correlation_override (type, entity_ids, created_by, service_name) VALUES ('never_merge', ARRAY[$1::uuid,$2::uuid], 't', 'X')`,
		"empty":               `INSERT INTO correlation_override (type, entity_ids, created_by, service_name) VALUES ('one_programme', ARRAY[$1::uuid,$2::uuid], 't', '')`,
		"padded":              `INSERT INTO correlation_override (type, entity_ids, created_by, service_name) VALUES ('one_programme', ARRAY[$1::uuid,$2::uuid], 't', ' X')`,
		"too long":            `INSERT INTO correlation_override (type, entity_ids, created_by, service_name) VALUES ('one_programme', ARRAY[$1::uuid,$2::uuid], 't', repeat('x', 121))`,
	} {
		if _, err := r.pool.Exec(r.ctx, q, a, b); err == nil {
			t.Errorf("%s: stored", name)
			_, _ = r.pool.Exec(r.ctx, `DELETE FROM correlation_override WHERE created_by = 't'`)
		}
	}
}

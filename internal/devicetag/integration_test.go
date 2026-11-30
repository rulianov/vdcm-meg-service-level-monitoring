//go:build integration

package devicetag

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"slices"
	"testing"

	"vdcm-monitor/internal/store"
)

func pgStore(t *testing.T) (*PGStore, func(q string, args ...any), func(q string, args ...any) string) {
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
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	one := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
		return s
	}
	return NewPGStore(pool), exec, one
}

// The tag list and the resolver over the real vdcm table: grouping without regard to case, the most frequent
// spelling, distinct device counts, removed devices left out, and the same matching rules as the in-memory model.
func TestListAndDevicesAgainstPostgres(t *testing.T) {
	st, exec, one := pgStore(t)
	ctx := context.Background()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	p := "dt" + hex.EncodeToString(b) // a prefix that no other test's tags have
	exec(`DELETE FROM vdcm WHERE mgmt_host LIKE '10.248.%'`)
	t.Cleanup(func() { _, _ = st.Pool.Exec(ctx, `DELETE FROM vdcm WHERE mgmt_host LIKE '10.248.%'`) })

	_, untaggedBefore, err := st.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dev := func(host string, tags ...string) string {
		tags = append([]string{}, tags...) // the column is NOT NULL: no tags is {}, not NULL
		return one(`INSERT INTO vdcm (name, mgmt_host, tags) VALUES ($1, $1, $2) RETURNING id::text`, host, tags)
	}
	d1 := dev("10.248.0.1", p+" Lab", p+" Edge")
	d2 := dev("10.248.0.2", p+" lab")
	d3 := dev("10.248.0.3", " "+p+" LAB ", p+" lab") // the same tag twice on one device: one device
	d4 := dev("10.248.0.4")
	d5 := dev("10.248.0.5", "", "  ") // only blanks: untagged
	gone := dev("10.248.0.6", p+" Lab")
	exec(`UPDATE vdcm SET removed_at = now(), enabled = false WHERE id = $1::uuid`, gone)

	tags, untagged, err := st.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ours []Count
	for _, c := range tags {
		if len(c.Tag) >= len(p) && Key(c.Tag)[:len(p)] == p {
			ours = append(ours, c)
		}
	}
	// " lab" is on d2 and d3 (2 devices), "Lab" on d1, "LAB" on d3: lab wins with 2 of the 4 spelling votes.
	if want := []Count{{p + " Edge", 1}, {p + " lab", 3}}; !slices.Equal(ours, want) {
		t.Errorf("tags %v, want %v (removed devices are not counted)", ours, want)
	}
	if untagged != untaggedBefore+2 {
		t.Errorf("untagged %d, want %d: d4 and the blank-tag device d5", untagged, untaggedBefore+2)
	}

	devices := func(none bool, tags ...string) []string {
		t.Helper()
		ids, err := st.Devices(ctx, tags, none)
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	has := func(ids []string, want ...string) bool {
		for _, w := range want {
			if !slices.Contains(ids, w) {
				return false
			}
		}
		return true
	}
	if ids := devices(false, "  "+p+" LAB"); len(ids) != 3 || !has(ids, d1, d2, d3) {
		t.Errorf("lab, any case: %v", ids)
	}
	if ids := devices(false, p+" edge", p+" nope"); len(ids) != 1 || !has(ids, d1) {
		t.Errorf("edge + an unknown tag: %v", ids)
	}
	if ids := devices(false, p+" nope"); ids == nil || len(ids) != 0 {
		t.Errorf("an unknown tag selects nothing: %#v", ids)
	}
	if ids := devices(true); !has(ids, d4, d5) || has(ids, d1, d2, d3, gone) {
		t.Errorf("none: devices without tags, not the removed ones: %v", ids)
	}
	if ids := devices(true, p+" edge"); !has(ids, d1, d4, d5) {
		t.Errorf("none + edge: %v", ids)
	}
	if ids := devices(false, p+" Lab"); has(ids, gone) {
		t.Errorf("a removed device is not selected: %v", ids)
	}
}

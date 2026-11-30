//go:build integration

package registry

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"

	"vdcm-monitor/internal/store"
)

func suffix() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func TestPGStore(t *testing.T) {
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
	defer pool.Close()
	st := NewPGStore(pool)

	host := "10.250.77.1" // reserved for this test
	v := &VDCM{Name: "it-" + suffix(), MgmtHost: host, RESTPort: 18443, MetricsSvcPort: 9123, MetricsHostPort: 9103,
		TLSMode: TLSPinned, TLSFingerprint: strings.Repeat("ab", 32), HARole: "standalone", Tags: []string{"lab", "it"}, Enabled: true}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE name=$1`, v.Name) })

	enc := "k1:ciphertext-not-plain"
	if err := st.Create(ctx, v, CredInput{Username: "guest", SecretEnc: enc}, &CredInput{Username: "admin", SecretEnc: enc + "2"}); err != nil {
		t.Fatal(err)
	}
	if v.ID == "" {
		t.Fatal("no id returned")
	}
	dup := *v
	if err := st.Create(ctx, &dup, CredInput{Username: "g", SecretEnc: enc}, nil); err != ErrConflict {
		t.Fatalf("duplicate address and port: %v", err)
	}

	got, err := st.Get(ctx, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ReadUser != "guest" || !got.HasReadPass || got.PrivUser != "admin" || !got.HasPrivPass || got.Health != "UNKNOWN" ||
		len(got.Tags) != 2 || got.TLSFingerprint != v.TLSFingerprint {
		t.Fatalf("%+v", got)
	}
	cred, err := st.Credential(ctx, v.ID, "read")
	if err != nil || cred.SecretEnc != enc || cred.Username != "guest" {
		t.Fatalf("%+v %v", cred, err)
	}

	// Whole word and regular expression (internal/textmatch): the filter reads qWord / qRegex and the store matches a pattern.
	h := &Handlers{}
	for q, want := range map[string]int{
		"qRegex=true&q=" + url.QueryEscape("^"+strings.ToUpper(v.Name)+"$"): 1, // ignores case
		"qWord=true&q=" + url.QueryEscape(v.Name):                           1,
		"qWord=true&q=" + url.QueryEscape(v.Name[:len(v.Name)-1]):           0, // not the whole word
		"q=" + url.QueryEscape(v.Name[:len(v.Name)-1]):                      1, // a substring is
		"qRegex=true&q=" + url.QueryEscape(v.Name+"x$"):                     0,
	} {
		vals, _ := url.ParseQuery(q)
		f, err := h.FilterFromQuery(ctx, vals)
		if err != nil {
			t.Fatal(err)
		}
		f.Tags = []string{"it"}
		got, err := st.List(ctx, f)
		if err != nil || len(got) != want {
			t.Fatalf("%s: %d devices, want %d (%v)", q, len(got), want, err)
		}
	}
	if _, err := h.FilterFromQuery(ctx, url.Values{"qRegex": {"true"}, "q": {"(oops"}}); err == nil {
		t.Fatal("a pattern that does not parse is an error")
	}

	list, err := st.List(ctx, Filter{Tags: []string{"it"}, Query: v.Name})
	if err != nil || len(list) != 1 || list[0].ID != v.ID {
		t.Fatalf("filtered list: %d %v", len(list), err)
	}
	if list, _ := st.List(ctx, Filter{Tags: []string{"no-such-tag"}, Query: v.Name}); len(list) != 0 {
		t.Fatal("tag filter")
	}
	if list, _ := st.List(ctx, Filter{Tags: []string{"LAB"}, Query: v.Name}); len(list) != 1 {
		t.Fatal("the tag filter ignores case")
	}
	if list, _ := st.List(ctx, Filter{Tags: []string{"nope", " It "}, Query: v.Name}); len(list) != 1 {
		t.Fatal("several tags are ORed")
	}

	// Changing only the tags or the product is not a change of how the device is polled: updated_at (the
	// collectors' cue to restart the device's loops) stays.
	tags := []string{"Edge", "lab"}
	before := got.UpdatedAt
	retagged, err := st.Update(ctx, v.ID, Patch{Tags: &tags})
	if err != nil || strings.Join(retagged.Tags, "|") != "Edge|lab" || !retagged.UpdatedAt.Equal(before) {
		t.Fatalf("tags only: %+v %v (updated_at %v -> %v)", retagged, err, before, retagged.UpdatedAt)
	}
	if list, _ := st.List(ctx, Filter{Tags: []string{" edge "}, Query: v.Name}); len(list) != 1 {
		t.Fatal("the tag filter finds the new tag, trimmed and in any case")
	}

	newName, off := v.Name+"-renamed", false
	newPass := "k1:rotated"
	after, err := st.Update(ctx, v.ID, Patch{Name: &newName, Enabled: &off, Read: &CredPatch{SecretEnc: &newPass}})
	if err != nil || after.Name != newName || after.Enabled || after.ReadUser != "guest" {
		t.Fatalf("%+v %v", after, err)
	}
	if c, _ := st.Credential(ctx, v.ID, "read"); c.SecretEnc != newPass || c.Username != "guest" {
		t.Fatalf("password replaced, user kept: %+v", c)
	}
	if _, err := st.Update(ctx, v.ID, Patch{RemovePriv: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Credential(ctx, v.ID, "privileged"); err != ErrNotFound {
		t.Fatalf("privileged credential should be gone: %v", err)
	}
	var none *string
	if got, err := st.Update(ctx, v.ID, Patch{HAGroupID: &none}); err != nil || got.HAGroupID != nil {
		t.Fatalf("clear group: %+v %v", got, err)
	}
	if ok, _ := st.HAGroupExists(ctx, "00000000-0000-0000-0000-0000000000aa"); ok {
		t.Fatal("unknown group")
	}

	if err := st.SoftDelete(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(ctx, v.ID); err != ErrNotFound {
		t.Fatalf("a removed vDCM must not be returned: %v", err)
	}
	if err := st.SoftDelete(ctx, v.ID); err != ErrNotFound {
		t.Fatalf("second delete: %v", err)
	}
	// The address can be registered again after removal (partial unique index).
	again := &VDCM{Name: v.Name + "-again", MgmtHost: host, RESTPort: 18443, MetricsSvcPort: 9123, MetricsHostPort: 9103,
		TLSMode: TLSInsecure, HARole: "standalone", Enabled: true}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE name=$1`, again.Name) })
	if err := st.Create(ctx, again, CredInput{Username: "guest", SecretEnc: enc}, nil); err != nil {
		t.Fatalf("re-registering a removed address: %v", err)
	}
	// History is kept: the removed row still exists.
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM vdcm WHERE id::text=$1 AND removed_at IS NOT NULL`, v.ID).Scan(&n)
	if n != 1 {
		t.Fatal("soft delete must keep the row")
	}
}

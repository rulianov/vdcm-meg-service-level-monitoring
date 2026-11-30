//go:build integration

package vdcmxlsx

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/store"
)

// Tags and Product through the real store: an export read back is unchanged, a file replaces the tags (normalised) and
// sets the product, a legacy Location column is ignored with a warning, and over-long tags stop the import.
func TestTagsAndProductRoundTripAgainstPostgres(t *testing.T) {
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
	clean := func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE mgmt_host LIKE '10.252.%'`) }
	clean()
	t.Cleanup(clean)
	keys, _ := crypto.NewKeyring("k1", map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)})
	st := registry.NewPGStore(pool)
	au := &fakeAuth{}
	reg := &registry.Handlers{Store: st, Keys: keys, Auth: au}
	mux := http.NewServeMux()
	(&Handlers{Reg: reg, Auth: au}).Register(mux)
	r := &rig{t: t, auth: au, keys: keys, mux: mux}

	enc, _ := keys.Encrypt("secret")
	mk := func(name, host string, tags []string, product string) {
		v := &registry.VDCM{Name: name, MgmtHost: host, RESTPort: 8443, MetricsSvcPort: 9123, MetricsHostPort: 9103,
			TLSMode: registry.TLSInsecure, HARole: "standalone", Tags: tags, Enabled: true, Product: product}
		if err := st.Create(ctx, v, registry.CredInput{Username: "guest", SecretEnc: enc}, nil); err != nil {
			t.Fatal(err)
		}
	}
	mk("A", "10.252.0.1", []string{"Dallas", "Edge Site 1"}, registry.ProductMEG)
	mk("B", "10.252.0.2", []string{}, registry.ProductVDCM)

	file := r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx?q=10.252.0.", nil, "").Body.Bytes()
	code, plan, body := r.importFile("admin", "", "e.xlsx", file)
	if code != 200 || plan.Totals.Unchanged != 2 || plan.Totals.Update != 0 || plan.Totals.Error != 0 {
		t.Fatalf("an export imports back unchanged: %d %s", code, body)
	}
	// The Devices page filter is case-insensitive.
	rows := cellsOf(t, r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx?tag=dallas", nil, "").Body.Bytes(), sheetName)
	if len(rows) != 2 || rows[1][1] != "10.252.0.1" {
		t.Errorf("export filtered by tag=dallas: %v", rows)
	}

	hdr := []string{"Management host", "Enabled", "Tags", "Product", "Location"}
	move := workbook(t, [][]string{hdr,
		{"10.252.0.1", "TRUE", "  Austin ; austin, lab|LAB  ;; ", "vdcm", "Old Place"}, // normalised; the legacy column is ignored
		{"10.252.0.2", "TRUE", "Dallas", "MEG", ""},
	})
	_, plan, body = r.importFile("admin", "", "m.xlsx", move)
	if plan.Totals.Update != 2 || plan.Totals.Error != 0 || !plan.CanApply {
		t.Fatalf("%s", body)
	}
	if !slices.ContainsFunc(plan.Warnings, func(w string) bool { return strings.Contains(w, `"Location"`) && strings.Contains(w, "ignored") }) {
		t.Errorf("the legacy Location column is ignored with a warning: %v", plan.Warnings)
	}
	if code, resp, body := r.importFile("admin", "?dryRun=false&confirm=true&planId="+plan.PlanID, "m.xlsx", move); code != 200 || !resp.Applied {
		t.Fatalf("%d %s", code, body)
	}
	got, _ := st.List(ctx, registry.Filter{Query: "10.252.0."})
	want := map[string]string{"10.252.0.1": "Austin|lab|vdcm", "10.252.0.2": "Dallas|meg"}
	for _, v := range got {
		if g := strings.Join(append(append([]string{}, v.Tags...), v.Product), "|"); g != want[v.MgmtHost] {
			t.Errorf("%s: %q, want %q", v.MgmtHost, g, want[v.MgmtHost])
		}
	}

	tooLong := workbook(t, [][]string{hdr[:3], {"10.252.0.1", "TRUE", strings.Repeat("x", 41)}})
	_, plan, _ = r.importFile("admin", "", "b.xlsx", tooLong)
	if plan.CanApply || plan.Totals.Error != 1 {
		t.Errorf("a tag over 40 characters must stop the import: %+v", plan.Totals)
	}
	// A file without a Tags column leaves the tags alone.
	noTags := workbook(t, [][]string{{"Management host", "Enabled"}, {"10.252.0.1", "TRUE"}})
	_, plan, _ = r.importFile("admin", "", "n.xlsx", noTags)
	if plan.Totals.Unchanged != 1 || plan.Totals.Update != 0 {
		t.Errorf("no Tags column, no change: %+v", plan.Totals)
	}
}

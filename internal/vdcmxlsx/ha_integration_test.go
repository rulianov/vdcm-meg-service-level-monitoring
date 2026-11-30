//go:build integration

package vdcmxlsx

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/store"
)

// HA membership of an import against the real store: the whole-group check, a swap in one transaction, one
// transaction on failure, and export then import is a no-op.
func TestImportHAAgainstPostgres(t *testing.T) {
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
	clean := func() {
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE mgmt_host LIKE '10.252.%'`)
		_, _ = pool.Exec(ctx, `DELETE FROM ha_group WHERE name IN ('XLSX HA Pair','XLSX HA Pool')`)
	}
	clean()
	t.Cleanup(clean)
	var pair, pool1 string
	if err := pool.QueryRow(ctx, `INSERT INTO ha_group (name, type) VALUES ('XLSX HA Pair','pair') RETURNING id::text`).Scan(&pair); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO ha_group (name, type) VALUES ('XLSX HA Pool','pool') RETURNING id::text`).Scan(&pool1); err != nil {
		t.Fatal(err)
	}
	keys, err := crypto.NewKeyring("k1", map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	st := registry.NewPGStore(pool)
	au := &fakeAuth{}
	mux := http.NewServeMux()
	(&Handlers{Reg: &registry.Handlers{Store: st, Keys: keys, Auth: au}, Auth: au}).Register(mux)
	r := &rig{t: t, auth: au, keys: keys, mux: mux}
	enc, _ := keys.Encrypt("secret")
	for i, host := range []string{"10.252.0.1", "10.252.0.2", "10.252.0.3", "10.252.0.4"} {
		v := &registry.VDCM{Name: "HA" + string(rune('1'+i)), MgmtHost: host, RESTPort: 8443, MetricsSvcPort: 9123, MetricsHostPort: 9103,
			TLSMode: registry.TLSInsecure, HARole: "standalone", Tags: []string{}, Enabled: true}
		if err := st.Create(ctx, v, registry.CredInput{Username: "guest", SecretEnc: enc}, nil); err != nil {
			t.Fatal(err)
		}
	}
	place := func(host string) (g, role string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT coalesce(ha_group_id::text,''), ha_role FROM vdcm WHERE mgmt_host=$1`, host).Scan(&g, &role); err != nil {
			t.Fatal(err)
		}
		return
	}
	hdr := []string{"Management host", "HA group", "HA role"}
	run := func(query string, rows ...[]string) (int, importResponse) {
		code, resp, _ := r.importFile("admin", query, "a.xlsx", workbook(t, append([][]string{hdr}, rows...)))
		return code, resp
	}
	row := func(host, group, role string) []string { return []string{host, group, role} }

	// two mains: refused in the dry run, and an apply attempt stores nothing
	if _, resp := run("", row("10.252.0.1", "XLSX HA Pair", "main"), row("10.252.0.2", "XLSX HA Pair", "main")); resp.Totals.Error != 2 || resp.CanApply {
		t.Fatalf("%+v", resp.Totals)
	}
	if code, resp := run("?dryRun=false&confirm=true", row("10.252.0.1", "XLSX HA Pair", "main"), row("10.252.0.2", "XLSX HA Pair", "main")); code != 422 || resp.Applied {
		t.Fatalf("apply of a bad file: %d", code)
	}
	if g, _ := place("10.252.0.1"); g != "" {
		t.Fatal("a refused import stored a membership")
	}
	// a valid pair and a pool in one file
	rows := [][]string{row("10.252.0.1", "XLSX HA Pair", "main"), row("10.252.0.2", "XLSX HA Pair", ""),
		row("10.252.0.3", "XLSX HA Pool", ""), row("10.252.0.4", "XLSX HA Pool", "spare")}
	if code, resp := run("?dryRun=false&confirm=true", rows...); code != 200 || !resp.Applied {
		t.Fatalf("apply: %d %+v", code, resp.Rows)
	}
	for host, want := range map[string][2]string{"10.252.0.1": {pair, "main"}, "10.252.0.2": {pair, "backup"}, "10.252.0.3": {pool1, "member"}, "10.252.0.4": {pool1, "spare"}} {
		if g, role := place(host); g != want[0] || role != want[1] {
			t.Errorf("%s: %q %q, want %q %q", host, g, role, want[0], want[1])
		}
	}
	// a main in a pool is refused
	if _, resp := run("", row("10.252.0.3", "", "main")); rowOf(resp, 2).Action != "error" {
		t.Errorf("a main in a pool: %+v", rowOf(resp, 2))
	}
	// swap main and backup in one transaction
	swap := [][]string{row("10.252.0.1", "XLSX HA Pair", "backup"), row("10.252.0.2", "XLSX HA Pair", "main")}
	if code, resp := run("?dryRun=false&confirm=true", swap...); code != 200 || !resp.Applied {
		t.Fatalf("swap: %d %+v", code, resp.Rows)
	}
	if _, role := place("10.252.0.1"); role != "backup" {
		t.Errorf("swap: %q", role)
	}
	if _, role := place("10.252.0.2"); role != "main" {
		t.Errorf("swap: %q", role)
	}
	// role standalone leaves, both columns
	if code, resp := run("?dryRun=false&confirm=true", row("10.252.0.4", "", "standalone")); code != 200 || !resp.Applied {
		t.Fatalf("leave: %d", code)
	}
	if g, role := place("10.252.0.4"); g != "" || role != "standalone" {
		t.Errorf("left: %q %q", g, role)
	}
	// export then import is a no-op
	rec := r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx?q=10.252.0.", nil, "")
	if rec.Code != 200 {
		t.Fatalf("export: %d", rec.Code)
	}
	code, resp, body := r.importFile("admin", "", "a.xlsx", rec.Body.Bytes())
	if code != 200 || resp.Totals.Unchanged != 4 || resp.Totals.Error != 0 {
		t.Fatalf("round trip: %d %s", code, body)
	}
	if strings.Contains(body, "not in an HA group") {
		t.Error("a round trip warns")
	}
}

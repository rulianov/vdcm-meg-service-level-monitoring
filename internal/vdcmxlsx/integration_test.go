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

// The import against the real store: one transaction, real unique index, real
// encryption round trip.
func TestImportAgainstPostgres(t *testing.T) {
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
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE mgmt_host LIKE '10.251.%' OR mgmt_host LIKE '%.xlsx-it.example'`)
		_, _ = pool.Exec(ctx, `DELETE FROM ha_group WHERE name = 'XLSX Pair'`)
	}
	clean()
	t.Cleanup(clean)
	var groupID string
	if err := pool.QueryRow(ctx, `INSERT INTO ha_group (name, type) VALUES ('XLSX Pair','pair') RETURNING id::text`).Scan(&groupID); err != nil {
		t.Fatal(err)
	}

	keys, err := crypto.NewKeyring("k1", map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	st := registry.NewPGStore(pool)
	au := &fakeAuth{}
	reg := &registry.Handlers{Store: st, Keys: keys, Auth: au}
	mux := http.NewServeMux()
	(&Handlers{Reg: reg, Auth: au}).Register(mux)
	r := &rig{t: t, auth: au, keys: keys, mux: mux}

	// A device that exists already, with a password.
	enc, _ := keys.Encrypt("original-secret")
	existing := &registry.VDCM{Name: "Existing", MgmtHost: "10.251.0.1", RESTPort: 8443, MetricsSvcPort: 9123, MetricsHostPort: 9103,
		TLSMode: registry.TLSInsecure, HARole: "standalone", Tags: []string{"old"}, Enabled: true}
	if err := st.Create(ctx, existing, registry.CredInput{Username: "guest", SecretEnc: enc}, nil); err != nil {
		t.Fatal(err)
	}
	bystander := &registry.VDCM{Name: "Bystander", MgmtHost: "10.251.0.9", RESTPort: 8443, MetricsSvcPort: 9123, MetricsHostPort: 9103,
		TLSMode: registry.TLSInsecure, HARole: "standalone", Tags: []string{}, Enabled: true}
	if err := st.Create(ctx, bystander, registry.CredInput{Username: "guest", SecretEnc: enc}, nil); err != nil {
		t.Fatal(err)
	}

	hdr := []string{"Name", "Management host", "REST port", "Enabled", "Tags", "TLS mode", "HA group", "HA role", "Username", "Password"}
	good := workbook(t, [][]string{hdr,
		{"New one", "10.251.0.2", "", "TRUE", "a; b", "insecure", "XLSX Pair", "main", "guest", "new-secret"},
		{"Existing renamed", "10.251.0.1", "", "FALSE", "new", "", "", "", "", ""},
	})
	_, plan, body := r.importFile("admin", "", "a.xlsx", good)
	if plan.Totals.Create != 1 || plan.Totals.Update != 1 || plan.Totals.Error != 0 {
		t.Fatalf("%s", body)
	}
	code, resp, body := r.importFile("admin", "?dryRun=false&confirm=true&planId="+plan.PlanID, "a.xlsx", good)
	if code != 200 || !resp.Applied {
		t.Fatalf("%d %s", code, body)
	}
	got, _ := st.List(ctx, registry.Filter{Query: "10.251.0."})
	if len(got) != 3 {
		t.Fatalf("%d devices", len(got))
	}
	byHost := map[string]registry.VDCM{}
	for _, v := range got {
		byHost[v.MgmtHost] = v
	}
	n := byHost["10.251.0.2"]
	if n.Name != "New one" || n.HAGroupID == nil || *n.HAGroupID != groupID || n.HARole != "main" || len(n.Tags) != 2 || !n.HasReadPass {
		t.Fatalf("%+v", n)
	}
	cred, _ := st.Credential(ctx, n.ID, "read")
	if pw, err := keys.Decrypt(cred.SecretEnc); err != nil || pw.Reveal() != "new-secret" || strings.Contains(cred.SecretEnc, "new-secret") {
		t.Fatalf("stored credential: %v", err)
	}
	e := byHost["10.251.0.1"]
	if e.Name != "Existing renamed" || e.Enabled || len(e.Tags) != 1 || e.Tags[0] != "new" {
		t.Fatalf("%+v", e)
	}
	if c, _ := st.Credential(ctx, e.ID, "read"); c.SecretEnc != enc {
		t.Fatal("a blank password must keep the stored one")
	}
	if byHost["10.251.0.9"].Name != "Bystander" || !byHost["10.251.0.9"].Enabled {
		t.Fatal("devices that are not in the file must not change")
	}
	if len(au.audits) != 1 {
		t.Fatalf("%v", au.audits)
	}

	// All or nothing: a duplicate create inside one batch hits the unique index after an earlier
	// create and an update were executed; none of them may stay.
	dup := &registry.VDCM{Name: "dup", MgmtHost: "10.251.0.3", RESTPort: 8443, MetricsSvcPort: 9123, MetricsHostPort: 9103, TLSMode: registry.TLSInsecure, HARole: "standalone", Enabled: true}
	dup2 := *dup
	err = st.ApplyBatch(ctx, []registry.BatchOp{
		{Create: &registry.BatchCreate{V: dup, Read: registry.CredInput{Username: "g", SecretEnc: enc}}},
		{Update: &registry.BatchUpdate{ID: e.ID, Patch: registry.Patch{Name: ptr("must not stick")}}},
		{Create: &registry.BatchCreate{V: &dup2, Read: registry.CredInput{Username: "g", SecretEnc: enc}}},
	})
	var be *registry.BatchError
	if !asBatchError(err, &be) || be.Index != 2 || be.Err != registry.ErrConflict {
		t.Fatalf("want a conflict at operation 2: %v", err)
	}
	if again, _ := st.List(ctx, registry.Filter{Query: "10.251.0.3"}); len(again) != 0 {
		t.Fatal("the first create must have been rolled back")
	}
	if cur, _ := st.Get(ctx, e.ID); cur.Name != "Existing renamed" {
		t.Fatalf("the update must have been rolled back: %q", cur.Name)
	}

	// The export of the real registry contains no secret.
	rec := r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx", nil, "")
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	zr, _ := zipEntries(rec.Body.Bytes())
	for name, content := range zr {
		if strings.Contains(content, "new-secret") || strings.Contains(content, "original-secret") || strings.Contains(content, "k1:") {
			t.Fatalf("%s leaks a secret", name)
		}
	}
	rows := cellsOf(t, rec.Body.Bytes(), sheetName)
	var sawGroup bool
	for _, row := range rows[1:] {
		for _, c := range row {
			if c == "XLSX Pair" {
				sawGroup = true
			}
		}
	}
	if !sawGroup {
		t.Fatal("the HA group is exported by name")
	}
}

func asBatchError(err error, target **registry.BatchError) bool {
	be, ok := err.(*registry.BatchError)
	*target = be
	return ok
}

// S-1 through the import against the real store: a row that changes the TLS mode or a metrics port without
// credentials is a row error and stores nothing; with credentials the stored ciphertext is replaced.
func TestImportRetargetAgainstPostgres(t *testing.T) {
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
	clean := func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE mgmt_host LIKE '10.251.7.%'`) }
	clean()
	t.Cleanup(clean)

	keys, err := crypto.NewKeyring("k1", map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	st := registry.NewPGStore(pool)
	au := &fakeAuth{}
	mux := http.NewServeMux()
	(&Handlers{Reg: &registry.Handlers{Store: st, Keys: keys, Auth: au}, Auth: au}).Register(mux)
	r := &rig{t: t, auth: au, keys: keys, mux: mux}

	enc, _ := keys.Encrypt("original-secret")
	dev := &registry.VDCM{Name: "Target", MgmtHost: "10.251.7.1", RESTPort: 8443, MetricsSvcPort: 9123, MetricsHostPort: 9103,
		TLSMode: registry.TLSInsecure, HARole: "standalone", Tags: []string{}, Enabled: true}
	if err := st.Create(ctx, dev, registry.CredInput{Username: "guest", SecretEnc: enc}, nil); err != nil {
		t.Fatal(err)
	}
	hdr := []string{"Management host", "Metrics service port", "TLS mode", "Username", "Password"}
	apply := "?dryRun=false&confirm=true"

	bad := workbook(t, [][]string{hdr, {"10.251.7.1", "9555", "verify", "", ""}})
	if code, _, body := r.importFile("admin", apply, "a.xlsx", bad); code != 422 || !strings.Contains(body, "different endpoint") {
		t.Fatalf("%d %s", code, body)
	}
	stored := func() (svc int, mode, secret string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT v.metrics_svc_port, v.tls_mode, c.secret_enc FROM vdcm v
			JOIN vdcm_credential c ON c.vdcm_id=v.id AND c.kind='read' WHERE v.id::text=$1`, dev.ID).Scan(&svc, &mode, &secret); err != nil {
			t.Fatal(err)
		}
		return
	}
	if svc, mode, secret := stored(); svc != 9123 || mode != registry.TLSInsecure || secret != enc {
		t.Fatalf("nothing may be stored: %d %s", svc, mode)
	}

	good := workbook(t, [][]string{hdr, {"10.251.7.1", "9555", "verify", "guest", "fresh-secret"}})
	if code, resp, body := r.importFile("admin", apply, "a.xlsx", good); code != 200 || !resp.Applied {
		t.Fatalf("%d %s", code, body)
	}
	svc, mode, secret := stored()
	if svc != 9555 || mode != registry.TLSVerify || secret == enc {
		t.Fatalf("%d %s: the ciphertext must be replaced", svc, mode)
	}
	if pw, err := keys.Decrypt(secret); err != nil || pw.Reveal() != "fresh-secret" {
		t.Fatalf("%v", err)
	}
}

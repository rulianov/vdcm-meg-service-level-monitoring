//go:build integration

package registry

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"vdcm-monitor/internal/store"
)

// S-1 against the real store: a retargeting PATCH without credentials changes nothing in the database, and one with
// credentials replaces the stored ciphertext of both credentials.
func TestRetargetAgainstPostgres(t *testing.T) {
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
	clean := func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE mgmt_host LIKE '10.250.78.%'`) }
	clean()
	t.Cleanup(clean)

	r := newRig(t)
	r.h.Store = NewPGStore(pool)
	r.mux = http.NewServeMux()
	r.h.Register(r.mux)

	req := valid()
	req["mgmtHost"] = "10.250.78.1"
	req["tls"] = map[string]any{"mode": "pinned", "fingerprint": strings.Repeat("ab", 32)}
	req["credentials"].(map[string]any)["privileged"] = creds("root-rw", "priv-old-secret")
	rec := r.do("engineer", "POST", "/api/v1/vdcms", req)
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var b vdcmBody
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	r.auth.audits = nil
	x := &rt{rig: r, id: b.ID}

	row := func() (host string, rest, svc int, mode string, readEnc, privEnc string) {
		t.Helper()
		err := pool.QueryRow(ctx, `SELECT v.mgmt_host, v.rest_port, v.metrics_svc_port, v.tls_mode,
			(SELECT secret_enc FROM vdcm_credential WHERE vdcm_id=v.id AND kind='read'),
			(SELECT secret_enc FROM vdcm_credential WHERE vdcm_id=v.id AND kind='privileged')
			FROM vdcm v WHERE v.id::text=$1`, b.ID).Scan(&host, &rest, &svc, &mode, &readEnc, &privEnc)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	host0, rest0, svc0, mode0, read0, priv0 := row()

	for name, body := range map[string]map[string]any{
		"host":      {"mgmtHost": "10.250.78.2"},
		"REST port": {"restPort": 9443},
		"metrics":   {"metricsServicePort": 9999},
		"TLS":       {"tls": map[string]any{"mode": "insecure"}},
		"read only": {"mgmtHost": "10.250.78.2", "credentials": map[string]any{"read": creds("guest", "fresh-read")}},
	} {
		if code, resp := x.patch(body); code != 422 || !strings.Contains(resp, `"credentials"`) {
			t.Fatalf("%s: %d %s", name, code, resp)
		}
		if h, rp, sp, m, re, pe := row(); h != host0 || rp != rest0 || sp != svc0 || m != mode0 || re != read0 || pe != priv0 {
			t.Fatalf("%s: the database must be unchanged", name)
		}
	}
	if len(r.auth.audits) != 0 {
		t.Fatalf("%v", r.auth.audits)
	}

	// Tags only: fine without credentials, ciphertext untouched.
	if code, resp := x.patch(map[string]any{"tags": []string{"x"}}); code != 200 {
		t.Fatalf("%d %s", code, resp)
	}
	if _, _, _, _, re, pe := row(); re != read0 || pe != priv0 {
		t.Fatal("credentials untouched by a tags change")
	}

	code, resp := x.patch(map[string]any{"mgmtHost": "10.250.78.2", "credentials": map[string]any{
		"read": creds("guest", "fresh-read"), "privileged": creds("root-rw", "fresh-priv")}})
	if code != 200 {
		t.Fatalf("%d %s", code, resp)
	}
	h, _, _, _, re, pe := row()
	if h != "10.250.78.2" || re == read0 || pe == priv0 {
		t.Fatalf("host %s: both ciphertexts must be replaced", h)
	}
	if _, pass := x.stored("read"); pass != "fresh-read" {
		t.Fatal("read password")
	}
	if _, pass := x.stored("privileged"); pass != "fresh-priv" {
		t.Fatal("privileged password")
	}
	if a := strings.Join(r.auth.audits, "\n"); !strings.Contains(a, `"retargeted":true`) || strings.Contains(a, "fresh-") || strings.Contains(a, "very-secret") {
		t.Fatalf("audit: %s", a)
	}
}

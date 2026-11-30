//go:build integration

package appsettings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/store"
)

type recordingGuard struct{ audits []string }

func (g *recordingGuard) Require(_ auth.Role, next http.HandlerFunc) http.Handler { return next }
func (g *recordingGuard) Audit(_ context.Context, _ *auth.Principal, action, target string, _, _ any) {
	g.audits = append(g.audits, action+" "+target)
}

func TestProtectionSettingStoreCacheAndHandler(t *testing.T) {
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
	clean := func() { _, _ = pool.Exec(ctx, `DELETE FROM app_setting WHERE key = 'protection'`) }
	clean()
	t.Cleanup(clean)
	st := &Store{Pool: pool}

	v, m, err := st.Protection(ctx)
	if err != nil || v.Mode != ProtectionFailover || m.Custom {
		t.Fatalf("no row: the default applies: %+v %+v %v", v, m, err)
	}
	if err := st.SetProtection(ctx, Protection{Mode: "never"}, "a"); err == nil {
		t.Fatal("an invalid mode must not be stored")
	}
	// A hand-edited row that no longer validates falls back to the default.
	if _, err := pool.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ('protection', '{"mode":"bogus"}', now(), 'x')`); err != nil {
		t.Fatal(err)
	}
	if v, m, _ := st.Protection(ctx); v.Mode != ProtectionFailover || m.Custom {
		t.Fatalf("%+v %+v", v, m)
	}

	// The cache answers for TTL, Invalidate drops it.
	now := time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC)
	c := &ProtectionCache{Store: st, Now: func() time.Time { return now }}
	if c.Mode(ctx) != ProtectionFailover {
		t.Fatal("default first")
	}
	if err := st.SetProtection(ctx, Protection{Mode: ProtectionOff}, "admin"); err != nil {
		t.Fatal(err)
	}
	if c.Mode(ctx) != ProtectionFailover {
		t.Fatal("inside the TTL the cached value is answered")
	}
	now = now.Add(ProtectionCacheTTL + time.Second)
	if c.Mode(ctx) != ProtectionOff {
		t.Fatal("after the TTL the setting is read again")
	}
	if err := st.SetProtection(ctx, Protection{Mode: ProtectionAnyBackup}, "admin"); err != nil {
		t.Fatal(err)
	}
	c.Invalidate()
	if c.Mode(ctx) != ProtectionAnyBackup {
		t.Fatal("Invalidate makes the next call read the database")
	}

	// The handlers: GET, PUT with audit, 422, and the cache of this process dropped at once.
	g := &recordingGuard{}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: st, ProtectionCache: c}).Register(mux)
	do := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/settings/protection", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := do(http.MethodPut, `{"mode":"nope"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rec := do(http.MethodPut, `{"mode":"failover"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Mode     string `json:"mode"`
		Custom   bool   `json:"custom"`
		Defaults struct {
			Mode string `json:"mode"`
		} `json:"defaults"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Mode != ProtectionFailover || !out.Custom || out.Defaults.Mode != ProtectionFailover {
		t.Fatalf("%s %v", rec.Body, err)
	}
	if len(g.audits) != 1 || g.audits[0] != "settings.protection.update app_setting:protection" {
		t.Fatalf("audit %v", g.audits)
	}
	if c.Mode(ctx) != ProtectionFailover {
		t.Fatal("the PUT drops the cache of its own process")
	}
	rec = do(http.MethodGet, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"failover"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

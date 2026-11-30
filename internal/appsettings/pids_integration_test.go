//go:build integration

package appsettings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"vdcm-monitor/internal/store"
)

func TestPidsSettingStoreAndHandler(t *testing.T) {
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
	clean := func() { _, _ = pool.Exec(ctx, `DELETE FROM app_setting WHERE key = 'pids'`) }
	clean()
	t.Cleanup(clean)
	st := &Store{Pool: pool}

	v, m, err := st.Pids(ctx)
	if err != nil || !v.Enabled || m.Custom {
		t.Fatalf("no row: the default (on) applies: %+v %+v %v", v, m, err)
	}
	// A hand-edited row that does not read falls back to the default.
	if _, err := pool.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ('pids', '{"enabled":"maybe"}', now(), 'x')`); err != nil {
		t.Fatal(err)
	}
	if v, m, _ := st.Pids(ctx); !v.Enabled || m.Custom {
		t.Fatalf("%+v %+v", v, m)
	}

	g := &recordingGuard{}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: st}).Register(mux)
	do := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/settings/pids", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do(http.MethodPut, `{"enabled":false}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) || !strings.Contains(rec.Body.String(), `"custom":true`) ||
		!strings.Contains(rec.Body.String(), `"defaults":{"enabled":true}`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(g.audits) != 1 || g.audits[0] != "settings.pids.update app_setting:pids" {
		t.Fatalf("audit %v", g.audits)
	}
	if v, m, err := st.Pids(ctx); err != nil || v.Enabled || !m.Custom || m.UpdatedAt == nil {
		t.Fatalf("stored: %+v %+v %v", v, m, err)
	}
	rec = do(http.MethodGet, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := do(http.MethodPut, `{"enabled":true}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

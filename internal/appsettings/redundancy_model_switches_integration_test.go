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

	"vdcm-monitor/internal/store"
)

func TestRedundancyModelSwitchesStoreAndHandler(t *testing.T) {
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
	clean := func() { _, _ = pool.Exec(ctx, `DELETE FROM app_setting WHERE key = 'redundancy_model'`) }
	clean()
	t.Cleanup(clean)
	st := &Store{Pool: pool}

	// A row written before the switches existed reads false for all three.
	if _, err := pool.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ('redundancy_model', '{"model":"shadow","fastLoopSeconds":60}'::jsonb, now(), 'x')`); err != nil {
		t.Fatal(err)
	}
	v, m, err := st.RedundancyModel(ctx)
	if err != nil || !m.Custom || v.Model != ModelShadow || v.StatusAlarms || v.SpliceMonitor || v.CatalogueV2 {
		t.Fatalf("an old row reads the switches as false: %+v %+v %v", v, m, err)
	}
	clean()

	// The store keeps the switches.
	if err := st.SetRedundancyModel(ctx, RedundancyModel{Model: ModelLegacy, StatusAlarms: true, CatalogueV2: true}, "admin"); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := st.RedundancyModel(ctx); !v.StatusAlarms || v.SpliceMonitor || !v.CatalogueV2 {
		t.Fatalf("%+v", v)
	}
	clean()

	// The existing GET and PUT routes carry them; the audit action is unchanged.
	g := &recordingGuard{}
	c := &RedundancyModelCache{Store: st}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: st, RedundancyModelCache: c}).Register(mux)
	do := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/settings/redundancy-model", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do(http.MethodGet, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"statusAlarms":false`) ||
		!strings.Contains(rec.Body.String(), `"spliceMonitor":false`) || !strings.Contains(rec.Body.String(), `"catalogueV2":false`) {
		t.Fatalf("a GET with no row shows the three switches false: %d %s", rec.Code, rec.Body)
	}
	rec = do(http.MethodPut, `{"model":"legacy","fastLoopSeconds":30,"statusAlarms":true,"spliceMonitor":true,"catalogueV2":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out struct {
		StatusAlarms  bool `json:"statusAlarms"`
		SpliceMonitor bool `json:"spliceMonitor"`
		CatalogueV2   bool `json:"catalogueV2"`
		Defaults      struct {
			StatusAlarms  bool `json:"statusAlarms"`
			SpliceMonitor bool `json:"spliceMonitor"`
			CatalogueV2   bool `json:"catalogueV2"`
		} `json:"defaults"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.StatusAlarms || !out.SpliceMonitor || out.CatalogueV2 ||
		out.Defaults.StatusAlarms || out.Defaults.SpliceMonitor || out.Defaults.CatalogueV2 {
		t.Fatalf("%s %v", rec.Body, err)
	}
	if len(g.audits) != 1 || g.audits[0] != "settings.redundancy_model.update app_setting:redundancy_model" {
		t.Fatalf("audit %v", g.audits)
	}
	if got := c.Get(ctx); !got.StatusAlarms || !got.SpliceMonitor || got.CatalogueV2 {
		t.Fatalf("the cache of this process was dropped by the PUT: %+v", got)
	}
}

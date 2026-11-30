//go:build integration

package metrics

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"testing"

	"vdcm-monitor/internal/store"
	"vdcm-monitor/internal/tsdb"
)

func customPool(t *testing.T) *CustomStore {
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
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM app_setting WHERE key = 'metrics'`) })
	_, _ = pool.Exec(ctx, `DELETE FROM app_setting WHERE key = 'metrics'`)
	return &CustomStore{Pool: pool}
}

// The setting is one app_setting row named metrics; with no row it reads as empty, and a write checks If-Match.
func TestCustomStoreRoundTrip(t *testing.T) {
	st := customPool(t)
	ctx := context.Background()
	v, m, err := st.Get(ctx)
	if err != nil || len(v.Metrics) != 0 || v.DefaultHidden == nil || m.UpdatedAt != nil {
		t.Fatalf("%+v %+v %v", v, m, err)
	}
	empty := CustomETag(v)
	next := CustomSetting{Metrics: []CustomMetric{cmGauge()}, DefaultHidden: []string{"srt-in-rtt"}}
	if _, err := st.Put(ctx, `"stale"`, next, "alice"); err != ErrCustomPrecondition {
		t.Fatalf("stale tag: %v", err)
	}
	before, err := st.Put(ctx, empty, next, "alice")
	if err != nil || len(before.Metrics) != 0 {
		t.Fatalf("%+v %v", before, err)
	}
	got, meta, err := st.Get(ctx)
	if err != nil || len(got.Metrics) != 1 || got.Metrics[0].ID != "dvb_cn" || got.DefaultHidden[0] != "srt-in-rtt" || meta.UpdatedBy != "alice" || meta.UpdatedAt == nil {
		t.Fatalf("%+v %+v %v", got, meta, err)
	}
	// The row is a single app_setting row with version 1.
	var raw []byte
	if err := st.Pool.QueryRow(ctx, `SELECT value FROM app_setting WHERE key = 'metrics'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var stored map[string]json.RawMessage
	if json.Unmarshal(raw, &stored) != nil || string(stored["version"]) != "1" {
		t.Errorf("%s", raw)
	}
	// Two writers with the same tag: exactly one wins.
	tag := CustomETag(got)
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := st.Put(ctx, tag, CustomSetting{DefaultHidden: []string{"x" + string(rune('a'+i))}}, "bob"); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if won != 1 {
		t.Errorf("%d writers won", won)
	}
	// A row that is not JSON counts as no setting (and does not break a read).
	if _, err := st.Pool.Exec(ctx, `UPDATE app_setting SET value = '"garbage"'::jsonb WHERE key = 'metrics'`); err != nil {
		t.Fatal(err)
	}
	if v, _, err := st.Get(ctx); err != nil || len(v.Metrics) != 0 {
		t.Errorf("%+v %v", v, err)
	}
}

// The handlers on the real store: a save is stored, applied and audited; a Load on another runtime picks it up.
func TestCustomHandlersOnTheDatabase(t *testing.T) {
	st := customPool(t)
	mux, _, rt, g, svc := customAPI(t, 1)
	_ = svc
	mux = http.NewServeMux()
	(&CustomHandlers{Auth: g, Store: st, Runtime: rt, Service: svc}).Register(mux)
	svc.Store.(*fakeStore).instant = func(string) ([]tsdb.Sample, error) { return nil, nil }
	body, _ := json.Marshal(map[string]any{"metrics": []CustomMetric{cmGauge()}, "defaultHidden": []string{"overview:svc-bitrate"}})
	if code := do(t, mux, "PUT", "/api/v1/settings/metrics", string(body), "admin", nil); code != 200 {
		t.Fatalf("%d", code)
	}
	if len(g.entries) != 1 || g.entries[0].action != "settings.metrics.update" {
		t.Fatalf("%+v", g.entries)
	}
	other := testCustom()
	var tag string
	if err := other.Load(context.Background(), st, &tag); err != nil {
		t.Fatal(err)
	}
	if _, ok := other.Catalogue().Lookup("custom.dvb_cn"); !ok || len(other.DefaultHidden()) != 1 {
		t.Error("another runtime did not pick the setting up")
	}
}

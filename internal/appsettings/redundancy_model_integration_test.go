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

	"vdcm-monitor/internal/store"
)

func TestRedundancyModelSettingStoreCacheAndHandler(t *testing.T) {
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

	v, m, err := st.RedundancyModel(ctx)
	if err != nil || v != DefaultRedundancyModel() || m.Custom {
		t.Fatalf("no row: the default applies: %+v %+v %v", v, m, err)
	}
	if err := st.SetRedundancyModel(ctx, RedundancyModel{Model: "never"}, "a"); err == nil {
		t.Fatal("an invalid model must not be stored")
	}
	if err := st.SetRedundancyModel(ctx, RedundancyModel{Model: ModelGroups, FastLoopSeconds: 3}, "a"); err == nil {
		t.Fatal("an out-of-range period must not be stored")
	}
	// A hand-edited row that no longer validates is ignored in favour of the default.
	for _, bad := range []string{`{"model":"bogus"}`, `{"model":"groups","fastLoopSeconds":9999}`, `"nonsense"`} {
		if _, err := pool.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ('redundancy_model', $1::jsonb, now(), 'x')
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, bad); err != nil {
			t.Fatal(err)
		}
		if v, m, _ := st.RedundancyModel(ctx); v != DefaultRedundancyModel() || m.Custom {
			t.Fatalf("%s: %+v %+v", bad, v, m)
		}
	}
	clean()

	// The cache answers for TTL, Invalidate drops it.
	now := time.Date(2026, 11, 11, 6, 0, 0, 0, time.UTC)
	c := &RedundancyModelCache{Store: st, Now: func() time.Time { return now }}
	if c.Model(ctx) != ModelGroups {
		t.Fatal("default first")
	}
	if err := st.SetRedundancyModel(ctx, RedundancyModel{Model: ModelShadow, FastLoopSeconds: 60}, "admin"); err != nil {
		t.Fatal(err)
	}
	if c.Model(ctx) != ModelGroups {
		t.Fatal("inside the TTL the cached value is answered")
	}
	now = now.Add(RedundancyModelCacheTTL + time.Second)
	if got := c.Get(ctx); got.Model != ModelShadow || got.FastEvery() != time.Minute {
		t.Fatalf("after the TTL the setting is read again: %+v", got)
	}
	if err := st.SetRedundancyModel(ctx, RedundancyModel{Model: ModelGroups}, "admin"); err != nil {
		t.Fatal(err)
	}
	c.Invalidate()
	if got := c.Get(ctx); got.Model != ModelGroups || got.FastEvery() != 30*time.Second {
		t.Fatalf("Invalidate makes the next call read the database: %+v", got)
	}

	// The handlers: GET, PUT with audit, 422, and the cache of this process dropped at once.
	g := &recordingGuard{}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: st, RedundancyModelCache: c}).Register(mux)
	do := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/settings/redundancy-model", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := do(http.MethodPut, `{"model":"nope"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(g.audits) != 0 {
		t.Fatalf("a rejected PUT is not audited: %v", g.audits)
	}
	rec := do(http.MethodPut, `{"model":"legacy","fastLoopSeconds":20}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var out struct {
		Model           string `json:"model"`
		FastLoopSeconds int    `json:"fastLoopSeconds"`
		Custom          bool   `json:"custom"`
		Defaults        struct {
			Model           string `json:"model"`
			FastLoopSeconds int    `json:"fastLoopSeconds"`
		} `json:"defaults"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Model != ModelLegacy || out.FastLoopSeconds != 20 || !out.Custom ||
		out.Defaults.Model != ModelGroups || out.Defaults.FastLoopSeconds != 30 {
		t.Fatalf("%s %v", rec.Body, err)
	}
	if len(g.audits) != 1 || g.audits[0] != "settings.redundancy_model.update app_setting:redundancy_model" {
		t.Fatalf("audit %v", g.audits)
	}
	if c.Model(ctx) != ModelLegacy {
		t.Fatal("the PUT drops the cache of its own process")
	}
	rec = do(http.MethodGet, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"model":"legacy"`) || !strings.Contains(rec.Body.String(), `"fastLoopSeconds":20`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

// M2 of an internal note that is not part of this repository: the PUT replaces the setting as a whole, but a body without pairNameJoinOff keeps the stored kill
// switch, so that the ordinary body of a rollout step cannot switch the pair name join back on.
func TestPutWithoutTheKillSwitchKeepsIt(t *testing.T) {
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
	g := &recordingGuard{}
	mux := http.NewServeMux()
	c := &RedundancyModelCache{Store: st}
	(&Handlers{Auth: g, Store: st, RedundancyModelCache: c}).Register(mux)
	put := func(body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/redundancy-model", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	off := func() bool {
		v, _, err := st.RedundancyModel(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v.PairNameJoinOff
	}
	put(`{"model":"groups","fastLoopSeconds":30}`)
	if off() {
		t.Fatal("the default leaves the join on")
	}
	put(`{"model":"groups","fastLoopSeconds":30,"pairNameJoinOff":true}`)
	if !off() {
		t.Fatal("the kill switch did not turn on")
	}
	// The ordinary body of the next rollout step, without the key: the switch stays.
	put(`{"model":"groups","fastLoopSeconds":60,"statusAlarms":true}`)
	if !off() {
		t.Fatal("a PUT without pairNameJoinOff switched the pair name join back on")
	}
	if v, _, _ := st.RedundancyModel(ctx); v.FastLoopSeconds != 60 || !v.StatusAlarms {
		t.Fatalf("the rest of the body is applied: %+v", v)
	}
	// Explicit false turns it on again.
	put(`{"model":"groups","fastLoopSeconds":60,"pairNameJoinOff":false}`)
	if off() {
		t.Fatal("an explicit false must turn the join on")
	}

	// The kill switch of the host identity (S7) is kept the same way.
	hostOff := func() bool {
		v, _, err := st.RedundancyModel(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v.HostFormsOff
	}
	if hostOff() {
		t.Fatal("the host identity is on by default")
	}
	put(`{"model":"groups","fastLoopSeconds":60,"hostFormsOff":true}`)
	if !hostOff() {
		t.Fatal("hostFormsOff did not turn on")
	}
	put(`{"model":"groups","fastLoopSeconds":30,"pairNameJoinOff":true}`) // the next rollout step, and the other switch
	if !hostOff() || !off() {
		t.Fatalf("a PUT without hostFormsOff must keep it: hostFormsOff=%v pairNameJoinOff=%v", hostOff(), off())
	}
	put(`{"model":"groups","fastLoopSeconds":30,"hostFormsOff":false}`)
	if hostOff() || !off() {
		t.Fatalf("explicit false: hostFormsOff=%v, the other switch is untouched: %v", hostOff(), off())
	}

	// The programme split and the fallback names (docs/DESIGN_PROGRAMME_LEVEL.md): on by default, kept when omitted.
	get := func() RedundancyModel {
		v, _, err := st.RedundancyModel(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := get(); v.ProgrammeSplitOff || v.FallbackNamesOff {
		t.Fatalf("both are on by default: %+v", v)
	}
	put(`{"model":"groups","fastLoopSeconds":30,"programmeSplitOff":true,"fallbackNamesOff":true}`)
	if v := get(); !v.ProgrammeSplitOff || !v.FallbackNamesOff {
		t.Fatalf("both switched off: %+v", v)
	}
	put(`{"model":"groups","fastLoopSeconds":45}`)
	if v := get(); !v.ProgrammeSplitOff || !v.FallbackNamesOff || v.FastLoopSeconds != 45 || !v.PairNameJoinOff {
		t.Fatalf("a PUT without the keys keeps every switch: %+v", v)
	}
	put(`{"model":"groups","fastLoopSeconds":45,"programmeSplitOff":false}`)
	if v := get(); v.ProgrammeSplitOff || !v.FallbackNamesOff {
		t.Fatalf("explicit false touches one switch only: %+v", v)
	}
	// The safe pairing of the services of a linked stream: on by default, kept when a PUT leaves the key out.
	if v := get(); v.GenericNameJoinOff {
		t.Fatalf("the safe pairing is on by default: %+v", v)
	}
	put(`{"model":"groups","fastLoopSeconds":45,"genericNameJoinOff":true}`)
	if v := get(); !v.GenericNameJoinOff || !v.FallbackNamesOff {
		t.Fatalf("switched off, the others untouched: %+v", v)
	}
	put(`{"model":"groups","fastLoopSeconds":50}`)
	if v := get(); !v.GenericNameJoinOff || v.FastLoopSeconds != 50 {
		t.Fatalf("a PUT without the key keeps it: %+v", v)
	}
	put(`{"model":"groups","fastLoopSeconds":50,"genericNameJoinOff":false}`)
	if v := get(); v.GenericNameJoinOff {
		t.Fatalf("explicit false switches it on: %+v", v)
	}
}

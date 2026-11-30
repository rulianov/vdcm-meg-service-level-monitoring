//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/incident"
	"vdcm-monitor/internal/monitor"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/redundancy"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/corpusdb"
)

func scratchLab(t *testing.T, corpus string) (*pgxpool.Pool, *corpusdb.Loaded) {
	t.Helper()
	base := os.Getenv("VDCM_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	dsn, drop, err := corpusdb.Scratch(ctx, base, "bk_wiring")
	if err != nil {
		t.Skipf("no scratch database: %v", err)
	}
	t.Cleanup(drop)
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	c, err := corpusdb.Read(filepath.Join("..", "..", corpusdb.CorpusDir, corpus+".json"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := corpusdb.Load(ctx, pool, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := corpusdb.Settle(ctx, pool, l); err != nil {
		t.Fatal(err)
	}
	return pool, l
}

// digest is a checksum of every row of the tables the redundancy rebuild could touch.
func digest(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var parts []string
	for _, tb := range []string{"service", "service_member", "service_path", "hop", "link", "correlation_key", "alarm", "alarm_impact", "incident", "incident_service",
		"event", "entity_edge", "redundancy_group", "redundancy_leg", "redundancy_shadow", "incident_path_state", "splice_channel", "app_setting"} {
		var n int
		var md string
		if err := pool.QueryRow(context.Background(), `SELECT count(*), coalesce(md5(string_agg(t::text, ',' ORDER BY t::text)), '') FROM `+tb+` t`).Scan(&n, &md); err != nil {
			t.Fatalf("%s: %v", tb, err)
		}
		parts = append(parts, fmt.Sprintf("%s=%d/%s", tb, n, md))
	}
	return strings.Join(parts, "\n")
}

func count(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// RED-X01: with the legacy model saved (the model the corpus was stored in; the default is groups since 2026-11-24) and every other
// setting at its default, the wiring changes nothing. The lab corpus is stored as the legacy monitor
// leaves it; one round of the engines built WITHOUT the wiring is the baseline; the same round with every engine and the
// Syncer built through the wiring must write nothing: no new service, no new path version, no new alarm or incident, no
// group, no shadow record.
func TestDefaultsChangeNothing(t *testing.T) {
	pool, l := scratchLab(t, "whole_lab")
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	clk := clock.Real{}

	type engines struct {
		sync []*service.Syncer
		corr *correlation.Engine
		ps   *path.Store
		inc  *incident.Engine
		red  *redundancy.Engine
	}
	build := func(w *redWiring) engines {
		var e engines
		e.sync = []*service.Syncer{{Pool: pool, Clock: clk, Log: log}}
		e.corr = &correlation.Engine{Pool: pool, Clock: clk, Log: log}
		e.ps = &path.Store{Pool: pool, Clock: clk, Log: log}
		protection := &appsettings.ProtectionCache{Store: &appsettings.Store{Pool: pool}}
		e.inc = &incident.Engine{Pool: pool, Clock: clk, Log: log, Protection: protection, Lifecycle: &alarm.Lifecycle{Pool: pool, Clock: clk, Log: log}}
		e.red = &redundancy.Engine{Pool: pool, Clock: clk, Log: log, Protection: protection, Alarms: &alarm.Monitor{Pool: pool, Clock: clk, Log: log}}
		if w != nil {
			w.Syncer(e.sync[0])
			w.Correlation(e.corr)
			w.PathStore(e.ps)
			w.Incident(e.inc, e.ps)
			w.Redundancy(e.red)
		}
		return e
	}
	round := func(e engines) {
		t.Helper()
		for _, v := range l.VDCM {
			if _, err := e.sync[0].Sync(ctx, v); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.corr.RunOnce(ctx, true); err != nil {
			t.Fatal(err)
		}
		if _, err := e.ps.Refresh(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := e.inc.Cycle(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := e.red.Cycle(ctx); err != nil {
			t.Fatal(err)
		}
	}

	base := build(nil)
	round(base) // the first path versions
	round(base) // steady state
	if count(t, pool, "service_path") == 0 {
		t.Fatal("the baseline stored no path version")
	}
	if err := (&appsettings.Store{Pool: pool}).SetRedundancyModel(ctx, appsettings.RedundancyModel{Model: appsettings.ModelLegacy, FastLoopSeconds: 30}, "test"); err != nil {
		t.Fatal(err)
	}
	before := digest(t, pool)

	red := newRedWiring(&appsettings.Store{Pool: pool})
	round(build(red))
	if after := digest(t, pool); after != before {
		t.Errorf("the wiring changed the database at the default setting:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	for _, tb := range []string{"redundancy_group", "redundancy_shadow", "splice_channel", "incident_path_state"} {
		if n := count(t, pool, tb); n != 0 {
			t.Errorf("%s has %d rows at the default setting", tb, n)
		}
	}
	if m := red.Model()(ctx); m != "legacy" {
		t.Errorf("model %q", m)
	}
}

// The settings routes end to end on a real database: GET needs an engineer, PUT an administrator; a PUT reaches the
// engines of the process at once (the one cache is dropped), switches the loops on, and the three switches follow.
func TestSettingsRoutesAndSwitches(t *testing.T) {
	pool, _ := scratchLab(t, "gold_plaza_lab")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Default()
	keys, _ := crypto.NewKeyring("k1", map[string][]byte{"k1": make([]byte, 32)})
	regStore := registry.NewPGStore(pool)
	settings := &appsettings.Store{Pool: pool}
	red := newRedWiring(settings)
	deps := apiDeps{keys: keys, regStore: regStore, regSource: &monitor.RegistrySource{Store: regStore},
		audit: monitor.NewAuditService(pool, regStore, keys, log), self: newSelfMonitor(cfg).svc, masks: newMaskRetention(pool, cfg, log), red: red}
	mux := http.NewServeMux()
	registerRoutes(ctx, mux, auth.NewService(newTokenStore(), clock.Real{}, auth.Config{}, log), pool, cfg, log, deps)

	ps := red.PathStore(&path.Store{Pool: pool})
	calls := 0
	loops := red.notLegacy(func(collector.Target) []collector.Loop {
		return []collector.Loop{{Name: "redundancy_state", Run: func(context.Context) error { calls++; return nil }}}
	})(collector.Target{ID: "d"})
	t.Cleanup(func() { alarm.UseCatalogueV2.Store(false) })

	req := func(method, role string, body any) *httptest.ResponseRecorder {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		r := httptest.NewRequest(method, "/api/v1/settings/redundancy-model", rd)
		r.RemoteAddr = "192.0.2.10:4000"
		r.Header.Set("Authorization", "Bearer token-"+role)
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}
	type setting struct {
		Model           string `json:"model"`
		FastLoopSeconds int    `json:"fastLoopSeconds"`
		StatusAlarms    bool   `json:"statusAlarms"`
		SpliceMonitor   bool   `json:"spliceMonitor"`
		CatalogueV2     bool   `json:"catalogueV2"`
	}
	read := func(rec *httptest.ResponseRecorder) setting {
		t.Helper()
		var s setting
		if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
			t.Fatalf("%v: %s", err, rec.Body.String())
		}
		return s
	}

	// Defaults, and who may read and write.
	if rec := req("GET", "viewer", nil); rec.Code != http.StatusForbidden {
		t.Errorf("a viewer reads the setting: %d", rec.Code)
	}
	rec := req("GET", "engineer", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET as engineer: %d %s", rec.Code, rec.Body.String())
	}
	if got := read(rec); got != (setting{Model: "groups", FastLoopSeconds: 30}) {
		t.Errorf("defaults: %+v", got)
	}
	if rec := req("PUT", "engineer", setting{Model: "shadow", FastLoopSeconds: 30}); rec.Code != http.StatusForbidden {
		t.Errorf("an engineer writes the setting: %d", rec.Code)
	}
	if rec := req("PUT", "admin", setting{Model: "chaos"}); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("an invalid model: %d %s", rec.Code, rec.Body.String())
	}
	if m := red.Model()(ctx); m != "groups" {
		t.Fatalf("the default model: %s", m)
	}
	defaultRuns := 0
	byDefault := red.notLegacy(func(collector.Target) []collector.Loop {
		return []collector.Loop{{Name: "redundancy_state", Run: func(context.Context) error { defaultRuns++; return nil }}}
	})(collector.Target{ID: "d"})
	if err := byDefault[0].Run(ctx); err != nil || defaultRuns != 1 {
		t.Fatalf("the state loop does not run in the default model: runs %d", defaultRuns)
	}

	// An administrator saves legacy (an installation that keeps the old model); the rest starts from there.
	if rec := req("PUT", "admin", setting{Model: "legacy", FastLoopSeconds: 30}); rec.Code != http.StatusOK {
		t.Fatalf("PUT legacy as admin: %d %s", rec.Code, rec.Body.String())
	}
	if m := red.Model()(ctx); m != "legacy" {
		t.Fatalf("model before the PUT: %s", m)
	}
	if err := loops[0].Run(ctx); err != nil || calls != 0 {
		t.Fatalf("the state loop ran in legacy: calls %d", calls)
	}

	// The administrator switches to shadow: the engines of this process see it at once (no 5 s wait).
	if rec := req("PUT", "admin", setting{Model: "shadow", FastLoopSeconds: 30}); rec.Code != http.StatusOK {
		t.Fatalf("PUT as admin: %d %s", rec.Code, rec.Body.String())
	}
	if m := red.Model()(ctx); m != "shadow" {
		t.Errorf("model after the PUT: %s (the cache was not dropped)", m)
	}
	if m := ps.Model(ctx); m != "shadow" {
		t.Errorf("the path store reads %s", m)
	}
	if got := read(req("GET", "engineer", nil)); got.Model != "shadow" {
		t.Errorf("GET after the PUT: %+v", got)
	}
	if err := loops[0].Run(ctx); err != nil || calls != 1 {
		t.Errorf("the state loop did not run in shadow: calls %d", calls)
	}

	// The three switches follow the setting; the catalogue switch is set by applyCatalogue (the goroutine runs it every 5 s).
	if red.StatusAlarms()(ctx) || red.SpliceEnabled()() || alarm.UseCatalogueV2.Load() {
		t.Error("a switch is on after the model changed")
	}
	if rec := req("PUT", "admin", setting{Model: "shadow", FastLoopSeconds: 30, StatusAlarms: true, SpliceMonitor: true, CatalogueV2: true}); rec.Code != http.StatusOK {
		t.Fatalf("PUT switches: %d %s", rec.Code, rec.Body.String())
	}
	red.applyCatalogue(ctx)
	if !red.StatusAlarms()(ctx) || !red.SpliceEnabled()() || !alarm.UseCatalogueV2.Load() {
		t.Errorf("the switches did not follow: status %v splice %v catalogue %v", red.StatusAlarms()(ctx), red.SpliceEnabled()(), alarm.UseCatalogueV2.Load())
	}
	// Back to the defaults: rollback.
	if rec := req("PUT", "admin", setting{Model: "legacy", FastLoopSeconds: 30}); rec.Code != http.StatusOK {
		t.Fatalf("PUT rollback: %d", rec.Code)
	}
	red.applyCatalogue(ctx)
	if red.Model()(ctx) != "legacy" || red.StatusAlarms()(ctx) || red.SpliceEnabled()() || alarm.UseCatalogueV2.Load() {
		t.Error("the rollback did not reach the readers")
	}
	if err := loops[0].Run(ctx); err != nil || calls != 1 {
		t.Errorf("the state loop ran after the rollback: calls %d", calls)
	}

	// RunCatalogue applies the setting before it waits for its first tick.
	if _, err := pool.Exec(ctx, `UPDATE app_setting SET value = '{"model":"legacy","fastLoopSeconds":30,"catalogueV2":true}' WHERE key = 'redundancy_model'`); err != nil {
		t.Fatal(err)
	}
	red.cache.Invalidate()
	rctx, rcancel := context.WithTimeout(ctx, 3*time.Second)
	defer rcancel()
	done := make(chan struct{})
	go func() { red.RunCatalogue(rctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for !alarm.UseCatalogueV2.Load() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !alarm.UseCatalogueV2.Load() {
		t.Error("RunCatalogue did not set the switch")
	}
	rcancel()
	<-done
}

// The shadow records are pruned after 7 days and no sooner.
func TestShadowRecordsArePruned(t *testing.T) {
	pool, _ := scratchLab(t, "gold_plaza_lab")
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if n := pruneShadowOnce(ctx, pool, log); n != 0 {
		t.Fatalf("pruned %d from an empty table", n)
	}
	for _, age := range []string{"1 hour", "6 days", "8 days", "30 days"} {
		if _, err := pool.Exec(ctx, `INSERT INTO redundancy_shadow (run_at, scope, subject, change) VALUES (now() - $1::interval, 'membership', $1, 'same')`, age); err != nil {
			t.Fatal(err)
		}
	}
	if n := pruneShadowOnce(ctx, pool, log); n != 2 {
		t.Errorf("pruned %d, want the two older than 7 days", n)
	}
	if n := count(t, pool, "redundancy_shadow"); n != 2 {
		t.Errorf("%d records left, want 2", n)
	}
}

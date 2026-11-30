//go:build load

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/monitor"
	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/load"
)

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil && n > 0 {
		return n
	}
	return def
}

// TestHTTPLoad serves the real API routes (mountAPI, the same route table the binary mounts) in this process against
// the database built by test/load and drives them with concurrent virtual users. Run it with
//
//	VDCM_LOAD_DATABASE_URL=... go test -tags=load -run TestHTTPLoad -v -timeout 30m ./cmd/vdcm-monitor
//
// VDCM_LOAD_USERS (50), VDCM_LOAD_SECONDS (60 per profile) and VDCM_LOAD_PROFILES (solo,realistic,stress) tune it.
func TestHTTPLoad(t *testing.T) {
	dsn := os.Getenv("VDCM_LOAD_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_LOAD_DATABASE_URL not set")
	}
	if err := load.CheckSafe(dsn); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	// The pool is configured as store.Open does (default size); only a statement tracer is added.
	sqlStats := load.NewSQLStats()
	pcfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	pcfg.ConnConfig.Tracer = sqlStats
	if n := envInt("VDCM_LOAD_POOL", 0); n > 0 { // pool_max_conns of the DSN; by default pgx uses max(4, number of CPUs)
		pcfg.MaxConns = int32(n)
	}
	pool, err := pgxpool.NewWithConfig(ctx, pcfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	t.Logf("pool max connections: %d", pool.Config().MaxConns)
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	mux := http.NewServeMux()
	cfg := config.Config{}
	regStore := registry.NewPGStore(pool)
	d := apiDeps{regStore: regStore, regSource: &monitor.RegistrySource{Store: regStore}, masks: newMaskRetention(pool, cfg, log)}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := mountAPI(rctx, mux, pool, cfg, log, d); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	users := envInt("VDCM_LOAD_USERS", 50)
	cookies, err := load.Users(ctx, pool, users)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := load.SampleIDs(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	secs := time.Duration(envInt("VDCM_LOAD_SECONDS", 60)) * time.Second
	base := load.RunConfig{BaseURL: srv.URL, CookieName: auth.DefaultCookieName, Seed: 1, Mix: load.Mix()}
	profiles := os.Getenv("VDCM_LOAD_PROFILES")
	if profiles == "" {
		profiles = "solo,realistic,stress,reports"
	}
	has := func(p string) bool { return contains(profiles, p) }

	if has("solo") { // one user, each endpoint alone: the cost of a single request without queueing
		only := os.Getenv("VDCM_LOAD_ONLY") // endpoint names, comma separated
		for _, ep := range load.Mix() {
			if only != "" && !strings.Contains(","+only+",", ","+ep.Name+",") {
				continue
			}
			c := base
			c.Cookies, c.Only, c.Duration = cookies[:1], []string{ep.Name}, 4*time.Second
			sqlStats.Reset()
			r := load.Run(ctx, c, &ids)
			if only != "" { // a named endpoint: say where its database time goes
				fmt.Printf("\nstatements of %s:\n\n%s\n", ep.Name, sqlStats.Top(8))
			}
			s := r.All
			t.Logf("SOLO %-30s n=%-4d p50 %-9v p95 %-9v max %-9v err %d", ep.Name, s.N, s.P50.Round(100*time.Microsecond), s.P95.Round(100*time.Microsecond), s.Max.Round(100*time.Microsecond), s.Errors)
		}
	}
	for _, p := range []struct {
		name           string
		think0, think1 time.Duration
	}{{"realistic", 1500 * time.Millisecond, 3500 * time.Millisecond}, {"stress", 0, 0}, {"reports", 4 * time.Second, 8 * time.Second}} {
		if !has(p.name) {
			continue
		}
		c := base
		c.Cookies, c.Duration, c.ThinkMin, c.ThinkMax = cookies, secs, p.think0, p.think1
		if p.name == "reports" { // three people reading the fleet reports at once
			c.Cookies, c.Only = cookies[:3], []string{"report availability", "report availability by vdcm", "report top-offenders"}
		} else {
			c.ExcludeReports = true // the reports have their own profile
		}
		sqlStats.Reset()
		sampler := load.StartSampler(ctx, pool, load.DatabaseName(dsn))
		var engStats []load.CycleStat
		engDone := make(chan struct{})
		if os.Getenv("VDCM_LOAD_ENGINE") == "1" { // the engine role's loops run beside the users, at production intervals
			var cycles []load.Cycle
			for _, cy := range load.NewLoops(pool).Cycles(pool) {
				switch cy.Name {
				case "health_refresh", "incident_cycle", "correlation_idle", "path_refresh_all", "sla_beat":
					cycles = append(cycles, cy)
				}
			}
			go func() { engStats = load.RunConcurrent(ctx, cycles, secs, 1); close(engDone) }()
		} else {
			close(engDone)
		}
		r := load.Run(ctx, c, &ids)
		<-engDone
		act := sampler.Stop()
		for _, e := range engStats {
			fmt.Printf("ENGINE beside users: %-18s interval %-5v runs %-3d p50 %-9v p95 %-9v max %-9v errors %d %s\n", e.Name, e.Interval, e.Runs, e.P50.Round(time.Millisecond), e.P95.Round(time.Millisecond), e.Max.Round(time.Millisecond), e.Errors, e.FirstError)
		}
		fmt.Printf("\n### %s: %d users, think %v-%v, %v\n\n%s\nDB: max non-idle connections %d, max active %d, max lock waiters %d, PG CPU %.1f s (shared host)\n",
			p.name, len(c.Cookies), p.think0, p.think1, secs, r.Markdown(), act.MaxConns, act.MaxActive, act.MaxLockWaiters, act.PGCPUSeconds)
		fmt.Printf("\nTop statements by total time (%s):\n\n%s\n", p.name, sqlStats.Top(15))
		if dir := os.Getenv("VDCM_LOAD_OUT"); dir != "" && p.name == "realistic" {
			_ = os.WriteFile(dir+"/explain-"+p.name+".md", []byte(sqlStats.Explain(ctx, pool, 12)), 0o644)
		}
	}
}

func contains(list, p string) bool {
	for i := 0; i+len(p) <= len(list); i++ {
		if list[i:i+len(p)] == p {
			return true
		}
	}
	return false
}

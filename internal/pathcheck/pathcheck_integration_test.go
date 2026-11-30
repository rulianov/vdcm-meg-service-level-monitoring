//go:build integration

package pathcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/corpusdb"
)

// A stored path with a finding raises path_inconsistent on the first device named, once, and the alarm clears when the next stored path
// of the service is clean. A service without findings raises nothing.
func TestPathInconsistentAlarmRaisesAndClears(t *testing.T) {
	base := os.Getenv("VDCM_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	dsn, drop, err := corpusdb.Scratch(ctx, base, "pp_pcheck")
	if err != nil {
		t.Skipf("no scratch database: %v", err)
	}
	t.Cleanup(drop)
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var v1, v2, svc, clean, cyc, orig, loop string
	for i, p := range []*string{&v1, &v2} {
		if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_state, health) VALUES ($1, $2, 'up', 'OK') RETURNING id::text`,
			fmt.Sprintf("pc-%d", i), fmt.Sprintf("10.77.0.%d", i+1)).Scan(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []struct {
		out  *string
		name string
	}{{&svc, "OCI"}, {&clean, "Clean"}, {&cyc, "Cycle"}, {&orig, "Origin"}, {&loop, "Loop"}} {
		if err := pool.QueryRow(ctx, `INSERT INTO service (name, health) VALUES ($1,'OK') RETURNING id::text`, p.name).Scan(p.out); err != nil {
			t.Fatal(err)
		}
	}
	put := func(id string, version int, ds ...path.Diagnostic) {
		g := path.Graph{Stages: []path.Stage{}, Edges: []path.Edge{}, Unresolved: []path.Unresolved{}, Diagnostics: ds}
		raw, _ := json.Marshal(g)
		if _, err := pool.Exec(ctx, `INSERT INTO service_path (service_id, version, graph, content_hash) VALUES ($1::uuid,$2,$3::jsonb,$4)`, id, version, string(raw), fmt.Sprintf("h-%s-%d", id, version)); err != nil {
			t.Fatal(err)
		}
	}
	put(svc, 1, path.Diagnostic{Code: path.DiagLinkSameGroupLabel, Detail: "a label joined the pair", Devices: []string{v1, v2}})
	put(clean, 1)
	// A link cycle is shown on the Path tab only: it raises no alarm.
	put(cyc, 1, path.Diagnostic{Code: path.DiagLinkCycle, Detail: "linked both ways", Devices: []string{v2, v1}})
	// So are the links the check left out of a drawing because a TS file cannot be fed, or because a label closed a loop
	// (an internal note that is not part of this repository).
	put(orig, 1, path.Diagnostic{Code: path.DiagLinkIntoOrigin, Detail: "a file has no upstream", Devices: []string{v2, v1}})
	put(loop, 1, path.Diagnostic{Code: path.DiagLinkLabelLoop, Detail: "a label closed a loop", Devices: []string{v1, v2}})
	clk := clock.NewFake(time.Date(2026, 11, 14, 6, 0, 0, 0, time.UTC))
	e := &Engine{Pool: pool, Clock: clk, Alarms: &alarm.Monitor{Pool: pool, Clock: clk}}
	open := func() int {
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM alarm WHERE origin='monitor' AND name=$1 AND state<>'cleared' AND vdcm_id::text=$2`, AlarmName, v1).Scan(&n)
		return n
	}
	raised := 0
	for i := 0; i < 6 && open() == 0; i++ {
		res, err := e.Cycle(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if res.Findings != 1 {
			t.Fatalf("findings %d, want 1 (the clean service has none)", res.Findings)
		}
		raised += res.Raised
		clk.Advance(30 * time.Second)
	}
	if open() != 1 || raised != 1 {
		t.Fatalf("open %d, raised %d", open(), raised)
	}
	var subject string
	_ = pool.QueryRow(ctx, `SELECT subject FROM alarm WHERE origin='monitor' AND name=$1 AND state<>'cleared'`, AlarmName).Scan(&subject)
	if subject == "" {
		t.Fatal("no subject")
	}
	// Nothing more is raised while the finding stays.
	for i := 0; i < 3; i++ {
		if res, err := e.Cycle(ctx); err != nil || res.Raised != 0 {
			t.Fatalf("%+v %v", res, err)
		}
		clk.Advance(30 * time.Second)
	}
	// The next stored path of the service is clean: the alarm clears.
	put(svc, 2)
	for i := 0; i < 6 && open() != 0; i++ {
		if _, err := e.Cycle(ctx); err != nil {
			t.Fatal(err)
		}
		clk.Advance(30 * time.Second)
	}
	if open() != 0 {
		t.Fatal("the alarm did not clear when the path became clean")
	}
}

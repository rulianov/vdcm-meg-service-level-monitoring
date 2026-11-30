//go:build integration

package incident

import (
	"encoding/json"
	"testing"
	"time"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/path"
)

// labGraph is the lab's pair: MUX 01 (main leg) and MUX 02 (backup leg). Inputs stay opposite on purpose.
func labGraph(mainActive, backupActive, mux01OnBackup bool) path.Graph {
	hop := func(name, leg string, active, onBackup bool) path.Hop {
		return path.Hop{VDCM: path.VDCMRef{Name: name, Reachable: true}, Leg: leg, Active: active, Blocks: []path.Block{}, Outputs: []path.Node{}, Inputs: []path.Node{
			{Entity: path.EntityRef{Label: "IN main"}, Role: path.RoleMain, Active: active && !onBackup},
			{Entity: path.EntityRef{Label: "IN backup"}, Role: path.RoleBackup, Active: active && onBackup},
		}}
	}
	return path.Graph{Stages: []path.Stage{{Index: 1, Redundancy: path.RedPair, Hops: []path.Hop{
		hop("MUX 01", path.LegMain, mainActive, mux01OnBackup), hop("MUX 02", path.LegBackup, backupActive, !mux01OnBackup)}}}}
}

// The mode is read at every refresh: changing it flips the flags of existing services on the next run, and
// the health follows the flag.
func TestProtectedFlagFollowsTheModeAndTheLabPair(t *testing.T) {
	r := newRig(t)
	st := &appsettings.Store{Pool: r.pool}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM app_setting WHERE key = 'protection'`) })
	cache := &appsettings.ProtectionCache{Store: st, Now: r.clk.Now}
	r.eng.Protection = cache
	version := 0
	store := func(g path.Graph) {
		version++
		b, _ := json.Marshal(g)
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO service_path (service_id, version, graph) VALUES ($1::uuid,$2,$3::jsonb)`, r.svc["onlyB"], version, b); err != nil {
			t.Fatal(err)
		}
	}
	refresh := func() (protected bool, health string) {
		t.Helper()
		r.advance(20 * time.Second) // beyond protectedEvery and the cache TTL
		r.cycle()
		if err := r.pool.QueryRow(r.ctx, `SELECT protected FROM service WHERE id::text=$1`, r.svc["onlyB"]).Scan(&protected); err != nil {
			t.Fatal(err)
		}
		return protected, r.health("onlyB")
	}
	setMode := func(mode string) {
		t.Helper()
		if err := st.SetProtection(r.ctx, appsettings.Protection{Mode: mode}, "test"); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(what string, wantProt bool, wantHealth string) {
		t.Helper()
		if p, h := refresh(); p != wantProt || h != wantHealth {
			t.Fatalf("%s: protected=%v health=%s, want %v %s", what, p, h, wantProt, wantHealth)
		}
	}

	// Default (no row): failover.
	store(labGraph(true, true, true))
	expect("main on its backup input, standby on main (default mode)", true, "WARNING")
	store(labGraph(true, true, false))
	expect("main back on its main input, hot standby on its backup input", false, "OK")
	store(labGraph(false, true, true))
	expect("real failover", true, "WARNING")

	// A mode change reaches the services already stored, on the next run.
	store(labGraph(true, true, false))
	expect("hot standby again", false, "OK")
	setMode(appsettings.ProtectionAnyBackup)
	expect("any_backup counts the hot standby", true, "WARNING")
	setMode(appsettings.ProtectionOff)
	expect("off never protects", false, "OK")
	store(labGraph(false, true, true))
	expect("off, even on a real failover", false, "OK")
	setMode(appsettings.ProtectionFailover)
	expect("failover again", true, "WARNING")
}

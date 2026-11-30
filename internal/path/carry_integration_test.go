//go:build integration

package path

import (
	"testing"
	"time"
)

// The stored path says what the live state of the group says about the carrying leg, not what an old gauge still
// shows: a gauge "in backup" that is older than the freshness the state judges by (45 s) says nothing about now, and
// the REST statement (fresh) says the main carries. The builder alone read that gauge whatever its age, wrote a version
// that put the backup on air, and the diagram and the actions followed it.
func TestStoredPathFollowsTheLiveStateNotAStaleGauge(t *testing.T) {
	e := setupGroupsIT(t, true)
	e.gauge(e.srcB, `{"Input_TSLoss":0,"Input_InBackup":1}`)
	e.gauge(e.bk, `{"Input_TSLoss":0}`)
	e.clk.Advance(60 * time.Second)
	e.exec(`UPDATE redundancy_group SET observed_at = $2 WHERE id = $1`, e.groupID, e.clk.Now()) // the state loop read the device again: the main carries

	r, _ := e.path("")
	g := r.hopOf("path-b").Groups[0]
	if g.State == nil || !g.State.ActiveKnown || g.State.OnBackup || !g.Legs[0].Active || g.Legs[1].Active {
		t.Fatalf("the main carries: legs %+v state %+v", g.Legs, g.State)
	}
	for _, n := range r.hopOf("path-b").Inputs {
		if n.Role == RoleBackup && n.Active {
			t.Errorf("the standby input is drawn active: %+v", n)
		}
	}
	if n := e.versions(); n != 1 {
		t.Fatalf("a stale gauge wrote %d versions", n)
	}
}

// The switch: the device now carries the backup (the state loop stored it, the gauge says so). The next refresh stores a
// version with the backup active, the served path and LiveCarry agree, and the version is written by Refresh itself
// (the engine's run), not only when somebody asks for the path.
func TestRefreshStoresTheSwitchAndTheServedPathAgrees(t *testing.T) {
	e := setupGroupsIT(t, true)
	e.gauge(e.srcB, `{"Input_TSLoss":0,"Input_InBackup":0}`)
	e.gauge(e.bk, `{"Input_TSLoss":0}`)
	if r, _ := e.path(""); r.Version != 1 {
		t.Fatalf("version 1: %d", r.Version)
	}

	e.clk.Advance(3 * time.Second)
	e.setActive(false) // redundancy_leg.active and observed_at, as the state loop writes them
	e.gauge(e.srcB, `{"Input_TSLoss":0,"Input_InBackup":1}`)
	res, err := e.store.Refresh(e.ctx, nil)
	if err != nil || res.Created < 1 || e.versions() != 2 {
		t.Fatalf("refresh after the switch: %+v %v, %d versions", res, err, e.versions())
	}
	stored, err := e.store.Get(e.ctx, e.service, Selector{Version: 2})
	if err != nil {
		t.Fatal(err)
	}
	var sg RGroup
	for _, st := range stored.Stages {
		for _, h := range st.Hops {
			for _, g := range h.Groups {
				sg = g
			}
		}
	}
	if sg.Legs[0].Active || !sg.Legs[1].Active || sg.State != nil {
		t.Fatalf("the stored version: legs %+v, state %+v (no live state is stored)", sg.Legs, sg.State)
	}
	served, _ := e.path("")
	cur, err := e.store.Current(e.ctx, e.service)
	if err != nil || cur.Version != 2 {
		t.Fatalf("current: %+v %v", cur.Version, err)
	}
	views := LiveCarry(cur.Graph)
	if served.Version != 2 || len(views) != 1 || views[0].Legs[e.srcB] || !views[0].Legs[e.bk] {
		t.Fatalf("served version %d, carry %+v", served.Version, views)
	}
	if res, _ := e.store.Refresh(e.ctx, nil); res.Created != 0 || e.versions() != 2 {
		t.Fatalf("a second refresh wrote a version: %+v", res)
	}

	// Forget drops the live cache: the next read computes again, at once.
	liveAt := cur.LiveAt
	e.store.Forget(e.service)
	e.clk.Advance(time.Second)
	if again, _ := e.store.Current(e.ctx, e.service); !again.LiveAt.After(liveAt) {
		t.Errorf("Forget did not drop the live graph: %v then %v", liveAt, again.LiveAt)
	}
}

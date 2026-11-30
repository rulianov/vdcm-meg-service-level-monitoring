//go:build integration

package correlation

import (
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// listen is a source with one input service and nothing behind it: the device receives and forwards nothing.
func listen(name string, sid int, in []vdcm.Key) ([]vdcm.Entity, []vdcm.Edge) {
	src := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S", Name: "in " + name, Keys: in, Attrs: map[string]any{}}
	isvc := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I", Name: name, Attrs: map[string]any{"serviceId": sid, "sourceId": "S", "serviceSystemName": name}}
	return []vdcm.Entity{src, isvc}, []vdcm.Edge{{From: src.Ref(), To: isvc.Ref(), Kind: vdcm.EdgeContains}}
}

func (r *rig) receivers(serviceID string) (n int) {
	return r.count(`SELECT count(*) FROM service_member WHERE service_id::text=$1 AND role=$2`, serviceID, service.RoleReceiver)
}

// The lab's "AP Bot": the next correlation run attaches the receivers, by itself, and takes them away again when
// the link goes or the receiver gets an output. The Syncers leave the receiver rows alone, and nothing churns.
func TestReceiveOnlyInputsAreAttachedAndRemovedByTheEngine(t *testing.T) {
	r := newRig(t)
	r.device("g", "172.16.1.1")
	r.device("x", "172.16.2.1")
	r.device("y", "172.16.3.1")
	grp := r.group(21)
	es, ed := pass("AP Bot", 1, nil, uk(vdcm.DirOut, grp, "172.16.1.1"))
	r.apply("g", es, ed)
	es, ed = listen("AP Bot", 1, uk(vdcm.DirIn, grp, ""))
	r.apply("x", es, ed)
	r.apply("y", es, ed)

	// Before the engine runs: one service, on g, with no receivers; x and y are in no service.
	sg := r.activeServices("g")
	if len(sg) != 1 || r.receivers(sg[0]) != 0 || len(r.activeServices("x")) != 0 || len(r.activeServices("y")) != 0 {
		t.Fatalf("before: g %v x %v y %v", sg, r.activeServices("x"), r.activeServices("y"))
	}
	res := r.run()
	if res.ServicesUpdated != 1 || res.ServicesCreated != 0 || res.ServicesRetired != 0 {
		t.Fatalf("first run: %+v", res)
	}
	if sg2 := r.activeServices("g"); len(sg2) != 1 || sg2[0] != sg[0] {
		t.Fatalf("the service kept its identity: %v vs %v", sg2, sg)
	}
	if n := r.receivers(sg[0]); n != 4 {
		t.Fatalf("receive-only members: %d, want 4 (a source and an input service on each device)", n)
	}
	if x, y := r.activeServices("x"), r.activeServices("y"); len(x) != 1 || x[0] != sg[0] || len(y) != 1 || y[0] != sg[0] {
		t.Fatalf("x %v y %v", x, y)
	}
	if n := r.count(`SELECT receivers_omitted FROM service WHERE id::text=$1`, sg[0]); n != 0 {
		t.Fatalf("omitted %d", n)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE kind='correlation_change' AND service_id::text=$1 AND payload->>'change'='members_changed'`, sg[0]); n != 1 {
		t.Fatalf("members_changed events: %d", n)
	}

	// Steady: nothing is written, forced or not, and the Syncers (which run after every discovery) keep the
	// receivers and do not retire or rename the service.
	if res := r.run(); res.Changed() || res.Events != 0 {
		t.Fatalf("second run wrote: %+v", res)
	}
	for _, d := range []string{"g", "x", "y"} {
		sr, err := r.syn.Sync(r.ctx, r.ids[d])
		if err != nil {
			t.Fatal(err)
		}
		if sr.Changed() {
			t.Errorf("Sync(%s) changed the services: %+v", d, sr)
		}
	}
	if n := r.receivers(sg[0]); n != 4 {
		t.Fatalf("the Syncers touched the receivers: %d", n)
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("run after the syncers: %+v", res)
	}
	// The receiving device is rediscovered, and its Syncer sees no service there: the receivers stay.
	es, ed = listen("AP Bot", 1, uk(vdcm.DirIn, grp, ""))
	r.apply("x", es, ed)
	if n := r.receivers(sg[0]); n != 4 || r.run().Changed() {
		t.Fatalf("after rediscovery: %d", n)
	}

	// y stops listening to the group: its two rows go, x's stay.
	es, ed = listen("AP Bot", 1, uk(vdcm.DirIn, r.group(22), ""))
	r.apply("y", es, ed)
	r.run()
	if n := r.receivers(sg[0]); n != 2 || len(r.activeServices("y")) != 0 {
		t.Fatalf("after y moved away: %d receive-only members, y in %v", n, r.activeServices("y"))
	}

	// x now forwards the programme: it is a normal stage of the service from the next run on.
	es, ed = pass("AP Bot", 1, uk(vdcm.DirIn, grp, ""), uk(vdcm.DirOut, r.group(23), "172.16.2.1"))
	r.apply("x", es, ed)
	r.run()
	if n := r.receivers(sg[0]); n != 0 {
		t.Fatalf("a receiver with an output is no receiver: %d", n)
	}
	if sx := r.activeServices("x"); len(sx) != 1 || sx[0] != sg[0] || r.serviceVDCMs(sg[0]) != 2 {
		t.Fatalf("x joined the service as a stage: %v on %d devices", sx, r.serviceVDCMs(sg[0]))
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("settled: %+v", res)
	}
}

// What the services list shows: a receive-only input with a major alarm and an unreachable receiving device
// leave the service no worse than WARNING.
func TestReceiveOnlyDoesNotMakeTheServiceListLookWorse(t *testing.T) {
	r := newRig(t)
	r.device("g", "172.16.1.1")
	r.device("x", "172.16.2.1")
	grp := r.group(24)
	es, ed := pass("AP Bot", 1, nil, uk(vdcm.DirOut, grp, "172.16.1.1"))
	r.apply("g", es, ed)
	es, ed = listen("AP Bot", 1, uk(vdcm.DirIn, grp, ""))
	r.apply("x", es, ed)
	r.run()
	sid := r.activeServices("g")[0]
	up := &service.HealthUpdater{Pool: r.pool, Clock: r.clk}
	health := func() (h string) {
		r.clk.Advance(10 * time.Second)
		if _, err := up.Refresh(r.ctx); err != nil {
			t.Fatal(err)
		}
		_ = r.pool.QueryRow(r.ctx, `SELECT health FROM service WHERE id::text=$1`, sid).Scan(&h)
		return
	}
	if h := health(); h != "OK" {
		t.Fatalf("quiet: %s", h)
	}
	// The receiving device is unreachable: still OK.
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET rest_state='down', svc_metrics_state='down' WHERE id::text=$1`, r.ids["x"]); err != nil {
		t.Fatal(err)
	}
	if h := health(); h != "OK" {
		t.Fatalf("receiver device down: %s", h)
	}
	// A critical loss on its source: WARNING, with or without the roll-up's verdict.
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		SELECT $1::uuid,'vdcm','k'||$2,'TS Loss','critical','loss',e.id,now(),'open' FROM entity e WHERE e.vdcm_id=$1::uuid AND e.native_id='S' AND e.kind='source'`, r.ids["x"], r.tag); err != nil {
		t.Fatal(err)
	}
	if h := health(); h != "WARNING" {
		t.Fatalf("critical loss on a receiver: %s", h)
	}
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm_impact (alarm_id, service_id, impact) SELECT a.id, $2::uuid, 'receiver' FROM alarm a WHERE a.vdcm_id=$1::uuid`, r.ids["x"], sid); err != nil {
		t.Fatal(err)
	}
	if h := health(); h != "WARNING" {
		t.Fatalf("with the roll-up's impact: %s", h)
	}
	// The same alarm on the sender's source is an ALARM (the rule is unchanged for real members).
	if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		SELECT $1::uuid,'vdcm','k2'||$2,'TS Loss','critical','loss',e.id,now(),'open' FROM entity e WHERE e.vdcm_id=$1::uuid AND e.native_id='S' AND e.kind='source'`, r.ids["g"], r.tag); err != nil {
		t.Fatal(err)
	}
	if h := health(); h != "ALARM" {
		t.Fatalf("sender alarm: %s", h)
	}
}

//go:build integration

package path

import (
	"testing"
)

// A service with a receive-only input stored as the correlation engine writes it (role 'receiver'): the path has
// the end stage, the hop table does not (the SLA failover figures read it), the omitted count travels in the
// graph, and the receiver is no "same input" sibling of the service that uses the same source.
func TestReceiveOnlyEndStageThroughTheStore(t *testing.T) {
	e := setupIT(t)
	// A third device that only listens to the multicast group the first one sends.
	vc := e.id(`INSERT INTO vdcm (name, mgmt_host, rest_state, health) VALUES ($1,$2,'up','OK') RETURNING id::text`, "path-c-"+e.tag, "10.251.1."+itoa(1+len(e.tag)))
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM vdcm WHERE id::text=$1`, vc) })
	src := e.id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,'source','c-src','in','UDP','{"metricTS":"233.31.1.11:50000"}') RETURNING id::text`, vc)
	in := e.id(`INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1::uuid,'input_service','c-in','News','{}') RETURNING id::text`, vc)
	e.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,'contains')`, src, in)
	var tsA string
	if err := e.pool.QueryRow(e.ctx, `SELECT id::text FROM entity WHERE vdcm_id::text=$1 AND kind='output_ts'`, e.vdcmA).Scan(&tsA); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO link (from_entity, to_entity, rule, confidence, status, explanation) VALUES ($1::uuid,$2::uuid,'udp',0.95,'auto',$3::jsonb)`,
		tsA, src, `{"evidence":[{"rule":"udp","key":"udp:233.31.1.11:50000","confidence":0.9}],"resolution":"single","candidates":1}`)
	e.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'receiver'),($1::uuid,$3::uuid,'receiver')`, e.service, src, in)
	e.exec(`UPDATE service SET receivers_omitted = 3 WHERE id::text=$1`, e.service)

	var g struct {
		Version          int     `json:"version"`
		Stages           []Stage `json:"stages"`
		ReceiversOmitted int     `json:"receiversOmitted"`
	}
	if code := e.get("", &g); code != 200 {
		t.Fatalf("get: %d", code)
	}
	if len(g.Stages) != 3 || !g.Stages[2].ReceiveOnly || g.Stages[0].ReceiveOnly || g.Stages[1].ReceiveOnly || g.ReceiversOmitted != 3 {
		t.Fatalf("stages %+v omitted %d", g.Stages, g.ReceiversOmitted)
	}
	if h := g.Stages[2].Hops; len(h) != 1 || !h[0].ReceiveOnly || h[0].VDCM.ID != vc || len(h[0].Inputs) != 1 || len(h[0].Outputs) != 0 {
		t.Fatalf("end hop %+v", h)
	}
	if n := e.count(`SELECT count(*) FROM hop WHERE service_id::text=$1 AND path_version=$2`, e.service, g.Version); n != 2 {
		t.Errorf("hop rows = %d, want 2 (the receivers are not recorded)", n)
	}
	if n := e.count(`SELECT count(*) FROM hop WHERE service_id::text=$1 AND vdcm_id::text=$2`, e.service, vc); n != 0 {
		t.Errorf("hop row for the receiving device: %d", n)
	}

	// Same input: a second service that really reads the source of the receiver does not merge with this one (a
	// shared source TS links nothing; only a shared input service does).
	other := e.id(`INSERT INTO service (name, anchor_key, health) VALUES ($1,$2,'OK') RETURNING id::text`, "path-it-other-"+e.tag, "xd:other-"+e.tag)
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM service WHERE id::text=$1`, other) })
	e.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'source')`, other, src)
	for _, id := range []string{e.service, other} {
		gid, list, _, err := e.store.members(e.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if gid != id || len(list) != 1 || list[0].ID != id {
			t.Errorf("members of %s: group %s %+v", id, gid, list)
		}
	}
}

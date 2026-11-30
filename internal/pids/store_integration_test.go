//go:build integration

package pids

import (
	"context"
	"os"
	"reflect"
	"testing"

	"vdcm-monitor/internal/store"
)

// The SQL of PGEntities and PGAlarms against a real schema: entity with its device, the contained services with
// their SID, the member entities of a service, and the open alarms of the entity, of its services and of its TS.
func TestPGStoreEntitiesAndAlarms(t *testing.T) {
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
	id := func(q string, args ...any) string {
		t.Helper()
		var out string
		if err := pool.QueryRow(ctx, q, args...).Scan(&out); err != nil {
			t.Fatalf("%v: %s", err, q)
		}
		return out
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%v: %s", err, q)
		}
	}
	vd := id(`INSERT INTO vdcm (name, mgmt_host, rest_state) VALUES ('xCoder 03', '10.9.9.9', 'up') RETURNING id::text`)
	vdOff := id(`INSERT INTO vdcm (name, mgmt_host, enabled, rest_state) VALUES ('Off', '10.9.9.8', false, 'down') RETURNING id::text`)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id = ANY($1::uuid[])`, []string{vd, vdOff})
	})
	ent := func(v, kind, native, name, attrs string) string {
		return id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,$2,$3,$4,'UDP',$5::jsonb) RETURNING id::text`, v, kind, native, name, attrs)
	}
	src := ent(vd, "source", "src-native", "IN RTP", `{"ONID": 1, "TSID": 7}`)
	srcNoIDs := ent(vd, "source", "src2-native", "IN other", `{}`)
	is1 := ent(vd, "input_service", "is-native-1", "Prog 1", `{"serviceId": 1}`)
	is2 := ent(vd, "input_service", "is-native-2", "Prog 2", `{"sid": 2}`)
	gone := ent(vd, "input_service", "is-gone", "Removed", `{"sid": 9}`)
	off := ent(vdOff, "source", "off-native", "IN off", `{}`)
	exec(`UPDATE entity SET removed_at = now() WHERE id = $1::uuid`, gone)
	for _, c := range []string{is1, is2, gone} {
		exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid, $2::uuid, 'contains')`, src, c)
	}
	exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid, $2::uuid, 'routes')`, src, srcNoIDs)
	svc := id(`INSERT INTO service (name, anchor_key) VALUES ('Prog 1 svc', 'pids-it-1') RETURNING id::text`)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM service WHERE id = $1::uuid`, svc) })
	exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid, $2::uuid, ''), ($1::uuid, $3::uuid, '')`, svc, is1, src)

	pe := PGEntities{Pool: pool}
	e, err := pe.Entity(ctx, src)
	if err != nil || e.VDCMID != vd || e.VDCMName != "xCoder 03" || e.Kind != "source" || e.NativeID != "src-native" || e.Label != "IN RTP" ||
		e.Protocol != "UDP" || e.ONID == nil || *e.ONID != 1 || e.TSID == nil || *e.TSID != 7 || !e.DeviceEnabled || e.RESTState != "up" {
		t.Fatalf("%+v %v", e, err)
	}
	if e, _ := pe.Entity(ctx, srcNoIDs); e.ONID != nil || e.TSID != nil {
		t.Errorf("no ON ID or TS ID in the attributes: %+v", e)
	}
	if e, err := pe.Entity(ctx, off); err != nil || e.DeviceEnabled || e.RESTState != "down" {
		t.Errorf("a disabled device is reported as such: %+v %v", e, err)
	}
	if _, err := pe.Entity(ctx, gone); err != ErrNoEntity {
		t.Errorf("a removed entity is gone: %v", err)
	}
	if _, err := pe.Entity(ctx, "00000000-0000-0000-0000-000000000000"); err != ErrNoEntity {
		t.Errorf("unknown: %v", err)
	}

	rel, err := pe.Related(ctx, src, svc)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, c := range rel.Children {
		if c.SID == nil {
			t.Fatalf("a child without SID: %+v", c)
		}
		got[c.EntityID] = *c.SID
	}
	if !reflect.DeepEqual(got, map[string]int{is1: 1, is2: 2}) {
		t.Errorf("children (removed ones left out, sid read from serviceId or sid): %v", got)
	}
	if !rel.Members[is1] || !rel.Members[src] || rel.Members[is2] || len(rel.Members) != 2 {
		t.Errorf("members of the service: %v", rel.Members)
	}
	if rel, err := pe.Related(ctx, src, ""); err != nil || rel.Members != nil || len(rel.Children) != 2 {
		t.Errorf("without a service id: %+v %v", rel, err)
	}
	if rel, err := pe.Related(ctx, src, "not-a-uuid"); err != nil || rel.Members != nil {
		t.Errorf("a service id that is not a UUID is ignored here (the handler refuses it): %+v %v", rel, err)
	}

	alarm := func(v, entity, name, sev, state, subject, detail string) string {
		return id(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, entity_id, subject, detail, opened_at, state)
			VALUES ($1::uuid, 'vdcm', $2, $3, $4, NULLIF($5,'')::uuid, $6, $7::jsonb, now(), $8) RETURNING id::text`,
			v, name+entity+state+subject, name, sev, entity, subject, detail, state)
	}
	onSrc := alarm(vd, src, "CC Error", "major", "open", "TS 1", `{"measureDetail": {"PID": ["481", "0x1E2"]}}`)
	onSvc := alarm(vd, is1, "PID Error", "minor", "flapping", "Service 1, PID 480", `{}`)
	noPID := alarm(vd, src, "UDP Stream Loss", "critical", "open", "TS 1", `{}`)
	_ = alarm(vd, src, "CC Error", "major", "cleared", "TS 1", `{"measureDetail": {"PID": ["202"]}}`)
	_ = alarm(vd, src, "CC Error", "major", "soaking", "TS 1", `{"measureDetail": {"PID": ["203"]}}`)
	_ = alarm(vd, is2, "PID Error", "minor", "open", "Service 2", `{"measureDetail": {"PID": ["300"]}}`) // another service of the same TS: joined too
	_ = alarm(vd, srcNoIDs, "CC Error", "major", "open", "other", `{"measureDetail": {"PID": ["999"]}}`)
	_ = alarm(vd, "", "Disk", "major", "open", "node", `{}`)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM alarm WHERE vdcm_id = $1::uuid`, vd) })

	pa := PGAlarms{Pool: pool}
	alarms, err := pa.OpenAlarms(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string][]string{}
	order := []string{}
	for _, a := range alarms {
		names[a.ID] = a.PIDs
		order = append(order, a.ID)
		if a.PIDs == nil || a.Since.IsZero() || a.Severity == "" || a.State == "" || a.EntityID == "" {
			t.Errorf("incomplete alarm: %+v", a)
		}
	}
	if len(alarms) != 4 {
		t.Fatalf("open, flapping and clearing alarms of the entity and its services, nothing cleared or soaking, nothing of another TS: %+v", alarms)
	}
	if !reflect.DeepEqual(names[onSrc], []string{"481", "0x1E2"}) {
		t.Errorf("PIDs from the measure detail: %v", names[onSrc])
	}
	if !reflect.DeepEqual(names[onSvc], []string{"480"}) {
		t.Errorf("PIDs from the subject text: %v", names[onSvc])
	}
	if len(names[noPID]) != 0 {
		t.Errorf("an alarm that names no PID: %v", names[noPID])
	}
	if order[0] != noPID {
		t.Errorf("worst first: %v", order)
	}
	// Viewed from the service: its own alarms and those of the TS it belongs to (not those of a sibling service).
	up, err := pa.OpenAlarms(ctx, is1)
	if err != nil || len(up) != 3 {
		t.Errorf("from the input service: %d %v", len(up), err)
	}
	if none, err := pa.OpenAlarms(ctx, off); err != nil || len(none) != 0 {
		t.Errorf("%v %v", none, err)
	}
}

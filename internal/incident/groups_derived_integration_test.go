//go:build integration

package incident

import (
	"context"
	"testing"
	"time"

	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/service"
)

// The derived impact of the backup relation (docs/PROPOSAL_BACKUP_SERVICE.md section 5) generalised to every relation
// kind: while the backup service's programme is on air the main service is on air with its chain, so an alarm in the
// chain hits the main too, with the hold-down of 30 s.
//
//	va: j_out (the backup service's output)  ==link==>  vb: leg_src (the leg's source on the xCoder)
//
// Service "main" holds the owner of the group, the main leg and, as a leg, leg_src; service "bk" holds j_out and holds
// leg_src as a receive-only input.
type kindRig struct {
	*gRig
	level   redgroup.Level
	role    string
	gid     string
	carries bool
}

var relationKinds = []struct {
	name     string
	level    redgroup.Level // "" is the ts_backup edge
	role     string
	wantKind string
	always   bool // a merged leg is always on air
}{
	{"ts_backup", redgroup.LevelInputTS, "backup", service.RelKindTSBackup, false},
	{"svc_alternate", redgroup.LevelSvcAlternate, "alternate", service.RelKindSvcAlternate, false},
	{"svc_backup", redgroup.LevelSvcAlternate, "backup", service.RelKindSvcBackup, false},
	{"out_alternate", redgroup.LevelOutAlternate, "alternate", service.RelKindOutAlternate, false},
	{"merged leg", redgroup.LevelSvcAlternate, "merged", service.RelKindSvcAlternate, true},
}

func newKindRig(t *testing.T, level redgroup.Level, role string) *kindRig {
	t.Helper()
	k := &kindRig{gRig: newGRig(t), level: level, role: role}
	g := k.gRig
	ownerKind, mainKind := "processing_service", "input_service"
	switch level {
	case redgroup.LevelInputTS:
		ownerKind = "source"
	case redgroup.LevelOutAlternate:
		ownerKind, mainKind = "output_service", "processing_service"
	}
	g.entity("j_out", g.va, "output_service")
	g.entity("leg_src", g.vb, "source")
	g.entity("own", g.vb, ownerKind)
	if level != redgroup.LevelInputTS {
		g.entity("main_leg", g.vb, mainKind)
	}
	g.entity("x_out", g.vb, "output_service")
	g.exec(`INSERT INTO link (from_entity, to_entity, rule, confidence, status) VALUES ($1::uuid,$2::uuid,'test',1,'auto')`, g.ent["j_out"], g.ent["leg_src"])
	members := map[string]string{"own": "", "leg_src": "leg", "x_out": ""}
	if level != redgroup.LevelInputTS {
		members["main_leg"] = "input"
	}
	g.service("main", members)
	g.service("bk", map[string]string{"j_out": "", "leg_src": "receiver"})
	mainLeg := "main_leg"
	if level == redgroup.LevelInputTS {
		mainLeg = "own"
		g.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs) VALUES ($1::uuid,$2::uuid,'ts_backup',false,'{"index":1}')`, g.ent["own"], g.ent["leg_src"])
	}
	var parent *int
	if role == "backup" {
		parent = bp(0)
	}
	k.gid = g.group("own", level, "Floating", legSpec{mainLeg, "main", 0, nil, bt(true)}, legSpec{"leg_src", role, 1, parent, bt(false)})
	k.set(false)
	return k
}

// set moves the device to the leg (or back): the leg's flag, the ts_backup edge and the stored paths agree.
func (k *kindRig) set(on bool) {
	k.t.Helper()
	k.carries = on
	mainLeg := "main_leg"
	if k.level == redgroup.LevelInputTS {
		mainLeg = "own"
	}
	k.flags(k.gid, bt(!on), bt(on))
	k.exec(`UPDATE entity_edge SET active=$1 WHERE kind='ts_backup' AND to_entity::text=$2`, on, k.ent["leg_src"])
	k.storePaths(on || k.role == "merged", mainLeg)
}

func (k *kindRig) storePaths(carries bool, mainLeg string) {
	k.t.Helper()
	node := func(key, vdcm string, active bool) path.Node {
		return path.Node{Entity: path.EntityRef{EntityID: k.ent[key], VDCMID: vdcm}, Active: active}
	}
	k.storeGraph("main", path.Graph{Stages: []path.Stage{{Index: 1, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: k.vb}, Active: true,
		Inputs: []path.Node{node(mainLeg, k.vb, !carries), node("leg_src", k.vb, carries)}, Outputs: []path.Node{node("x_out", k.vb, true)}}}}}})
	k.storeGraph("bk", path.Graph{
		Stages: []path.Stage{
			{Index: 1, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: k.va}, Active: true, Outputs: []path.Node{node("j_out", k.va, true)}}}},
			{Index: 2, Hops: []path.Hop{{VDCM: path.VDCMRef{ID: k.vb}, Active: true, Inputs: []path.Node{node("leg_src", k.vb, true)}}}},
		},
		Edges: []path.Edge{{FromEntity: k.ent["j_out"], ToEntity: k.ent["leg_src"]}},
	})
}

func (k *kindRig) relation() service.BackupRelation {
	k.t.Helper()
	rels, err := service.LoadBackupRelations(k.ctx, k.pool, k.svc["main"])
	if err != nil {
		k.t.Fatal(err)
	}
	for _, r := range rels {
		if r.MainID == k.svc["main"] && r.BackupID == k.svc["bk"] {
			return r
		}
	}
	k.t.Fatalf("no relation between main and bk: %+v", rels)
	return service.BackupRelation{}
}

func (k *kindRig) bound(alarmID string) int {
	return k.count(`SELECT count(*) FROM alarm_event WHERE alarm_id::text=$1 AND kind='bound'`, alarmID)
}

// For every relation kind: standby touches only the backup service; on air the chain's alarm hits the main (service
// impact, the incident, health ALARM, the state interval's cause, one 'bound' event); a flap inside the hold-down
// churns nothing; standby for good undoes it after the hold.
func TestDerivedImpactAllRelationKinds(t *testing.T) {
	for _, kc := range relationKinds {
		t.Run(kc.name, func(t *testing.T) {
			k := newKindRig(t, kc.level, kc.role)
			rel := k.relation()
			if rel.Kind != kc.wantKind || rel.GroupID != k.gid {
				t.Fatalf("relation kind %q group %q, want %q %q", rel.Kind, rel.GroupID, kc.wantKind, k.gid)
			}
			k.at(10)
			a := k.raiseOn("j_out", "Output Loss")
			dev := k.raiseDeviceAlarm(k.va)
			k.cycle()
			inc := k.alarmOf(k.va, "Output Loss").Incident
			if inc == "" {
				t.Fatal("no incident")
			}
			if k.impactOf(a, "bk") != "service" {
				t.Fatalf("the backup service is hit: %q", k.impactOf(a, "bk"))
			}
			if kc.always {
				// A merged leg is always on air: the chain hits the main from the start.
				if k.impactOf(a, "main") != "service" || k.impactOf(dev, "main") != "service" || k.health("main") != "ALARM" {
					t.Fatalf("merged: main=%q device=%q %s", k.impactOf(a, "main"), k.impactOf(dev, "main"), k.health("main"))
				}
				return
			}
			if k.impactOf(a, "main") != "" || k.impactOf(dev, "main") != "" || k.health("main") != "OK" {
				t.Fatalf("standby: main=%q device=%q health %s", k.impactOf(a, "main"), k.impactOf(dev, "main"), k.health("main"))
			}

			// On air.
			k.advance(20 * time.Second)
			k.set(true)
			if r := k.relation(); !r.Active {
				t.Fatalf("the relation is active: %+v", r)
			}
			st := k.cycle()
			if st.Escalated != 1 || st.Opened != 0 {
				t.Fatalf("one escalation for the same incident: %+v", st)
			}
			if k.impactOf(a, "main") != "service" || k.impactOf(dev, "main") != "service" {
				t.Fatalf("on air: main=%q device=%q", k.impactOf(a, "main"), k.impactOf(dev, "main"))
			}
			if got := k.incidentServices(a); got["main"] != "service" || got["bk"] != "service" {
				t.Fatalf("incident services %v", got)
			}
			if k.health("main") != "ALARM" {
				t.Fatalf("health %s", k.health("main"))
			}
			if k.bound(a) != 1 || k.bound(dev) != 1 {
				t.Fatalf("one bound event per alarm: %d %d", k.bound(a), k.bound(dev))
			}
			if n := k.count(`SELECT count(*) FROM state_interval WHERE subject_type='service' AND subject_id::text=$1 AND state='ALARM' AND cause_alarm_id IS NOT NULL`, k.svc["main"]); n != 1 {
				t.Fatalf("the main's ALARM interval names a cause: %d", n)
			}
			if st := k.cycle(); st.Changed() {
				t.Fatalf("steady: %+v", st)
			}

			// A flap inside the hold-down: no churn, no new event.
			k.advance(10 * time.Second)
			k.set(false)
			if st := k.cycle(); st.Changed() || k.impactOf(a, "main") != "service" || k.health("main") != "ALARM" {
				t.Fatalf("held: %+v %q %s", st, k.impactOf(a, "main"), k.health("main"))
			}
			k.advance(10 * time.Second)
			k.set(true)
			if st := k.cycle(); st.Changed() || k.bound(a) != 1 {
				t.Fatalf("flap: %+v bound %d", st, k.bound(a))
			}

			// Standby for good: undone after the hold.
			k.advance(5 * time.Second)
			k.set(false)
			k.advance(backupHold / 2)
			k.cycle()
			if k.impactOf(a, "main") != "service" {
				t.Fatal("still held halfway")
			}
			k.advance(backupHold)
			k.cycle()
			if k.impactOf(a, "main") != "" || k.impactOf(dev, "main") != "" || k.impactOf(a, "bk") != "service" {
				t.Fatalf("after the hold: main=%q device=%q bk=%q", k.impactOf(a, "main"), k.impactOf(dev, "main"), k.impactOf(a, "bk"))
			}
			if got := k.incidentServices(a); got["main"] != "" || got["bk"] != "service" {
				t.Fatalf("incident services after standby %v", got)
			}
			if k.health("main") != "OK" {
				t.Fatalf("health after standby: %s", k.health("main"))
			}
		})
	}
}

// The relation ends: a retired backup service or a removed leg undoes the derived impact at once, without the hold.
func TestDerivedImpactEndsWithTheRelation(t *testing.T) {
	for name, end := range map[string]func(k *kindRig){
		"retired": func(k *kindRig) { k.exec(`UPDATE service SET retired_at=now() WHERE id::text=$1`, k.svc["bk"]) },
		"leg removed": func(k *kindRig) {
			k.exec(`DELETE FROM redundancy_leg WHERE group_id=$1 AND pos=1`, k.gid)
		},
	} {
		t.Run(name, func(t *testing.T) {
			k := newKindRig(t, redgroup.LevelOutAlternate, "alternate")
			k.set(true)
			k.at(10)
			a := k.raiseOn("j_out", "Output Loss")
			k.cycle()
			if k.impactOf(a, "main") != "service" {
				t.Fatal("on air")
			}
			end(k)
			k.advance(time.Second)
			k.cycle()
			if k.impactOf(a, "main") != "" || k.health("main") != "OK" {
				t.Fatalf("main=%q %s", k.impactOf(a, "main"), k.health("main"))
			}
		})
	}
}

// The relation kinds the legacy model derives from are ts_backup only: in the legacy model an alternate relation, if the
// groups tables hold one, derives nothing.
func TestLegacyModelDerivesTSBackupOnly(t *testing.T) {
	k := newKindRig(t, redgroup.LevelSvcAlternate, "alternate")
	k.eng.Model = func(context.Context) string { return "legacy" }
	k.set(true)
	k.at(10)
	a := k.raiseOn("j_out", "Output Loss")
	k.cycle()
	if r := k.relation(); r.Kind != service.RelKindSvcAlternate || !r.Active {
		t.Fatalf("the relation exists: %+v", r)
	}
	if k.impactOf(a, "main") != "" || k.health("main") != "OK" {
		t.Fatalf("legacy derives ts_backup only: main=%q %s", k.impactOf(a, "main"), k.health("main"))
	}
}

func (k *kindRig) raiseDeviceAlarm(vdcmID string) string {
	k.t.Helper()
	var id string
	if err := k.pool.QueryRow(k.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'monitor','vdcm_unreachable','vdcm_unreachable','major','equipment',NULL,$2,'open') RETURNING id::text`, vdcmID, k.clk.Now().Add(-5*time.Second)).Scan(&id); err != nil {
		k.t.Fatal(err)
	}
	return id
}

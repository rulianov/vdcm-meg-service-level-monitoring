//go:build integration

package service

import (
	"testing"
	"time"
)

// Health and history read what the incident engine writes (alarm_impact): the impact of an alarm on a member (service,
// redundancy, none) and the derived rows of the active backup chain, for every relation kind. servicesSQL is unchanged
// by the redundancy rebuild; this pins how it treats the new impact none and the relation kinds of the groups model.
func TestHealthAndHistoryForAllRelationKinds(t *testing.T) {
	for _, kc := range []struct {
		name, level, role, kind string
		edge                    bool // the legacy ts_backup branch of the relation SQL
	}{
		{"ts_backup", "input_ts", "backup", RelKindTSBackup, true},
		{"svc_alternate", "svc_alternate", "alternate", RelKindSvcAlternate, false},
		{"svc_backup", "svc_alternate", "backup", RelKindSvcBackup, false},
		{"out_alternate", "out_alternate", "alternate", RelKindOutAlternate, false},
		{"merged leg", "svc_alternate", "merged", RelKindSvcAlternate, false},
	} {
		t.Run(kc.name, func(t *testing.T) {
			rg := newRig(t)
			if _, err := rg.pool.Exec(rg.ctx, `UPDATE vdcm SET rest_state='up' WHERE id::text=$1`, rg.id); err != nil {
				t.Fatal(err)
			}
			r := &relRig{t: rg, ents: map[string]string{}, svcs: map[string]string{}}
			ownerKind := "processing_service"
			switch kc.level {
			case "input_ts":
				ownerKind = "source"
			case "out_alternate":
				ownerKind = "output_service"
			}
			r.entity("own", ownerKind)
			r.entity("mainLeg", "input_service")
			r.entity("leg", "source")
			r.entity("chain", "output_service")
			r.service("X")
			r.service("Y")
			r.members("X", map[string]string{"own": "source", "mainLeg": "input", "leg": "leg"})
			r.members("Y", map[string]string{"chain": "", "leg": "receiver"})
			mainLeg := "mainLeg"
			if kc.edge {
				r.edge("own", "leg", "ts_backup", `{"index":1}`, true)
				mainLeg = "own"
			}
			r.group("own", kc.level, [4]any{mainLeg, "main", 0, false}, [4]any{"leg", kc.role, 1, true})

			rels, err := LoadBackupRelations(rg.ctx, rg.pool, r.svcs["X"])
			if err != nil {
				t.Fatal(err)
			}
			var found bool
			for _, x := range rels {
				if x.MainID == r.svcs["X"] && x.BackupID == r.svcs["Y"] {
					found = true
					if x.Kind != kc.kind || x.LegRole != kc.role || !x.Active {
						t.Fatalf("relation %+v, want kind %s role %s active", x, kc.kind, kc.role)
					}
				}
			}
			if !found {
				t.Fatalf("no relation X>Y: %+v", rels)
			}

			up := &HealthUpdater{Pool: rg.pool, Clock: rg.clk}
			health := func(name string) (h string) {
				t.Helper()
				rg.clk.Advance(10 * time.Second)
				if _, err := up.Refresh(rg.ctx); err != nil {
					t.Fatal(err)
				}
				if err := rg.pool.QueryRow(rg.ctx, `SELECT health FROM service WHERE id::text=$1`, r.svcs[name]).Scan(&h); err != nil {
					t.Fatal(err)
				}
				return
			}
			alarm := func(entity, name string) (id string) {
				t.Helper()
				if err := rg.pool.QueryRow(rg.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
					VALUES ($1::uuid,'vdcm',$2,$2,'critical','loss',$3::uuid,now(),'open') RETURNING id::text`, rg.id, name, r.ents[entity]).Scan(&id); err != nil {
					t.Fatal(err)
				}
				return
			}
			setImpact := func(alarmID, svc, impact string) {
				t.Helper()
				if impact == "" {
					r.exec(`DELETE FROM alarm_impact WHERE alarm_id::text=$1 AND service_id::text=$2`, alarmID, r.svcs[svc])
					return
				}
				r.exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,$3)
					ON CONFLICT (alarm_id, service_id) DO UPDATE SET impact=EXCLUDED.impact`, alarmID, r.svcs[svc], impact)
			}
			derived := func(alarmID string) map[string]bool {
				t.Helper()
				rows, err := rg.pool.Query(rg.ctx, `SELECT service_id FROM (`+DerivedImpactSQL+`) d WHERE alarm_id = $1`, alarmID)
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				out := map[string]bool{}
				for rows.Next() {
					var s string
					if err := rows.Scan(&s); err != nil {
						t.Fatal(err)
					}
					out[s] = true
				}
				return out
			}

			// An alarm on the leg endpoint, a member of X: none warns nothing, redundancy warns, service alarms; with no
			// row yet it counts in full (the engine has not looked).
			if h := health("X"); h != "OK" {
				t.Fatalf("quiet: %s", h)
			}
			onLeg := alarm("leg", "TS Loss")
			for _, c := range []struct{ impact, want string }{{"none", "OK"}, {"redundancy", "WARNING"}, {"service", "ALARM"}, {"", "ALARM"}} {
				setImpact(onLeg, "X", c.impact)
				if h := health("X"); h != c.want {
					t.Fatalf("a member's alarm with impact %q: %s, want %s", c.impact, h, c.want)
				}
			}
			r.exec(`UPDATE alarm SET state='cleared' WHERE id::text=$1`, onLeg)
			if h := health("X"); h != "OK" {
				t.Fatalf("cleared: %s", h)
			}

			// An alarm in the backup service's chain (not a member of X): only an impact 'service' derives it; none and
			// redundancy do not, and a row of none is never read as a derived one.
			chain := alarm("chain", "Output Loss")
			for _, c := range []struct {
				impact string
				want   string
				listed bool
			}{{"", "OK", false}, {"none", "OK", false}, {"redundancy", "OK", false}, {"service", "ALARM", true}} {
				setImpact(chain, "X", c.impact)
				if h := health("X"); h != c.want {
					t.Fatalf("a derived row %q: %s, want %s", c.impact, h, c.want)
				}
				if got := derived(chain)[r.svcs["X"]]; got != c.listed {
					t.Fatalf("DerivedImpactSQL for impact %q: %v", c.impact, got)
				}
			}
			// The history names the derived alarm as the cause of the change to ALARM.
			var cause string
			if err := rg.pool.QueryRow(rg.ctx, `SELECT coalesce(cause_alarm_id::text,'') FROM state_interval
				WHERE subject_type='service' AND subject_id::text=$1 AND state='ALARM' ORDER BY from_at DESC LIMIT 1`, r.svcs["X"]).Scan(&cause); err != nil {
				t.Fatal(err)
			}
			if cause != chain {
				t.Fatalf("cause alarm %q, want %q", cause, chain)
			}
			// It stops when the engine takes the row away (standby again).
			setImpact(chain, "X", "")
			if h := health("X"); h != "OK" {
				t.Fatalf("after the row is gone: %s", h)
			}
			r.exec(`DELETE FROM service WHERE id::text = ANY($1)`, mapValues(r.svcs))
		})
	}
}

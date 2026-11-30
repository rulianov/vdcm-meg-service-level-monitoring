//go:build integration

package rebuild

import (
	"testing"
)

// A one-programme override that names its service survives the Admin rebuild (the overrides are kept): the Syncer and the engine that
// the rebuild runs give the service that holds the override's entities the operator's name again, whether or not the services are regrouped, and
// the dry run does not plan a rename.
func TestRebuildKeepsTheNameOfAProgrammeOverride(t *testing.T) {
	for _, regroup := range []bool{false, true} {
		name := "regular round"
		if regroup {
			name = "regroup"
		}
		t.Run(name, func(t *testing.T) {
			a := newInstall(t, "groups", "lab", false, []string{"dev-03", "dev-01", "dev-02"})
			a.settle()
			a.settle()
			// Two entities of one device that one live service holds: its first output service and its first input service.
			var svcID, e1, e2 string
			err := a.pool.QueryRow(a.ctx, `
				SELECT s.id::text, x1.id::text, x2.id::text
				FROM service s
				JOIN service_member m1 ON m1.service_id = s.id AND m1.role = 'output'
				JOIN entity x1 ON x1.id = m1.entity_id AND x1.removed_at IS NULL
				JOIN service_member m2 ON m2.service_id = s.id AND m2.role = 'input'
				JOIN entity x2 ON x2.id = m2.entity_id AND x2.removed_at IS NULL AND x2.vdcm_id = x1.vdcm_id
				WHERE s.retired_at IS NULL
				ORDER BY s.name, s.id, x1.id, x2.id LIMIT 1`).Scan(&svcID, &e1, &e2)
			if err != nil {
				t.Fatalf("no service with an output and an input service of one device: %v", err)
			}
			const operatorName = "Operator named programme"
			a.exec(`INSERT INTO correlation_override (type, entity_ids, created_by, service_name) VALUES ('one_programme', ARRAY[$1::uuid, $2::uuid], 'tester', $3)`, e1, e2, operatorName)
			a.settle()
			a.settle()
			holder := func() string {
				var n string
				if err := a.pool.QueryRow(a.ctx, `SELECT s.name FROM service s JOIN service_member m ON m.service_id = s.id AND m.entity_id = $1::uuid
					WHERE s.retired_at IS NULL`, e1).Scan(&n); err != nil {
					t.Fatalf("the service that holds the entity: %v", err)
				}
				return n
			}
			if got := holder(); got != operatorName {
				t.Fatalf("named by the override before the rebuild: %q", got)
			}
			// The dry run plans no rename of it.
			p, err := a.svc.Plan(a.ctx, Options{Regroup: regroup})
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range p.Services.Changed {
				if c.NewName != "" {
					t.Errorf("the plan renames %q to %q", c.Name, c.NewName)
				}
			}
			a.rebuild(Options{Regroup: regroup})
			if got := holder(); got != operatorName {
				t.Fatalf("after the rebuild: %q", got)
			}
			if n := a.count(`SELECT count(*) FROM correlation_override WHERE service_name = $1`, operatorName); n != 1 {
				t.Errorf("the override is kept: %d", n)
			}
			// A second rebuild changes nothing.
			a.settle()
			a.settle()
			a.rebuild(Options{Regroup: regroup})
			if got := holder(); got != operatorName {
				t.Fatalf("after a second rebuild: %q", got)
			}
			// Clearing the name gives the automatic name back at the next run.
			a.exec(`UPDATE correlation_override SET service_name = NULL WHERE service_name = $1`, operatorName)
			a.settle()
			a.settle()
			if got := holder(); got == operatorName || got == "" {
				t.Fatalf("after clearing: %q", got)
			}
		})
	}
}

//go:build integration

package correlation_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/corpusdb"
)

// The before/after proof of migration 00031 (data-only clean-up of HA membership), through the database like the name
// twin's proof: the lab-shaped corpora (the Pylon DGW and Encoders pairs of pylon_backup_source and whole_lab, the
// OCI pair of pair_name_twin_tsx) are loaded into a scratch database migrated only to version 30, settled and their
// paths stored; then migration 00031 runs, and the stored services, their paths and the content hash of every stored
// path must be the same, and a new path computation must write no version at all. Every corpus is run twice: with
// its HA groups, and with the groups taken away but the roles kept (main/backup declared, no group: the implicit pair of
// the lab's MUX 01 / MUX 02). A removed device that still holds a place in a group is added to the grouped runs: the
// migration cleans it, and the output does not move.

func TestHAMembershipMigrationChangesNoLabShapedOutput(t *testing.T) {
	base := os.Getenv("VDCM_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	for _, corpus := range []string{"pylon_backup_source", "whole_lab", "pair_name_twin_tsx"} {
		for _, variant := range []string{"grouped", "implicit"} {
			t.Run(corpus+"/"+variant, func(t *testing.T) {
				dsn, drop, err := corpusdb.ScratchAt(ctx, base, "ha_mig", 30)
				if err != nil {
					t.Skipf("no scratch database: %v", err)
				}
				t.Cleanup(drop)
				pool, err := store.Open(ctx, dsn)
				if err != nil {
					t.Fatal(err)
				}
				defer pool.Close()
				// The Syncer and the engine of this release read correlation_override.service_name (migration 00037, additive and nullable,
				// created with IF NOT EXISTS). A database at version 30 has no such column, so it is added here, the one thing the code
				// needs that a later migration made; the proof is about 00031, which does not touch it.
				if _, err := pool.Exec(ctx, `ALTER TABLE correlation_override ADD COLUMN IF NOT EXISTS service_name text`); err != nil {
					t.Fatal(err)
				}
				c, err := corpusdb.Read(filepath.Join("testdata", "corpus", corpus+".json"))
				if err != nil {
					t.Fatal(err)
				}
				l, err := corpusdb.Load(ctx, pool, c)
				if err != nil {
					t.Fatal(err)
				}
				switch variant {
				case "implicit":
					if _, err := pool.Exec(ctx, `UPDATE vdcm SET ha_group_id = NULL`); err != nil {
						t.Fatal(err)
					}
				case "grouped":
					if _, err := pool.Exec(ctx, `INSERT INTO vdcm (name, mgmt_host, ha_group_id, ha_role, removed_at, enabled)
						SELECT 'removed holder', '10.253.99.1', ha_group_id, 'main', now(), false FROM vdcm WHERE ha_group_id IS NOT NULL LIMIT 1`); err != nil {
						t.Fatal(err)
					}
				}
				var declared, grouped int
				_ = pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE ha_group_id IS NULL AND ha_role <> 'standalone' AND removed_at IS NULL),
					count(*) FILTER (WHERE ha_group_id IS NOT NULL AND removed_at IS NULL) FROM vdcm`).Scan(&declared, &grouped)
				if (variant == "implicit" && (declared == 0 || grouped != 0)) || (variant == "grouped" && grouped == 0) {
					t.Fatalf("the fixture has %d declared and %d grouped devices", declared, grouped)
				}
				if err := corpusdb.Settle(ctx, pool, l); err != nil {
					t.Fatal(err)
				}
				ps := &path.Store{Pool: pool, Clock: clock.Real{}}
				if _, err := ps.Refresh(ctx, nil); err != nil {
					t.Fatal(err)
				}
				before := storedOutput(ctx, t, pool)
				if len(before) < 3 {
					t.Fatalf("only %d stored facts", len(before))
				}

				if err := store.Migrate(ctx, dsn); err != nil { // applies 00031
					t.Fatal(err)
				}
				var stale int
				_ = pool.QueryRow(ctx, `SELECT count(*) FROM vdcm WHERE removed_at IS NOT NULL AND ha_group_id IS NOT NULL`).Scan(&stale)
				if stale != 0 {
					t.Errorf("%d removed devices still hold a group", stale)
				}
				if variant == "implicit" {
					var still int
					_ = pool.QueryRow(ctx, `SELECT count(*) FROM vdcm WHERE ha_group_id IS NULL AND ha_role <> 'standalone' AND removed_at IS NULL`).Scan(&still)
					if still != declared {
						t.Errorf("the implicit pairs changed: %d declared devices before, %d after", declared, still)
					}
				}
				if err := corpusdb.Settle(ctx, pool, l); err != nil {
					t.Fatal(err)
				}
				res, err := ps.Refresh(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				if res.Created != 0 {
					t.Errorf("the migration made %d new path versions", res.Created)
				}
				after := storedOutput(ctx, t, pool)
				var diff []string
				for k, v := range before {
					if after[k] != v {
						diff = append(diff, fmt.Sprintf("different: %s\n   before: %s\n   after:  %s", k, v, after[k]))
					}
				}
				for k, v := range after {
					if _, ok := before[k]; !ok {
						diff = append(diff, fmt.Sprintf("only after: %s\n   %s", k, v))
					}
				}
				sort.Strings(diff)
				if len(diff) > 0 {
					t.Fatalf("%d differences:\n%s", len(diff), strings.Join(diff, "\n"))
				}
				t.Logf("%d stored services, paths and path hashes, identical", len(after))
			})
		}
	}
}

// storedOutput reads what a monitor has stored for the services: the member set and name of each live service, its
// path as the API gives it (stages, legs, the group and its mode), and the content hash and version count of its
// stored paths. Service ids differ between databases and runs, so a service is named by its member set.
func storedOutput(ctx context.Context, t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	out := map[string]string{}
	rows, err := pool.Query(ctx, `SELECT s.id::text, s.name,
		coalesce((SELECT string_agg(m.entity_id::text || ':' || m.role, ',' ORDER BY m.entity_id) FROM service_member m WHERE m.service_id=s.id),''),
		coalesce((SELECT string_agg(p.version::text || '=' || p.content_hash, ',' ORDER BY p.version) FROM service_path p WHERE p.service_id=s.id),'')
		FROM service s WHERE s.retired_at IS NULL ORDER BY s.anchor_key, s.id`)
	if err != nil {
		t.Fatal(err)
	}
	type svc struct{ id, key string }
	var live []svc
	for rows.Next() {
		var id, name, members, hashes string
		if err := rows.Scan(&id, &name, &members, &hashes); err != nil {
			t.Fatal(err)
		}
		live = append(live, svc{id, members})
		out["service "+members] = name
		out["path hashes "+members] = hashes
	}
	rows.Close()
	ps := &path.Store{Pool: pool, Clock: clock.Real{}}
	for _, s := range live {
		st, err := ps.Get(ctx, s.id, path.Selector{})
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, stage := range st.Graph.Stages {
			grp := ""
			if stage.HAGroup != nil {
				grp = stage.HAGroup.Name + "/" + stage.HAGroup.Type + "/" + stage.HAGroup.Mode
			}
			fmt.Fprintf(&b, "stage %d %s %s receiveOnly=%v:", stage.Index, stage.Redundancy, grp, stage.ReceiveOnly)
			for _, h := range stage.Hops {
				fmt.Fprintf(&b, " [%s %s active=%v in=%d out=%d]", h.VDCM.ID, h.Leg, h.Active, len(h.Inputs), len(h.Outputs))
			}
			b.WriteString("\n")
		}
		out["path "+s.key] = b.String()
	}
	return out
}

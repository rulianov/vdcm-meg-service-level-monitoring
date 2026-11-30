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

	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/corpusdb"
)

// The before/after proof through the database: every corpus is loaded into two scratch databases (the groups typed as a
// database types them: two devices make a pair), settled once with the pair name join off and once with it on, and the
// stored services (anchor, name, members with their roles, retired rows, forwarded_to) and the stored paths (stages,
// redundancy, hops, legs, the group and its mode) are compared. Only the corpus made for the rule may differ.

func settleWith(ctx context.Context, t *testing.T, corpus string, nameOff bool) map[string]string {
	t.Helper()
	base := os.Getenv("VDCM_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	dsn, drop, err := corpusdb.Scratch(ctx, base, "nj_corpus")
	if err != nil {
		t.Skipf("no scratch database: %v", err)
	}
	t.Cleanup(drop)
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	c, err := corpusdb.Read(filepath.Join("testdata", "corpus", corpus+".json"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := corpusdb.Load(ctx, pool, c)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.Real{}
	syn := &service.Syncer{Pool: pool, Clock: clk}
	var ids []string
	for _, v := range l.VDCM {
		ids = append(ids, v)
	}
	sort.Strings(ids)
	sync := func() {
		for _, v := range ids {
			if _, err := syn.Sync(ctx, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	sync()
	eng := &correlation.Engine{Pool: pool, Clock: clk, NameJoinOff: func(context.Context) bool { return nameOff }}
	if _, err := eng.RunOnce(ctx, true); err != nil {
		t.Fatal(err)
	}
	sync()

	out := map[string]string{}
	rows, err := pool.Query(ctx, `SELECT s.id::text, s.anchor_key, s.name, s.retired_at IS NOT NULL, coalesce(s.forwarded_to::text,''),
		coalesce((SELECT string_agg(m.entity_id::text || ':' || m.role, ',' ORDER BY m.entity_id) FROM service_member m WHERE m.service_id=s.id),'')
		FROM service s ORDER BY s.anchor_key, s.id`)
	if err != nil {
		t.Fatal(err)
	}
	// Service ids, anchors and the choice of the keeper among rows created in the same instant are random between two
	// databases, so a live service is named by its member set; retired rows are only counted.
	var live []string
	liveKey := map[string]string{}
	retired := 0
	for rows.Next() {
		var id, anchor, name, fwd, members string
		var ret bool
		if err := rows.Scan(&id, &anchor, &name, &ret, &fwd, &members); err != nil {
			t.Fatal(err)
		}
		if ret {
			retired++
			continue
		}
		live = append(live, id)
		liveKey[id] = members
		out["service "+members] = name
	}
	rows.Close()
	out["retired rows"] = fmt.Sprint(retired)
	ps := &path.Store{Pool: pool, Clock: clk}
	if _, err := ps.Refresh(ctx, live); err != nil {
		t.Fatal(err)
	}
	for _, id := range live {
		st, err := ps.Get(ctx, id, path.Selector{})
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, s := range st.Graph.Stages {
			grp := ""
			if s.HAGroup != nil {
				grp = s.HAGroup.Name + "/" + s.HAGroup.Type + "/" + s.HAGroup.Mode
			}
			fmt.Fprintf(&b, "stage %d %s %s receiveOnly=%v:", s.Index, s.Redundancy, grp, s.ReceiveOnly)
			for _, h := range s.Hops {
				fmt.Fprintf(&b, " [%s %s active=%v in=%d out=%d]", h.VDCM.ID, h.Leg, h.Active, len(h.Inputs), len(h.Outputs))
			}
			b.WriteString("\n")
		}
		out["path "+liveKey[id]] = b.String()
	}
	return out
}

func TestPairNameJoinChangesNoExistingCorpusInTheDatabase(t *testing.T) {
	ctx := context.Background()
	files, _ := filepath.Glob(filepath.Join("testdata", "corpus", "*.json"))
	if len(files) == 0 {
		t.Fatal("no corpus files")
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		t.Run(name, func(t *testing.T) {
			if name == "pair_oci_fqdn" {
				// In the legacy model the Syncer and the engine disagree about two services of this fixture after every round
				// (docs/DESIGN_PATH_PAIR_ROBUST.md section 15, finding 1), so a single settle is not a stable thing to compare; the
				// fixture has its own pipeline test (TestOwnerCaseWholePipeline), and the pure proof covers it.
				t.Skip("the legacy Syncer and the engine disagree about two services of this fixture")
			}
			off := settleWith(ctx, t, name, true)
			on := settleWith(ctx, t, name, false)
			var diff []string
			for k, v := range off {
				if on[k] != v {
					diff = append(diff, fmt.Sprintf("only off or different: %s\n   off: %s\n   on:  %s", k, v, on[k]))
				}
			}
			for k, v := range on {
				if _, ok := off[k]; !ok {
					diff = append(diff, fmt.Sprintf("only on: %s\n   on: %s", k, v))
				}
			}
			sort.Strings(diff)
			if name == "pair_name_twin_tsx" {
				if len(diff) == 0 {
					t.Fatal("the rule changes nothing in the fixture made for it")
				}
				return
			}
			if len(diff) > 0 {
				t.Fatalf("%d differences:\n%s", len(diff), strings.Join(diff, "\n"))
			}
			t.Logf("%d stored services and paths, identical", len(on))
		})
	}
}

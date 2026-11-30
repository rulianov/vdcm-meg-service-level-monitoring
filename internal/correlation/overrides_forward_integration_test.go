//go:build integration

package correlation

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// M1 of an internal note that is not part of this repository: an operator's override is the operator's word that entities are one programme (or were, a moment ago,
// when it is removed). The services it merges or splits are DIFFERENTLY named here (the case where the veto of the reconcile used to retire the
// absorbed service without a forward): the absorbed service is forwarded, its tags are carried, its masks follow, a merged event is written, and
// removing the override gives the automatic result back without losing any of that.

func (r *rig) models(m string) {
	fn := func(context.Context) string { return m }
	r.eng.Model, r.syn.Model = fn, fn
}

// svcOf is the live service of the device that holds the entity.
func (r *rig) svcOf(dev string, kind vdcm.Kind, native string) string {
	r.t.Helper()
	var id string
	if err := r.pool.QueryRow(r.ctx, `SELECT s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text=$1 AND e.kind=$2 AND e.native_id=$3 ORDER BY s.created_at, s.id LIMIT 1`, r.ids[dev], string(kind), native).Scan(&id); err != nil {
		r.t.Fatalf("service of %s: %v", native, err)
	}
	return id
}

func (r *rig) tagList(id string) string {
	r.t.Helper()
	t := append([]string(nil), r.tagsOf(id)...)
	sort.Strings(t)
	return strings.Join(t, ",")
}

func (r *rig) mask(id string) string {
	r.t.Helper()
	var m string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO alarm_mask (scope_kind, service_id, alarm_name, reason, created_by) VALUES ('service', $1::uuid, 'x', 'r', 't') RETURNING id::text`, id).Scan(&m); err != nil {
		r.t.Fatal(err)
	}
	return m
}

func (r *rig) maskOwner(m string) string {
	r.t.Helper()
	var s string
	if err := r.pool.QueryRow(r.ctx, `SELECT service_id::text FROM alarm_mask WHERE id::text=$1`, m).Scan(&s); err != nil {
		r.t.Fatal(err)
	}
	return s
}

func (r *rig) forwardOf(id string) (live bool, to string) {
	r.t.Helper()
	var ret bool
	var f *string
	if err := r.pool.QueryRow(r.ctx, `SELECT retired_at IS NULL, forwarded_to::text FROM service WHERE id::text=$1`, id).Scan(&ret, &f); err != nil {
		r.t.Fatal(err)
	}
	if f != nil {
		to = *f
	}
	return ret, to
}

func (r *rig) mergedEvents(a, b string) int {
	return r.count(`SELECT count(*) FROM event WHERE kind='correlation_change' AND payload->>'change'='merged' AND service_id::text = ANY($1)`, []string{a, b})
}

func TestOneProgrammeOverrideForwardsTheAbsorbedService(t *testing.T) {
	for _, model := range []string{"legacy", "groups"} {
		for _, syncerFirst := range []bool{false, true} {
			for _, other := range []string{"OCI", "Zulu"} { // the name of the second programme sorts before or after the first one's
				t.Run(fmt.Sprintf("%s/syncer-first=%v/%s", model, syncerFirst, other), func(t *testing.T) {
					r := newRig(t)
					r.models(model)
					r.device("S", "10.9.2.1")
					es, ed := fanoutInv(other) // Soccer and another: two programmes, two names
					r.apply("S", es, ed)
					r.settled("S")
					soccer, oci := r.svcOf("S", vdcm.KindProcessingService, "pSoccer"), r.svcOf("S", vdcm.KindProcessingService, "pOCI")
					if soccer == oci {
						t.Fatal("setup: two services")
					}
					r.setTags(soccer, "soccer-tag")
					r.setTags(oci, "oci-tag")
					mSoccer, mOCI := r.mask(soccer), r.mask(oci)
					t.Cleanup(func() {
						_, _ = r.pool.Exec(r.ctx, `DELETE FROM alarm_mask WHERE id::text = ANY($1)`, []string{mSoccer, mOCI})
					})
					mux, _ := r.api()
					a, b := r.entityID("S", vdcm.KindProcessingService, "pSoccer"), r.entityID("S", vdcm.KindProcessingService, "pOCI")
					if code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "one_programme", "entityIds": []string{a, b}}); code != 201 {
						t.Fatalf("%d %v", code, d)
					}
					if syncerFirst {
						if _, err := r.syn.Sync(r.ctx, r.ids["S"]); err != nil {
							t.Fatal(err)
						}
					}
					r.settled("S")
					if got := r.liveServiceShape("S"); len(got) != 1 {
						t.Fatalf("one service: %v", got)
					}
					keeper := r.svcOf("S", vdcm.KindProcessingService, "pSoccer")
					gone := soccer
					if keeper == soccer {
						gone = oci
					}
					if live, to := r.forwardOf(gone); live || to != keeper {
						t.Fatalf("the absorbed service is retired WITH a forward to the survivor: live=%v forwarded_to=%q survivor=%q", live, to, keeper)
					}
					if got := r.tagList(keeper); got != "oci-tag,soccer-tag" {
						t.Errorf("the survivor carries the tags of both: %q", got)
					}
					if r.maskOwner(mSoccer) != keeper || r.maskOwner(mOCI) != keeper {
						t.Errorf("both masks follow the survivor: %s %s want %s", r.maskOwner(mSoccer), r.maskOwner(mOCI), keeper)
					}
					if r.mergedEvents(keeper, gone) == 0 {
						t.Error("a merged event is written")
					}
					// A restart (new engine, new Syncer state) writes nothing.
					r.eng = &Engine{Pool: r.pool, Clock: r.clk, Model: r.eng.Model}
					if res := r.run(); res.Changed() || res.IdentityWritten != 0 {
						t.Errorf("a restart writes nothing: %+v", res)
					}

					// Removing the override: the part that was merged away comes back as a service of its own; nothing is lost.
					code, _, _ := call(t, mux, "GET", "/api/v1/correlation/overrides", nil)
					if code != 200 {
						t.Fatal(code)
					}
					var id string
					_ = r.pool.QueryRow(r.ctx, `SELECT id::text FROM correlation_override WHERE type='one_programme' AND entity_ids @> $1::uuid[]`, []string{a, b}).Scan(&id)
					if code, _, _ := call(t, mux, "DELETE", "/api/v1/correlation/overrides/"+id, nil); code != 200 {
						t.Fatal(code)
					}
					r.settled("S")
					if got := r.liveServiceShape("S"); len(got) != 2 {
						t.Fatalf("two services again: %v", got)
					}
					if n := r.count(`SELECT count(*) FROM correlation_override WHERE type LIKE '%\_released'`); n != 0 {
						t.Errorf("the engine drops the released row: %d left", n)
					}
					back := r.svcOf("S", vdcm.KindProcessingService, "pSoccer")
					other := r.svcOf("S", vdcm.KindProcessingService, "pOCI")
					if back == other {
						t.Fatal("split")
					}
					// The split-off service starts with the tags of the service it was split from; the masks that moved stay with the survivor.
					for _, s := range []string{back, other} {
						if got := r.tagList(s); got != "oci-tag,soccer-tag" {
							t.Errorf("service %s starts with the tags of the service it came from: %q", s, got)
						}
					}
					if r.maskOwner(mSoccer) != keeper || r.maskOwner(mOCI) != keeper {
						t.Error("the masks stay with the survivor")
					}
					if res := r.run(); res.Changed() {
						t.Errorf("settled: %+v", res)
					}
				})
			}
		}
	}
}

// The reverse: different_programme splits what the automatic rule keeps as one service; removing it merges the two back and the split-off service
// is forwarded into the one that stays (its masks and tags follow). The names differ (an ABR ladder in one chain keeps the two programmes together).
func TestRemovingADifferentProgrammeOverrideForwardsTheSplitOffService(t *testing.T) {
	for _, model := range []string{"legacy", "groups"} {
		for _, syncerFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/syncer-first=%v", model, syncerFirst), func(t *testing.T) {
				r := newRig(t)
				r.models(model)
				r.device("S", "10.9.3.1")
				es, ed := fanoutInvWith("OCI", func(es *[]vdcm.Entity, ed *[]vdcm.Edge) {
					*es = append(*es, vdcm.Entity{Kind: vdcm.KindProfile, NativeID: "pr", Name: "720p", Attrs: map[string]any{}})
					*ed = append(*ed, vdcm.Edge{From: vdcm.Ref{Kind: vdcm.KindProcessingService, NativeID: "pOCI"}, To: vdcm.Ref{Kind: vdcm.KindProfile, NativeID: "pr"}, Kind: vdcm.EdgeContains})
				})
				r.apply("S", es, ed)
				r.settled("S")
				if got := r.liveServiceShape("S"); len(got) != 1 {
					t.Fatalf("setup: the automatic rule keeps one service: %v", got)
				}
				whole := r.svcOf("S", vdcm.KindProcessingService, "pOCI")
				r.setTags(whole, "whole-tag")
				mux, _ := r.api()
				a, b := r.entityID("S", vdcm.KindProcessingService, "pSoccer"), r.entityID("S", vdcm.KindProcessingService, "pOCI")
				code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "different_programme", "entityIds": []string{a, b}})
				if code != 201 {
					t.Fatalf("%d %v", code, d)
				}
				id := d["override"].(map[string]any)["id"].(string)
				r.settled("S")
				if got := r.liveServiceShape("S"); len(got) != 2 {
					t.Fatalf("split in two: %v", got)
				}
				one, two := r.svcOf("S", vdcm.KindProcessingService, "pSoccer"), r.svcOf("S", vdcm.KindProcessingService, "pOCI")
				// A SPLIT: a service created by the override starts with the tags of the service it was split from.
				for _, s := range []string{one, two} {
					if got := r.tagList(s); got != "whole-tag" {
						t.Errorf("service %s after the split: tags %q", s, got)
					}
				}
				r.setTags(one, "one-tag")
				r.setTags(two, "two-tag")
				mOne, mTwo := r.mask(one), r.mask(two)
				t.Cleanup(func() {
					_, _ = r.pool.Exec(r.ctx, `DELETE FROM alarm_mask WHERE id::text = ANY($1)`, []string{mOne, mTwo})
				})

				if code, _, _ := call(t, mux, "DELETE", "/api/v1/correlation/overrides/"+id, nil); code != 200 {
					t.Fatal(code)
				}
				if syncerFirst {
					if _, err := r.syn.Sync(r.ctx, r.ids["S"]); err != nil {
						t.Fatal(err)
					}
				}
				r.settled("S")
				if got := r.liveServiceShape("S"); len(got) != 1 {
					t.Fatalf("one service again: %v", got)
				}
				keeper := r.svcOf("S", vdcm.KindProcessingService, "pOCI")
				gone := one
				if keeper == one {
					gone = two
				}
				if live, to := r.forwardOf(gone); live || to != keeper {
					t.Fatalf("the split-off service is retired WITH a forward: live=%v to=%q keeper=%q", live, to, keeper)
				}
				if got := r.tagList(keeper); got != "one-tag,two-tag" {
					t.Errorf("tags of both: %q", got)
				}
				if r.maskOwner(mOne) != keeper || r.maskOwner(mTwo) != keeper {
					t.Errorf("masks follow: %s %s want %s", r.maskOwner(mOne), r.maskOwner(mTwo), keeper)
				}
				if r.mergedEvents(keeper, gone) == 0 {
					t.Error("a merged event is written")
				}
				if res := r.run(); res.Changed() {
					t.Errorf("settled: %+v", res)
				}
			})
		}
	}
}

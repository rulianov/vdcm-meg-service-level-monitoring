//go:build integration

package correlation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// fanoutInventory is the lab's Source device: one input service feeding the processing services "Soccer" and "OCI", each delivering two output
// services under its own name. ociName lets a test give OCI's output services the name of the other programme (the automatic rule then keeps
// one service).
func fanoutInv(ociName string) ([]vdcm.Entity, []vdcm.Edge) { return fanoutInvWith(ociName, nil) }

// fanoutInvWith is fanoutInv after mutate has changed the inventory.
func fanoutInvWith(ociName string, mutate func(*[]vdcm.Entity, *[]vdcm.Edge)) ([]vdcm.Entity, []vdcm.Edge) {
	n := func(k vdcm.Kind, id, name string, attrs map[string]any) vdcm.Entity {
		if attrs == nil {
			attrs = map[string]any{}
		}
		return vdcm.Entity{Kind: k, NativeID: id, Name: name, Attrs: attrs}
	}
	es := []vdcm.Entity{
		n(vdcm.KindSource, "S", "SPRT.trp", nil),
		n(vdcm.KindInputService, "in", "Soccer", map[string]any{"serviceId": 1, "sourceId": "S"}),
		n(vdcm.KindProcessingService, "pSoccer", "Soccer", nil),
		n(vdcm.KindProcessingService, "pOCI", "OCI", nil),
		n(vdcm.KindOutputTS, "tS1", "SRT :26006", nil), n(vdcm.KindOutputTS, "tS2", "SRT :26007", nil),
		n(vdcm.KindOutputTS, "tO1", "SRT :26015", nil), n(vdcm.KindOutputTS, "tO2", "SRT :26016", nil),
		n(vdcm.KindOutputService, "oS1", "Soccer", map[string]any{"sid": 1}), n(vdcm.KindOutputService, "oS2", "Soccer", map[string]any{"sid": 1}),
		n(vdcm.KindOutputService, "oO1", ociName, map[string]any{"sid": 1}), n(vdcm.KindOutputService, "oO2", ociName, map[string]any{"sid": 1}),
	}
	ref := func(k vdcm.Kind, id string) vdcm.Ref { return vdcm.Ref{Kind: k, NativeID: id} }
	ed := []vdcm.Edge{
		{From: ref(vdcm.KindSource, "S"), To: ref(vdcm.KindInputService, "in"), Kind: vdcm.EdgeContains},
		{From: ref(vdcm.KindInputService, "in"), To: ref(vdcm.KindProcessingService, "pSoccer"), Kind: vdcm.EdgeProcesses},
		{From: ref(vdcm.KindInputService, "in"), To: ref(vdcm.KindProcessingService, "pOCI"), Kind: vdcm.EdgeProcesses},
	}
	for _, c := range [][3]string{{"pSoccer", "oS1", "tS1"}, {"pSoccer", "oS2", "tS2"}, {"pOCI", "oO1", "tO1"}, {"pOCI", "oO2", "tO2"}} {
		ed = append(ed, vdcm.Edge{From: ref(vdcm.KindProcessingService, c[0]), To: ref(vdcm.KindOutputService, c[1]), Kind: vdcm.EdgeRoutes},
			vdcm.Edge{From: ref(vdcm.KindOutputTS, c[2]), To: ref(vdcm.KindOutputService, c[1]), Kind: vdcm.EdgeContains})
	}
	if mutate != nil {
		mutate(&es, &ed)
	}
	return es, ed
}

func (r *rig) entityID(dev string, kind vdcm.Kind, native string) string {
	r.t.Helper()
	var id string
	if err := r.pool.QueryRow(r.ctx, `SELECT id::text FROM entity WHERE vdcm_id::text=$1 AND kind=$2 AND native_id=$3`, r.ids[dev], string(kind), native).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	return id
}

// liveServiceShape lists the live services that have a member on the device as "members" strings, sorted: what the pipeline made of it.
func (r *rig) liveServiceShape(dev string) []string {
	var out []string
	for _, id := range r.activeServices(dev) {
		rows, err := r.pool.Query(r.ctx, `SELECT e.native_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE m.service_id::text=$1 AND e.vdcm_id::text=$2 AND e.kind IN ('processing_service','output_service') ORDER BY 1`, id, r.ids[dev])
		if err != nil {
			r.t.Fatal(err)
		}
		var m []string
		for rows.Next() {
			var n string
			_ = rows.Scan(&n)
			m = append(m, n)
		}
		rows.Close()
		out = append(out, strings.Join(m, ","))
	}
	sortStrings(out)
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// settled runs the engine until it writes nothing and asserts that the Syncer of the device agrees (writes nothing either).
func (r *rig) settled(dev string) {
	r.t.Helper()
	for i := 0; i < 4; i++ {
		res := r.run()
		sres, err := r.syn.Sync(r.ctx, r.ids[dev])
		if err != nil {
			r.t.Fatal(err)
		}
		if !res.Changed() && !sres.Changed() {
			return
		}
	}
	r.t.Fatalf("the engine and the Syncer of %s do not settle", dev)
}

func TestProgrammeOverridesThroughThePipeline(t *testing.T) {
	r := newRig(t)
	r.device("S", "10.9.0.1")
	r.device("T", "10.9.0.2")
	es, ed := fanoutInv("Soccer") // the same output name: the automatic rule keeps ONE service
	r.apply("S", es, ed)
	te, td := pass("other", 3, uk(vdcm.DirIn, r.group(1), ""), uk(vdcm.DirOut, r.group(2), "10.9.0.2"))
	r.apply("T", te, td)
	r.settled("S")
	wholeShape := r.liveServiceShape("S")
	if len(wholeShape) != 1 {
		t.Fatalf("setup: one service on S: %v", wholeShape)
	}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM correlation_override WHERE created_by = $1`, "system") })

	pS, pO := r.entityID("S", vdcm.KindProcessingService, "pSoccer"), r.entityID("S", vdcm.KindProcessingService, "pOCI")
	tEnt := r.entityID("T", vdcm.KindInputService, "I")
	mux, fa := r.api()

	// Refused: unknown type, one entity, two vDCMs for a programme kind, an entity that does not exist, an unknown field.
	for name, body := range map[string]map[string]any{
		"unknown type":       {"type": "same_programme", "entityIds": []string{pS, pO}},
		"one entity":         {"type": "different_programme", "entityIds": []string{pS}},
		"the same one twice": {"type": "different_programme", "entityIds": []string{pS, pS}},
		"two vDCMs":          {"type": "different_programme", "entityIds": []string{pS, tEnt}},
		"missing entity":     {"type": "one_programme", "entityIds": []string{pS, "00000000-0000-0000-0000-000000000001"}},
		"not an id":          {"type": "one_programme", "entityIds": []string{pS, "nope"}},
		"too many":           {"type": "one_programme", "entityIds": manyIDs(25)},
	} {
		code, _, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", body)
		if code != 422 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "one_programme", "entityIds": []string{pS, pO}, "nope": 1}); code != 400 {
		t.Errorf("unknown field: %d", code)
	}
	if n := r.count(`SELECT count(*) FROM correlation_override WHERE entity_ids && $1::uuid[]`, []string{pS, pO}); n != 0 {
		t.Fatalf("a refused override was stored")
	}
	// The older kinds across vDCMs are accepted as before.
	if code, _, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "never_merge", "entityIds": []string{pS, tEnt}}); code != 201 {
		t.Errorf("never_merge across vDCMs: %d", code)
	}
	var oldID string
	_ = r.pool.QueryRow(r.ctx, `SELECT id::text FROM correlation_override WHERE type='never_merge' AND entity_ids && $1::uuid[]`, []string{pS}).Scan(&oldID)
	if code, _, _ := call(t, mux, "DELETE", "/api/v1/correlation/overrides/"+oldID, nil); code != 200 {
		t.Errorf("delete never_merge: %d", code)
	}

	// Different programmes: the service splits in two, the engine and the Syncer agree, nothing is written by a second run.
	code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "different_programme", "entityIds": []string{pO, pS}})
	if code != 201 {
		t.Fatalf("create: %d %v", code, d)
	}
	ov := d["override"].(map[string]any)
	id := ov["id"].(string)
	if ov["result"] != service.VerdictApplied || ov["createdBy"] == "" || !strings.Contains(fmt.Sprint(ov["sentence"]), "operator override") {
		t.Fatalf("created: %v", ov)
	}
	r.settled("S")
	shape := r.liveServiceShape("S")
	if len(shape) != 2 || shape[0] != "oO1,oO2,pOCI" || shape[1] != "oS1,oS2,pSoccer" {
		t.Fatalf("two services after the override: %v", shape)
	}
	if res := r.run(); res.Changed() {
		t.Errorf("a second run writes nothing: %+v", res)
	}
	// It survives restarts: new engine, new Syncer.
	r.eng = &Engine{Pool: r.pool, Clock: r.clk}
	r.settled("S")
	if got := r.liveServiceShape("S"); fmt.Sprint(got) != fmt.Sprint(shape) {
		t.Errorf("after a restart: %v", got)
	}
	// The list names the entities and says what happened; the audit trail has the creation.
	mux, fa = r.api()
	code, list, _ := call(t, mux, "GET", "/api/v1/correlation/overrides", nil)
	var mine map[string]any
	for _, it := range items(list) {
		if it["id"] == id {
			mine = it
		}
	}
	if code != 200 || mine == nil || mine["result"] != service.VerdictApplied || len(mine["entities"].([]any)) != 2 {
		t.Fatalf("list: %d %v", code, mine)
	}
	if es := mine["entities"].([]any); es[0].(map[string]any)["name"] == "" || es[0].(map[string]any)["vdcmName"] == "" {
		t.Errorf("entities carry names: %v", es)
	}

	// Creating the same override again stores nothing new.
	if code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "different_programme", "entityIds": []string{pS, pO}}); code != 200 || d["existing"] != true {
		t.Errorf("duplicate: %d %v", code, d)
	}
	if n := r.count(`SELECT count(*) FROM correlation_override WHERE type='different_programme' AND entity_ids @> $1::uuid[]`, []string{pS, pO}); n != 1 {
		t.Errorf("%d rows", n)
	}

	// A contradiction: the newer wins; the response says which override it hides; Explain-level result of the old one is "overridden".
	code, d, _ = call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "one_programme", "entityIds": []string{pS, pO}})
	if code != 201 {
		t.Fatalf("conflicting create: %d %v", code, d)
	}
	newID := d["override"].(map[string]any)["id"].(string)
	if sup := fmt.Sprint(d["supersedes"]); !strings.Contains(sup, id) {
		t.Errorf("the response names the override it hides: %v", d["supersedes"])
	}
	r.settled("S")
	if got := r.liveServiceShape("S"); len(got) != 1 {
		t.Fatalf("the newer one-programme wins: %v", got)
	}
	_, list, _ = call(t, mux, "GET", "/api/v1/correlation/overrides", nil)
	for _, it := range items(list) {
		if it["id"] == id && (it["result"] != service.VerdictOverridden || it["by"] != newID) {
			t.Errorf("the older one says it is overridden by the newer: %v", it)
		}
	}
	// Removing the newer one brings the older one back.
	if code, _, _ := call(t, mux, "DELETE", "/api/v1/correlation/overrides/"+newID, nil); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	r.settled("S")
	if got := r.liveServiceShape("S"); len(got) != 2 {
		t.Fatalf("the older override is honoured again: %v", got)
	}

	// Removing the last one restores the automatic result, and the services that merge back are forwarded (follow forwards).
	if code, _, _ := call(t, mux, "DELETE", "/api/v1/correlation/overrides/"+id, nil); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if code, _, _ := call(t, mux, "DELETE", "/api/v1/correlation/overrides/"+id, nil); code != 404 {
		t.Errorf("deleting twice: %d", code)
	}
	r.settled("S")
	if got := r.liveServiceShape("S"); len(got) != 1 || got[0] != wholeShape[0] {
		t.Fatalf("the automatic result is back: %v, was %v", got, wholeShape)
	}
	if n := r.count(`SELECT count(*) FROM service s WHERE s.retired_at IS NOT NULL AND s.forwarded_to IS NULL AND s.id IN
		(SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text=$1)`, r.ids["S"]); n != 0 {
		t.Errorf("%d retired services of S have no forward", n)
	}
	fa.mu.Lock()
	audit := strings.Join(fa.audit, "\n")
	fa.mu.Unlock()
	for _, want := range []string{"correlation.override.create " + newID, "correlation.override.delete " + newID, "correlation.override.delete " + id} {
		if !strings.Contains(audit, want) {
			t.Errorf("audit lacks %q:\n%s", want, audit)
		}
	}
}

func manyIDs(n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1))
	}
	return out
}

// One programme where the automatic rule splits: the operator joins two programmes; removing the override splits them again.
func TestOneProgrammeOverrideThroughThePipeline(t *testing.T) {
	r := newRig(t)
	r.device("S", "10.9.1.1")
	es, ed := fanoutInv("OCI")
	r.apply("S", es, ed)
	r.settled("S")
	if got := r.liveServiceShape("S"); len(got) != 2 {
		t.Fatalf("setup: the automatic rule splits: %v", got)
	}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM correlation_override WHERE created_by = $1`, "system") })
	mux, _ := r.api()
	a, b := r.entityID("S", vdcm.KindOutputService, "oS1"), r.entityID("S", vdcm.KindOutputService, "oO2")
	code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "one_programme", "entityIds": []string{a, b}})
	if code != 201 {
		t.Fatalf("%d %v", code, d)
	}
	id := d["override"].(map[string]any)["id"].(string)
	r.settled("S")
	if got := r.liveServiceShape("S"); len(got) != 1 {
		t.Fatalf("one service: %v", got)
	}
	// An engine with the programme level switched off ignores it; the rows stay.
	off := &Engine{Pool: r.pool, Clock: r.clk, ProgrammeSplitOff: func(context.Context) bool { return true }}
	r.eng = off
	r.syn.ProgrammeSplitOff = func(context.Context) bool { return true }
	r.settled("S")
	if got := r.liveServiceShape("S"); len(got) != 1 {
		t.Fatalf("switched off, the legacy result is one service: %v", got)
	}
	if n := r.count(`SELECT count(*) FROM correlation_override WHERE id::text=$1`, id); n != 1 {
		t.Fatal("the row stays")
	}
	r.eng = &Engine{Pool: r.pool, Clock: r.clk}
	r.syn.ProgrammeSplitOff = nil
	if code, _, _ := call(t, mux, "DELETE", "/api/v1/correlation/overrides/"+id, nil); code != 200 {
		t.Fatal(code)
	}
	r.settled("S")
	if got := r.liveServiceShape("S"); len(got) != 2 {
		t.Fatalf("split again by the automatic rule: %v", got)
	}
}

// S2 of the review: an entity named after a URL with a token or a stream key is shown redacted in the list, in the answer of the POST and in the
// sentence; the secret never leaves the package.
func TestOverrideListRedactsEntityNames(t *testing.T) {
	const secret = "SENTINEL-TOKEN-8472"
	r := newRig(t)
	r.device("S", "10.9.4.1")
	es, ed := fanoutInv("OCI")
	r.apply("S", es, ed)
	r.settled("S")
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM correlation_override WHERE created_by = 'system'`) })
	a, b := r.entityID("S", vdcm.KindProcessingService, "pSoccer"), r.entityID("S", vdcm.KindProcessingService, "pOCI")
	if _, err := r.pool.Exec(r.ctx, `UPDATE entity SET name = $2 WHERE id::text = $1`, a, "rtmp://live.example/app/KEY?token="+secret); err != nil {
		t.Fatal(err)
	}
	mux, _ := r.api()
	raw := func(method, path string, body any) string {
		var rd *bytes.Reader
		if body != nil {
			bb, _ := json.Marshal(body)
			rd = bytes.NewReader(bb)
		} else {
			rd = bytes.NewReader(nil)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, rd))
		return rec.Body.String()
	}
	post := raw("POST", "/api/v1/correlation/overrides", map[string]any{"type": "one_programme", "entityIds": []string{a, b}})
	list := raw("GET", "/api/v1/correlation/overrides", nil)
	for what, body := range map[string]string{"POST": post, "GET": list} {
		if strings.Contains(body, secret) {
			t.Errorf("%s shows the secret: %s", what, body)
		}
		if !strings.Contains(body, "(hidden)") {
			t.Errorf("%s: the name is redacted, not dropped: %s", what, body)
		}
	}
}

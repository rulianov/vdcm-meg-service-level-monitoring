//go:build integration

package correlation

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// liveNames lists the names of the live services that have a member on the device, sorted.
func (r *rig) liveNames(dev string) []string {
	var out []string
	for _, id := range r.activeServices(dev) {
		var n string
		if err := r.pool.QueryRow(r.ctx, `SELECT name FROM service WHERE id::text=$1`, id).Scan(&n); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, n)
	}
	sortStrings(out)
	return out
}

// stable asserts that neither the engine nor the Syncer of the device writes anything any more.
func (r *rig) stable(dev string) {
	r.t.Helper()
	if res := r.run(); res.Changed() {
		r.t.Errorf("the engine writes again: %+v", res)
	}
	sres, err := r.syn.Sync(r.ctx, r.ids[dev])
	if err != nil {
		r.t.Fatal(err)
	}
	if sres.Changed() {
		r.t.Errorf("the Syncer writes again: %+v", sres)
	}
}

// The name of a one-programme override: set at creation, kept by every later sync and engine run and by a restart, changed and cleared with PATCH,
// refused where it does not belong, audited.
func TestOverrideServiceNameThroughThePipeline(t *testing.T) {
	r := newRig(t)
	r.device("S", "10.9.7.1")
	es, ed := fanoutInv("OCI") // the automatic rule: two services, "Soccer" and "OCI"
	r.apply("S", es, ed)
	r.settled("S")
	if got := r.liveNames("S"); strings.Join(got, ",") != "OCI,Soccer" {
		t.Fatalf("setup: %v", got)
	}
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM correlation_override WHERE created_by = 'system'`) })
	mux, fa := r.api()
	a, b := r.entityID("S", vdcm.KindOutputService, "oS1"), r.entityID("S", vdcm.KindOutputService, "oO2")
	pS, pO := r.entityID("S", vdcm.KindProcessingService, "pSoccer"), r.entityID("S", vdcm.KindProcessingService, "pOCI")

	// Refused: a name on a kind that has none, a name that is too long, with a line break, of the wrong JSON type; nothing is stored.
	for name, body := range map[string]map[string]any{
		"different programmes": {"type": "different_programme", "entityIds": []string{pS, pO}, "serviceName": "ESPORT"},
		"never_merge":          {"type": "never_merge", "entityIds": []string{pS, pO}, "serviceName": "ESPORT"},
		"too long":             {"type": "one_programme", "entityIds": []string{a, b}, "serviceName": strings.Repeat("x", 121)},
		"a line break":         {"type": "one_programme", "entityIds": []string{a, b}, "serviceName": "ES\nPN"},
		"not a string":         {"type": "one_programme", "entityIds": []string{a, b}, "serviceName": 7},
	} {
		code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", body)
		want := 422
		if name == "not a string" {
			want = 400
		}
		if code != want {
			t.Errorf("%s: %d %v", name, code, d)
		}
	}
	if n := r.count(`SELECT count(*) FROM correlation_override WHERE entity_ids && $1::uuid[]`, []string{a, b, pS, pO}); n != 0 {
		t.Fatalf("a refused override was stored: %d", n)
	}

	// Create with a name (trimmed): one service, called ESPORT, by the engine and by the Syncer.
	code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "one_programme", "entityIds": []string{a, b}, "serviceName": "  ESPORT  "})
	if code != 201 {
		t.Fatalf("create: %d %v", code, d)
	}
	ov := d["override"].(map[string]any)
	id := ov["id"].(string)
	if ov["serviceName"] != "ESPORT" || ov["named"] != true || !strings.Contains(ov["sentence"].(string), `named "ESPORT"`) {
		t.Fatalf("created: %v", ov)
	}
	r.settled("S")
	if got := r.liveNames("S"); strings.Join(got, ",") != "ESPORT" {
		t.Fatalf("one service called ESPORT: %v", got)
	}
	r.stable("S")
	// Later syncs do not take it back: the inventory is applied again (a discovery), the Syncer and the engine run several times.
	for i := 0; i < 3; i++ {
		r.apply("S", es, ed)
		r.settled("S")
	}
	// A restart: a new engine.
	r.eng = &Engine{Pool: r.pool, Clock: r.clk}
	r.settled("S")
	if got := r.liveNames("S"); strings.Join(got, ",") != "ESPORT" {
		t.Fatalf("after syncs and a restart: %v", got)
	}
	r.stable("S")
	// The list carries the name, and says that it is used.
	created := fa
	mux, fa = r.api()
	_, list, _ := call(t, mux, "GET", "/api/v1/correlation/overrides", nil)
	var mine map[string]any
	for _, it := range items(list) {
		if it["id"] == id {
			mine = it
		}
	}
	if mine == nil || mine["serviceName"] != "ESPORT" || mine["named"] != true {
		t.Fatalf("list: %v", mine)
	}

	// The same override again with another name sets that name on the one that exists; with no name it changes nothing.
	if code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "one_programme", "entityIds": []string{b, a}, "serviceName": "ESPORT 2"}); code != 200 || d["existing"] != true || d["override"].(map[string]any)["serviceName"] != "ESPORT 2" {
		t.Fatalf("same override, new name: %d %v", code, d)
	}
	if code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "one_programme", "entityIds": []string{b, a}}); code != 200 || d["override"].(map[string]any)["serviceName"] != "ESPORT 2" {
		t.Fatalf("same override, no name: %d %v", code, d)
	}
	if n := r.count(`SELECT count(*) FROM correlation_override WHERE entity_ids @> $1::uuid[]`, []string{a, b}); n != 1 {
		t.Fatalf("%d rows", n)
	}
	r.settled("S")
	if got := r.liveNames("S"); strings.Join(got, ",") != "ESPORT 2" {
		t.Fatalf("renamed by the second create: %v", got)
	}

	// PATCH: rename, the same name again (nothing written, not audited), refusals.
	path := "/api/v1/correlation/overrides/" + id
	code, d, _ = call(t, mux, "PATCH", path, map[string]any{"serviceName": "ESPORT HD"})
	if code != 200 || d["changed"] != true || d["override"].(map[string]any)["serviceName"] != "ESPORT HD" || d["override"].(map[string]any)["named"] != true {
		t.Fatalf("patch: %d %v", code, d)
	}
	r.settled("S")
	if got := r.liveNames("S"); strings.Join(got, ",") != "ESPORT HD" {
		t.Fatalf("renamed: %v", got)
	}
	auditBefore := len(fa.audit)
	if code, d, _ := call(t, mux, "PATCH", path, map[string]any{"serviceName": " ESPORT HD "}); code != 200 || d["changed"] != false {
		t.Errorf("same name: %d %v", code, d)
	}
	fa.mu.Lock()
	if len(fa.audit) != auditBefore {
		t.Errorf("an unchanged name is not audited: %v", fa.audit[auditBefore:])
	}
	fa.mu.Unlock()
	for name, c := range map[string]struct {
		path string
		body any
		want int
	}{
		"no field":       {path, map[string]any{}, 422},
		"too long":       {path, map[string]any{"serviceName": strings.Repeat("é", 121)}, 422},
		"a tab":          {path, map[string]any{"serviceName": "A\tB"}, 422},
		"not a string":   {path, map[string]any{"serviceName": []string{"x"}}, 422},
		"unknown field":  {path, map[string]any{"serviceName": "X", "type": "never_merge"}, 400},
		"unknown id":     {"/api/v1/correlation/overrides/00000000-0000-0000-0000-000000000009", map[string]any{"serviceName": "X"}, 404},
		"not an id":      {"/api/v1/correlation/overrides/nope", map[string]any{"serviceName": "X"}, 404},
		"empty body":     {path, nil, 400},
		"max length fit": {path, map[string]any{"serviceName": strings.Repeat("é", 120)}, 200},
	} {
		if code, d, _ := call(t, mux, "PATCH", c.path, c.body); code != c.want {
			t.Errorf("%s: %d %v", name, code, d)
		}
	}
	if code, _, _ := call(t, mux, "PATCH", path, map[string]any{"serviceName": "ESPORT HD"}); code != 200 {
		t.Fatal(code)
	}

	// Clearing (null) gives the automatic name back: one service, named as the automatic rule names a merged one.
	code, d, _ = call(t, mux, "PATCH", path, map[string]any{"serviceName": nil})
	if code != 200 || d["changed"] != true {
		t.Fatalf("clear: %d %v", code, d)
	}
	if _, has := d["override"].(map[string]any)["serviceName"]; has {
		t.Errorf("a cleared name is absent: %v", d["override"])
	}
	r.settled("S")
	got := r.liveNames("S")
	if len(got) != 1 || got[0] == "ESPORT HD" || got[0] == "" || got[0] == "ESPORT 2" {
		t.Fatalf("the automatic name is back: %v", got)
	}
	r.stable("S")
	var stored *string
	_ = r.pool.QueryRow(r.ctx, `SELECT service_name FROM correlation_override WHERE id::text=$1`, id).Scan(&stored)
	if stored != nil {
		t.Errorf("stored %q", *stored)
	}
	// A blank name clears too, and a name can be set again.
	if code, _, _ := call(t, mux, "PATCH", path, map[string]any{"serviceName": "Sports"}); code != 200 {
		t.Fatal(code)
	}
	r.settled("S")
	if got := r.liveNames("S"); strings.Join(got, ",") != "Sports" {
		t.Fatalf("named again: %v", got)
	}
	if code, d, _ := call(t, mux, "PATCH", path, map[string]any{"serviceName": "   "}); code != 200 || d["changed"] != true {
		t.Fatalf("blank clears: %d %v", code, d)
	}
	r.settled("S")
	if got := r.liveNames("S"); len(got) != 1 || got[0] == "Sports" {
		t.Fatalf("cleared by a blank name: %v", got)
	}

	// A different-programme override cannot be named, by PATCH either (422); a removed override cannot be patched (404).
	code, d, _ = call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "never_merge", "entityIds": []string{pS, pO}})
	if code != 201 {
		t.Fatalf("%d %v", code, d)
	}
	nmID := d["override"].(map[string]any)["id"].(string)
	if code, _, _ := call(t, mux, "PATCH", "/api/v1/correlation/overrides/"+nmID, map[string]any{"serviceName": "X"}); code != 422 {
		t.Errorf("never_merge named: %d", code)
	}
	if code, _, _ := call(t, mux, "PATCH", "/api/v1/correlation/overrides/"+nmID, map[string]any{"serviceName": nil}); code != 422 {
		t.Errorf("never_merge cleared: %d", code)
	}
	if code, _, _ := call(t, mux, "DELETE", "/api/v1/correlation/overrides/"+nmID, nil); code != 200 {
		t.Fatal(code)
	}
	if code, _, _ := call(t, mux, "PATCH", path, map[string]any{"serviceName": "ESPORT"}); code != 200 {
		t.Fatal(code)
	}
	r.settled("S")
	if code, _, _ := call(t, mux, "DELETE", path, nil); code != 200 {
		t.Fatal(code)
	}
	if code, _, _ := call(t, mux, "PATCH", path, map[string]any{"serviceName": "ESPORT"}); code != 404 {
		t.Errorf("a removed override: %d", code)
	}
	r.settled("S")
	if got := r.liveNames("S"); strings.Join(got, ",") != "OCI,Soccer" {
		t.Fatalf("removing the override gives the automatic services and names back: %v", got)
	}
	fa.mu.Lock()
	audit := strings.Join(fa.audit, "\n")
	fa.mu.Unlock()
	created.mu.Lock()
	audit += "\n" + strings.Join(created.audit, "\n")
	created.mu.Unlock()
	for _, want := range []string{"correlation.override.create " + id, "correlation.override.update " + id, "correlation.override.delete " + id} {
		if !strings.Contains(audit, want) {
			t.Errorf("audit lacks %q:\n%s", want, audit)
		}
	}
	for i, act := range fa.audit {
		if act == "correlation.override.update "+id && fa.after[i] == nil {
			t.Errorf("the update records what it changed to: %v", fa.after[i])
		}
	}
}

// The name of an override that is not applied is not used, and does not rename anything it does not own: the newer different-programme
// override beats the naming one-programme override, and the result says so.
func TestOverrideServiceNameOfAnOverriddenOverride(t *testing.T) {
	r := newRig(t)
	r.device("S", "10.9.8.1")
	es, ed := fanoutInv("OCI")
	r.apply("S", es, ed)
	r.settled("S")
	t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM correlation_override WHERE created_by = 'system'`) })
	mux, _ := r.api()
	pS, pO := r.entityID("S", vdcm.KindProcessingService, "pSoccer"), r.entityID("S", vdcm.KindProcessingService, "pOCI")
	code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "one_programme", "entityIds": []string{pS, pO}, "serviceName": "ESPORT"})
	if code != 201 {
		t.Fatalf("%d %v", code, d)
	}
	oneID := d["override"].(map[string]any)["id"].(string)
	r.settled("S")
	if got := r.liveNames("S"); strings.Join(got, ",") != "ESPORT" {
		t.Fatalf("%v", got)
	}
	if code, d, _ := call(t, mux, "POST", "/api/v1/correlation/overrides", map[string]any{"type": "different_programme", "entityIds": []string{pS, pO}}); code != 201 {
		t.Fatalf("%d %v", code, d)
	}
	r.settled("S")
	if got := r.liveNames("S"); strings.Join(got, ",") != "OCI,Soccer" {
		t.Fatalf("two services with their own names, none called ESPORT: %v", got)
	}
	_, list, _ := call(t, mux, "GET", "/api/v1/correlation/overrides", nil)
	for _, it := range items(list) {
		if it["id"] == oneID {
			if it["result"] != "overridden" || it["serviceName"] != "ESPORT" || it["named"] == true || !strings.Contains(it["sentence"].(string), `"ESPORT" is not used`) {
				t.Errorf("the naming override is overridden: %v", it)
			}
		}
	}
}

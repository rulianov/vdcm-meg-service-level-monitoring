//go:build integration

package correlation

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// "Not a pair": an engineer dismisses a suggestion; it is persisted per set of devices, audited, hidden from the
// suggestions whatever the evidence says, and restored by deleting the dismissal.
func TestHASuggestionDismissAndRestore(t *testing.T) {
	r := newRig(t)
	for _, n := range []string{"m", "b", "mux1", "mux2"} {
		r.device(n, "172.16.32.1")
	}
	r.reports("m", "Main", r.host("b"))
	r.reports("b", "Backup", r.host("m"))
	r.declare("mux1", "main")
	r.declare("mux2", "backup")
	t.Cleanup(func() {
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM ha_suggestion_dismissal WHERE vdcm_ids && $1::text[]`, []string{r.ids["m"], r.ids["b"], r.ids["mux1"], r.ids["mux2"]})
	})
	mux, fa := r.api()
	cur := mux
	sug := func(m *http.ServeMux, a, b string) map[string]any {
		return r.findSuggestion(t, mustGet(t, m, "/api/v1/ha-groups/suggestions"), a, b)
	}

	det, dec := sug(cur, "m", "b"), sug(cur, "mux1", "mux2")
	if det == nil || dec == nil {
		t.Fatalf("both pairs are proposed before the dismissal: %v %v", det, dec)
	}
	id := det["id"].(string)

	// Unknown suggestion, note too long.
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups/suggestions/nope/dismiss", nil); code != 404 {
		t.Errorf("unknown suggestion: %d", code)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+id+"/dismiss", map[string]any{"note": strings.Repeat("x", MaxDismissNote+1)}); code != 422 {
		t.Errorf("long note: %d", code)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+id+"/dismiss", map[string]any{"nope": 1}); code != 400 {
		t.Errorf("unknown field: %d", code)
	}
	if n := r.count(`SELECT count(*) FROM ha_suggestion_dismissal WHERE id=$1`, id); n != 0 {
		t.Fatalf("a refused dismissal was stored")
	}

	code, d, _ := call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+id+"/dismiss", map[string]any{"note": "  two sites, same sources "})
	if code != 200 || d["id"] != id || d["note"] != "two sites, same sources" || len(d["members"].([]any)) != 2 {
		t.Fatalf("dismiss: %d %v", code, d)
	}
	if sug(cur, "m", "b") != nil {
		t.Fatal("the dismissed pair is proposed")
	}
	if sug(cur, "mux1", "mux2") == nil {
		t.Error("the other pair disappeared with it")
	}
	// Confirming it is no longer possible.
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+id+"/confirm", nil); code != 404 {
		t.Errorf("confirming a dismissed suggestion: %d", code)
	}
	r.wantPlace("m", "", "standalone")

	// Stronger evidence does not bring it back: the devices now also share outputs and are declared.
	r.declare("m", "main")
	r.declare("b", "backup")
	if sug(cur, "m", "b") != nil {
		t.Error("a dismissed pair came back with more evidence")
	}

	// The dismissal is in the table and is read by a handler that knows nothing of the first one (a restart).
	mux2, fa2 := r.api()
	cur = mux2
	if sug(cur, "m", "b") != nil {
		t.Error("the dismissal did not survive a new handler")
	}
	list := mustGet(t, mux2, "/api/v1/ha-groups/suggestions/dismissed")
	if len(items(list)) < 1 {
		t.Fatalf("dismissed list: %v", list)
	}
	var found map[string]any
	for _, it := range items(list) {
		if it["id"] == id {
			found = it
		}
	}
	if found == nil || found["note"] != "two sites, same sources" || !strings.Contains(fmt.Sprint(found["members"]), "m-"+r.tag) || found["dismissedAt"] == nil {
		t.Fatalf("dismissed item: %v", found)
	}

	// Audited with the devices and the note, nothing else.
	fa.mu.Lock()
	var auditAfter string
	for i, a := range fa.audit {
		if a == "ha_suggestion.dismiss "+id {
			auditAfter = fmt.Sprint(fa.after[i])
		}
	}
	fa.mu.Unlock()
	if !strings.Contains(auditAfter, r.ids["m"]) || !strings.Contains(auditAfter, r.ids["b"]) || !strings.Contains(auditAfter, "two sites, same sources") {
		t.Errorf("audit of the dismissal: %q", auditAfter)
	}

	// Dismissing again changes the note only (one row per set of devices).
	if code, d, _ = call(t, mux2, "POST", "/api/v1/ha-groups/suggestions/"+id+"/dismiss", map[string]any{"note": "checked with the owner"}); code != 200 || d["note"] != "checked with the owner" {
		t.Errorf("dismissing again: %d %v", code, d)
	}
	if n := r.count(`SELECT count(*) FROM ha_suggestion_dismissal WHERE id=$1`, id); n != 1 {
		t.Errorf("%d rows for one pair", n)
	}

	// Restore: 204, the pair is proposed again (its evidence is still there), a second restore is 404.
	if code, _, _ := call(t, mux2, "DELETE", "/api/v1/ha-groups/suggestions/dismissed/"+id, nil); code != 204 {
		t.Fatalf("restore: %d", code)
	}
	if sug(cur, "m", "b") == nil {
		t.Error("the restored pair is not proposed")
	}
	if code, _, _ := call(t, mux2, "DELETE", "/api/v1/ha-groups/suggestions/dismissed/"+id, nil); code != 404 {
		t.Errorf("restoring twice: %d", code)
	}
	if n := r.count(`SELECT count(*) FROM ha_suggestion_dismissal WHERE id=$1`, id); n != 0 {
		t.Error("the dismissal is still stored")
	}
	fa2.mu.Lock()
	var restored bool
	for _, a := range fa2.audit {
		restored = restored || a == "ha_suggestion.restore "+id
	}
	fa2.mu.Unlock()
	if !restored {
		t.Errorf("the restore is not audited: %v", fa2.audit)
	}
}

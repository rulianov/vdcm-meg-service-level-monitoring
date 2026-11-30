package registry

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// POST and PATCH /vdcms write HA membership through the one membership rules (docs/DESIGN_HA_SINGLE_PLACE.md):
// consistent semantics, the group judged as a whole, additive fields, old request shapes still accepted.

func (r *rig) addDevice(host string, ha map[string]any) (int, vdcmBody, map[string]any) {
	r.t.Helper()
	req := valid()
	req["name"], req["mgmtHost"] = "Dev "+host, host
	if ha != nil {
		req["ha"] = ha
	}
	rec := r.do("engineer", "POST", "/api/v1/vdcms", req)
	var b vdcmBody
	var raw map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	_ = json.Unmarshal(rec.Body.Bytes(), &raw)
	return rec.Code, b, raw
}

func (r *rig) patchDevice(id string, body map[string]any) (int, vdcmBody, map[string]any) {
	r.t.Helper()
	rec := r.do("engineer", "PATCH", "/api/v1/vdcms/"+id, body)
	var b vdcmBody
	var raw map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	_ = json.Unmarshal(rec.Body.Bytes(), &raw)
	return rec.Code, b, raw
}

func fieldsOf(raw map[string]any) string {
	var out []string
	if errs, ok := raw["errors"].([]any); ok {
		for _, e := range errs {
			m := e.(map[string]any)
			out = append(out, fmt.Sprint(m["field"], ": ", m["message"]))
		}
	}
	return strings.Join(out, "; ") + " | " + fmt.Sprint(raw["detail"])
}

func TestCreateWithGroupTakesTheFreeSlot(t *testing.T) {
	r := newRig(t)
	g := "g1"
	code, a, _ := r.addDevice("10.0.0.1", map[string]any{"groupId": g})
	if code != 201 || a.HA.Role != "main" || *a.HA.GroupID != g || a.HA.State != "member" || a.HA.GroupName != "" && a.HA.GroupName != g {
		t.Fatalf("the first device of an empty pair is the main, not standalone: %d %+v", code, a.HA)
	}
	code, b, _ := r.addDevice("10.0.0.2", map[string]any{"groupId": g})
	if code != 201 || b.HA.Role != "backup" {
		t.Fatalf("the second takes the free slot: %d %+v", code, b.HA)
	}
	code, _, raw := r.addDevice("10.0.0.3", map[string]any{"groupId": g})
	if code != 422 || !strings.Contains(fieldsOf(raw), "already has a main and a backup") {
		t.Fatalf("a third device in a pair: %d %s", code, fieldsOf(raw))
	}
	// a named role that is taken: the group's own message
	code, _, raw = r.addDevice("10.0.0.4", map[string]any{"groupId": g, "role": "main"})
	if code != 422 || !strings.Contains(fieldsOf(raw), "at most two members") || !strings.Contains(fieldsOf(raw), `"g1"`) {
		t.Fatalf("two mains: %d %s", code, fieldsOf(raw))
	}
	if n := len(r.store.vdcms); n != 2 {
		t.Errorf("the refused devices were stored: %d", n)
	}
	// standalone with a group, a role the type does not know, and an unknown group
	for name, ha := range map[string]map[string]any{
		"standalone with a group": {"groupId": g, "role": "standalone"},
		"a member in a pair":      {"groupId": g, "role": "member"},
		"an unknown group":        {"groupId": "nope", "role": "main"},
		"an empty group id":       {"groupId": ""},
		"a bad role":              {"role": "king"},
	} {
		if code, _, _ := r.addDevice("10.0.9.9", ha); code != 422 {
			t.Errorf("%s: %d", name, code)
		}
	}
}

func TestCreateWithRoleAloneIsADeclarationWithAWarning(t *testing.T) {
	r := newRig(t)
	code, a, raw := r.addDevice("10.0.0.1", map[string]any{"role": "main"})
	if code != 201 || a.HA.GroupID != nil || a.HA.Role != "main" || a.HA.State != "declared" {
		t.Fatalf("%d %+v", code, a.HA)
	}
	w, _ := raw["warnings"].([]any)
	if len(w) != 1 || !strings.Contains(fmt.Sprint(w[0]), "not in an HA group") {
		t.Fatalf("warnings %v", raw["warnings"])
	}
	// no ha at all: standalone, no warnings field
	code, b, raw := r.addDevice("10.0.0.2", nil)
	if code != 201 || b.HA.Role != "standalone" || b.HA.State != "standalone" || raw["warnings"] != nil {
		t.Fatalf("%d %+v %v", code, b.HA, raw["warnings"])
	}
	// GET shows the state, and no warnings (they belong to the write)
	rec := r.do("viewer", "GET", "/api/v1/vdcms/"+a.ID, nil)
	var got map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got["warnings"] != nil || got["ha"].(map[string]any)["state"] != "declared" {
		t.Errorf("%v", got["ha"])
	}
}

func TestPatchHASemantics(t *testing.T) {
	r := newRig(t)
	g := "g1"
	_, a, _ := r.addDevice("10.0.0.1", map[string]any{"groupId": g, "role": "main"})
	_, b, _ := r.addDevice("10.0.0.2", map[string]any{"groupId": g, "role": "backup"})
	_, c, _ := r.addDevice("10.0.0.3", nil)

	// the group's rules apply to a change of role: two mains are refused with the group's own message, nothing is stored
	code, _, raw := r.patchDevice(b.ID, map[string]any{"ha": map[string]any{"role": "main"}})
	if code != 422 || !strings.Contains(fieldsOf(raw), `HA group "g1"`) || !strings.Contains(fieldsOf(raw), "Dev 10.0.0.1") {
		t.Fatalf("two mains: %d %s", code, fieldsOf(raw))
	}
	if r.store.vdcms[b.ID].HARole != "backup" {
		t.Errorf("the refused change was stored")
	}
	// joining a full pair, without a role
	code, _, raw = r.patchDevice(c.ID, map[string]any{"ha": map[string]any{"groupId": g}})
	if code != 422 || !strings.Contains(fieldsOf(raw), "already has a main and a backup") {
		t.Fatalf("%d %s", code, fieldsOf(raw))
	}
	// role standalone on a grouped device means leave the group (both columns), a vacancy stays
	code, got, raw := r.patchDevice(b.ID, map[string]any{"ha": map[string]any{"role": "standalone"}})
	if code != 200 || got.HA.GroupID != nil || got.HA.Role != "standalone" || got.HA.State != "standalone" || raw["warnings"] != nil {
		t.Fatalf("leave: %d %+v %v", code, got.HA, raw["warnings"])
	}
	if r.store.vdcms[a.ID].HAGroupID == nil || r.store.vdcms[a.ID].HARole != "main" {
		t.Error("the partner is not touched")
	}
	// the free slot is the backup now: no role needed
	code, got, _ = r.patchDevice(c.ID, map[string]any{"ha": map[string]any{"groupId": g}})
	if code != 200 || got.HA.Role != "backup" || got.HA.State != "member" {
		t.Fatalf("join: %d %+v", code, got.HA)
	}
	// standalone with a group in one request is a contradiction
	if code, _, _ := r.patchDevice(b.ID, map[string]any{"ha": map[string]any{"groupId": g, "role": "standalone"}}); code != 422 {
		t.Errorf("standalone with a group: %d", code)
	}
	// clearGroup (as before) leaves the group, standalone unless a role is named; with a role it is a declaration
	code, got, _ = r.patchDevice(c.ID, map[string]any{"ha": map[string]any{"clearGroup": true}})
	if code != 200 || got.HA.GroupID != nil || got.HA.Role != "standalone" {
		t.Fatalf("clearGroup: %d %+v", code, got.HA)
	}
	code, got, raw = r.patchDevice(c.ID, map[string]any{"ha": map[string]any{"clearGroup": true, "role": "backup"}})
	w, _ := raw["warnings"].([]any)
	if code != 200 || got.HA.State != "declared" || len(w) != 1 {
		t.Fatalf("clearGroup with a role: %d %+v %v", code, got.HA, raw["warnings"])
	}
	if code, _, _ := r.patchDevice(c.ID, map[string]any{"ha": map[string]any{"clearGroup": true, "groupId": g}}); code != 422 {
		t.Errorf("clearGroup with a group: %d", code)
	}
	// a role alone on an ungrouped device keeps working as today (an implicit pair), with a warning
	code, got, raw = r.patchDevice(b.ID, map[string]any{"ha": map[string]any{"role": "backup"}})
	w, _ = raw["warnings"].([]any)
	if code != 200 || got.HA.GroupID != nil || got.HA.Role != "backup" || got.HA.State != "declared" || len(w) != 1 {
		t.Fatalf("role alone: %d %+v %v", code, got.HA, raw["warnings"])
	}
	// no ha in the body: the membership is untouched, no warning even for a declared device
	code, got, raw = r.patchDevice(b.ID, map[string]any{"name": "renamed"})
	if code != 200 || got.HA.Role != "backup" || raw["warnings"] != nil {
		t.Fatalf("%d %+v %v", code, got.HA, raw["warnings"])
	}
	// unknown group and bad role words
	if code, _, _ := r.patchDevice(b.ID, map[string]any{"ha": map[string]any{"groupId": "nope"}}); code != 422 {
		t.Errorf("unknown group: %d", code)
	}
	if code, _, _ := r.patchDevice(b.ID, map[string]any{"ha": map[string]any{"role": "king"}}); code != 422 {
		t.Errorf("bad role: %d", code)
	}
	// the audit entry carries the membership before and after
	var last string
	r.auth.mu.Lock()
	for _, a := range r.auth.audits {
		if strings.HasPrefix(a, "vdcm.update") {
			last = a
		}
	}
	r.auth.mu.Unlock()
	if !strings.Contains(last, "haRole") {
		t.Errorf("audit: %s", last)
	}
}

// The old request shapes: what the device dialog and scripts sent before still works.
func TestPatchOldShapesStillWork(t *testing.T) {
	r := newRig(t)
	_, a, _ := r.addDevice("10.0.0.1", nil)
	for _, role := range []string{"main", "backup", "member", "spare", "standalone"} {
		if code, got, _ := r.patchDevice(a.ID, map[string]any{"ha": map[string]any{"role": role}}); code != 200 || got.HA.Role != role {
			t.Errorf("role %s: %d %+v", role, code, got.HA)
		}
	}
	// group and role together, as the groups dialog data shaped them
	if code, got, _ := r.patchDevice(a.ID, map[string]any{"ha": map[string]any{"groupId": "g1", "role": "main"}}); code != 200 || got.HA.Role != "main" || got.HA.State != "member" {
		t.Errorf("%d %+v", code, got.HA)
	}
	// the new fields are additive: the old ones are all still there
	rec := r.do("viewer", "GET", "/api/v1/vdcms/"+a.ID, nil)
	var raw map[string]map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &raw)
	for _, k := range []string{"groupId", "role", "state"} {
		if _, ok := raw["ha"][k]; !ok {
			t.Errorf("ha.%s missing: %v", k, raw["ha"])
		}
	}
}

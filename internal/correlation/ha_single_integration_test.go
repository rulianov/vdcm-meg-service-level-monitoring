//go:build integration

package correlation

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The single membership writer, the detection and the confirmation against PostgreSQL
// (docs/DESIGN_HA_SINGLE_PLACE.md).

func (r *rig) host(name string) string {
	r.t.Helper()
	var h string
	if err := r.pool.QueryRow(r.ctx, `SELECT mgmt_host FROM vdcm WHERE id::text=$1`, r.ids[name]).Scan(&h); err != nil {
		r.t.Fatal(err)
	}
	return h
}

// reports sets what the device itself reports (vdcm.ha_info: backup.role and the peer addresses).
func (r *rig) reports(name, role string, peers ...string) {
	r.t.Helper()
	b, _ := json.Marshal(HAInfo{Role: role, Peers: peers})
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET ha_info=$2::jsonb WHERE id::text=$1`, r.ids[name], string(b)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) declare(name, role string) {
	r.t.Helper()
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET ha_role=$2 WHERE id::text=$1`, r.ids[name], role); err != nil {
		r.t.Fatal(err)
	}
}

// place reads the two columns of a device.
func (r *rig) place(name string) (group, role string) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, `SELECT coalesce(ha_group_id::text,''), ha_role FROM vdcm WHERE id::text=$1`, r.ids[name]).Scan(&group, &role); err != nil {
		r.t.Fatal(err)
	}
	return group, role
}

func (r *rig) wantPlace(name, group, role string) {
	r.t.Helper()
	if g, ro := r.place(name); g != group || ro != role {
		r.t.Errorf("%s is in %q as %q, want %q as %q", name, g, ro, group, role)
	}
}

func (r *rig) findSuggestion(t *testing.T, body map[string]any, names ...string) map[string]any {
	t.Helper()
	for _, s := range items(body) {
		got := fmt.Sprint(s["members"])
		all := true
		for _, n := range names {
			all = all && strings.Contains(got, r.ids[n])
		}
		if all && len(s["members"].([]any)) == len(names) {
			return s
		}
	}
	return nil
}

func TestHAMembershipThroughTheGroupEndpoints(t *testing.T) {
	r := newRig(t)
	for _, n := range []string{"a", "b", "c", "d"} {
		r.device(n, "172.16.30.1")
	}
	mux, fa := r.api()
	mem := func(m ...string) []map[string]any {
		var out []map[string]any
		for i := 0; i+1 < len(m); i += 2 {
			out = append(out, map[string]any{"vdcmId": r.ids[m[i]], "role": m[i+1]})
		}
		return out
	}
	pairName := "t" + r.tag + "-pair"

	// A declared role does not make a group; creating the group takes the role it is given and keeps the group id.
	r.declare("a", "backup")
	code, body, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": pairName, "type": "pair", "members": mem("a", "main", "b", "backup")})
	if code != 201 {
		t.Fatalf("create: %d %v", code, body)
	}
	gid := body["id"].(string)
	r.wantPlace("a", gid, "main")
	r.wantPlace("b", gid, "backup")
	if body["warnings"] == nil || len(body["warnings"].([]any)) != 0 {
		t.Errorf("warnings must be an empty list: %v", body["warnings"])
	}

	// Atomic: one bad change in a request stores nothing of it.
	ha := &HAStore{Pool: r.pool}
	_, err := ha.SetMembership(r.ctx, []MembershipChange{{VDCMID: r.ids["c"], Group: gid, Role: "backup"}, {VDCMID: r.ids["d"], Group: gid, Role: "main"}})
	if err == nil {
		t.Fatal("a third device in a full pair was accepted")
	}
	r.wantPlace("c", "", "standalone")
	r.wantPlace("d", "", "standalone")
	r.wantPlace("a", gid, "main")

	// Swap in one request, id stable; a swap in two single-role steps is not possible (it would pass through two mains).
	code, body, _ = call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"members": mem("a", "backup", "b", "main")})
	if code != 200 || body["id"] != gid {
		t.Fatalf("swap: %d %v", code, body)
	}
	r.wantPlace("a", gid, "backup")
	r.wantPlace("b", gid, "main")
	if _, err := ha.SetMembership(r.ctx, []MembershipChange{{VDCMID: r.ids["a"], Role: "main"}}); err == nil || !strings.Contains(err.Error(), pairName) {
		t.Errorf("one role change that makes two mains must name the group: %v", err)
	}

	// Replace a device keeping the slot, the group row and its id: a leaves, c takes the backup slot.
	code, body, _ = call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"members": mem("b", "main", "c", "backup")})
	if code != 200 || body["id"] != gid {
		t.Fatalf("replace: %d %v", code, body)
	}
	r.wantPlace("a", "", "standalone")
	r.wantPlace("c", gid, "backup")

	// Remove: a vacancy, the group stays.
	code, body, _ = call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"members": mem("b", "main")})
	if code != 200 || len(body["members"].([]any)) != 1 {
		t.Fatalf("vacancy: %d %v", code, body)
	}
	r.wantPlace("c", "", "standalone")

	// A device that is in another group is refused (409), a pool refuses main and backup, a pair two mains (422).
	pool := "t" + r.tag + "-pool"
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": pool, "type": "pool", "members": mem("b", "member")}); code != 409 {
		t.Errorf("a device of another group: %d", code)
	}
	if code, body, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": pool, "type": "pool", "members": mem("c", "main")}); code != 422 || !strings.Contains(fmt.Sprint(body["detail"]), "member and spare") {
		t.Errorf("a pool with a main: %d %v", code, body)
	}
	r.wantPlace("c", "", "standalone")

	// A pool end to end: create with members and a spare, add a member, change the spare, validated like a pair.
	code, body, _ = call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": pool, "type": "pool", "members": mem("c", "member", "d", "spare")})
	if code != 201 || body["type"] != "pool" || body["spareTotal"].(float64) != 1 {
		t.Fatalf("pool: %d %v", code, body)
	}
	pid := body["id"].(string)
	code, body, _ = call(t, mux, "PATCH", "/api/v1/ha-groups/"+pid, map[string]any{"members": mem("c", "member", "d", "spare", "a", "member")})
	if code != 200 || len(body["members"].([]any)) != 3 {
		t.Fatalf("pool add: %d %v", code, body)
	}
	r.wantPlace("a", pid, "member")
	if code, _, _ := call(t, mux, "PATCH", "/api/v1/ha-groups/"+pid, map[string]any{"mode": "active_active"}); code != 422 {
		t.Errorf("pool active_active: %d", code)
	}

	// Delete has one meaning: both columns cleared for every device that pointed at the group, removed ones too.
	if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET removed_at=now(), enabled=false WHERE id::text=$1`, r.ids["d"]); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := call(t, mux, "DELETE", "/api/v1/ha-groups/"+pid, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	for _, n := range []string{"a", "c", "d"} {
		r.wantPlace(n, "", "standalone")
	}
	fa.mu.Lock()
	last := len(fa.audit) - 1
	action, before := fa.audit[last], fa.before[last]
	fa.mu.Unlock()
	if !strings.HasPrefix(action, "ha_group.delete") || !strings.Contains(fmt.Sprint(before), r.ids["a"]) {
		t.Errorf("the delete is audited with its members: %s %v", action, before)
	}
	if n := r.count(`SELECT count(*) FROM vdcm WHERE ha_group_id IS NULL AND ha_role <> 'standalone' AND id::text = ANY($1)`, []string{r.ids["a"], r.ids["c"], r.ids["d"]}); n != 0 {
		t.Errorf("%d devices kept a role after the group was deleted", n)
	}
}

func TestHADetectionAndConfirmation(t *testing.T) {
	r := newRig(t)
	for _, n := range []string{"m", "b", "x", "l1", "l2", "mux1", "mux2"} {
		r.device(n, "172.16.31.1")
	}
	mux, fa := r.api()

	// Facts, not a group: the devices report a redundancy pair, one names the other, node_active tells which is active.
	r.reports("m", "Main", r.host("b"))
	r.reports("b", "Backup", r.host("m"))
	_, _ = r.pool.Exec(r.ctx, `UPDATE vdcm SET node_active = (id::text = $1) WHERE id::text IN ($1, $2)`, r.ids["m"], r.ids["b"])
	// Declared only (the lab's MUX 01 / MUX 02): an implicit pair.
	r.declare("mux1", "main")
	r.declare("mux2", "backup")
	// Two Live/Live devices.
	r.reports("l1", "LiveLive", r.host("l2"))
	r.reports("l2", "LiveLive", r.host("l1"))

	body := mustGet(t, mux, "/api/v1/ha-groups/suggestions")
	det := r.findSuggestion(t, body, "m", "b")
	if det == nil {
		t.Fatalf("no suggestion for the reporting pair: %v", body)
	}
	if det["agreed"] != true || det["confirmable"] != true || fmt.Sprint(det["reasons"]) != "[backup_role]" || det["mode"] != "active_standby" {
		t.Errorf("%v", det)
	}
	kinds := map[string]int{}
	for _, e := range det["evidence"].([]any) {
		kinds[e.(map[string]any)["kind"].(string)]++
	}
	if kinds["device_role"] != 2 || kinds["peer"] < 1 || kinds["node_active"] != 2 {
		t.Errorf("evidence %v", det["evidence"])
	}
	dec := r.findSuggestion(t, body, "mux1", "mux2")
	if dec == nil || fmt.Sprint(dec["reasons"]) != "[declared_roles]" || dec["confirmable"] != true || dec["agreed"] != false {
		t.Fatalf("declared pair: %v", dec)
	}
	ll := r.findSuggestion(t, body, "l1", "l2")
	if ll == nil || ll["mode"] != "active_active" || ll["needsRoles"] != true || ll["confirmable"] != false {
		t.Fatalf("live/live pair: %v", ll)
	}

	// Nothing was created by the detection.
	if n := r.count(`SELECT count(*) FROM vdcm WHERE ha_group_id IS NOT NULL AND id::text = ANY($1)`, []string{r.ids["m"], r.ids["b"], r.ids["mux1"], r.ids["mux2"], r.ids["l1"], r.ids["l2"]}); n != 0 {
		t.Fatalf("the monitor created %d memberships by itself", n)
	}
	r.run()
	r.wantPlace("mux1", "", "main")

	// One call confirms it: a real group, detected = true, the roles of the evidence, the name proposed.
	code, g, _ := call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+det["id"].(string)+"/confirm", nil)
	if code != 201 || g["type"] != "pair" || g["detected"] != true || g["name"] != det["name"] {
		t.Fatalf("confirm: %d %v", code, g)
	}
	gid := g["id"].(string)
	r.wantPlace("m", gid, "main")
	r.wantPlace("b", gid, "backup")
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+det["id"].(string)+"/confirm", nil); code != 404 {
		t.Errorf("confirming twice: %d", code)
	}
	if r.findSuggestion(t, mustGet(t, mux, "/api/v1/ha-groups/suggestions"), "m", "b") != nil {
		t.Error("a confirmed pair is proposed again")
	}
	fa.mu.Lock()
	var confirmed bool
	for _, a := range fa.audit {
		confirmed = confirmed || strings.HasPrefix(a, "ha_group.confirm")
	}
	fa.mu.Unlock()
	if !confirmed {
		t.Error("the confirmation is not audited")
	}

	// The declared pair is confirmed with a name of the operator's choice; the roles come from the declaration.
	code, g, _ = call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+dec["id"].(string)+"/confirm", map[string]any{"name": "t" + r.tag + " MUX"})
	if code != 201 || g["name"] != "t"+r.tag+" MUX" {
		t.Fatalf("declared confirm: %d %v", code, g)
	}
	r.wantPlace("mux1", g["id"].(string), "main")
	r.wantPlace("mux2", g["id"].(string), "backup")

	// Live/Live: the roles are the operator's, the mode is proposed. Without them: 422; a name that exists: 409.
	id := ll["id"].(string)
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+id+"/confirm", nil); code != 422 {
		t.Errorf("confirm without roles: %d", code)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+id+"/confirm", map[string]any{"name": "t" + r.tag + " MUX",
		"members": []map[string]any{{"vdcmId": r.ids["l1"], "role": "main"}, {"vdcmId": r.ids["l2"], "role": "backup"}}}); code != 409 {
		t.Errorf("name taken: %d", code)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+id+"/confirm", map[string]any{
		"members": []map[string]any{{"vdcmId": r.ids["x"], "role": "main"}}}); code != 422 {
		t.Errorf("a device that is not in the suggestion: %d", code)
	}
	code, g, _ = call(t, mux, "POST", "/api/v1/ha-groups/suggestions/"+id+"/confirm", map[string]any{
		"name": "t" + r.tag + " LL", "members": []map[string]any{{"vdcmId": r.ids["l1"], "role": "main"}, {"vdcmId": r.ids["l2"], "role": "backup"}}})
	if code != 201 || g["mode"] != "active_active" {
		t.Fatalf("live/live confirm: %d %v", code, g)
	}

	// A confirmed group is never changed by the monitor. A device that reports another peer or role gives a warning in
	// the group, nothing else.
	r.reports("b", "Backup", r.host("x"))
	r.reports("x", "Backup", r.host("b"))
	r.run()
	got := mustGet(t, mux, "/api/v1/ha-groups/"+gid)
	ws := fmt.Sprint(got["warnings"])
	if !strings.Contains(ws, "names x-"+r.tag+" as its redundancy peer, but x-"+r.tag+" is not in this group") {
		t.Errorf("warnings %v", got["warnings"])
	}
	r.reports("b", "Main", r.host("m"))
	got = mustGet(t, mux, "/api/v1/ha-groups/"+gid)
	if ws = fmt.Sprint(got["warnings"]); !strings.Contains(ws, "is backup in this group, but the device reports backup.role Main") {
		t.Errorf("warnings %v", got["warnings"])
	}
	r.wantPlace("b", gid, "backup")
	r.wantPlace("m", gid, "main")
	if r.findSuggestion(t, mustGet(t, mux, "/api/v1/ha-groups/suggestions"), "b", "x") != nil {
		t.Error("a device of a confirmed group is proposed into another group")
	}
	// An operator edit clears detected.
	if code, g, _ = call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"name": "t" + r.tag + " renamed"}); code != 200 || g["detected"] != false {
		t.Errorf("edit: %d %v", code, g)
	}
}

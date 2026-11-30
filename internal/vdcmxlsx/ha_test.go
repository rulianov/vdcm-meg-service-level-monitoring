package vdcmxlsx

import (
	"strings"
	"testing"

	"vdcm-monitor/internal/registry"
)

// The import judges the HA membership of the whole file: every group the file touches must be valid after all rows
// and the stored members are merged, in the dry run and again when it is applied.

var haHeader = []string{"Management host", "HA group", "HA role", "Username", "Password"}

func (r *rig) haImport(rows ...[]string) (int, importResponse) {
	r.t.Helper()
	code, resp, body := r.importFile("admin", "", "a.xlsx", workbook(r.t, append([][]string{haHeader}, rows...)))
	if code != 200 {
		r.t.Fatalf("%d %s", code, body)
	}
	return code, resp
}

func (r *rig) haApply(rows ...[]string) importResponse {
	r.t.Helper()
	code, resp, body := r.importFile("admin", "?dryRun=false&confirm=true", "a.xlsx", workbook(r.t, append([][]string{haHeader}, rows...)))
	if code != 200 || !resp.Applied {
		r.t.Fatalf("apply: %d %s", code, body)
	}
	return resp
}

func errText(p registry.RowPlan) string {
	var out []string
	for _, e := range p.Errors {
		out = append(out, e.Field+": "+e.Message)
	}
	return strings.Join(out, "; ")
}

func (r *rig) placeOf(host string) (group, role string) {
	for _, v := range r.store.vdcms {
		if v.MgmtHost == host {
			if v.HAGroupID != nil {
				group = *v.HAGroupID
			}
			return group, v.HARole
		}
	}
	r.t.Fatalf("no device %s", host)
	return
}

func TestImportJudgesTheWholeGroup(t *testing.T) {
	r := newRig(t)
	for i, h := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"} {
		r.seed("D"+string(rune('1'+i)), h, 8443, "guest", "pw")
	}
	// two mains of one group in two rows: both rows are errors and the message names the group
	_, resp := r.haImport([]string{"10.0.0.1", "Pair A", "main", "", ""}, []string{"10.0.0.2", "Pair A", "main", "", ""})
	for _, n := range []int{2, 3} {
		p := rowOf(resp, n)
		if p.Action != "error" || !strings.Contains(errText(p), `HA group "Pair A"`) || !strings.Contains(errText(p), "one main and one backup") {
			t.Errorf("row %d: %+v", n, p)
		}
	}
	if resp.CanApply || resp.Totals.Error != 2 {
		t.Errorf("%+v", resp.Totals)
	}
	// a third device in a pair finds no slot: it is the row at fault, the other two are fine
	_, resp = r.haImport([]string{"10.0.0.1", "Pair A", "main", "", ""}, []string{"10.0.0.2", "Pair A", "backup", "", ""}, []string{"10.0.0.3", "Pair A", "", "", ""})
	if p := rowOf(resp, 4); p.Action != "error" || !strings.Contains(errText(p), "already has a main and a backup") {
		t.Errorf("row 4: %+v", p)
	}
	for _, n := range []int{2, 3} {
		if p := rowOf(resp, n); p.Action != "update" {
			t.Errorf("row %d: %+v", n, p)
		}
	}
	// named roles on three: the pair is too big, all three are named
	_, resp = r.haImport([]string{"10.0.0.1", "Pair A", "main", "", ""}, []string{"10.0.0.2", "Pair A", "backup", "", ""}, []string{"10.0.0.3", "Pair A", "backup", "", ""})
	for _, n := range []int{2, 3, 4} {
		if p := rowOf(resp, n); p.Action != "error" || !strings.Contains(errText(p), "at most two members") {
			t.Errorf("row %d: %+v", n, p)
		}
	}
	// a member role in a pair, and a main in a pool group is checked the same way (a pair here)
	if _, resp = r.haImport([]string{"10.0.0.1", "Pair A", "member", "", ""}); rowOf(resp, 2).Action != "error" {
		t.Errorf("%+v", rowOf(resp, 2))
	}
	// the valid pair applies, and what the dry run said is what is stored
	_, resp = r.haImport([]string{"10.0.0.1", "Pair A", "main", "", ""}, []string{"10.0.0.2", "Pair A", "backup", "", ""})
	if resp.Totals.Update != 2 || resp.Totals.Error != 0 || !resp.CanApply {
		t.Fatalf("%+v", resp.Totals)
	}
	r.haApply([]string{"10.0.0.1", "Pair A", "main", "", ""}, []string{"10.0.0.2", "Pair A", "backup", "", ""})
	if g, role := r.placeOf("10.0.0.1"); g != "g-1" || role != "main" {
		t.Errorf("%q %q", g, role)
	}
	if g, role := r.placeOf("10.0.0.2"); g != "g-1" || role != "backup" {
		t.Errorf("%q %q", g, role)
	}
	// a stored member counts: a second main against the stored one is refused although the file has a single row
	_, resp = r.haImport([]string{"10.0.0.3", "Pair A", "main", "", ""})
	if p := rowOf(resp, 2); p.Action != "error" || !strings.Contains(errText(p), "Pair A") {
		t.Errorf("%+v", p)
	}
	// the swap of main and backup is one change in the file: valid as a whole, although each row alone would clash
	_, resp = r.haImport([]string{"10.0.0.1", "Pair A", "backup", "", ""}, []string{"10.0.0.2", "Pair A", "main", "", ""})
	if resp.Totals.Update != 2 || resp.Totals.Error != 0 {
		t.Fatalf("swap: %+v %+v", resp.Totals, resp.Rows)
	}
	r.haApply([]string{"10.0.0.1", "Pair A", "backup", "", ""}, []string{"10.0.0.2", "Pair A", "main", "", ""})
	if _, role := r.placeOf("10.0.0.1"); role != "backup" {
		t.Errorf("swap: %q", role)
	}
	if _, role := r.placeOf("10.0.0.2"); role != "main" {
		t.Errorf("swap: %q", role)
	}
	// the same file again is a no-op
	if _, resp = r.haImport([]string{"10.0.0.1", "Pair A", "backup", "", ""}, []string{"10.0.0.2", "Pair A", "main", "", ""}); resp.Totals.Unchanged != 2 {
		t.Errorf("a round trip is a no-op: %+v", resp.Totals)
	}
}

func TestImportStandaloneWithAGroupIsAnError(t *testing.T) {
	r := newRig(t)
	r.seed("D1", "10.0.0.1", 8443, "guest", "pw")
	_, resp := r.haImport([]string{"10.0.0.1", "Pair A", "standalone", "", ""})
	p := rowOf(resp, 2)
	if p.Action != "error" || p.Errors[0].Field != "ha_role" || !strings.Contains(p.Errors[0].Message, "standalone") {
		t.Errorf("update: %+v", p)
	}
	// also for a row that creates a device
	_, resp = r.haImport([]string{"10.0.0.9", "Pair A", "standalone", "guest", "pw"})
	if p := rowOf(resp, 2); p.Action != "error" || p.Errors[0].Field != "ha_role" {
		t.Errorf("create: %+v", p)
	}
}

func TestImportRoleOnlyWarnsAndStandaloneLeaves(t *testing.T) {
	r := newRig(t)
	r.seed("D1", "10.0.0.1", 8443, "guest", "pw")
	r.seed("D2", "10.0.0.2", 8443, "guest", "pw")
	// a role without a group: accepted (an implicit pair), with a warning on the row
	_, resp := r.haImport([]string{"10.0.0.1", "", "main", "", ""})
	p := rowOf(resp, 2)
	if p.Action != "update" || len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "not in an HA group") {
		t.Fatalf("%+v", p)
	}
	r.haApply([]string{"10.0.0.1", "", "main", "", ""})
	if g, role := r.placeOf("10.0.0.1"); g != "" || role != "main" {
		t.Errorf("%q %q", g, role)
	}
	// the same row for a device that is declared already: nothing to say
	if _, resp = r.haImport([]string{"10.0.0.1", "", "main", "", ""}); rowOf(resp, 2).Action != "unchanged" || len(rowOf(resp, 2).Warnings) != 0 {
		t.Errorf("%+v", rowOf(resp, 2))
	}
	// a group with no role: the free slot, named in the plan; a declared role is kept when it fits
	_, resp = r.haImport([]string{"10.0.0.1", "Pair A", "", "", ""}, []string{"10.0.0.2", "Pair A", "", "", ""})
	p1, p2 := rowOf(resp, 2), rowOf(resp, 3)
	if resp.Totals.Error != 0 || !hasChange(p2, "ha_role", "backup") || hasChange(p1, "ha_role", "") {
		t.Fatalf("%+v %+v", p1, p2)
	}
	r.haApply([]string{"10.0.0.1", "Pair A", "", "", ""}, []string{"10.0.0.2", "Pair A", "", "", ""})
	if _, role := r.placeOf("10.0.0.1"); role != "main" {
		t.Errorf("declared main stays main: %q", role)
	}
	if g, role := r.placeOf("10.0.0.2"); g != "g-1" || role != "backup" {
		t.Errorf("free slot: %q %q", g, role)
	}
	// role standalone, no group cell: the device leaves its group (both columns), shown in the plan with a warning
	_, resp = r.haImport([]string{"10.0.0.2", "", "standalone", "", ""})
	p = rowOf(resp, 2)
	if p.Action != "update" || !hasChange(p, "ha_group", "") || !hasChange(p, "ha_role", "standalone") || len(p.Warnings) == 0 {
		t.Fatalf("%+v", p)
	}
	r.haApply([]string{"10.0.0.2", "", "standalone", "", ""})
	if g, role := r.placeOf("10.0.0.2"); g != "" || role != "standalone" {
		t.Errorf("left: %q %q", g, role)
	}
	// a blank group cell and a blank role cell keep everything
	if _, resp = r.haImport([]string{"10.0.0.1", "", "", "", ""}); rowOf(resp, 2).Action != "unchanged" {
		t.Errorf("%+v", rowOf(resp, 2))
	}
}

func hasChange(p registry.RowPlan, field, to string) bool {
	for _, c := range p.Changes {
		if c.Field == field && c.To == to {
			return true
		}
	}
	return false
}

func TestImportCreatesIntoAGroup(t *testing.T) {
	r := newRig(t)
	r.seed("D1", "10.0.0.1", 8443, "guest", "pw")
	// a new device joins the group of a stored one: the free slot; a second new one is one too many
	_, resp := r.haImport([]string{"10.0.0.1", "Pair A", "main", "", ""}, []string{"10.0.0.8", "Pair A", "", "guest", "pw"})
	if resp.Totals.Create != 1 || resp.Totals.Update != 1 || resp.Totals.Error != 0 {
		t.Fatalf("%+v %+v", resp.Totals, resp.Rows)
	}
	_, resp = r.haImport([]string{"10.0.0.1", "Pair A", "main", "", ""}, []string{"10.0.0.8", "Pair A", "", "guest", "pw"}, []string{"10.0.0.9", "Pair A", "", "guest", "pw"})
	if p := rowOf(resp, 4); p.Action != "error" {
		t.Errorf("the third: %+v", p)
	}
	r.haApply([]string{"10.0.0.1", "Pair A", "main", "", ""}, []string{"10.0.0.8", "Pair A", "", "guest", "pw"})
	if g, role := r.placeOf("10.0.0.8"); g != "g-1" || role != "backup" {
		t.Errorf("%q %q", g, role)
	}
	// two new devices that both say main
	_, resp = r.haImport([]string{"10.0.0.5", "Pair A", "main", "guest", "pw"}, []string{"10.0.0.6", "Pair A", "main", "guest", "pw"})
	if resp.Totals.Error != 2 {
		t.Errorf("%+v", resp.Totals)
	}
}

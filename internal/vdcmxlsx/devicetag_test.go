package vdcmxlsx

import (
	"context"
	"slices"
	"strings"
	"testing"

	"vdcm-monitor/internal/registry"
)

func (r *rig) retag(v *registry.VDCM, product string, tags ...string) {
	r.t.Helper()
	if _, err := r.store.Update(context.Background(), v.ID, registry.Patch{Tags: &tags, Product: &product}); err != nil {
		r.t.Fatal(err)
	}
}

func colIndex(t *testing.T, header []string, h string) int {
	t.Helper()
	for i, c := range header {
		if c == h {
			return i
		}
	}
	t.Fatalf("no column %q in %v", h, header)
	return -1
}

func hasColumn(header []string, h string) bool { return slices.Contains(header, h) }

func TestExportAndTemplateHaveTagsAndProductButNoLocation(t *testing.T) {
	r := newRig(t)
	a := r.seed("Tagged", "10.0.0.1", 8443, "guest", "pw")
	r.seed("Plain", "10.0.0.2", 8443, "guest", "pw")
	r.retag(a, registry.ProductMEG, "Dallas", "lab")

	rows := cellsOf(t, r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx", nil, "").Body.Bytes(), sheetName)
	if hasColumn(rows[0], "Location") {
		t.Errorf("the Location column is gone: %v", rows[0])
	}
	ti, pi := colIndex(t, rows[0], "Tags"), colIndex(t, rows[0], "Product")
	cell := func(row []string, i int) string {
		if i < len(row) {
			return row[i]
		}
		return ""
	}
	if cell(rows[1], ti) != "Dallas; lab" || cell(rows[1], pi) != "meg" {
		t.Errorf("a tagged MEG: %v", rows[1])
	}

	tpl := cellsOf(t, r.do("viewer", "GET", "/api/v1/vdcms/import-template.xlsx", nil, "").Body.Bytes(), sheetName)
	colIndex(t, tpl[0], "Tags")
	colIndex(t, tpl[0], "Product")
	if hasColumn(tpl[0], "Location") {
		t.Errorf("the template has no Location column: %v", tpl[0])
	}
	readme := cellsOf(t, r.do("viewer", "GET", "/api/v1/vdcms/import-template.xlsx", nil, "").Body.Bytes(), readmeSheet)
	var documented int
	for _, row := range readme {
		if len(row) > 0 && (row[0] == "Tags" || row[0] == "Product") {
			documented++
		}
		if len(row) > 0 && row[0] == "Location" {
			t.Error("the Read me sheet no longer describes Location")
		}
	}
	if documented != 2 {
		t.Errorf("the Read me sheet should describe Tags and Product: %d", documented)
	}
}

func TestExportFiltersByTagCaseInsensitivelyAndProduct(t *testing.T) {
	r := newRig(t)
	a := r.seed("A", "10.0.0.1", 8443, "guest", "pw")
	b := r.seed("B", "10.0.0.2", 8443, "guest", "pw")
	r.seed("C", "10.0.0.3", 8443, "guest", "pw")
	r.retag(a, registry.ProductVDCM, "Dallas")
	r.retag(b, registry.ProductMEG, "dallas", "x")
	names := func(q string) string {
		rows := cellsOf(t, r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx"+q, nil, "").Body.Bytes(), sheetName)
		var out []string
		for _, row := range rows[1:] {
			out = append(out, row[0])
		}
		return strings.Join(out, ",")
	}
	for q, want := range map[string]string{
		"": "A,B,C", "?tag=DALLAS": "A,B", "?tag=x": "B", "?tag=x&tag=nope": "B", "?tag=nope&tag=Dallas": "A,B", "?tag=nope": "", "?product=meg": "B", "?tag=dallas&product=vdcm": "A",
	} {
		if got := names(q); got != want {
			t.Errorf("%s: %q, want %q", q, got, want)
		}
	}
	if rec := r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx?product=router", nil, ""); rec.Code != 400 {
		t.Errorf("unknown product: %d", rec.Code)
	}
}

// An export imported again changes nothing, and the tags and products survive it.
func TestExportImportsBackUnchanged(t *testing.T) {
	r := newRig(t)
	a := r.seed("A", "10.0.0.1", 8443, "guest", "pw")
	b := r.seed("B", "10.0.0.2", 8443, "guest", "pw")
	r.seed("C", "10.0.0.3", 8443, "guest", "pw")
	r.retag(a, registry.ProductMEG, "Dallas", "Edge Site 1")
	r.retag(b, registry.ProductVDCM)

	file := r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx", nil, "").Body.Bytes()
	p, err := Parse("e.xlsx", file)
	if err != nil {
		t.Fatal(err)
	}
	if got := *p.Records[0].Tags; !slices.Equal(got, []string{"Dallas", "Edge Site 1"}) || *p.Records[0].Product != "meg" || len(*p.Records[1].Tags) != 0 {
		t.Fatalf("parsed: %+v %+v", p.Records[0], p.Records[1])
	}
	code, resp, raw := r.importFile("admin", "", "e.xlsx", file)
	if code != 200 || resp.Totals.Unchanged != 3 || resp.Totals.Update != 0 || resp.Totals.Error != 0 {
		t.Fatalf("an export must import back unchanged: %d %s", code, raw)
	}
}

func TestImportSetsNormalisedTagsAndProduct(t *testing.T) {
	r := newRig(t)
	r.seed("A", "10.0.0.1", 8443, "guest", "pw")
	r.seed("B", "10.0.0.2", 8443, "guest", "pw")

	hdr := append(append([]string{}, header...), "Product")
	data := workbook(t, [][]string{
		hdr,
		{"", "10.0.0.1", "", "", "  Dallas ; dallas,Edge   Site 1;; lab|LAB ", "", "", "", "MEG"}, // A: normalised, becomes a MEG
		{"", "10.0.0.2", "", "", "lab", "", "", "", ""},                                           // B: unchanged tags, blank product keeps it
		{"New", "10.9.9.9", "", "", "Austin", "pinned", "guest", "pw", "meg"},                     // created with a tag
	})
	code, plan, raw := r.importFile("admin", "", "a.xlsx", data)
	if code != 200 || !plan.CanApply || plan.Totals.Create != 1 || plan.Totals.Update != 1 || plan.Totals.Unchanged != 1 {
		t.Fatalf("%d %s", code, raw)
	}
	var got []string
	for _, c := range rowOf(plan, 2).Changes {
		got = append(got, c.Field+":"+c.From+">"+c.To)
	}
	if strings.Join(got, " ") != "tags:lab>Dallas; Edge Site 1; lab product:vdcm>meg" {
		t.Errorf("row 2 changes: %q", got)
	}
	if code, resp, raw := r.importFile("admin", "?dryRun=false&confirm=true&planId="+plan.PlanID, "a.xlsx", data); code != 200 || !resp.Applied {
		t.Fatalf("%d %s", code, raw)
	}
	byHost := map[string]registry.VDCM{}
	for _, v := range r.store.vdcms {
		byHost[v.MgmtHost] = *v
	}
	want := map[string]string{"10.0.0.1": "Dallas|Edge Site 1|lab|meg", "10.0.0.2": "lab|vdcm", "10.9.9.9": "Austin|meg"}
	for host, w := range want {
		v := byHost[host]
		if g := strings.Join(append(append([]string{}, v.Tags...), v.Product), "|"); g != w {
			t.Errorf("%s: %q, want %q", host, g, w)
		}
	}
}

func TestImportTagLimitsAreRowErrors(t *testing.T) {
	r := newRig(t)
	r.seed("A", "10.0.0.1", 8443, "guest", "pw")
	var many []string
	for i := 0; i < 21; i++ {
		many = append(many, "t"+strings.Repeat("x", i))
	}
	data := workbook(t, [][]string{
		header,
		{"", "10.0.0.1", "", "", strings.Repeat("y", 41), "", "", ""},
		{"N", "10.8.8.8", "", "", strings.Join(many, ";"), "pinned", "guest", "pw"},
		{"M", "10.8.8.9", "", "", strings.Repeat("é", 40), "pinned", "guest", "pw"},
	})
	code, plan, raw := r.importFile("admin", "", "a.xlsx", data)
	if code != 200 || plan.CanApply || plan.Totals.Error != 2 || plan.Totals.Create != 1 {
		t.Fatalf("%d %s", code, raw)
	}
	for row, msg := range map[int]string{2: "at most 40 characters", 3: "at most 20 tags"} {
		if e := rowOf(plan, row).Errors; len(e) != 1 || e[0].Field != "tags" || !strings.Contains(e[0].Message, msg) {
			t.Errorf("row %d: %+v, want %q", row, e, msg)
		}
	}
}

// An old sheet that still has a Location column is read: the column is ignored with a warning, nothing fails.
func TestImportIgnoresALegacyLocationColumnWithAWarning(t *testing.T) {
	r := newRig(t)
	r.seed("A", "10.0.0.1", 8443, "guest", "pw")
	hdr := append(append([]string{}, header...), "Location")
	data := workbook(t, [][]string{
		hdr,
		{"", "10.0.0.1", "", "", "lab", "", "", "", "Dallas"},
		{"N", "10.8.8.8", "", "", "", "pinned", "guest", "pw", "Austin"},
	})
	code, plan, raw := r.importFile("admin", "", "old.xlsx", data)
	if code != 200 || !plan.CanApply || plan.Totals.Error != 0 || plan.Totals.Create != 1 || plan.Totals.Unchanged != 1 {
		t.Fatalf("%d %s", code, raw)
	}
	var warned bool
	for _, w := range plan.Warnings {
		if strings.Contains(w, `"Location"`) && strings.Contains(w, "ignored") && strings.Contains(w, "Tags") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("a warning names the Location column and points at Tags: %v", plan.Warnings)
	}
	if !slices.Contains(plan.Columns.Ignored, "Location") || slices.Contains(plan.Columns.Recognized, "Location") {
		t.Errorf("columns: %+v", plan.Columns)
	}
}

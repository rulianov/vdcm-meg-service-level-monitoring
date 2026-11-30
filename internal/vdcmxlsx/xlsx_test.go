package vdcmxlsx

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/textproto"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"vdcm-monitor/internal/registry"
)

// ---- helpers ----------------------------------------------------------------

// workbook builds an .xlsx with the given rows on the sheet "Devices".
func workbook(t testing.TB, rows [][]string, mod ...func(f *excelize.File)) []byte {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	if err := f.SetSheetName("Sheet1", sheetName); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		for j, v := range r {
			if v == "" {
				continue
			}
			cell, _ := excelize.CoordinatesToCellName(j+1, i+1)
			if err := f.SetCellStr(sheetName, cell, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, m := range mod {
		m(f)
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func upload(t testing.TB, filename string, data []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, filename))
	h.Set("Content-Type", "application/octet-stream")
	pw, _ := mw.CreatePart(h)
	_, _ = pw.Write(data)
	_ = mw.Close()
	return buf.Bytes(), mw.FormDataContentType()
}

func (r *rig) importFile(role, query, filename string, data []byte) (int, importResponse, string) {
	r.t.Helper()
	body, ct := upload(r.t, filename, data)
	rec := r.do(role, "POST", "/api/v1/vdcms/import"+query, body, ct)
	var resp importResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec.Code, resp, rec.Body.String()
}

var header = []string{"Name", "Management host", "REST port", "Enabled", "Tags", "TLS mode", "Username", "Password"}

func rowOf(resp importResponse, n int) registry.RowPlan {
	for _, r := range resp.Rows {
		if r.Row == n {
			return r
		}
	}
	return registry.RowPlan{}
}

func cellsOf(t *testing.T, data []byte, sheet string) [][]string {
	t.Helper()
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := f.GetRows(sheet)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// ---- export -----------------------------------------------------------------

func TestExportNeverContainsSecrets(t *testing.T) {
	r := newRig(t)
	r.seed("Source 01", "10.0.0.1", 8443, "guest", "very-secret-pass")
	v := r.seed("Source 02", "10.0.0.2", 8443, "guest2", "another-secret-pass")
	enc, _ := r.keys.Encrypt("priv-secret-pass")
	pu := "admin"
	_, _ = r.store.Update(nil, v.ID, registry.Patch{Priv: &registry.CredPatch{Username: &pu, SecretEnc: &enc}}) //nolint:staticcheck

	rec := r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx", nil, "")
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, "vdcms-20261106-103000.xlsx") {
		t.Fatalf("file name: %q", got)
	}
	// Look into every part of the workbook, not just the cells.
	zr, err := zipEntries(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range zr {
		for _, secret := range []string{"very-secret-pass", "another-secret-pass", "priv-secret-pass", "k1:"} {
			if strings.Contains(content, secret) {
				t.Fatalf("%s contains %q", name, secret)
			}
		}
	}

	rows := cellsOf(t, rec.Body.Bytes(), sheetName)
	if len(rows) != 3 {
		t.Fatalf("rows: %v", rows)
	}
	idx := map[string]int{}
	for i, h := range rows[0] {
		idx[h] = i
	}
	for _, h := range []string{"Name", "Management host", "REST port", "Enabled", "Tags", "TLS mode", "TLS fingerprint", "Metrics service port",
		"Metrics host port", "HA group", "HA role", "Username", "Password (write only)", "Privileged username", "Privileged password (write only)",
		"Device name (read-only)", "Software version (read-only)", "Health (read-only)", "REST reachability (read-only)", "Last discovery (read-only)"} {
		if _, ok := idx[h]; !ok {
			t.Errorf("missing column %q in %v", h, rows[0])
		}
	}
	row := rows[2]
	cell := func(h string) string {
		if i := idx[h]; i < len(row) {
			return row[i]
		}
		return ""
	}
	if cell("Management host") != "10.0.0.2" || cell("Username") != "guest2" || cell("Privileged username") != "admin" ||
		cell("Device name (read-only)") != "dev-Source 02" || cell("Enabled") != "TRUE" || cell("Tags") != "lab" || cell("REST port") != "8443" {
		t.Fatalf("row: %v", row)
	}
	for _, h := range []string{"Password (write only)", "Privileged password (write only)"} {
		for _, rr := range rows[1:] {
			if i := idx[h]; i < len(rr) && rr[i] != "" {
				t.Fatalf("%s must be empty: %q", h, rr[i])
			}
		}
	}
	if got := cellsOf(t, rec.Body.Bytes(), readmeSheet); len(got) < 15 {
		t.Fatalf("the Read me sheet is missing: %v", got)
	}
}

func TestExportGuardsAgainstFormulaInjection(t *testing.T) {
	r := newRig(t)
	for i, name := range []string{`=HYPERLINK("http://evil","x")`, "+1+1", "-2", "@SUM(A1)", "\t=1", "plain"} {
		r.seed(name, fmt.Sprintf("10.0.1.%d", i+1), 8443, "=cmd|' /C calc'!A0", "pw")
	}
	rec := r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx", nil, "")
	f, err := excelize.OpenReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for row := 2; row <= 7; row++ {
		for c := 1; c <= len(columns); c++ {
			cell, _ := excelize.CoordinatesToCellName(c, row)
			v, _ := f.GetCellValue(sheetName, cell)
			if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
				t.Fatalf("%s starts with a formula character: %q", cell, v)
			}
			if fm, _ := f.GetCellFormula(sheetName, cell); fm != "" {
				t.Fatalf("%s is a formula: %q", cell, fm)
			}
			if v != "" {
				if tp, _ := f.GetCellType(sheetName, cell); tp == excelize.CellTypeFormula {
					t.Fatalf("%s has the formula type", cell)
				}
			}
		}
	}
	if v, _ := f.GetCellValue(sheetName, "A2"); v != `'=HYPERLINK("http://evil","x")` {
		t.Fatalf("A2 = %q", v)
	}
	if v, _ := f.GetCellValue(sheetName, "A7"); v != "plain" {
		t.Fatalf("an ordinary value must not be altered: %q", v)
	}

	// The apostrophe is removed again on import, so the export round-trips.
	p, err := Parse("e.xlsx", rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if got := *p.Records[0].Name; got != `=HYPERLINK("http://evil","x")` {
		t.Fatalf("round trip: %q", got)
	}
	if p.Records[4].Name != nil || len(p.Records[4].DeclaredIssues) == 0 {
		t.Fatalf("a control character in a value is refused on import: %+v", p.Records[4])
	}
}

func TestTemplate(t *testing.T) {
	r := newRig(t)
	rec := r.do("viewer", "GET", "/api/v1/vdcms/import-template.xlsx", nil, "")
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/vnd.openxmlformats") {
		t.Fatalf("%d %s", rec.Code, rec.Header())
	}
	rows := cellsOf(t, rec.Body.Bytes(), sheetName)
	if len(rows) != 2 || rows[1][1] != "192.0.2.10" {
		t.Fatalf("header and one example row expected: %v", rows)
	}
	f, _ := excelize.OpenReader(bytes.NewReader(rec.Body.Bytes()))
	defer f.Close()
	dvs, err := f.GetDataValidations(sheetName)
	if err != nil || len(dvs) < 5 {
		t.Fatalf("validations: %d %v", len(dvs), err)
	}
	var enabled bool
	for _, dv := range dvs {
		if dv.Sqref == "D2:D2001" && strings.Contains(dv.Formula1, "TRUE") && strings.Contains(dv.Formula1, "FALSE") {
			enabled = true
		}
	}
	if !enabled {
		t.Fatalf("no TRUE/FALSE list on the Enabled column: %+v", dvs)
	}
	// The example is not importable as it stands (no password), so it cannot register a made-up device.
	p, err := Parse("t.xlsx", rec.Body.Bytes())
	if err != nil || len(p.Records) != 1 {
		t.Fatalf("%v", err)
	}
	if code, resp, _ := r.importFile("admin", "", "t.xlsx", rec.Body.Bytes()); code != 200 || resp.Totals.Error != 1 || resp.CanApply {
		t.Fatalf("the example row alone must be an error: %d %+v", code, resp.Totals)
	}
}

// ---- parsing ----------------------------------------------------------------

func TestParse(t *testing.T) {
	t.Run("recognises aliases, ignores read-only columns, warns about unknown ones", func(t *testing.T) {
		data := workbook(t, [][]string{
			{"Host", "port", "ENABLED", "Site", "Device name (read-only)", "Password (write only)", "tags"},
			{"Edge-1.Example", "8444.0", "no", "Paris", "x", " p w ", "a; b,c|a"},
			{"", "", "", "", "", "", ""},
			{"10.0.0.9", "", "", "", "", "", ""},
		})
		p, err := Parse("a.xlsx", data)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Records) != 2 || p.Records[0].Row != 2 || p.Records[1].Row != 4 {
			t.Fatalf("blank rows are skipped, row numbers are the sheet's: %+v", p.Records)
		}
		r := p.Records[0]
		if r.Host != "Edge-1.Example" || *r.RESTPort != 8444 || *r.Enabled || *r.ReadPassword != " p w " ||
			strings.Join(*r.Tags, "|") != "a|b|c|a" {
			t.Fatalf("%+v", r)
		}
		if len(p.Unknown) != 1 || p.Unknown[0] != "Site" || len(p.Ignored) != 1 || len(p.Warnings) != 1 {
			t.Fatalf("unknown %v ignored %v warnings %v", p.Unknown, p.Ignored, p.Warnings)
		}
		if p.Records[1].RESTPort != nil || p.Records[1].Enabled != nil || p.Records[1].Name != nil {
			t.Fatalf("blank cells mean not given: %+v", p.Records[1])
		}
	})

	t.Run("bad cell values become row issues", func(t *testing.T) {
		data := workbook(t, [][]string{{"Management host", "REST port", "Enabled", "Name"}, {"10.0.0.1", "eighty", "maybe", "a\nb"}})
		p, err := Parse("a.xlsx", data)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(p.Records[0].DeclaredIssues); got != 3 {
			t.Fatalf("%+v", p.Records[0].DeclaredIssues)
		}
	})

	t.Run("formulas are refused", func(t *testing.T) {
		data := workbook(t, [][]string{{"Management host", "Name"}, {"10.0.0.1", ""}}, func(f *excelize.File) {
			_ = f.SetCellValue(sheetName, "B2", "xy")
			_ = f.SetCellFormula(sheetName, "B2", `"x"&"y"`)
		})
		p, err := Parse("a.xlsx", data)
		if err != nil {
			t.Fatal(err)
		}
		if p.Records[0].Name != nil || len(p.Records[0].DeclaredIssues) != 1 || !strings.Contains(p.Records[0].DeclaredIssues[0].Message, "formula") {
			t.Fatalf("%+v", p.Records[0])
		}
	})

	// A formula that was never calculated (files written by scripts) has no cached value: it must still be refused,
	// not read as a blank cell (a blank Tags cell clears the tags; a blank password keeps the stored one). Also when it
	// is the last cell of its row.
	t.Run("formulas without a cached value are refused", func(t *testing.T) {
		data := workbook(t, [][]string{{"Management host", "Tags", "Name", "Password"}, {"10.0.0.1", "", "D1"}, {"10.0.0.2", "lab", "D2"}},
			func(f *excelize.File) {
				_ = f.SetCellFormula(sheetName, "B2", `"a;"&"b"`)
				_ = f.SetCellFormula(sheetName, "D3", `"p"&"w"`)
			})
		p, err := Parse("a.xlsx", data)
		if err != nil {
			t.Fatal(err)
		}
		for i, col := range []string{registry.ColTags, registry.ColPassword} {
			is := p.Records[i].DeclaredIssues
			if len(is) != 1 || is[0].Field != col || !strings.Contains(is[0].Message, "formula") {
				t.Errorf("record %d: %+v", i, p.Records[i])
			}
		}
		if p.Records[1].ReadPassword != nil {
			t.Errorf("the formula became a password")
		}
	})

	// A hand-written semicolon file with "Austin;meg" in the Tags cell has one field more than the header: the extra
	// value is ignored, which must not happen silently.
	t.Run("values in columns without a header are reported", func(t *testing.T) {
		p, err := Parse("a.csv", []byte("Name;Management host;Tags\nA;10.0.0.1;Austin, meg\nB;10.0.0.2;Austin;meg\nC;10.0.0.3;x;;\n"))
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Records) != 3 || len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "row 3:") ||
			!strings.Contains(p.Warnings[0], "without a header") {
			t.Fatalf("%d records, warnings %q", len(p.Records), p.Warnings)
		}
		if got := *p.Records[1].Tags; len(got) != 1 || got[0] != "Austin" {
			t.Errorf("tags %q", got)
		}
		// an export read back has none
		p, err = Parse("a.csv", []byte("Name,Management host,,Tags\nA,10.0.0.1,,lab\n"))
		if err != nil || len(p.Warnings) != 0 {
			t.Fatalf("%v %q", err, p.Warnings)
		}
	})

	t.Run("csv with BOM and semicolons", func(t *testing.T) {
		csv := "\xEF\xBB\xBFName;Management host;REST port;Tags\r\nA;10.0.0.1;8443;x,y\r\n\r\nB;10.0.0.2;;\r\n"
		p, err := Parse("list.CSV", []byte(csv))
		if err != nil {
			t.Fatal(err)
		}
		if p.Format != "csv" || len(p.Records) != 2 || *p.Records[0].Name != "A" || len(*p.Records[0].Tags) != 2 || p.Records[1].Row != 4 {
			t.Fatalf("%+v", p)
		}
		if len(*p.Records[1].Tags) != 0 {
			t.Fatal("a blank tags cell in a file with a tags column clears the tags")
		}
	})

	t.Run("file level errors", func(t *testing.T) {
		long := [][]string{{"Management host"}}
		for i := 0; i < MaxRows+1; i++ {
			long = append(long, []string{fmt.Sprintf("h%d.example", i)})
		}
		for name, c := range map[string]struct {
			file string
			data []byte
		}{
			"wrong extension":     {"a.txt", []byte("x")},
			"xls":                 {"a.xlsx", append([]byte{0xD0, 0xCF, 0x11, 0xE0}, 'x')},
			"not a zip":           {"a.xlsx", []byte("hello")},
			"broken zip":          {"a.xlsx", []byte("PK\x03\x04garbage")},
			"empty csv":           {"a.csv", nil},
			"binary csv":          {"a.csv", []byte("a,b\x00\n1,2")},
			"no host column":      {"a.xlsx", workbook(t, [][]string{{"Name"}, {"x"}})},
			"duplicate column":    {"a.xlsx", workbook(t, [][]string{{"Host", "Management host"}, {"a", "b"}})},
			"header only":         {"a.xlsx", workbook(t, [][]string{{"Management host"}})},
			"too many rows":       {"a.xlsx", workbook(t, long)},
			"larger than 5 MB":    {"a.csv", bytes.Repeat([]byte("a,b\n"), MaxFileBytes/4+10)},
			"cell longer than ok": {"a.csv", []byte("Management host\n" + strings.Repeat("x", 10))},
		} {
			p, err := Parse(c.file, c.data)
			if name == "cell longer than ok" {
				if err != nil || p == nil {
					t.Errorf("%s: %v", name, err)
				}
				continue
			}
			var fe *FileError
			if err == nil || !asFileError(err, &fe) {
				t.Errorf("%s: want a FileError, got %v", name, err)
			}
		}
	})
}

func asFileError(err error, target **FileError) bool {
	fe, ok := err.(*FileError)
	*target = fe
	return ok
}

// ---- import: dry run --------------------------------------------------------

func TestDryRunPlansWithoutWriting(t *testing.T) {
	r := newRig(t)
	r.seed("Keep me", "10.0.0.1", 8443, "guest", "old-secret")
	r.seed("Rename me", "Edge.Example", 8443, "guest", "old-secret")
	r.seed("Same", "10.0.0.3", 8443, "guest", "old-secret")
	r.seed("Not in the file", "10.0.0.4", 8443, "guest", "old-secret")
	data := workbook(t, [][]string{
		header,
		{"Brand new", "10.9.9.9", "", "TRUE", "new; lab", "insecure", "guest", "new-secret-pw"}, // 2 create
		{"Renamed", "edge.example", "8443", "FALSE", "lab", "", "", ""},                         // 3 update (case-insensitive match)
		{"Same", "10.0.0.3", "8443", "TRUE", "lab", "pinned", "guest", ""},                      // 4 unchanged
		{"Dup", "10.9.9.9", "", "", "", "", "", ""},                                             // 5 duplicate of row 2
		{"Bad port", "10.7.7.7", "70000", "", "", "", "u", "p"},                                 // 6 error
		{"Bad host", "http://x", "", "", "", "", "u", "p"},                                      // 7 error
		{"No cred", "10.8.8.8", "", "", "", "", "", ""},                                         // 8 error
		{"Blocked", "169.254.169.254", "", "", "", "insecure", "u", "p"},                        // 9 error
		{"", "10.0.0.1", "", "", "lab", "", "", "rotated-secret"},                               // 10 update: password only
	})
	before := fmt.Sprint(r.store.vdcms, r.store.creds)
	code, resp, raw := r.importFile("admin", "", "list.xlsx", data)
	if code != 200 || !resp.DryRun || resp.Applied {
		t.Fatalf("%d %s", code, raw)
	}
	if fmt.Sprint(r.store.vdcms, r.store.creds) != before || r.store.batches != 0 || r.changes != 0 || len(r.auth.audits) != 0 {
		t.Fatal("a dry run must not write, notify or audit anything")
	}
	want := map[int]string{2: "create", 3: "update", 4: "unchanged", 5: "error", 6: "error", 7: "error", 8: "error", 9: "error", 10: "update"}
	for row, action := range want {
		if got := rowOf(resp, row); got.Action != action {
			t.Errorf("row %d: %s, want %s: %+v", row, got.Action, action, got)
		}
	}
	if resp.Totals != (totals{Rows: 9, Create: 1, Update: 2, Unchanged: 1, Error: 5}) || resp.CanApply {
		t.Fatalf("totals %+v canApply=%v", resp.Totals, resp.CanApply)
	}
	up := rowOf(resp, 3)
	if up.MatchedBy != "mgmtHost+restPort" || up.ID == "" || len(up.Changes) != 2 {
		t.Fatalf("%+v", up)
	}
	changed := map[string]registry.FieldChange{}
	for _, c := range up.Changes {
		changed[c.Field] = c
	}
	if c := changed["name"]; c.From != "Rename me" || c.To != "Renamed" {
		t.Fatalf("%+v", changed)
	}
	if c := changed["enabled"]; c.From != "true" || c.To != "false" {
		t.Fatalf("%+v", changed)
	}
	pw := rowOf(resp, 10)
	if len(pw.Changes) != 1 || pw.Changes[0].Field != "password" || !pw.Changes[0].Secret || pw.Changes[0].To != "" || pw.Changes[0].From != "" {
		t.Fatalf("a password change is shown without values: %+v", pw.Changes)
	}
	if e := rowOf(resp, 5).Errors; len(e) != 1 || !strings.Contains(e[0].Message, "row 2") {
		t.Fatalf("duplicate: %+v", e)
	}
	if e := rowOf(resp, 6).Errors; e[0].Field != "rest_port" {
		t.Fatalf("%+v", e)
	}
	if e := rowOf(resp, 7).Errors; e[0].Field != "mgmt_host" {
		t.Fatalf("%+v", e)
	}
	if e := rowOf(resp, 8).Errors; e[0].Field != "username" {
		t.Fatalf("%+v", e)
	}
	if e := rowOf(resp, 9).Errors; e[0].Field != "mgmt_host" || !strings.Contains(e[0].Message, "not allowed") {
		t.Fatalf("%+v", e)
	}
	if !strings.Contains(resp.Notice, "never deletes") {
		t.Fatal(resp.Notice)
	}
	for _, s := range []string{"new-secret-pw", "rotated-secret", "old-secret", "k1:"} {
		if strings.Contains(raw, s) {
			t.Fatalf("the response contains %q", s)
		}
	}
}

func TestDryRunIsTheDefaultAndApplyNeedsConfirm(t *testing.T) {
	r := newRig(t)
	data := workbook(t, [][]string{header, {"A", "10.0.0.1", "", "", "", "insecure", "u", "p"}})
	if code, resp, _ := r.importFile("admin", "", "a.xlsx", data); code != 200 || !resp.DryRun || len(r.store.vdcms) != 0 {
		t.Fatalf("default must be a dry run: %d %+v", code, resp)
	}
	for _, q := range []string{"?dryRun=false", "?dryRun=false&confirm=yes", "?dryRun=maybe"} {
		if code, _, _ := r.importFile("admin", q, "a.xlsx", data); code != 400 || len(r.store.vdcms) != 0 {
			t.Errorf("%s: %d", q, code)
		}
	}
}

func TestRolesAndUploadChecks(t *testing.T) {
	r := newRig(t)
	data := workbook(t, [][]string{header, {"A", "10.0.0.1", "", "", "", "insecure", "u", "p"}})
	for role, want := range map[string]int{"": 401, "viewer": 403, "operator": 403, "engineer": 403, "admin": 200} {
		if code, _, _ := r.importFile(role, "", "a.xlsx", data); code != want {
			t.Errorf("import as %q: %d, want %d", role, code, want)
		}
	}
	for role, want := range map[string]int{"": 401, "viewer": 200, "operator": 200} {
		if rec := r.do(role, "GET", "/api/v1/vdcms/export.xlsx", nil, ""); rec.Code != want {
			t.Errorf("export as %q: %d, want %d", role, rec.Code, want)
		}
		if rec := r.do(role, "GET", "/api/v1/vdcms/import-template.xlsx", nil, ""); rec.Code != want {
			t.Errorf("template as %q: %d, want %d", role, rec.Code, want)
		}
	}
	if rec := r.do("admin", "POST", "/api/v1/vdcms/import", []byte(`{"a":1}`), "application/json"); rec.Code != 422 {
		t.Errorf("not multipart: %d", rec.Code)
	}
	if code, _, _ := r.importFile("admin", "", "a.txt", []byte("x")); code != 422 {
		t.Errorf("wrong type: %d", code)
	}
	if code, _, _ := r.importFile("admin", "", "big.csv", bytes.Repeat([]byte("a,b\n"), MaxFileBytes/4+1000)); code != 413 {
		t.Errorf("too large: %d", code)
	}
	if code, _, body := r.importFile("admin", "", "a.csv", []byte("Name\nx\n")); code != 422 || !strings.Contains(body, "Management host") {
		t.Errorf("no host column: %d %s", code, body)
	}
}

// ---- import: apply ----------------------------------------------------------

func TestApplyStoresEverythingOrNothing(t *testing.T) {
	r := newRig(t)
	keep := r.seed("Keep me", "10.0.0.1", 8443, "guest", "old-secret")
	edit := r.seed("Rename me", "10.0.0.2", 8443, "guest", "old-secret")
	r.seed("Untouched", "10.0.0.3", 8443, "guest", "old-secret")
	data := workbook(t, [][]string{
		header,
		{"Brand new", "10.9.9.9", "9443", "TRUE", "new; lab", "pinned", "guest", "new-secret-pw"},
		{"Renamed", "10.0.0.2", "", "", "", "", "", ""},
		{"Keep me", "10.0.0.1", "", "", "lab", "", "", "rotated-secret"},
	})
	_, plan, _ := r.importFile("admin", "", "a.xlsx", data)
	if !plan.CanApply || plan.Totals.Create != 1 || plan.Totals.Update != 2 {
		t.Fatalf("%+v", plan.Totals)
	}

	// One operation fails: nothing may be stored.
	r.store.failAt = 2
	code, resp, _ := r.importFile("admin", "?dryRun=false&confirm=true&planId="+plan.PlanID, "a.xlsx", data)
	if code == 200 || resp.Applied {
		t.Fatalf("a failing batch must not report success: %d", code)
	}
	if len(r.store.vdcms) != 3 || r.store.vdcms[edit.ID].Name != "Rename me" || len(r.auth.audits) != 0 || r.changes != 0 {
		t.Fatalf("all-or-nothing violated: %d devices, name %q, audits %v", len(r.store.vdcms), r.store.vdcms[edit.ID].Name, r.auth.audits)
	}

	r.store.failAt = -1
	code, resp, raw := r.importFile("admin", "?dryRun=false&confirm=true&planId="+plan.PlanID, "a.xlsx", data)
	if code != 200 || !resp.Applied || resp.DryRun || resp.Totals.Create != 1 || resp.Totals.Update != 2 {
		t.Fatalf("%d %s", code, raw)
	}
	if r.store.batches != 2 {
		t.Fatalf("one transaction per apply: %d", r.store.batches)
	}
	if len(r.store.vdcms) != 4 {
		t.Fatalf("devices: %d (one created, none deleted)", len(r.store.vdcms))
	}
	var created *registry.VDCM
	for _, v := range r.store.vdcms {
		if v.MgmtHost == "10.9.9.9" {
			created = v
		}
	}
	if created == nil || created.RESTPort != 9443 || created.Name != "Brand new" || created.TLSMode != "pinned" ||
		created.TLSFingerprint != strings.Repeat("ab", 32) || len(created.Tags) != 2 || !created.Enabled || created.ReadUser != "guest" {
		t.Fatalf("created: %+v", created)
	}
	if rowOf(resp, 2).ID != created.ID {
		t.Fatal("the result names the new device")
	}
	if r.store.vdcms[edit.ID].Name != "Renamed" {
		t.Fatal("update")
	}
	// Passwords: stored encrypted; blank keeps, a value replaces.
	read := func(id string) string {
		c, err := r.store.Credential(nil, id, "read") //nolint:staticcheck
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(c.SecretEnc, "secret") {
			t.Fatalf("plaintext stored: %q", c.SecretEnc)
		}
		pw, err := r.keys.Decrypt(c.SecretEnc)
		if err != nil {
			t.Fatal(err)
		}
		return pw.Reveal()
	}
	if read(created.ID) != "new-secret-pw" || read(keep.ID) != "rotated-secret" || read(edit.ID) != "old-secret" {
		t.Fatal("passwords: new stored, rotated replaced, blank kept")
	}
	if got := r.store.vdcms[keep.ID].Tags; len(got) != 1 || got[0] != "lab" {
		t.Fatalf("%v", got)
	}
	if r.changes != 1 {
		t.Fatalf("collectors must be told once: %d", r.changes)
	}
	// Exactly one audit record, counts only.
	if len(r.auth.audits) != 1 || !strings.HasPrefix(r.auth.audits[0], "vdcm.import vdcms") {
		t.Fatalf("%v", r.auth.audits)
	}
	a := r.auth.audits[0]
	for _, bad := range []string{"secret", "10.9.9.9", "Brand new", "guest", "a.xlsx", "k1:"} {
		if strings.Contains(a, bad) {
			t.Fatalf("the audit record contains %q: %s", bad, a)
		}
	}
	if !strings.Contains(a, `"created":1`) || !strings.Contains(a, `"updated":2`) {
		t.Fatal(a)
	}
	for _, s := range []string{"new-secret-pw", "rotated-secret", "old-secret", "k1:"} {
		if strings.Contains(raw, s) {
			t.Fatalf("the response contains %q", s)
		}
	}
	// Applying the same file again changes nothing but the (re-set) password.
	_, again, _ := r.importFile("admin", "", "a.xlsx", data)
	if again.Totals.Create != 0 {
		t.Fatalf("idempotent: %+v", again.Totals)
	}
}

func TestApplyRefusesAFileWithErrors(t *testing.T) {
	r := newRig(t)
	data := workbook(t, [][]string{header, {"Good", "10.0.0.1", "", "", "", "insecure", "u", "p"}, {"Bad", "bad host", "", "", "", "", "u", "p"}})
	code, resp, _ := r.importFile("admin", "?dryRun=false&confirm=true", "a.xlsx", data)
	if code != 422 || resp.Applied || len(r.store.vdcms) != 0 || r.store.batches != 0 || resp.Totals.Error != 1 {
		t.Fatalf("%d %+v", code, resp.Totals)
	}
	if len(resp.Rows) != 2 {
		t.Fatal("the plan is returned with the refusal")
	}
}

func TestApplyDetectsAChangedRegistry(t *testing.T) {
	r := newRig(t)
	data := workbook(t, [][]string{header, {"A", "10.0.0.1", "", "", "", "insecure", "u", "p"}})
	_, plan, _ := r.importFile("admin", "", "a.xlsx", data)
	r.seed("Someone else got there first", "10.0.0.1", 8443, "g", "p")
	code, resp, _ := r.importFile("admin", "?dryRun=false&confirm=true&planId="+plan.PlanID, "a.xlsx", data)
	if code != 409 || resp.Applied || len(r.store.vdcms) != 1 {
		t.Fatalf("%d %+v", code, resp.Totals)
	}
}

func TestPinnedCertificateIsReadWhenApplying(t *testing.T) {
	r := newRig(t)
	data := workbook(t, [][]string{header,
		{"Pinned", "10.0.0.1", "", "", "", "", "u", "p"}, // default mode: pinned
		{"Pinned 2", "10.0.0.2", "", "", "", "pinned", "u", "p"}})
	_, plan, _ := r.importFile("admin", "", "a.xlsx", data)
	if len(r.pinned) != 0 {
		t.Fatal("a dry run must not connect to any device")
	}
	if len(rowOf(plan, 2).Warnings) != 1 {
		t.Fatalf("the plan says the certificate will be read: %+v", rowOf(plan, 2))
	}
	if code, _, body := r.importFile("admin", "?dryRun=false&confirm=true", "a.xlsx", data); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if len(r.pinned) != 2 {
		t.Fatalf("pinned: %v", r.pinned)
	}
	for _, v := range r.store.vdcms {
		if v.TLSFingerprint != strings.Repeat("ab", 32) {
			t.Fatalf("%+v", v)
		}
	}

	// A device that cannot be reached blocks the whole import.
	r2 := newRig(t)
	data = workbook(t, [][]string{header, {"A", "10.0.0.5", "", "", "", "insecure", "u", "p"}, {"B", "10.0.0.66", "", "", "", "pinned", "u", "p"}})
	r2.store.vdcms = map[string]*registry.VDCM{}
	code, resp, _ := r2.importFile("admin", "?dryRun=false&confirm=true", "a.xlsx", data)
	if code == 200 || resp.Applied || len(r2.store.vdcms) != 0 {
		t.Fatalf("%d, devices %d", code, len(r2.store.vdcms))
	}
	if e := rowOf(resp, 3).Errors; len(e) == 0 || e[0].Field != "tls_fingerprint" {
		t.Fatalf("%+v", resp.Rows)
	}
}

func TestUpdateRules(t *testing.T) {
	r := newRig(t)
	v := r.seed("Dev", "10.0.0.1", 8443, "guest", "old-secret")
	grp := "g-1"
	_, _ = r.store.Update(nil, v.ID, registry.Patch{HAGroupID: ptr(&grp)}) //nolint:staticcheck
	cols := []string{"Management host", "HA group", "HA role", "TLS mode", "Metrics service port", "Privileged username", "Privileged password", "Tags"}

	plan := func(row ...string) registry.RowPlan {
		data := workbook(t, [][]string{cols, row})
		code, resp, body := r.importFile("admin", "", "a.xlsx", data)
		if code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		return resp.Rows[0]
	}
	if p := plan("10.0.0.1", "pair a", "", "", "", "", "", "lab"); p.Action != "unchanged" {
		t.Fatalf("group name is case-insensitive and equal: %+v", p)
	}
	if p := plan("10.0.0.1", "No such group", "", "", "", "", "", "lab"); p.Action != "error" || p.Errors[0].Field != "ha_group" {
		t.Fatalf("%+v", p)
	}
	if p := plan("10.0.0.1", "", "king", "", "", "", "", "lab"); p.Action != "error" || p.Errors[0].Field != "ha_role" {
		t.Fatalf("%+v", p)
	}
	// Joining the group without a role took the free slot of the empty pair: main. A role cell changes the slot.
	if p := plan("10.0.0.1", "", "main", "", "", "", "", "lab"); p.Action != "unchanged" {
		t.Fatalf("the device is main already: %+v", p)
	}
	if p := plan("10.0.0.1", "", "backup", "", "", "", "", "lab"); p.Action != "update" || p.Changes[0].Field != "ha_role" || p.Changes[0].From != "main" {
		t.Fatalf("%+v", p)
	}
	if p := plan("10.0.0.1", "", "", "off", "", "", "", "lab"); p.Action != "error" || p.Errors[0].Field != "tls_mode" {
		t.Fatalf("%+v", p)
	}
	if p := plan("10.0.0.1", "", "", "", "99999", "", "", "lab"); p.Action != "error" || p.Errors[0].Field != "metrics_service_port" {
		t.Fatalf("%+v", p)
	}
	if p := plan("10.0.0.1", "", "", "", "", "root", "", "lab"); p.Action != "error" || p.Errors[0].Field != "privileged_username" {
		t.Fatalf("a privileged credential needs both parts when none is stored: %+v", p)
	}
	if p := plan("10.0.0.1", "", "", "", "", "root", "pw", "lab"); p.Action != "update" || len(p.Changes) != 2 {
		t.Fatalf("%+v", p)
	}
	if p := plan("10.0.0.1", "", "", "", "", "", "", ""); p.Action != "update" || p.Changes[0].Field != "tags" || p.Changes[0].To != "" {
		t.Fatalf("a blank tags cell clears the tags: %+v", p)
	}
	// Another TLS mode points the stored credentials at a different endpoint: the row must carry new ones (retarget_test.go).
	if p := plan("10.0.0.1", "", "", "verify", "", "", "", "lab"); p.Action != "error" || p.Errors[0].Field != "username" {
		t.Fatalf("%+v", p)
	}
}

func ptr[T any](v T) *T { return &v }

func TestCSVImportAndFormulaLookingValues(t *testing.T) {
	r := newRig(t)
	csv := "Name,Management host,TLS mode,Username,Password\n=1+1,10.0.0.1,insecure,u,p\n"
	code, resp, body := r.importFile("admin", "?dryRun=false&confirm=true", "list.csv", []byte(csv))
	if code != 200 || !resp.Applied {
		t.Fatalf("%d %s", code, body)
	}
	for _, v := range r.store.vdcms {
		if v.Name != "=1+1" {
			t.Fatalf("a value is data, never evaluated: %q", v.Name)
		}
	}
	// ...and it comes out guarded again.
	rec := r.do("viewer", "GET", "/api/v1/vdcms/export.xlsx", nil, "")
	if rows := cellsOf(t, rec.Body.Bytes(), sheetName); rows[1][0] != "'=1+1" {
		t.Fatalf("%v", rows[1])
	}
}

func TestLargeFilePerformance(t *testing.T) {
	r := newRig(t)
	rows := [][]string{header}
	for i := 0; i < MaxRows; i++ {
		rows = append(rows, []string{fmt.Sprintf("D%d", i), fmt.Sprintf("10.1.%d.%d", i/250, i%250+1), "", "", "a", "insecure", "u", "p"})
	}
	data := workbook(t, rows)
	code, resp, body := r.importFile("admin", "?dryRun=false&confirm=true", "big.xlsx", data)
	if code != 200 || resp.Totals.Create != MaxRows || len(r.store.vdcms) != MaxRows {
		t.Fatalf("%d %.300s", code, body)
	}
}

func zipEntries(data []byte) (map[string]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(b)
	}
	return out, nil
}

func TestDuplicateHostsDifferingInCaseAreDuplicates(t *testing.T) {
	r := newRig(t)
	data := workbook(t, [][]string{header,
		{"A", "Edge.Example", "", "", "", "insecure", "u", "p"},
		{"B", "edge.example", "8443", "", "", "insecure", "u", "p"},
		{"C", "edge.example", "9443", "", "", "insecure", "u", "p"}})
	_, plan, _ := r.importFile("admin", "", "a.xlsx", data)
	if rowOf(plan, 3).Action != "error" || !strings.Contains(rowOf(plan, 3).Errors[0].Message, "row 2") {
		t.Fatalf("%+v", rowOf(plan, 3))
	}
	if rowOf(plan, 4).Action == "error" && strings.Contains(rowOf(plan, 4).Errors[0].Message, "row") {
		t.Fatalf("another port is another device: %+v", rowOf(plan, 4))
	}
}

func TestSwitchingAnExistingDeviceToPinnedReadsTheCertificate(t *testing.T) {
	r := newRig(t)
	v := r.seed("Dev", "10.0.0.1", 8443, "guest", "pw")
	mode, empty := registry.TLSInsecure, ""
	_, _ = r.store.Update(nil, v.ID, registry.Patch{TLSMode: &mode, TLSFingerprint: &empty}) //nolint:staticcheck
	data := workbook(t, [][]string{{"Management host", "TLS mode", "Username", "Password"}, {"10.0.0.1", "pinned", "guest", "fresh-pw"}})
	code, plan, body := r.importFile("admin", "", "a.xlsx", data)
	if code != 200 || plan.Totals.Update != 1 || len(rowOf(plan, 2).Warnings) != 1 || len(r.pinned) != 0 {
		t.Fatalf("%d %s", code, body)
	}
	if code, _, body := r.importFile("admin", "?dryRun=false&confirm=true", "a.xlsx", data); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	got := r.store.vdcms[v.ID]
	if got.TLSMode != registry.TLSPinned || got.TLSFingerprint != strings.Repeat("ab", 32) {
		t.Fatalf("the real certificate must be stored, never the stand-in: %+v", got)
	}
}

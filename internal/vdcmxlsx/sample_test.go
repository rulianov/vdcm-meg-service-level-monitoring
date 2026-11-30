package vdcmxlsx

import (
	"bytes"
	"encoding/csv"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"

	"vdcm-monitor/internal/registry"
)

// The owner's sample import file, docs/samples/vdcm-import-sample.xlsx and its CSV twin, is built from Template() (the
// generator behind GET /vdcms/import-template.xlsx):
//
//	go test ./internal/vdcmxlsx -run TestSampleFiles -update-sample
//
// Without the flag the test reads the committed files and checks that they still import as docs/samples describes:
// six devices, documentation addresses only, empty password cells (each row is reported as needing a password), and,
// once passwords are typed in, six creates with the HA pair placed as main and backup.
var updateSample = flag.Bool("update-sample", false, "rewrite docs/samples/vdcm-import-sample.{xlsx,csv} from Template()")

const sampleGroup = "Dallas mux pair"

// sampleRows are the devices of the sample, by column id. Blank cells are left out on purpose (defaults on create).
// The addresses are documentation ranges (RFC 5737); the user names are placeholders; there is no password.
var sampleRows = []map[string]string{
	{registry.ColName: "Dallas mux A", registry.ColHost: "192.0.2.10", registry.ColEnabled: "TRUE", registry.ColProduct: "vdcm",
		registry.ColTags: "Dallas; mux", registry.ColTLSMode: "pinned", registry.ColHAGroup: sampleGroup, registry.ColHARole: "main",
		registry.ColUser: "monitor-ro"},
	{registry.ColName: "Dallas mux B", registry.ColHost: "192.0.2.11", registry.ColEnabled: "TRUE", registry.ColProduct: "vdcm",
		registry.ColTags: "Dallas; mux", registry.ColTLSMode: "pinned", registry.ColHAGroup: sampleGroup, registry.ColHARole: "backup",
		registry.ColUser: "monitor-ro"},
	{registry.ColName: "Dallas packager 01", registry.ColHost: "192.0.2.20", registry.ColEnabled: "TRUE", registry.ColProduct: "vdcm",
		registry.ColTags: "Dallas; packager", registry.ColTLSMode: "pinned",
		registry.ColTLSFP: "5E:0C:41:9B:7A:22:D3:18:6F:E4:90:3B:C1:57:A8:0D:62:F9:14:BE:83:2C:D5:47:9A:E6:01:7F:B8:3D:C4:59",
		registry.ColUser:  "monitor-ro"},
	{registry.ColName: "Austin MEG 01", registry.ColHost: "198.51.100.5", registry.ColEnabled: "TRUE", registry.ColProduct: "meg",
		registry.ColTags: "Austin; meg", registry.ColTLSMode: "pinned", registry.ColUser: "monitor-ro"},
	{registry.ColName: "Austin transcoder 01", registry.ColHost: "198.51.100.21", registry.ColRESTPort: "9443", registry.ColEnabled: "TRUE",
		registry.ColProduct: "vdcm", registry.ColTags: "Austin; transcoder", registry.ColTLSMode: "pinned",
		registry.ColSvcPort: "9124", registry.ColUser: "monitor-ro", registry.ColPrivUser: "monitor-admin"},
	{registry.ColName: "Lab spare", registry.ColHost: "198.51.100.30", registry.ColEnabled: "FALSE", registry.ColProduct: "vdcm",
		registry.ColTags: "Lab", registry.ColUser: "monitor-ro"},
}

func samplePath(ext string) string {
	return filepath.Join("..", "..", "docs", "samples", "vdcm-import-sample."+ext)
}

// writableColumns are the columns an import reads, in the template's order.
func writableColumns() []column {
	var out []column
	for _, c := range columns {
		if !c.ReadOnly {
			out = append(out, c)
		}
	}
	return out
}

func buildSampleXLSX(t *testing.T) []byte {
	t.Helper()
	tpl, err := Template()
	if err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenReader(bytes.NewReader(tpl))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for i, row := range sampleRows {
		for ci, c := range columns {
			cell, _ := excelize.CoordinatesToCellName(ci+1, i+2)
			v := row[c.ID]
			switch {
			case v == "": // also clears the template's example row
				err = f.SetCellValue(sheetName, cell, nil)
			case c.Kind == kInt:
				n, _ := strconv.Atoi(v)
				err = f.SetCellInt(sheetName, cell, int64(n))
			default:
				err = f.SetCellStr(sheetName, cell, v)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildSampleCSV(t *testing.T) []byte {
	t.Helper()
	cols := writableColumns()
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	hdr := make([]string, len(cols))
	for i, c := range cols {
		hdr[i] = c.Header
	}
	_ = w.Write(hdr)
	for _, row := range sampleRows {
		rec := make([]string, len(cols))
		for i, c := range cols {
			rec[i] = row[c.ID]
		}
		_ = w.Write(rec)
	}
	w.Flush()
	if err := w.Error(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSampleFiles(t *testing.T) {
	if *updateSample {
		if err := os.MkdirAll(filepath.Dir(samplePath("xlsx")), 0o755); err != nil {
			t.Fatal(err)
		}
		for ext, data := range map[string][]byte{"xlsx": buildSampleXLSX(t), "csv": buildSampleCSV(t)} {
			if err := os.WriteFile(samplePath(ext), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	xlsx, err := os.ReadFile(samplePath("xlsx"))
	if err != nil {
		t.Fatalf("%v (generate it with -update-sample)", err)
	}
	csvData, err := os.ReadFile(samplePath("csv"))
	if err != nil {
		t.Fatal(err)
	}

	// Both files say the same thing, and nothing secret is in them.
	px, err := Parse("vdcm-import-sample.xlsx", xlsx)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := Parse("vdcm-import-sample.csv", csvData)
	if err != nil {
		t.Fatal(err)
	}
	if len(px.Records) != len(sampleRows) || len(px.Unknown) != 0 || len(px.Warnings) != 0 {
		t.Fatalf("xlsx: %d records, unknown %v, warnings %v", len(px.Records), px.Unknown, px.Warnings)
	}
	for i := range px.Records {
		x, c := px.Records[i], pc.Records[i]
		x.Row, c.Row = 0, 0
		if !reflect.DeepEqual(x, c) {
			t.Errorf("record %d differs between xlsx and csv:\n%+v\n%+v", i, x, c)
		}
		if x.ReadPassword != nil || x.PrivPassword != nil {
			t.Errorf("record %d carries a password", i)
		}
		if h := x.Host; !strings.HasPrefix(h, "192.0.2.") && !strings.HasPrefix(h, "198.51.100.") {
			t.Errorf("record %d: %s is not a documentation address", i, h)
		}
	}

	// As shipped: every row is new and needs its password typed in; nothing else is wrong.
	r := newRig(t)
	r.store.groups = append(r.store.groups, registry.HAGroup{ID: "g-dallas", Name: sampleGroup, Type: "pair"})
	for _, f := range []struct {
		name string
		data []byte
	}{{"vdcm-import-sample.xlsx", xlsx}, {"vdcm-import-sample.csv", csvData}} {
		code, resp, body := r.importFile("admin", "", f.name, f.data)
		if code != 200 || resp.Totals.Error != len(sampleRows) || resp.CanApply {
			t.Fatalf("%s: %d %s", f.name, code, body)
		}
		for _, p := range resp.Rows {
			for _, e := range p.Errors {
				if e.Field != registry.ColPassword && e.Field != registry.ColPrivPass {
					t.Errorf("%s row %d: unexpected error %+v", f.name, p.Row, e)
				}
			}
		}
	}

	// With passwords typed in, the file creates the six devices and places the pair.
	f, err := excelize.OpenReader(bytes.NewReader(xlsx))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	pwCol, privCol := 0, 0
	for i, c := range columns {
		switch c.ID {
		case registry.ColPassword:
			pwCol = i + 1
		case registry.ColPrivPass:
			privCol = i + 1
		}
	}
	for i, row := range sampleRows {
		cell, _ := excelize.CoordinatesToCellName(pwCol, i+2)
		_ = f.SetCellStr(sheetName, cell, "test-only")
		if row[registry.ColPrivUser] != "" {
			cell, _ = excelize.CoordinatesToCellName(privCol, i+2)
			_ = f.SetCellStr(sheetName, cell, "test-only")
		}
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	code, resp, body := r.importFile("admin", "", "filled.xlsx", buf.Bytes())
	if code != 200 || resp.Totals.Create != len(sampleRows) || !resp.CanApply {
		t.Fatalf("filled: %d %s", code, body)
	}
	if code, resp, body = r.importFile("admin", "?dryRun=false&confirm=true&planId="+resp.PlanID, "filled.xlsx", buf.Bytes()); code != 200 || !resp.Applied {
		t.Fatalf("apply: %d %s", code, body)
	}
	if g, role := r.placeOf("192.0.2.10"); g != "g-dallas" || role != "main" {
		t.Errorf("192.0.2.10: %q %q", g, role)
	}
	if g, role := r.placeOf("192.0.2.11"); g != "g-dallas" || role != "backup" {
		t.Errorf("192.0.2.11: %q %q", g, role)
	}
	for _, v := range r.store.vdcms {
		if v.MgmtHost == "198.51.100.5" && v.Product != registry.ProductMEG {
			t.Errorf("MEG row stored as %q", v.Product)
		}
		if v.MgmtHost == "198.51.100.30" && v.Enabled {
			t.Error("the spare row is disabled in the sample")
		}
		if v.MgmtHost == "192.0.2.20" && v.TLSFingerprint != registry.NormalizeFingerprint(sampleRows[2][registry.ColTLSFP]) {
			t.Errorf("fingerprint stored as %q", v.TLSFingerprint)
		}
	}
}

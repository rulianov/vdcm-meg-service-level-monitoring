package vdcmxlsx

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"vdcm-monitor/internal/registry"
)

// guard keeps a spreadsheet program from reading a cell as a formula. A value
// that starts with = + - @ (or a tab or carriage return) gets a leading
// apostrophe, and is written as a string cell besides; the reader removes the
// apostrophe again so that an export can be imported unchanged.
func guard(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// unguard undoes guard for the values it can have produced.
func unguard(s string) string {
	if len(s) > 1 && s[0] == '\'' && strings.ContainsRune("=+-@\t\r", rune(s[1])) {
		return s[1:]
	}
	return s
}

// styles holds the workbook styles.
type styles struct{ header, info, text, plain int }

func addStyles(f *excelize.File) (styles, error) {
	var st styles
	var err error
	if st.header, err = f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true, Color: "FFFFFF"},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"305F8C"}},
		Alignment: &excelize.Alignment{Vertical: "center", WrapText: true}}); err != nil {
		return st, err
	}
	if st.info, err = f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true, Color: "444444"},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"D9D9D9"}},
		Alignment: &excelize.Alignment{Vertical: "center", WrapText: true}}); err != nil {
		return st, err
	}
	numFmtText := 49 // "@": keep what is typed, e.g. a fingerprint that looks like 1E10
	if st.text, err = f.NewStyle(&excelize.Style{NumFmt: numFmtText}); err != nil {
		return st, err
	}
	st.plain = 0
	return st, nil
}

// layout writes the header row, column formats, validations and the Read me
// sheet; the caller adds the data rows. rows is how many data rows to prepare
// validations and text formats for.
func layout(f *excelize.File, st styles, rows int) error {
	if err := f.SetSheetName("Sheet1", sheetName); err != nil {
		return err
	}
	last := rows + 1
	if last < 2 {
		last = 2
	}
	for i, c := range columns {
		col, _ := excelize.ColumnNumberToName(i + 1)
		if err := f.SetCellStr(sheetName, col+"1", c.Header); err != nil {
			return err
		}
		if err := f.SetColWidth(sheetName, col, col, c.Width); err != nil {
			return err
		}
		if c.Kind != kInt && c.Kind != kBool {
			if err := f.SetColStyle(sheetName, col, st.text); err != nil {
				return err
			}
		}
		rng := fmt.Sprintf("%s2:%s%d", col, col, last)
		switch {
		case c.ReadOnly:
		case len(c.Enum) > 0:
			dv := excelize.NewDataValidation(true)
			dv.Sqref = rng
			dv.AllowBlank = true
			if err := dv.SetDropList(c.Enum); err != nil {
				return err
			}
			dv.SetError(excelize.DataValidationErrorStyleStop, "Invalid value", "Allowed: "+strings.Join(c.Enum, ", "))
			if err := f.AddDataValidation(sheetName, dv); err != nil {
				return err
			}
		case c.Kind == kInt:
			dv := excelize.NewDataValidation(true)
			dv.Sqref = rng
			dv.AllowBlank = true
			dv.SetRange(1, 65535, excelize.DataValidationTypeWhole, excelize.DataValidationOperatorBetween)
			dv.SetError(excelize.DataValidationErrorStyleStop, "Invalid port", "A whole number from 1 to 65535")
			if err := f.AddDataValidation(sheetName, dv); err != nil {
				return err
			}
		}
	}
	for i, c := range columns { // after the column formats, which would override them
		col, _ := excelize.ColumnNumberToName(i + 1)
		hs := st.header
		if c.ReadOnly {
			hs = st.info
		}
		if err := f.SetCellStyle(sheetName, col+"1", col+"1", hs); err != nil {
			return err
		}
	}
	if err := f.SetRowHeight(sheetName, 1, 32); err != nil {
		return err
	}
	if err := f.SetPanes(sheetName, &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"}); err != nil {
		return err
	}
	lastCol, _ := excelize.ColumnNumberToName(len(columns))
	if err := f.AutoFilter(sheetName, "A1:"+lastCol+strconv.Itoa(last), nil); err != nil {
		return err
	}
	return readme(f)
}

func readme(f *excelize.File) error {
	if _, err := f.NewSheet(readmeSheet); err != nil {
		return err
	}
	bold, _ := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true, Size: 14}})
	hdr, _ := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}, Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"E7EEF5"}}})
	wrap, _ := f.NewStyle(&excelize.Style{Alignment: &excelize.Alignment{WrapText: true, Vertical: "top"}})
	lines := []string{
		"Device list: how this file works",
		"",
		"One row per device on the sheet \"Devices\". Edit it and import it back (Devices > Import) or use it to register many devices at once.",
		"A row is matched to a registered device by Management host + REST port (the host without regard to case). No match: the device is created. Match: the differing fields are updated.",
		"A blank cell means \"keep the current value\" (on create: the default). The one exception is Tags, where a blank cell clears the tags.",
		"The import never deletes or disables a device: devices that are not in the file are left exactly as they are.",
		"HA: the devices of one HA group are checked together, after all rows are merged with the stored members (a pair: one main and one backup; a pool: members and spares). Groups are made in the HA groups dialog. A role without a group is accepted with a warning; standalone with a group is an error.",
		"Passwords are write only. They are never exported; the Password columns of an export are empty. On update a blank password keeps the stored one.",
		"Columns marked (read-only) are information from the monitor and are ignored on import. Unknown columns are ignored with a warning. Formulas are not accepted.",
		"Limits: .xlsx or .csv, at most 5 MB and 2000 device rows. The import first shows what it would do; nothing is stored until an administrator confirms, and then all rows are stored or none.",
		"Cells that would start a formula in a spreadsheet program (= + - @) are exported with a leading apostrophe, which the import removes again.",
		"",
	}
	for i, l := range lines {
		if err := f.SetCellStr(readmeSheet, "A"+strconv.Itoa(i+1), l); err != nil {
			return err
		}
	}
	_ = f.SetCellStyle(readmeSheet, "A1", "A1", bold)
	for i := 3; i <= len(lines)-1; i++ {
		_ = f.SetCellStyle(readmeSheet, "A"+strconv.Itoa(i), "A"+strconv.Itoa(i), wrap)
	}
	r := len(lines) + 1
	for i, h := range []string{"Column", "Meaning and allowed values"} {
		c, _ := excelize.ColumnNumberToName(i + 1)
		_ = f.SetCellStr(readmeSheet, c+strconv.Itoa(r), h)
		_ = f.SetCellStyle(readmeSheet, c+strconv.Itoa(r), c+strconv.Itoa(r), hdr)
	}
	for _, c := range columns {
		r++
		_ = f.SetCellStr(readmeSheet, "A"+strconv.Itoa(r), c.Header)
		_ = f.SetCellStr(readmeSheet, "B"+strconv.Itoa(r), c.Help)
		_ = f.SetCellStyle(readmeSheet, "B"+strconv.Itoa(r), "B"+strconv.Itoa(r), wrap)
	}
	_ = f.SetColWidth(readmeSheet, "A", "A", 34)
	_ = f.SetColWidth(readmeSheet, "B", "B", 110)
	// The long lines of the introduction span both columns.
	for i := 3; i <= len(lines)-1; i++ {
		_ = f.MergeCell(readmeSheet, "A"+strconv.Itoa(i), "B"+strconv.Itoa(i))
		_ = f.SetRowHeight(readmeSheet, i, 32)
	}
	return nil
}

func ts(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04:05")
}

// Export renders the registry as a workbook. Nothing secret is ever written:
// the password columns are present (so the file can be filled in and
// imported) but empty.
func Export(vs []registry.VDCM, groups []registry.HAGroup) ([]byte, error) {
	f := excelize.NewFile()
	defer f.Close()
	st, err := addStyles(f)
	if err != nil {
		return nil, err
	}
	if err := layout(f, st, max(len(vs), MaxRows)); err != nil {
		return nil, err
	}
	groupName := map[string]string{}
	for _, g := range groups {
		groupName[g.ID] = g.Name
	}
	for i, v := range vs {
		row := i + 2
		group := ""
		if v.HAGroupID != nil {
			group = groupName[*v.HAGroupID]
		}
		vals := map[string]any{
			registry.ColName: v.Name, registry.ColHost: v.MgmtHost, registry.ColRESTPort: v.RESTPort,
			registry.ColEnabled: strings.ToUpper(strconv.FormatBool(v.Enabled)), registry.ColTags: strings.Join(v.Tags, "; "),
			registry.ColTLSMode: v.TLSMode, registry.ColTLSFP: v.TLSFingerprint,
			registry.ColSvcPort: v.MetricsSvcPort, registry.ColHostPort: v.MetricsHostPort,
			registry.ColHAGroup: group, registry.ColHARole: v.HARole,
			registry.ColProduct: productOf(v.Product),
			registry.ColUser:    v.ReadUser, registry.ColPrivUser: v.PrivUser,
			"device_name": v.DeviceName, "sw_version": v.SWVersion, "health": v.Health, "reachability": v.RESTState,
			"last_discovery": ts(v.LastDiscoveryAt),
		}
		for ci, c := range columns {
			val, ok := vals[c.ID]
			if !ok {
				continue // the secret columns
			}
			cell, _ := excelize.CoordinatesToCellName(ci+1, row)
			switch x := val.(type) {
			case int:
				err = f.SetCellInt(sheetName, cell, int64(x))
			case string:
				if x == "" {
					continue
				}
				err = f.SetCellStr(sheetName, cell, guard(x))
			}
			if err != nil {
				return nil, err
			}
		}
	}
	return write(f)
}

func write(f *excelize.File) ([]byte, error) {
	f.SetActiveSheet(0)
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Template renders the empty import file: the header, one example row and the
// validations.
func Template() ([]byte, error) {
	f := excelize.NewFile()
	defer f.Close()
	st, err := addStyles(f)
	if err != nil {
		return nil, err
	}
	if err := layout(f, st, MaxRows); err != nil {
		return nil, err
	}
	for ci, c := range columns {
		if c.Example == "" || c.ReadOnly {
			continue
		}
		cell, _ := excelize.CoordinatesToCellName(ci+1, 2)
		if c.Kind == kInt {
			n, _ := strconv.Atoi(c.Example)
			err = f.SetCellInt(sheetName, cell, int64(n))
		} else {
			err = f.SetCellStr(sheetName, cell, c.Example)
		}
		if err != nil {
			return nil, err
		}
	}
	// The example has no password on purpose: it is not importable until a
	// real one is typed in, so it cannot register a made-up device by accident.
	return write(f)
}

// productOf is the product as exported: a device read before the product existed is a vDCM.
func productOf(p string) string {
	if p == "" {
		return registry.ProductVDCM
	}
	return p
}

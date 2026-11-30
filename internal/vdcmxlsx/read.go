package vdcmxlsx

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"

	"vdcm-monitor/internal/registry"
)

// FileError is a problem with the file as a whole (wrong type, too large, no
// header), as opposed to a problem with one row.
type FileError struct {
	Msg      string
	TooLarge bool
}

func (e *FileError) Error() string { return e.Msg }

func fileErr(format string, a ...any) error { return &FileError{Msg: fmt.Sprintf(format, a...)} }

// Parsed is the content of an import file.
type Parsed struct {
	Format   string // xlsx or csv
	Records  []registry.ImportRecord
	Warnings []string
	// Columns: the headers found, by what they were taken for.
	Recognized []string
	Ignored    []string // read-only information columns
	Unknown    []string
}

type rawCell struct {
	S       string
	Formula bool
}

type rawRow struct {
	Num   int
	Cells []rawCell
}

// Parse reads an .xlsx or .csv file. name is only used to tell the formats
// apart; the content is checked as well.
func Parse(name string, data []byte) (*Parsed, error) {
	if len(data) > MaxFileBytes {
		return nil, &FileError{Msg: fmt.Sprintf("the file is larger than %d MB", MaxFileBytes>>20), TooLarge: true}
	}
	lower := strings.ToLower(name)
	var rows []rawRow
	var format string
	var err error
	switch {
	case bytes.HasPrefix(data, []byte{0xD0, 0xCF, 0x11, 0xE0}):
		return nil, fileErr("this is an old binary .xls file or an encrypted workbook: save it as .xlsx (Excel Workbook) and try again")
	case strings.HasSuffix(lower, ".xlsx"):
		if !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
			return nil, fileErr("the file is not a valid .xlsx workbook")
		}
		format = "xlsx"
		rows, err = readXLSX(data)
	case strings.HasSuffix(lower, ".csv"):
		format = "csv"
		rows, err = readCSV(data)
	default:
		return nil, fileErr("only .xlsx and .csv files are accepted")
	}
	if err != nil {
		return nil, err
	}
	p, err := interpret(rows)
	if err != nil {
		return nil, err
	}
	p.Format = format
	return p, nil
}

func readXLSX(data []byte) ([]rawRow, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{
		UnzipSizeLimit: 64 << 20, UnzipXMLSizeLimit: 32 << 20, RawCellValue: true})
	if err != nil {
		return nil, fileErr("the file cannot be read as an .xlsx workbook (is it password protected or damaged?)")
	}
	defer f.Close()
	sheet := ""
	for _, s := range f.GetSheetList() {
		if strings.EqualFold(s, sheetName) {
			sheet = s
			break
		}
	}
	if sheet == "" {
		for _, s := range f.GetSheetList() {
			if !strings.EqualFold(s, readmeSheet) {
				sheet = s
				break
			}
		}
	}
	if sheet == "" {
		return nil, fileErr("the workbook has no sheet with devices")
	}
	vals, err := f.GetRows(sheet)
	if err != nil {
		return nil, fileErr("the sheet cannot be read")
	}
	if len(vals) > maxScanRows {
		return nil, fileErr("the sheet has more than %d rows", maxScanRows)
	}
	width := 0
	for i, r := range vals {
		if len(r) > maxColumns {
			return nil, fileErr("row %d has more than %d columns", i+1, maxColumns)
		}
		width = max(width, len(r))
	}
	out := make([]rawRow, 0, len(vals))
	for i, r := range vals {
		cells := make([]rawCell, len(r))
		used := false
		for j, v := range r {
			cells[j].S = v
			used = used || strings.TrimSpace(v) != ""
		}
		// Formulas are never evaluated or trusted: their cached result could be anything, so the cell is refused
		// later. A formula that was never calculated (files written by scripts) has no cached value and reads as an
		// empty cell, which would mean "unchanged" or, in Tags, "clear": every cell of a row in use is checked, empty
		// or not, up to the widest row (an empty cell at the end of a row is not in r).
		if used {
			for j := 0; j < width; j++ {
				name, _ := excelize.CoordinatesToCellName(j+1, i+1)
				if fm, err := f.GetCellFormula(sheet, name); err == nil && fm != "" {
					for len(cells) <= j {
						cells = append(cells, rawCell{})
					}
					cells[j].Formula = true
				}
			}
		}
		out = append(out, rawRow{Num: i + 1, Cells: cells})
	}
	return out, nil
}

func readCSV(data []byte) ([]rawRow, error) {
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil, fileErr("the CSV file must be UTF-8 text")
	}
	// The first line decides the delimiter: Excel in many locales writes semicolons.
	first := data
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		first = data[:i]
	}
	delim, best := ',', bytes.Count(first, []byte(","))
	for _, d := range []rune{';', '\t'} {
		if n := bytes.Count(first, []byte(string(d))); n > best {
			delim, best = d, n
		}
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.ReuseRecord = false
	var out []rawRow
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fileErr("the CSV file cannot be read: %v", err)
		}
		line, _ := r.FieldPos(0)
		if len(rec) > maxColumns {
			return nil, fileErr("line %d has more than %d columns", line, maxColumns)
		}
		if len(out) >= maxScanRows {
			return nil, fileErr("the file has more than %d lines", maxScanRows)
		}
		cells := make([]rawCell, len(rec))
		for j, v := range rec {
			cells[j].S = v
		}
		out = append(out, rawRow{Num: line, Cells: cells})
	}
	return out, nil
}

func blank(r rawRow) bool {
	for _, c := range r.Cells {
		if strings.TrimSpace(c.S) != "" {
			return false
		}
	}
	return true
}

func interpret(rows []rawRow) (*Parsed, error) {
	p := &Parsed{}
	hi := -1
	for i, r := range rows {
		if !blank(r) {
			hi = i
			break
		}
	}
	if hi < 0 {
		return nil, fileErr("the file is empty")
	}
	// Header: which column is which.
	colAt := map[int]*column{}
	seen := map[string]string{}
	for j, c := range rows[hi].Cells {
		h := strings.TrimSpace(c.S)
		if h == "" {
			continue
		}
		col, ok := byNorm[norm(h)]
		switch {
		case !ok:
			if why, retired := retiredColumns[norm(h)]; retired {
				p.Warnings = append(p.Warnings, fmt.Sprintf("column %q is no longer used and is ignored: %s", h, why))
				p.Ignored = append(p.Ignored, h)
				continue
			}
			p.Unknown = append(p.Unknown, h)
		case col.ReadOnly:
			p.Ignored = append(p.Ignored, h)
		default:
			if prev, dup := seen[col.ID]; dup {
				return nil, fileErr("the columns %q and %q both mean %q", prev, h, col.Header)
			}
			seen[col.ID] = h
			colAt[j] = col
			p.Recognized = append(p.Recognized, h)
		}
	}
	if _, ok := seen[registry.ColHost]; !ok {
		return nil, fileErr("the header row has no \"Management host\" column")
	}
	for i, u := range p.Unknown {
		if i == 20 {
			p.Warnings = append(p.Warnings, fmt.Sprintf("and %d more unknown columns", len(p.Unknown)-20))
			break
		}
		p.Warnings = append(p.Warnings, fmt.Sprintf("column %q is not known and is ignored", u))
	}
	_, hasTags := seen[registry.ColTags]
	headed := map[int]bool{}
	for j, c := range rows[hi].Cells {
		headed[j] = strings.TrimSpace(c.S) != ""
	}
	var stray []string // rows with a value in a column without a header, which is ignored

	for _, r := range rows[hi+1:] {
		if blank(r) {
			continue
		}
		for j, cell := range r.Cells {
			if !headed[j] && strings.TrimSpace(cell.S) != "" {
				stray = append(stray, strconv.Itoa(r.Num))
				break
			}
		}
		if len(p.Records) >= MaxRows {
			return nil, fileErr("the file has more than %d device rows", MaxRows)
		}
		rec := registry.ImportRecord{Row: r.Num}
		if hasTags {
			none := []string{}
			rec.Tags = &none
		}
		issue := func(col, msg string) {
			rec.DeclaredIssues = append(rec.DeclaredIssues, registry.RowIssue{Field: col, Message: msg})
		}
		for j, cell := range r.Cells {
			col := colAt[j]
			if col == nil || (cell.S == "" && !cell.Formula) {
				continue
			}
			if cell.Formula {
				issue(col.ID, "formulas are not accepted: replace the cell with its value")
				continue
			}
			if len(cell.S) > maxCellLen {
				issue(col.ID, fmt.Sprintf("longer than %d characters", maxCellLen))
				continue
			}
			setField(&rec, col, cell.S, issue)
		}
		p.Records = append(p.Records, rec)
	}
	if len(p.Records) == 0 {
		return nil, fileErr("the file has a header but no device rows")
	}
	if len(stray) > 0 {
		label := "row "
		if len(stray) > 1 {
			label = "rows "
		}
		if len(stray) > 10 {
			stray = append(stray[:10], "...")
		}
		p.Warnings = append(p.Warnings, label+strings.Join(stray, ", ")+": values in columns without a header are ignored; "+
			"check that the row lines up with the header (in a CSV file, quote a value that contains the separator)")
	}
	return p, nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func parseBool(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "yes", "y", "1", "on", "enabled":
		return true, true
	case "false", "no", "n", "0", "off", "disabled":
		return false, true
	}
	return false, false
}

func parseInt(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if n, err := strconv.Atoi(s); err == nil {
		return n, true
	}
	// A number cell can come back as 8443.0.
	if f, err := strconv.ParseFloat(s, 64); err == nil && f == math.Trunc(f) && math.Abs(f) < 1e9 {
		return int(f), true
	}
	return 0, false
}

func splitTags(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == ',' || r == '|' || r == '\n' || r == '\r' })
}

func setField(rec *registry.ImportRecord, col *column, raw string, issue func(col, msg string)) {
	if col.Kind == kSecret { // taken as typed: spaces can be part of a password
		if col.ID == registry.ColPassword {
			rec.ReadPassword = &raw
		} else {
			rec.PrivPassword = &raw
		}
		return
	}
	v := unguard(strings.TrimSpace(raw))
	if v == "" {
		return
	}
	if col.Kind != kList && hasControl(v) {
		issue(col.ID, "must not contain control characters or line breaks")
		return
	}
	switch col.Kind {
	case kInt:
		n, ok := parseInt(v)
		if !ok {
			issue(col.ID, "must be a whole number")
			return
		}
		switch col.ID {
		case registry.ColRESTPort:
			rec.RESTPort = &n
		case registry.ColSvcPort:
			rec.MetricsSvcPort = &n
		case registry.ColHostPort:
			rec.MetricsHostPort = &n
		}
	case kBool:
		b, ok := parseBool(v)
		if !ok {
			issue(col.ID, "must be TRUE or FALSE")
			return
		}
		rec.Enabled = &b
	case kList:
		t := splitTags(v)
		for i := range t {
			t[i] = unguard(strings.TrimSpace(t[i]))
			if hasControl(t[i]) {
				issue(col.ID, "tags must not contain control characters")
				return
			}
		}
		rec.Tags = &t
	default:
		switch col.ID {
		case registry.ColName:
			rec.Name = &v
		case registry.ColHost:
			rec.Host = v
		case registry.ColTLSMode:
			rec.TLSMode = &v
		case registry.ColTLSFP:
			rec.TLSFingerprint = &v
		case registry.ColHAGroup:
			rec.HAGroup = &v
		case registry.ColHARole:
			rec.HARole = &v
		case registry.ColProduct:
			rec.Product = &v
		case registry.ColUser:
			rec.ReadUser = &v
		case registry.ColPrivUser:
			rec.PrivUser = &v
		}
	}
}

package statements

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// XLSXImporter reads a spreadsheet export with the column layout of one of the CSV profiles
// (American Express offers its «Aktivität» download as Excel too). Cells are read raw: a date cell
// is an Excel serial number, turned into a date here; text cells are as typed.
type XLSXImporter struct{ profile csvProfile }

// Format implements FileImporter.
func (x XLSXImporter) Format() string { return "xlsx:" + x.profile.id }

// zipMagic starts every XLSX (an OOXML zip).
var zipMagic = []byte("PK\x03\x04")

// Detect implements FileImporter: a zip named .xlsx whose first sheet has the profile's header.
// The header check needs the whole file; head is enough to tell a zip.
func (x XLSXImporter) Detect(filename string, head []byte) int {
	if !bytes.HasPrefix(head, zipMagic) || !strings.HasSuffix(strings.ToLower(filename), ".xlsx") {
		return 0
	}
	return 50
}

// maxSheetRows bounds a spreadsheet import (a year of card activity is a few hundred rows).
const maxSheetRows = 20000

// xlsxLimits bound what an upload may inflate to (excelize allows 16 GB by default): generous for a
// bank statement of a few MiB, fatal for a zip bomb.
var xlsxLimits = excelize.Options{UnzipSizeLimit: 256 << 20, UnzipXMLSizeLimit: 16 << 20}

// sheetRows reads the first sheet raw; date1904 is the workbook's date system.
func sheetRows(data []byte) (out [][]string, date1904 bool, err error) {
	f, err := excelize.OpenReader(bytes.NewReader(data), xlsxLimits)
	if err != nil {
		return nil, false, fmt.Errorf("%w: spreadsheet: %w", ErrUnknownFormat, err)
	}
	defer f.Close()
	if props, err := f.GetWorkbookProps(); err == nil && props.Date1904 != nil {
		date1904 = *props.Date1904
	}
	out, err = readSheet(f)
	return out, date1904, err
}

func readSheet(f *excelize.File) ([][]string, error) {
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, ErrUnknownFormat
	}
	rows, err := f.Rows(sheets[0])
	if err != nil {
		return nil, fmt.Errorf("%w: spreadsheet: %w", ErrUnknownFormat, err)
	}
	defer rows.Close()
	var out [][]string
	for rows.Next() {
		if len(out) == maxSheetRows {
			return nil, ErrTooLarge
		}
		cols, err := rows.Columns(excelize.Options{RawCellValue: true})
		if err != nil {
			return nil, fmt.Errorf("%w: spreadsheet: %w", ErrUnknownFormat, err)
		}
		for i := range cols {
			cols[i] = strings.TrimSpace(cols[i])
		}
		out = append(out, cols)
	}
	return out, rows.Error()
}

// serialDates turns the Excel serial numbers in the booking column into dates the profile reads.
func (p csvProfile) serialDates(rows [][]string, date1904 bool) {
	hdr, idx, ok := p.header(rows)
	if !ok {
		return
	}
	col, ok := idx[colBooking]
	if !ok {
		return
	}
	for _, row := range rows[hdr+1:] {
		if col >= len(row) {
			continue
		}
		n, err := strconv.ParseFloat(row[col], 64)
		if err != nil || n < 1 || n > 2958465 { // 9999-12-31
			continue
		}
		if t, err := excelize.ExcelDateToTime(n, date1904); err == nil {
			row[col] = t.Format("2006-01-02")
		}
	}
}

// Parse implements FileImporter.
func (x XLSXImporter) Parse(data []byte) (Statement, error) {
	rows, date1904, err := sheetRows(data)
	if err != nil {
		return Statement{}, err
	}
	x.profile.serialDates(rows, date1904)
	st, err := x.profile.parseRows(rows)
	if err != nil {
		return Statement{}, err
	}
	for i := range st.Transactions {
		st.Transactions[i].Raw["format"] = x.Format()
	}
	return st, nil
}

package xlsx

import (
	"archive/zip"
	"bufio"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Errors from the Writer. Use [errors.Is] to test for them.
var (
	ErrInvalidChar  = errors.New("xlsx: cell has a character a workbook cannot hold")
	ErrCellTooLong  = errors.New("xlsx: cell exceeds Excel's 32,767 characters")
	ErrSheetName    = errors.New("xlsx: invalid sheet name")
	ErrTooManyRows  = errors.New("xlsx: sheet exceeds Excel's 1,048,576 rows")
	ErrTooManyCells = errors.New("xlsx: row exceeds Excel's 16,384 columns")
	ErrClosed       = errors.New("xlsx: write after Close")
)

// maxCellChars is Excel's limit on the length of a cell.
const maxCellChars = 32767

// Cell styles in the styles part the Writer writes.
const (
	styleGeneral  = 0
	styleDate     = 1 // yyyy-mm-dd
	styleDateTime = 2 // yyyy-mm-dd hh:mm:ss
)

// A Writer writes records to a one-sheet .xlsx workbook, like
// [encoding/csv.Writer] does for CSV.
//
// Every field is stored as a text cell, never as a formula: a value such as
// =HYPERLINK("http://evil") is shown as that text and never runs. Unlike
// CSV, nothing has to be escaped or prefixed, so values are stored exactly
// as given. (An [Encoder] also writes numbers, booleans and dates as typed
// cells.)
//
// Rows are streamed into the file as they are written. Call [Writer.Close]
// when done: the file is not a valid workbook until then.
type Writer struct {
	// Sheet is the worksheet's name. The default is "Sheet1". Excel
	// allows up to 31 characters, none of : \ / ? * [ ], and no ' at the
	// start or end.
	Sheet string

	dst     io.Writer
	zw      *zip.Writer
	bw      *bufio.Writer
	row     int
	started bool
	closed  bool
	err     error
}

// NewWriter returns a Writer that writes a workbook to w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{dst: w}
}

// Write writes one record as a row of text cells. Empty fields leave the
// cell empty.
func (w *Writer) Write(record []string) error {
	cells := make([]any, len(record))
	for i, s := range record {
		cells[i] = s
	}
	return w.writeRow(cells)
}

// WriteAll writes multiple records using Write and then calls Close.
func (w *Writer) WriteAll(records [][]string) error {
	for _, rec := range records {
		if err := w.Write(rec); err != nil {
			return err
		}
	}
	return w.Close()
}

// Flush writes any buffered rows to the underlying io.Writer. The output is
// still not a complete workbook until Close.
func (w *Writer) Flush() {
	if w.err == nil && w.bw != nil {
		w.fail(w.bw.Flush())
		if w.err == nil {
			w.fail(w.zw.Flush())
		}
	}
}

// Error reports any error from a previous Write, Flush or Close.
func (w *Writer) Error() error { return w.err }

// Close finishes the workbook. It does not close the underlying io.Writer.
func (w *Writer) Close() error {
	if w.closed {
		return w.err
	}
	if w.err == nil {
		w.start()
	}
	w.closed = true
	if w.err != nil {
		return w.err
	}
	io.WriteString(w.bw, `</sheetData></worksheet>`)
	w.fail(w.bw.Flush())
	for _, p := range w.parts() {
		if w.err != nil {
			break
		}
		f, err := w.zw.Create(p.name)
		if w.fail(err) {
			break
		}
		_, err = io.WriteString(f, p.body)
		w.fail(err)
	}
	if w.err == nil {
		w.fail(w.zw.Close())
	}
	return w.err
}

// fail records err as the Writer's sticky error and reports whether there
// is one.
func (w *Writer) fail(err error) bool {
	if w.err == nil && err != nil {
		w.err = err
	}
	return w.err != nil
}

func (w *Writer) start() {
	if w.started || w.err != nil {
		return
	}
	w.started = true
	if w.Sheet == "" {
		w.Sheet = "Sheet1"
	}
	if err := checkSheetName(w.Sheet); w.fail(err) {
		return
	}
	w.zw = zip.NewWriter(w.dst)
	f, err := w.zw.Create("xl/worksheets/sheet1.xml")
	if w.fail(err) {
		return
	}
	w.bw = bufio.NewWriter(f)
	io.WriteString(w.bw, xml.Header+`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
}

func checkSheetName(name string) error {
	n := utf8.RuneCountInString(name)
	switch {
	case !utf8.ValidString(name), n > 31,
		strings.ContainsAny(name, `:\/?*[]`),
		strings.HasPrefix(name, "'"), strings.HasSuffix(name, "'"),
		strings.EqualFold(name, "History"),
		strings.ContainsFunc(name, func(r rune) bool { return !xmlChar(r) }):
		return fmt.Errorf("%w: %q", ErrSheetName, name)
	}
	return nil
}

// writeRow writes one row. Each cell is nil (empty), string, bool, int64,
// uint64, float64 or time.Time.
func (w *Writer) writeRow(cells []any) error {
	if w.closed {
		return ErrClosed
	}
	w.start()
	if w.err != nil {
		return w.err
	}
	if w.row >= maxExcelRows {
		return ErrTooManyRows
	}
	if len(cells) > maxExcelCols {
		return ErrTooManyCells
	}
	// Check every cell before writing any, so a bad value cannot leave a
	// half-written row in the file.
	for i, c := range cells {
		if s, ok := c.(string); ok {
			if err := checkCell(s); err != nil {
				return &CellError{Sheet: w.Sheet, Row: w.row + 1, Col: i + 1, Err: err}
			}
		}
		if f, ok := c.(float64); ok && (math.IsNaN(f) || math.IsInf(f, 0)) {
			return &CellError{Sheet: w.Sheet, Row: w.row + 1, Col: i + 1, Err: fmt.Errorf("%w: %v", ErrType, f)}
		}
	}
	w.row++
	fmt.Fprintf(w.bw, `<row r="%d">`, w.row)
	for i, c := range cells {
		ref := cellRef(i+1, w.row)
		switch v := c.(type) {
		case nil:
		case string:
			if v == "" {
				continue
			}
			// An inline string cell: text, never a formula.
			fmt.Fprintf(w.bw, `<c r="%s" t="inlineStr"><is><t xml:space="preserve">`, ref)
			xml.EscapeText(w.bw, []byte(v))
			io.WriteString(w.bw, `</t></is></c>`)
		case bool:
			b := "0"
			if v {
				b = "1"
			}
			fmt.Fprintf(w.bw, `<c r="%s" t="b"><v>%s</v></c>`, ref, b)
		case int64:
			w.number(ref, float64(v), strconv.FormatInt(v, 10), v > 1<<53 || v < -(1<<53))
		case uint64:
			w.number(ref, float64(v), strconv.FormatUint(v, 10), v > 1<<53)
		case float64:
			w.number(ref, v, strconv.FormatFloat(v, 'g', -1, 64), false)
		case time.Time:
			serial, style := excelDate(v)
			if serial < 0 || serial >= maxSerial+1 {
				// Excel cannot show it as a date; keep it exact as text.
				fmt.Fprintf(w.bw, `<c r="%s" t="inlineStr"><is><t>%s</t></is></c>`, ref, v.Format(time.RFC3339Nano))
				continue
			}
			fmt.Fprintf(w.bw, `<c r="%s" s="%d"><v>%s</v></c>`, ref, style, strconv.FormatFloat(serial, 'f', -1, 64))
		}
	}
	_, err := io.WriteString(w.bw, `</row>`)
	w.fail(err)
	return w.err
}

// number writes a number cell, or a text cell when Excel would lose
// digits: Excel keeps 15 significant digits, so integers beyond 2^53 are
// stored as text to stay exact.
func (w *Writer) number(ref string, f float64, text string, asText bool) {
	if asText {
		fmt.Fprintf(w.bw, `<c r="%s" t="inlineStr"><is><t>%s</t></is></c>`, ref, text)
		return
	}
	fmt.Fprintf(w.bw, `<c r="%s"><v>%s</v></c>`, ref, text)
}

func checkCell(s string) error {
	if !utf8.ValidString(s) {
		return ErrInvalidChar
	}
	n := 0
	for _, r := range s {
		if !xmlChar(r) {
			return ErrInvalidChar
		}
		n++
		if r > 0xFFFF {
			n++ // Excel counts UTF-16 units
		}
	}
	if n > maxCellChars {
		return ErrCellTooLong
	}
	return nil
}

// xmlChar reports whether r may appear in an XML 1.0 document.
func xmlChar(r rune) bool {
	return r == '\t' || r == '\n' || r == '\r' ||
		r >= 0x20 && r <= 0xD7FF || r >= 0xE000 && r <= 0xFFFD || r >= 0x10000 && r <= 0x10FFFF
}

// excelDate converts t, as shown on a wall clock in its own location, to
// an Excel serial date in the 1900 system, and picks a date or date-time
// style.
func excelDate(t time.Time) (float64, int) {
	wall := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
	d := wall.Sub(epoch1900)
	serial := d.Hours() / 24
	if wall.Before(time.Date(1900, 3, 1, 0, 0, 0, 0, time.UTC)) {
		serial-- // Excel's day 60 is 1900-02-29, which did not exist
	}
	style := styleDate
	if wall.Hour() != 0 || wall.Minute() != 0 || wall.Second() != 0 || wall.Nanosecond() != 0 {
		style = styleDateTime
	}
	return serial, style
}

type part struct{ name, body string }

func (w *Writer) parts() []part {
	var name strings.Builder
	xml.EscapeText(&name, []byte(w.Sheet))
	sheetName := strings.ReplaceAll(name.String(), `"`, "&quot;")
	return []part{
		{"[Content_Types].xml", xml.Header + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="` + ctWorkbook + `"/>` +
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
			`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
			`</Types>`},
		{"_rels/.rels", xml.Header + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
			`</Relationships>`},
		{"xl/workbook.xml", xml.Header + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
			`<sheets><sheet name="` + sheetName + `" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", xml.Header + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
			`</Relationships>`},
		{"xl/styles.xml", xml.Header + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
			`<numFmts count="2"><numFmt numFmtId="164" formatCode="yyyy-mm-dd"/><numFmt numFmtId="165" formatCode="yyyy-mm-dd hh:mm:ss"/></numFmts>` +
			`<fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts>` +
			`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
			`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
			`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
			`<cellXfs count="3">` +
			`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
			`<xf numFmtId="164" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
			`<xf numFmtId="165" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
			`</cellXfs>` +
			`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
			`</styleSheet>`},
	}
}

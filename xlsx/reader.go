// Package xlsx reads and writes Excel workbooks (.xlsx) safely, with the
// same API as the csv package in this module.
//
//	import "github.com/golibco/safefile/xlsx"
//
//	r := xlsx.NewReader(f)
//	r.Sheet = "Contacts" // optional: the first worksheet by default
//	for {
//		rec, err := r.Read()
//		if err == io.EOF {
//			break
//		}
//		if err != nil {
//			return err
//		}
//		// use rec
//	}
//
// For structs, [Unmarshal], [Decoder] and [ReadFile] work as in the csv
// package, with the same csv and validate tags.
//
// To export, [Writer], [Marshal] and [Encoder] write every string as a
// text cell, never a formula, so a value like =HYPERLINK("http://evil") is
// shown and never runs; nothing needs escaping. The Encoder writes numbers,
// booleans and dates as typed cells.
//
// The Reader adds, by default:
//   - caps on input size and on decompressed size, enforced while reading,
//     whatever the zip headers claim (zip bombs); the decompressed cap also
//     covers the memory the shared strings take, so a small file cannot
//     make the Reader hold far more than MaxUnzippedBytes
//   - rejection of duplicate zip entries, which different tools could read
//     differently, and of links that point outside the package
//   - rejection of DTDs, so no XML entity tricks
//   - rejection of macro-enabled workbooks (.xlsm) unless AllowMacros
//   - rejection of legacy .xls, encrypted workbooks and .xlsb, with a clear
//     error
//   - caps on rows, columns and cell length; styled empty cells never
//     widen a row
//   - nothing is written to disk and formulas are never evaluated: a
//     formula cell reads as the value Excel saved
//
// Cells read as text: numbers as Excel shows them in the General format
// (at most 15 significant digits), dates as 2006-01-02 or
// 2006-01-02 15:04:05, booleans as TRUE or FALSE, errors as #N/A and the
// like. Empty rows are skipped and trailing empty cells are dropped; use
// [Reader.FieldPos] for a field's row and column.
package xlsx

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/golibco/safefile/internal/limit"
	"github.com/golibco/safefile/internal/schema"
	"github.com/golibco/safefile/internal/sniff"
)

// Default limits, used when the matching Reader field is zero.
const (
	DefaultMaxBytes         = 50 << 20  // 50 MiB of .xlsx file
	DefaultMaxUnzippedBytes = 256 << 20 // 256 MiB once decompressed
	DefaultMaxRecords       = 1_000_000
	DefaultMaxFields        = maxExcelCols // 16,384: column XFD, Excel's own limit
	DefaultMaxFieldBytes    = 64 << 10     // 64 KiB
)

// Errors. Use [errors.Is] to test for them.
var (
	ErrTooLarge         = limit.ErrTooLarge
	ErrUnzippedTooLarge = errors.New("xlsx: workbook expands past MaxUnzippedBytes")
	ErrNotXLSX          = errors.New("xlsx: not an .xlsx workbook")
	ErrLegacyFormat     = errors.New("xlsx: legacy .xls or encrypted workbook; save it as .xlsx without a password")
	ErrMacros           = errors.New("xlsx: workbook contains macros")
	ErrInvalid          = errors.New("xlsx: malformed workbook")
	ErrNoSheet          = errors.New("xlsx: no such worksheet")
	ErrTooManyRecords   = errors.New("xlsx: sheet exceeds MaxRecords")
	ErrTooManyFields    = errors.New("xlsx: row exceeds MaxFields")
	ErrFieldTooLong     = errors.New("xlsx: cell exceeds MaxFieldBytes")
	ErrBinary           = sniff.ErrBinary
	ErrInvalidUTF8      = sniff.ErrInvalidUTF8
	ErrFieldCount       = schema.ErrFieldCount
)

// A CellError gives the position of an error in a sheet. Col is 0 for an
// error about a whole row.
type CellError struct {
	Sheet string
	Row   int
	Col   int
	Err   error
}

// Cell returns the cell reference, such as "B7", or "" for a whole row.
func (e *CellError) Cell() string {
	if e.Col <= 0 {
		return ""
	}
	return cellRef(e.Col, e.Row)
}

func (e *CellError) Error() string {
	msg := strings.TrimPrefix(e.Err.Error(), "xlsx: ")
	if e.Col <= 0 {
		return fmt.Sprintf("xlsx: sheet %q, row %d: %s", e.Sheet, e.Row, msg)
	}
	return fmt.Sprintf("xlsx: sheet %q, cell %s: %s", e.Sheet, e.Cell(), msg)
}

func (e *CellError) Unwrap() error { return e.Err }

// A Reader reads rows from one worksheet of an .xlsx workbook.
//
// For each limit, zero means the package default and a negative value
// means no limit.
//
// On any error the record is nil. Errors about one row (a [*CellError]
// wrapping a field or schema problem) leave the Reader usable. Errors
// about the workbook (size, malformed or unsupported file, macros, row
// count) are sticky: every later Read returns the same error.
type Reader struct {
	// Sheet names the worksheet to read, ignoring case. The default is the
	// first worksheet.
	Sheet string

	// MaxBytes caps the size of the .xlsx file. The file is read into
	// memory, as a zip needs random access.
	MaxBytes int64
	// MaxUnzippedBytes caps the bytes decompressed from the file, across
	// every part read, plus the memory the shared-string table takes. It
	// bounds the Reader's memory use.
	MaxUnzippedBytes int64
	// MaxRecords caps the number of non-empty rows, header included.
	MaxRecords int
	// MaxFields caps the column of a non-empty cell (1 is column A). The
	// default is Excel's own limit; set it lower to refuse wide sheets.
	// Empty cells never widen a row.
	MaxFields int
	// MaxFieldBytes caps the length of one cell in bytes.
	MaxFieldBytes int

	// AllowMacros reads macro-enabled workbooks (.xlsm, .xltm, .xlam). The
	// Reader never runs macros, but a file kept and later opened in Excel
	// could, so they are refused by default.
	AllowMacros bool

	// Schema, if set, checks every row against expected columns. See
	// [Schema]. Set it before the first Read.
	Schema *Schema

	src     io.Reader
	wb      *workbook
	sh      *sheetReader
	st      *schema.State
	row     int // row number of the last record
	records int
	err     error
}

// NewReader returns a new Reader that reads from r.
func NewReader(r io.Reader) *Reader {
	return &Reader{src: r}
}

// Sheets returns the names of the workbook's worksheets, in order.
func (r *Reader) Sheets() ([]string, error) {
	if err := r.load(); err != nil {
		return nil, err
	}
	names := make([]string, len(r.wb.sheets))
	for i, s := range r.wb.sheets {
		names[i] = s.name
	}
	return names, nil
}

// Read reads one row. At the end of the sheet it returns nil, [io.EOF].
func (r *Reader) Read() (record []string, err error) {
	if r.err != nil {
		return nil, r.err
	}
	if r.sh == nil {
		if err := r.openSheet(); err != nil {
			r.err = err
			return nil, err
		}
	}
	for {
		row, cells, err := r.sh.next(limit.Or(r.MaxFields, DefaultMaxFields))
		if err != nil {
			if err != io.EOF && sticky(err) {
				r.err = err
			}
			return nil, err
		}
		for len(cells) > 0 && cells[len(cells)-1] == "" {
			cells = cells[:len(cells)-1]
		}
		if len(cells) == 0 {
			continue
		}
		r.row = row
		r.records++
		if max := limit.Or(r.MaxRecords, DefaultMaxRecords); max >= 0 && r.records > max {
			r.err = ErrTooManyRecords
			return nil, r.err
		}
		if err := r.check(row, cells); err != nil {
			if sticky(err) {
				r.err = err
			}
			return nil, err
		}
		if r.st == nil {
			return cells, nil
		}
		if r.st.Header {
			if err := r.st.ReadHeader(cells); err != nil {
				r.err = &CellError{Sheet: r.sh.name, Row: row, Err: err}
				return nil, r.err
			}
			continue
		}
		if len(cells) > r.st.Width {
			return nil, &CellError{Sheet: r.sh.name, Row: row, Col: len(cells),
				Err: fmt.Errorf("%w: want %d fields, got %d", ErrFieldCount, r.st.Width, len(cells))}
		}
		for len(cells) < r.st.Width {
			cells = append(cells, "")
		}
		out, bad, err := r.st.Apply(cells, false)
		if err != nil {
			return nil, &CellError{Sheet: r.sh.name, Row: row, Col: bad + 1, Err: err}
		}
		return out, nil
	}
}

// ReadAll reads all the remaining rows. A successful call returns
// err == nil, not err == io.EOF.
func (r *Reader) ReadAll() (records [][]string, err error) {
	for {
		rec, err := r.Read()
		if err == io.EOF {
			return records, nil
		}
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
}

// FieldPos returns the row and column (1 is column A) of field in the
// record most recently returned by Read. With a Schema, field indexes the
// schema's columns; a column missing from the header gives column 0.
func (r *Reader) FieldPos(field int) (line, column int) {
	if r.st != nil && r.st.Order != nil {
		if field < 0 || field >= len(r.st.Order) {
			panic("out of range index passed to FieldPos")
		}
		return r.row, r.st.Order[field] + 1
	}
	return r.row, field + 1
}

func (r *Reader) check(row int, cells []string) error {
	max := limit.Or(r.MaxFieldBytes, DefaultMaxFieldBytes)
	for i, c := range cells {
		err := sniff.Field(c)
		if err == nil && max >= 0 && len(c) > max {
			err = ErrFieldTooLong
		}
		if err != nil {
			return &CellError{Sheet: r.sh.name, Row: row, Col: i + 1, Err: err}
		}
	}
	return nil
}

// sticky reports errors about the whole workbook.
func sticky(err error) bool {
	var ce *CellError
	if !errors.As(err, &ce) {
		return true
	}
	return errors.Is(err, ErrInvalid) || errors.Is(err, ErrBinary) || errors.Is(err, ErrInvalidUTF8)
}

func (r *Reader) load() error {
	if r.err != nil {
		return r.err
	}
	if r.wb != nil {
		return nil
	}
	lr := limit.NewReader(r.src, limit.Or(r.MaxBytes, DefaultMaxBytes), -1)
	data, err := io.ReadAll(lr)
	if err == nil {
		var p *pkg
		if p, err = openPackage(data, limit.Or(r.MaxUnzippedBytes, DefaultMaxUnzippedBytes)); err == nil {
			r.wb, err = loadWorkbook(p, r.AllowMacros)
		}
	}
	if err != nil {
		r.err = err
	}
	return err
}

func (r *Reader) openSheet() error {
	if err := r.load(); err != nil {
		return err
	}
	info := r.wb.sheets[0]
	if r.Sheet != "" {
		found := false
		for _, s := range r.wb.sheets {
			if strings.EqualFold(s.name, r.Sheet) {
				info, found = s, true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: %q", ErrNoSheet, r.Sheet)
		}
	}
	if r.Schema != nil {
		st, err := schema.NewState(r.Schema)
		if err != nil {
			return err
		}
		r.st = st
	}
	sh, err := openSheet(r.wb, info)
	if err != nil {
		return err
	}
	r.sh = sh
	return nil
}

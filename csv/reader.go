// Package csv reads and writes CSV like [encoding/csv], with safety on by
// default.
//
// The API mirrors encoding/csv: swap the import and code keeps compiling.
//
//	import "github.com/golibco/safefile/csv"
//
//	r := csv.NewReader(f)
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
// The Reader adds, by default:
//   - a cap on total input size ([Reader.MaxBytes]), reported as an error, not
//     a silent truncation like [io.LimitReader]
//   - caps on records, fields per record and field length
//   - rejection of binary input (sniffed magic bytes, NUL bytes) and invalid
//     UTF-8, so an .exe or .xlsx renamed to .csv fails fast
//   - strict quoting and a consistent field count (as encoding/csv's defaults)
//
// The Writer escapes cells that a spreadsheet would run as a formula
// (CSV/formula injection).
//
// For structs, [Unmarshal], [Decoder], [Marshal] and [Encoder] work like
// encoding/json, with validation from a validate tag. [ReadFile] goes from
// a user-supplied file name to validated structs in one call.
//
// No CSV library can prevent SQL injection: that happens where the values
// meet the database. Always pass parsed values as query parameters
// ($1, ?), never with fmt.Sprintf.
package csv

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Default limits, used when the matching Reader field is zero.
const (
	DefaultMaxBytes       = 50 << 20 // 50 MiB
	DefaultMaxRecords     = 1_000_000
	DefaultMaxFields      = 1_000
	DefaultMaxFieldBytes  = 64 << 10 // 64 KiB
	DefaultMaxRecordBytes = 1 << 20  // 1 MiB
)

// Errors that encoding/csv also returns, re-exported so callers need only
// this package.
var (
	ErrBareQuote  = csv.ErrBareQuote
	ErrQuote      = csv.ErrQuote
	ErrFieldCount = csv.ErrFieldCount
)

// Safety errors. Use [errors.Is] to test for them.
var (
	ErrTooLarge       = errors.New("csv: input exceeds MaxBytes")
	ErrRecordTooLarge = errors.New("csv: record exceeds MaxRecordBytes")
	ErrTooManyRecords = errors.New("csv: input exceeds MaxRecords")
	ErrTooManyFields  = errors.New("csv: record exceeds MaxFields")
	ErrFieldTooLong   = errors.New("csv: field exceeds MaxFieldBytes")
	ErrBinary         = errors.New("csv: input is binary, not text")
	ErrInvalidUTF8    = errors.New("csv: input is not valid UTF-8")
)

// A ParseError is returned for parsing errors. Line and column numbers are
// 1-indexed. It is the same type as encoding/csv's ParseError.
type ParseError = csv.ParseError

// A Reader reads records from a CSV-encoded file.
//
// It has the fields and methods of [encoding/csv.Reader], plus limits. For
// each limit, zero means the package default and a negative value means no
// limit.
//
// Unlike encoding/csv, Read never returns a partial record: on any error the
// record is nil. Errors about one record ([ParseError]: bad quoting, wrong
// field count, too many fields, field too long) leave the Reader usable, as
// in encoding/csv. Errors about the whole input (size, record count, binary
// data, invalid UTF-8, I/O) are sticky: every later Read returns the same
// error.
type Reader struct {
	// Comma, Comment, FieldsPerRecord, LazyQuotes, TrimLeadingSpace and
	// ReuseRecord behave as in encoding/csv.
	Comma            rune
	Comment          rune
	FieldsPerRecord  int
	LazyQuotes       bool
	TrimLeadingSpace bool
	ReuseRecord      bool

	// MaxBytes caps the total input size in bytes.
	MaxBytes int64
	// MaxRecords caps the number of records, header included.
	MaxRecords int
	// MaxFields caps the number of fields in one record.
	MaxFields int
	// MaxFieldBytes caps the length of one field in bytes.
	MaxFieldBytes int
	// MaxRecordBytes caps the bytes read for one record, and so the memory
	// one record can use. It is enforced while reading, before the record
	// is built, so one huge or unterminated quoted field cannot exhaust
	// memory (golang/go#20169). Read-ahead makes it approximate, to within
	// 4 KiB.
	MaxRecordBytes int

	// Schema, if set, checks every record against expected columns. See
	// [Schema]. Set it before the first Read.
	Schema *Schema

	src     io.Reader
	u       *csv.Reader
	records int
	skipped int64 // bytes of byte order mark skipped
	err     error // sticky error
	schema  *schemaState
	mr      *maxReader
}

// NewReader returns a new Reader that reads from r.
func NewReader(r io.Reader) *Reader {
	return &Reader{Comma: ',', src: r}
}

// Read reads one record (a slice of fields) from r. At end of input it
// returns nil, [io.EOF].
func (r *Reader) Read() (record []string, err error) {
	return r.read(r.ReuseRecord)
}

// ReadAll reads all the remaining records from r. A successful call returns
// err == nil, not err == io.EOF.
func (r *Reader) ReadAll() (records [][]string, err error) {
	for {
		rec, err := r.read(false)
		if err == io.EOF {
			return records, nil
		}
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
}

// FieldPos returns the line and column of field in the record most recently
// returned by Read, as in encoding/csv. It panics if field is out of range.
func (r *Reader) FieldPos(field int) (line, column int) {
	if r.u == nil {
		panic("out of range index passed to FieldPos")
	}
	if r.schema != nil && r.schema.order != nil {
		if field < 0 || field >= len(r.schema.order) {
			panic("out of range index passed to FieldPos")
		}
		field = r.schema.order[field]
		if field < 0 { // optional column absent from the header
			line, _ := r.u.FieldPos(0)
			return line, 0
		}
	}
	return r.u.FieldPos(field)
}

// InputOffset returns the input stream byte offset of the current reader
// position, as in encoding/csv. It counts any UTF-8 byte order mark that
// was skipped.
func (r *Reader) InputOffset() int64 {
	if r.u == nil {
		return 0
	}
	return r.skipped + r.u.InputOffset()
}

func (r *Reader) read(reuse bool) ([]string, error) {
	if r.err != nil {
		return nil, r.err
	}
	if r.u == nil {
		if err := r.init(); err != nil {
			r.err = err
			return nil, err
		}
	}
	r.u.Comma = r.Comma
	r.u.Comment = r.Comment
	r.u.FieldsPerRecord = r.FieldsPerRecord
	r.u.LazyQuotes = r.LazyQuotes
	r.u.TrimLeadingSpace = r.TrimLeadingSpace
	r.u.ReuseRecord = reuse

	r.mr.window = 0
	rec, err := r.u.Read()
	// encoding/csv records the first record's field count in
	// FieldsPerRecord; keep it so the next sync does not reset it.
	r.FieldsPerRecord = r.u.FieldsPerRecord
	if err != nil {
		var pe *ParseError
		if err != io.EOF && !errors.As(err, &pe) {
			r.err = err // size limit or I/O error: the stream is done
		}
		return nil, err
	}
	if err := r.check(rec); err != nil {
		if errors.Is(err, ErrBinary) || errors.Is(err, ErrInvalidUTF8) || errors.Is(err, ErrTooManyRecords) {
			r.err = err
		}
		return nil, err
	}
	if st := r.schema; st != nil {
		if st.header {
			if err := st.readHeader(rec); err != nil {
				r.err = err
				return nil, err
			}
			return r.read(reuse)
		}
		out, bad, err := st.apply(rec, reuse)
		if err != nil {
			start, _ := r.u.FieldPos(0)
			line, col := start, 1
			if bad >= 0 {
				line, col = r.u.FieldPos(bad)
			}
			return nil, &ParseError{StartLine: start, Line: line, Column: col, Err: err}
		}
		return out, nil
	}
	return rec, nil
}

// init sniffs the start of the input and builds the underlying reader.
func (r *Reader) init() error {
	r.mr = &maxReader{r: r.src, n: -1, windowMax: -1}
	if max := limit64(r.MaxBytes, DefaultMaxBytes); max >= 0 {
		r.mr.n = max + 1
	}
	if max := limit(r.MaxRecordBytes, DefaultMaxRecordBytes); max >= 0 {
		r.mr.windowMax = int64(max) + readAhead
	}
	br := bufio.NewReaderSize(r.mr, readAhead)
	head, err := br.Peek(512)
	if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
		return err
	}
	if bytes.HasPrefix(head, bom) {
		br.Discard(len(bom))
		r.skipped = int64(len(bom))
		head = head[len(bom):]
	}
	// DetectContentType calls any control byte "application/octet-stream".
	// Reject that only for NUL, which no text file contains; other control
	// characters are left to Schema, so the result does not depend on
	// whether they fall in the first 512 bytes. Anything it recognises as
	// a format (zip, exe, pdf, html, images, ...) is rejected.
	switch ct := http.DetectContentType(head); {
	case strings.HasPrefix(ct, "text/plain"):
	case ct == "application/octet-stream" && bytes.IndexByte(head, 0) < 0:
	default:
		return ErrBinary
	}
	r.u = csv.NewReader(br)
	if r.Schema != nil {
		st, err := newSchemaState(r.Schema)
		if err != nil {
			return err
		}
		r.schema = st
		if r.FieldsPerRecord == 0 {
			r.FieldsPerRecord = -1 // the schema checks the field count
		}
	}
	return nil
}

var bom = []byte("\xEF\xBB\xBF")

func (r *Reader) check(rec []string) error {
	r.records++
	if max := limit(r.MaxRecords, DefaultMaxRecords); max >= 0 && r.records > max {
		return ErrTooManyRecords
	}
	if max := limit(r.MaxFields, DefaultMaxFields); max >= 0 && len(rec) > max {
		line, _ := r.u.FieldPos(0)
		return &ParseError{StartLine: line, Line: line, Column: 1, Err: ErrTooManyFields}
	}
	maxField := limit(r.MaxFieldBytes, DefaultMaxFieldBytes)
	for i, f := range rec {
		var err error
		switch {
		case maxField >= 0 && len(f) > maxField:
			err = ErrFieldTooLong
		case strings.IndexByte(f, 0) >= 0:
			err = ErrBinary
		case !utf8.ValidString(f):
			err = ErrInvalidUTF8
		default:
			continue
		}
		line, col := r.u.FieldPos(i)
		start, _ := r.u.FieldPos(0)
		return &ParseError{StartLine: start, Line: line, Column: col, Err: err}
	}
	return nil
}

func limit(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

func limit64(v, def int64) int64 {
	if v == 0 {
		return def
	}
	return v
}

const readAhead = 4096

// maxReader enforces MaxBytes and MaxRecordBytes on the raw input.
//
// For MaxBytes it reads at most n-1 bytes, then returns ErrTooLarge if more
// remain. Unlike io.LimitReader it reports the overflow instead of silently
// truncating, so a cut-off file can never look complete.
//
// For MaxRecordBytes, window counts bytes read since the Reader started the
// current record; past windowMax it returns ErrRecordTooLarge.
type maxReader struct {
	r         io.Reader
	n         int64 // bytes allowed plus one; negative means no limit
	window    int64
	windowMax int64 // negative means no limit
}

func (m *maxReader) Read(p []byte) (int, error) {
	if m.windowMax >= 0 && m.window > m.windowMax {
		return 0, ErrRecordTooLarge
	}
	if m.n < 0 {
		n, err := m.r.Read(p)
		m.window += int64(n)
		return n, err
	}
	if m.n == 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > m.n {
		p = p[:m.n]
	}
	n, err := m.r.Read(p)
	m.n -= int64(n)
	m.window += int64(n)
	if m.n == 0 {
		return n - 1, ErrTooLarge
	}
	return n, err
}

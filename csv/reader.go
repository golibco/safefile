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

	"github.com/golibco/safefile/internal/limit"
	"github.com/golibco/safefile/internal/schema"
	"github.com/golibco/safefile/internal/sniff"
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
	ErrTooLarge       = limit.ErrTooLarge
	ErrRecordTooLarge = limit.ErrRecordTooLarge
	ErrTooManyRecords = errors.New("csv: input exceeds MaxRecords")
	ErrTooManyFields  = errors.New("csv: record exceeds MaxFields")
	ErrFieldTooLong   = errors.New("csv: field exceeds MaxFieldBytes")
	ErrBinary         = sniff.ErrBinary
	ErrInvalidUTF8    = sniff.ErrInvalidUTF8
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
	st      *schema.State
	lr      *limit.Reader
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
	if r.st != nil && r.st.Order != nil {
		if field < 0 || field >= len(r.st.Order) {
			panic("out of range index passed to FieldPos")
		}
		field = r.st.Order[field]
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

	r.lr.StartRecord()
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
	if st := r.st; st != nil {
		if st.Header {
			if err := st.ReadHeader(rec); err != nil {
				r.err = err
				return nil, err
			}
			return r.read(reuse)
		}
		out, bad, err := st.Apply(rec, reuse)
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
	r.lr = limit.NewReader(r.src,
		limit.Or(r.MaxBytes, DefaultMaxBytes),
		int64(limit.Or(r.MaxRecordBytes, DefaultMaxRecordBytes)))
	br := bufio.NewReaderSize(r.lr, limit.ReadAhead)
	head, err := br.Peek(512)
	if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
		return err
	}
	if bytes.HasPrefix(head, sniff.BOM) {
		br.Discard(len(sniff.BOM))
		r.skipped = int64(len(sniff.BOM))
		head = head[len(sniff.BOM):]
	}
	if err := sniff.Head(head); err != nil {
		return err
	}
	r.u = csv.NewReader(br)
	if r.Schema != nil {
		st, err := schema.NewState(r.Schema)
		if err != nil {
			return err
		}
		r.st = st
		if r.FieldsPerRecord == 0 {
			r.FieldsPerRecord = -1 // the schema checks the field count
		}
	}
	return nil
}

func (r *Reader) check(rec []string) error {
	r.records++
	if max := limit.Or(r.MaxRecords, DefaultMaxRecords); max >= 0 && r.records > max {
		return ErrTooManyRecords
	}
	if max := limit.Or(r.MaxFields, DefaultMaxFields); max >= 0 && len(rec) > max {
		line, _ := r.u.FieldPos(0)
		return &ParseError{StartLine: line, Line: line, Column: 1, Err: ErrTooManyFields}
	}
	maxField := limit.Or(r.MaxFieldBytes, DefaultMaxFieldBytes)
	for i, f := range rec {
		err := sniff.Field(f)
		if err == nil && maxField >= 0 && len(f) > maxField {
			err = ErrFieldTooLong
		}
		if err == nil {
			continue
		}
		line, col := r.u.FieldPos(i)
		start, _ := r.u.FieldPos(0)
		return &ParseError{StartLine: start, Line: line, Column: col, Err: err}
	}
	return nil
}

package xlsx

import (
	"bytes"
	"io"

	"github.com/golibco/safefile"
	"github.com/golibco/safefile/internal/decode"
)

// Unmarshal parses an .xlsx workbook into v, a pointer to a slice of
// structs (or of struct pointers), reading the first worksheet, whose first
// non-empty row is the header. It is all or nothing: on any error v is
// unchanged. Columns map to fields as in the csv package: by csv tag or
// field name, with validate tag rules.
func Unmarshal(data []byte, v any) error {
	return NewDecoder(bytes.NewReader(data)).decodeAll(v)
}

// ReadFile opens name inside dir with [safefile.Open], so the name cannot
// leave dir, and decodes the first worksheet into v, as [Unmarshal] does.
//
//	var contacts []Contact
//	err := xlsx.ReadFile("/srv/uploads", userFilename, &contacts)
func ReadFile(dir, name string, v any) error {
	f, err := safefile.Open(dir, name)
	if err != nil {
		return err
	}
	defer f.Close()
	return NewDecoder(f).decodeAll(v)
}

// A Decoder reads structs from a worksheet whose first non-empty row is a
// header. Columns map to fields by csv tag or field name, case-insensitively
// and in any order; validate tags, time layouts and Validate() methods work
// as in the csv package.
//
// The embedded [Reader] picks the sheet and sets limits, for example
// dec.Sheet or dec.MaxBytes. Do not call Read on a Decoder.
type Decoder struct {
	*Reader
	disallowUnknown bool
	dec             *decode.Struct
}

// NewDecoder returns a Decoder that reads from r.
func NewDecoder(r io.Reader) *Decoder {
	return &Decoder{Reader: NewReader(r)}
}

// DisallowUnknownFields makes the Decoder reject a header that has a
// column no struct field uses.
func (d *Decoder) DisallowUnknownFields() { d.disallowUnknown = true }

// Header returns the header row, once the first Decode has read it.
func (d *Decoder) Header() []string {
	if d.st == nil || d.st.Header {
		return nil
	}
	return d.st.Names
}

// Decode reads the next row into v, which must be a pointer to a struct,
// always of the same type. Fields are reset to their zero values first. At
// the end of the sheet Decode returns [io.EOF].
//
// A row that fails a check returns a [*CellError] wrapping a [*FieldError]
// and leaves the Decoder usable, so the caller may skip it.
func (d *Decoder) Decode(v any) error {
	if d.dec == nil {
		if d.Reader.sh != nil {
			return decode.ErrAfterRead
		}
		st, s, err := decode.For(v, d.disallowUnknown)
		if err != nil {
			return err
		}
		d.Reader.Schema, d.dec = s, st
	} else if err := d.dec.Check(v); err != nil {
		return err
	}
	rec, err := d.Reader.Read()
	if err != nil {
		return err
	}
	return d.dec.Fill(v, rec, func(i int, err error) error {
		row, col := d.row, 0
		if i >= 0 {
			row, col = d.FieldPos(i)
		}
		return &CellError{Sheet: d.sh.name, Row: row, Col: col, Err: err}
	})
}

func (d *Decoder) decodeAll(v any) error { return decode.All(v, d.Decode) }

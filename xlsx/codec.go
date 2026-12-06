package xlsx

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"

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

// Marshal returns an .xlsx workbook holding v, a slice of structs (or of
// struct pointers), with a header row, like [encoding/json.Marshal]. Fields
// map to columns as for [Decoder]. Strings are text cells and never
// formulas; numbers, booleans and times are typed cells. See [Encoder].
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := NewEncoder(&buf)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// An Encoder writes structs as rows of a workbook, with a header row
// first. The embedded [Writer] sets the sheet name; call Close when done.
//
// Cells are typed: strings and encoding.TextMarshaler values are text,
// never formulas; integers and floats are numbers (integers beyond 2^53,
// which Excel would round, are text); bools are TRUE/FALSE; time.Time is a
// date, or a date and time, as shown on a wall clock in the time's own
// location. A nil pointer or zero time leaves the cell empty.
type Encoder struct {
	*Writer
	dec *decode.Struct
}

// NewEncoder returns an Encoder that writes a workbook to w.
func NewEncoder(w io.Writer) *Encoder {
	return &Encoder{Writer: NewWriter(w)}
}

// Encode writes v, a struct, a pointer to a struct, or a slice of either.
// The first call writes the header row. Every struct must be of the same
// type.
func (e *Encoder) Encode(v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		for i := range rv.Len() {
			if err := e.encode(rv.Index(i)); err != nil {
				return err
			}
		}
		if rv.Len() == 0 {
			return e.header(reflect.New(elemStruct(rv.Type())).Interface())
		}
		return nil
	}
	return e.encode(rv)
}

func elemStruct(t reflect.Type) reflect.Type {
	t = t.Elem()
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func (e *Encoder) encode(rv reflect.Value) error {
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return errors.New("xlsx: Encode of a nil pointer")
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return fmt.Errorf("xlsx: Encode needs a struct, got %v", rv.Type())
	}
	ptr := reflect.New(rv.Type())
	ptr.Elem().Set(rv)
	if err := e.header(ptr.Interface()); err != nil {
		return err
	}
	row := make([]any, len(e.dec.Fields))
	for i := range e.dec.Fields {
		v, err := e.dec.Fields[i].Value(ptr.Elem())
		if err != nil {
			return err
		}
		row[i] = v
	}
	return e.writeRow(row)
}

// header checks v's type and writes the header row on first use.
func (e *Encoder) header(v any) error {
	if e.dec != nil {
		return e.dec.Check(v)
	}
	if e.Writer.row > 0 {
		return errors.New("xlsx: Encode after Write")
	}
	st, _, err := decode.For(v, false)
	if err != nil {
		return err
	}
	e.dec = st
	names := make([]string, len(st.Fields))
	for i, f := range st.Fields {
		names[i] = f.Name
	}
	return e.Write(names)
}

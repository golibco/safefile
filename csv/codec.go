package csv

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/golibco/safefile"
	"github.com/golibco/safefile/internal/fields"
)

// Unmarshal parses CSV data with a header row into v, which must be a
// pointer to a slice of structs (or of struct pointers). It works like
// [encoding/json.Unmarshal]; see [Decoder] for how columns map to fields.
//
// Unmarshal is all or nothing: on any error v is left unchanged. To skip
// bad rows instead, use a [Decoder].
func Unmarshal(data []byte, v any) error {
	return NewDecoder(bytes.NewReader(data)).decodeAll(v)
}

// ReadFile opens name inside dir with [safefile.Open], so the name cannot
// leave dir, and decodes the whole file into v, as [Unmarshal] does.
//
//	var contacts []Contact
//	err := csv.ReadFile("/srv/uploads", userFilename, &contacts)
func ReadFile(dir, name string, v any) error {
	f, err := safefile.Open(dir, name)
	if err != nil {
		return err
	}
	defer f.Close()
	return NewDecoder(f).decodeAll(v)
}

// A Decoder reads structs from a CSV stream with a header row, like
// [encoding/json.Decoder].
//
// Columns match struct fields by name, case-insensitively and in any order.
// The name is the field's csv tag, or the field name; csv:"-" skips a
// field. Fields may be strings, bools, integers, floats, time.Time, types
// that implement [encoding.TextUnmarshaler], or pointers to these. An empty
// cell leaves the zero value (nil for a pointer).
//
// Tags:
//
//	Name   string    `csv:"name" validate:"required,max=100"`
//	Email  string    `csv:"email" validate:"required,email"`
//	Age    *int      `csv:"age" validate:"min=0,max=150"`
//	Plan   string    `csv:"plan" validate:"oneof=free pro"`
//	Joined time.Time `csv:"joined" layout:"2006-01-02"`
//
// The validate tag uses go-playground/validator's syntax for these rules:
// required, min, max and len (length in characters for text, value for
// numbers), oneof (space-separated) and email. An unknown rule is an
// error, so a typo cannot silently skip a check. allowcontrol lets a text
// field hold control and bidi characters, which are rejected by default
// (see [Column.AllowControl]). A time.Time field without a layout tag
// accepts RFC 3339 or 2006-01-02.
//
// A column for a required field must be in the header. Other columns may
// be missing, and columns with no field are ignored unless
// [Decoder.DisallowUnknownFields] is called.
//
// If the struct has a method Validate() error, Decode calls it after
// filling the struct, for checks across fields.
//
// The embedded [Reader] sets the limits and format, for example
// dec.MaxBytes or dec.Comma. Do not call Read on a Decoder.
type Decoder struct {
	*Reader
	disallowUnknown bool
	typ             reflect.Type
	fields          []fields.Field
}

// NewDecoder returns a Decoder that reads from r.
func NewDecoder(r io.Reader) *Decoder {
	return &Decoder{Reader: NewReader(r)}
}

// DisallowUnknownFields makes the Decoder reject a header that has a
// column no struct field uses, like [encoding/json.Decoder.DisallowUnknownFields].
func (d *Decoder) DisallowUnknownFields() { d.disallowUnknown = true }

// Header returns the header row, once the first Decode has read it.
func (d *Decoder) Header() []string {
	if d.schema == nil || d.schema.header {
		return nil
	}
	return d.schema.names
}

// Decode reads the next record into v, which must be a pointer to a
// struct, always of the same type. Fields are reset to their zero values
// first. At the end of input Decode returns [io.EOF].
//
// A record that fails a check returns a [*ParseError] wrapping a
// [*FieldError] and leaves the Decoder usable, so the caller may skip it.
func (d *Decoder) Decode(v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("csv: Decode needs a non-nil pointer to a struct, got %T", v)
	}
	if err := d.setType(rv.Elem().Type()); err != nil {
		return err
	}
	rec, err := d.Reader.Read()
	if err != nil {
		return err
	}
	sv := rv.Elem()
	sv.SetZero()
	for i := range d.fields {
		f := &d.fields[i]
		if err := f.Set(sv, rec[i]); err != nil {
			line, col := d.FieldPos(i)
			start, _ := d.FieldPos(0)
			return &ParseError{StartLine: start, Line: line, Column: col, Err: &FieldError{Column: f.Name, Err: err}}
		}
	}
	if val, ok := v.(interface{ Validate() error }); ok {
		if err := val.Validate(); err != nil {
			start, _ := d.FieldPos(0)
			return &ParseError{StartLine: start, Line: start, Column: 1, Err: err}
		}
	}
	return nil
}

func (d *Decoder) setType(t reflect.Type) error {
	if d.typ != nil {
		if t != d.typ {
			return fmt.Errorf("csv: Decode into %v after %v", t, d.typ)
		}
		return nil
	}
	if d.Reader.u != nil {
		return errors.New("csv: Decode after Read")
	}
	fs, err := fields.Of(t)
	if err != nil {
		return err
	}
	cols := make([]Column, len(fs))
	for i, f := range fs {
		cols[i] = Column{
			Name:         f.Name,
			Optional:     !f.Rules.Required,
			AllowControl: f.Rules.AllowControl,
		}
	}
	d.Reader.Schema = &Schema{Columns: cols, Header: true, AllowExtraColumns: !d.disallowUnknown}
	d.typ, d.fields = t, fs
	return nil
}

func (d *Decoder) decodeAll(v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Slice {
		return fmt.Errorf("csv: need a non-nil pointer to a slice, got %T", v)
	}
	st := rv.Elem().Type().Elem()
	isPtr := st.Kind() == reflect.Pointer
	if isPtr {
		st = st.Elem()
	}
	if st.Kind() != reflect.Struct {
		return fmt.Errorf("csv: need a slice of structs, got %T", v)
	}
	out := reflect.MakeSlice(rv.Elem().Type(), 0, 0)
	for {
		p := reflect.New(st)
		err := d.Decode(p.Interface())
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if isPtr {
			out = reflect.Append(out, p)
		} else {
			out = reflect.Append(out, p.Elem())
		}
	}
	rv.Elem().Set(out)
	return nil
}

// Marshal returns the CSV encoding of v, a slice of structs (or of struct
// pointers), with a header row, like [encoding/json.Marshal]. Cells are
// escaped as [Writer] does. See [Decoder] for the field mapping.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := NewEncoder(&buf)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	enc.Flush()
	return buf.Bytes(), enc.Error()
}

// An Encoder writes structs as CSV records, with a header row first, like
// [encoding/json.Encoder]. The embedded [Writer] sets the format and
// escaping, for example enc.Comma or enc.Escape. Call Flush when done and
// check Error.
type Encoder struct {
	*Writer
	typ    reflect.Type
	fields []fields.Field
	row    []string
}

// NewEncoder returns an Encoder that writes to w.
func NewEncoder(w io.Writer) *Encoder {
	return &Encoder{Writer: NewWriter(w)}
}

// Encode writes v, a struct, a pointer to a struct, or a slice of either.
// The first call writes the header row. Every struct must be of the same
// type.
func (e *Encoder) Encode(v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		et := rv.Type().Elem()
		if et.Kind() == reflect.Pointer {
			et = et.Elem()
		}
		if err := e.setType(et); err != nil {
			return err
		}
		for i := range rv.Len() {
			if err := e.encode(rv.Index(i)); err != nil {
				return err
			}
		}
		return nil
	}
	return e.encode(rv)
}

func (e *Encoder) encode(rv reflect.Value) error {
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return errors.New("csv: Encode of a nil pointer")
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return fmt.Errorf("csv: Encode needs a struct, got %v", rv.Type())
	}
	if err := e.setType(rv.Type()); err != nil {
		return err
	}
	e.row = e.row[:0]
	for i := range e.fields {
		s, err := e.fields[i].Format(rv)
		if err != nil {
			return err
		}
		e.row = append(e.row, s)
	}
	return e.Write(e.row)
}

func (e *Encoder) setType(t reflect.Type) error {
	if e.typ != nil {
		if t != e.typ {
			return fmt.Errorf("csv: Encode of %v after %v", t, e.typ)
		}
		return nil
	}
	if t.Kind() != reflect.Struct {
		return fmt.Errorf("csv: Encode needs structs, got %v", t)
	}
	fs, err := fields.Of(t)
	if err != nil {
		return err
	}
	header := make([]string, len(fs))
	for i, f := range fs {
		header[i] = f.Name
	}
	e.typ, e.fields = t, fs
	return e.Write(header)
}

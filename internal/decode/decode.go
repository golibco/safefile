// Package decode fills structs from schema-ordered records. The csv and
// xlsx Decoders share it; each supplies how to report a position.
package decode

import (
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/golibco/safefile/internal/fields"
	"github.com/golibco/safefile/internal/schema"
)

// A Struct decodes records into one struct type.
type Struct struct {
	Type   reflect.Type
	Fields []fields.Field
}

// For returns a Struct for the type v points to, and the header Schema
// that reads records in field order. A column is optional unless its field
// is required.
func For(v any, disallowUnknown bool) (*Struct, *schema.Schema, error) {
	t, err := target(v)
	if err != nil {
		return nil, nil, err
	}
	fs, err := fields.Of(t)
	if err != nil {
		return nil, nil, err
	}
	cols := make([]schema.Column, len(fs))
	for i, f := range fs {
		cols[i] = schema.Column{
			Name:         f.Name,
			Optional:     !f.Rules.Required,
			AllowControl: f.Rules.AllowControl,
		}
	}
	s := &schema.Schema{Columns: cols, Header: true, AllowExtraColumns: !disallowUnknown}
	return &Struct{Type: t, Fields: fs}, s, nil
}

func target(v any) (reflect.Type, error) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return nil, fmt.Errorf("safefile: Decode needs a non-nil pointer to a struct, got %T", v)
	}
	return rv.Elem().Type(), nil
}

// Check reports an error if v does not point to a value of s's type.
func (s *Struct) Check(v any) error {
	t, err := target(v)
	if err != nil {
		return err
	}
	if t != s.Type {
		return fmt.Errorf("safefile: Decode into %v after %v", t, s.Type)
	}
	return nil
}

// Fill resets the struct v points to and fills it from rec, which is in
// field order. A field that fails is reported through at(i, err), where
// err is a *schema.FieldError; a failing Validate() method through
// at(-1, err).
func (s *Struct) Fill(v any, rec []string, at func(i int, err error) error) error {
	sv := reflect.ValueOf(v).Elem()
	sv.SetZero()
	for i := range s.Fields {
		f := &s.Fields[i]
		if err := f.Set(sv, rec[i]); err != nil {
			return at(i, &schema.FieldError{Column: f.Name, Err: err})
		}
	}
	if val, ok := v.(interface{ Validate() error }); ok {
		if err := val.Validate(); err != nil {
			return at(-1, err)
		}
	}
	return nil
}

// ErrAfterRead is returned by a Decoder used after its Reader was read
// directly.
var ErrAfterRead = errors.New("safefile: Decode after Read")

// All decodes every record into v, a pointer to a slice of structs or of
// struct pointers, calling decode for each. It is all or nothing: on error
// v is unchanged.
func All(v any, decode func(any) error) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Slice {
		return fmt.Errorf("safefile: need a non-nil pointer to a slice, got %T", v)
	}
	et := rv.Elem().Type().Elem()
	isPtr := et.Kind() == reflect.Pointer
	if isPtr {
		et = et.Elem()
	}
	if et.Kind() != reflect.Struct {
		return fmt.Errorf("safefile: need a slice of structs, got %T", v)
	}
	out := reflect.MakeSlice(rv.Elem().Type(), 0, 0)
	for {
		p := reflect.New(et)
		err := decode(p.Interface())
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

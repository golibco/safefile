// Package fields maps struct fields to text cells: names from csv tags,
// conversion to and from text, and validate-tag rules.
package fields

import (
	"encoding"
	"errors"
	"fmt"
	"math"
	"net/mail"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Errors for a cell that fails a check. Public packages re-export them.
var (
	ErrRequired   = errors.New("required field is empty")
	ErrType       = errors.New("field has the wrong type")
	ErrTooLong    = errors.New("field is longer than MaxLen")
	ErrNotAllowed = errors.New("field is not an allowed value")
	ErrRange      = errors.New("field is out of range")
	ErrEmail      = errors.New("field is not an email address")
)

// NormName is the form column names are compared in: trimmed and lower
// case.
func NormName(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// kind is how a struct field is converted to and from text.
type kind int

const (
	kString kind = iota
	kBool
	kInt
	kUint
	kFloat
	kTime
	kText // encoding.TextUnmarshaler / TextMarshaler
)

var (
	timeType            = reflect.TypeFor[time.Time]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
	textMarshalerType   = reflect.TypeFor[encoding.TextMarshaler]()
)

// A Field is one struct field mapped to a column.
type Field struct {
	Name   string // column name
	GoName string // for error messages about the struct
	index  []int
	ptr    bool         // field is a pointer to base
	base   reflect.Type // the field's type, without the pointer
	kind   kind
	layout string // time layout from the layout tag
	Rules  Rules
}

// Rules come from the validate tag: comma-separated rules, with values
// after "=", for example "required,min=1,max=100,oneof=a b".
type Rules struct {
	Required     bool
	min, max     float64
	hasMin       bool
	hasMax       bool
	length       int
	hasLen       bool
	oneof        []string
	email        bool
	AllowControl bool // left to the caller's text check
}

var cache sync.Map // reflect.Type -> []Field

// Of returns the fields of struct type t, in order. Exported fields are
// included unless tagged csv:"-"; fields of embedded structs are promoted.
func Of(t reflect.Type) ([]Field, error) {
	if f, ok := cache.Load(t); ok {
		return f.([]Field), nil
	}
	var fields []Field
	seen := map[string]string{}
	for _, sf := range reflect.VisibleFields(t) {
		if sf.Anonymous {
			continue // its exported fields are visited on their own
		}
		if !sf.IsExported() {
			continue
		}
		tag := sf.Tag.Get("csv")
		if tag == "-" {
			continue
		}
		if err := checkPath(t, sf.Index); err != nil {
			return nil, fmt.Errorf("safefile: field %s: %w", sf.Name, err)
		}
		name, _, _ := strings.Cut(tag, ",")
		if name == "" {
			name = sf.Name
		}
		f := Field{Name: name, GoName: sf.Name, index: sf.Index, base: sf.Type, layout: sf.Tag.Get("layout")}
		if f.base.Kind() == reflect.Pointer {
			f.ptr = true
			f.base = f.base.Elem()
		}
		k, err := kindOf(f.base)
		if err != nil {
			return nil, fmt.Errorf("safefile: field %s: %w", sf.Name, err)
		}
		f.kind = k
		if f.layout != "" && k != kTime {
			return nil, fmt.Errorf("safefile: field %s: layout tag on a %v field", sf.Name, f.base)
		}
		if f.Rules, err = parseRules(sf.Tag.Get("validate"), k); err != nil {
			return nil, fmt.Errorf("safefile: field %s: %w", sf.Name, err)
		}
		key := NormName(name)
		if other, dup := seen[key]; dup {
			return nil, fmt.Errorf("safefile: fields %s and %s both use column %q", other, sf.Name, name)
		}
		seen[key] = sf.Name
		fields = append(fields, f)
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("safefile: %v has no exported fields", t)
	}
	cache.Store(t, fields)
	return fields, nil
}

// checkPath rejects fields promoted through an embedded pointer, which
// would need allocating on decode and may be nil on encode.
func checkPath(t reflect.Type, index []int) error {
	for _, i := range index[:len(index)-1] {
		f := t.Field(i)
		if f.Type.Kind() == reflect.Pointer {
			return errors.New("promoted through an embedded pointer, which is not supported")
		}
		t = f.Type
	}
	return nil
}

func kindOf(t reflect.Type) (kind, error) {
	if t == timeType {
		return kTime, nil
	}
	if reflect.PointerTo(t).Implements(textUnmarshalerType) {
		return kText, nil
	}
	switch t.Kind() {
	case reflect.String:
		return kString, nil
	case reflect.Bool:
		return kBool, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return kInt, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return kUint, nil
	case reflect.Float32, reflect.Float64:
		return kFloat, nil
	}
	return 0, fmt.Errorf("unsupported type %v", t)
}

func parseRules(tag string, k kind) (Rules, error) {
	var r Rules
	if tag == "" {
		return r, nil
	}
	sized := k == kString || k == kText || k == kInt || k == kUint || k == kFloat
	for _, part := range strings.Split(tag, ",") {
		key, val, hasVal := strings.Cut(strings.TrimSpace(part), "=")
		num := func() (float64, error) {
			if !hasVal {
				return 0, fmt.Errorf("validate rule %q needs a value", key)
			}
			if !sized {
				return 0, fmt.Errorf("validate rule %q does not apply to this type", key)
			}
			return strconv.ParseFloat(val, 64)
		}
		var err error
		switch key {
		case "":
		case "required":
			r.Required = true
		case "min":
			r.min, err = num()
			r.hasMin = true
		case "max":
			r.max, err = num()
			r.hasMax = true
		case "len":
			var n float64
			n, err = num()
			r.length, r.hasLen = int(n), true
			if err == nil && (k != kString && k != kText || n != math.Trunc(n) || n < 0) {
				err = errors.New(`validate rule "len" needs a text field and a whole number`)
			}
		case "oneof":
			r.oneof = strings.Fields(val)
			if len(r.oneof) == 0 {
				err = errors.New(`validate rule "oneof" needs values`)
			}
		case "email":
			r.email = true
			if k != kString {
				err = errors.New(`validate rule "email" needs a string field`)
			}
		case "allowcontrol":
			r.AllowControl = true
		default:
			// Fail closed: an unknown rule must not look like a check.
			err = fmt.Errorf("unknown validate rule %q", key)
		}
		if err != nil {
			return r, err
		}
	}
	return r, nil
}

// Set converts s and stores it in the field of struct v. An empty s leaves
// the zero value, unless the field is required.
func (f *Field) Set(v reflect.Value, s string) error {
	if s == "" {
		if f.Rules.Required {
			return ErrRequired
		}
		return nil // leave the zero value (nil for pointers)
	}
	fv := v.FieldByIndex(f.index)
	if f.ptr {
		p := reflect.New(f.base)
		fv.Set(p)
		fv = p.Elem()
	}
	var num float64 // numeric value, for min and max
	switch f.kind {
	case kString:
		fv.SetString(s)
	case kBool:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return typeErr(f)
		}
		fv.SetBool(b)
	case kInt:
		n, err := strconv.ParseInt(s, 10, f.base.Bits())
		if err != nil {
			return typeErr(f)
		}
		fv.SetInt(n)
		num = float64(n)
	case kUint:
		n, err := strconv.ParseUint(s, 10, f.base.Bits())
		if err != nil {
			return typeErr(f)
		}
		fv.SetUint(n)
		num = float64(n)
	case kFloat:
		n, err := strconv.ParseFloat(s, f.base.Bits())
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return typeErr(f)
		}
		fv.SetFloat(n)
		num = n
	case kTime:
		t, err := parseTime(s, f.layout)
		if err != nil {
			return typeErr(f)
		}
		fv.Set(reflect.ValueOf(t))
	case kText:
		if err := fv.Addr().Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(s)); err != nil {
			return fmt.Errorf("%w: %w", ErrType, err)
		}
	}
	return f.Rules.check(s, num, f.kind)
}

func typeErr(f *Field) error {
	switch f.kind {
	case kTime:
		layout := f.layout
		if layout == "" {
			layout = "RFC 3339, 2006-01-02 or 2006-01-02 15:04:05"
		}
		return fmt.Errorf("%w: want a time (%s)", ErrType, layout)
	}
	return fmt.Errorf("%w: want %v", ErrType, f.base)
}

func (r *Rules) check(s string, num float64, k kind) error {
	if r.oneof != nil && !slices.Contains(r.oneof, s) {
		return ErrNotAllowed
	}
	size := num
	if k == kString || k == kText {
		size = float64(utf8.RuneCountInString(s))
	}
	if r.hasLen && int(size) != r.length {
		return ErrRange
	}
	if r.hasMin && size < r.min {
		return ErrRange
	}
	if r.hasMax && size > r.max {
		if k == kString || k == kText {
			return ErrTooLong
		}
		return ErrRange
	}
	if r.email {
		a, err := mail.ParseAddress(s)
		if err != nil || a.Address != s || a.Name != "" {
			return ErrEmail
		}
	}
	return nil
}

// timeLayouts are tried in order when a field has no layout tag. The last
// three are what spreadsheet dates and times read as.
var timeLayouts = []string{time.RFC3339Nano, time.DateOnly, time.DateTime, "2006-01-02T15:04:05", time.TimeOnly}

// parseTime parses s with layout, or, when layout is empty, with each of
// timeLayouts.
func parseTime(s, layout string) (time.Time, error) {
	if layout != "" {
		return time.Parse(layout, s)
	}
	var err error
	for _, l := range timeLayouts {
		var t time.Time
		if t, err = time.Parse(l, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, err
}

// Format converts the field of struct v to text. A nil pointer or a zero
// time.Time gives "".
func (f *Field) Format(v reflect.Value) (string, error) {
	fv := v.FieldByIndex(f.index)
	if f.ptr {
		if fv.IsNil() {
			return "", nil
		}
		fv = fv.Elem()
	}
	switch f.kind {
	case kString:
		return fv.String(), nil
	case kBool:
		return strconv.FormatBool(fv.Bool()), nil
	case kInt:
		return strconv.FormatInt(fv.Int(), 10), nil
	case kUint:
		return strconv.FormatUint(fv.Uint(), 10), nil
	case kFloat:
		return strconv.FormatFloat(fv.Float(), 'g', -1, f.base.Bits()), nil
	case kTime:
		t := fv.Interface().(time.Time)
		if t.IsZero() {
			return "", nil
		}
		if f.layout != "" {
			return t.Format(f.layout), nil
		}
		return t.Format(time.RFC3339Nano), nil
	case kText:
		var m encoding.TextMarshaler
		switch {
		case f.base.Implements(textMarshalerType):
			m = fv.Interface().(encoding.TextMarshaler)
		case fv.CanAddr() && reflect.PointerTo(f.base).Implements(textMarshalerType):
			m = fv.Addr().Interface().(encoding.TextMarshaler)
		default:
			return "", fmt.Errorf("safefile: field %s: %v has no MarshalText method", f.GoName, f.base)
		}
		b, err := m.MarshalText()
		return string(b), err
	}
	return "", nil
}

// Value returns the field of struct v as a typed value for formats with
// typed cells: nil (a nil pointer or zero time.Time), string, bool, int64,
// uint64, float64 or time.Time. Text types (encoding.TextMarshaler) give
// their text as a string.
func (f *Field) Value(v reflect.Value) (any, error) {
	fv := v.FieldByIndex(f.index)
	if f.ptr {
		if fv.IsNil() {
			return nil, nil
		}
		fv = fv.Elem()
	}
	switch f.kind {
	case kString:
		return fv.String(), nil
	case kBool:
		return fv.Bool(), nil
	case kInt:
		return fv.Int(), nil
	case kUint:
		return fv.Uint(), nil
	case kFloat:
		return fv.Float(), nil
	case kTime:
		t := fv.Interface().(time.Time)
		if t.IsZero() {
			return nil, nil
		}
		return t, nil
	}
	s, err := f.Format(v)
	return s, err
}

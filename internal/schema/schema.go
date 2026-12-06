// Package schema checks records against declared columns. The csv and
// xlsx packages expose its types through aliases.
package schema

import (
	"encoding/csv"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/golibco/safefile/internal/fields"
	"github.com/golibco/safefile/internal/textcheck"
)

// A Type is the kind of value a Column holds.
type Type int

const (
	Text  Type = iota // any text (the default)
	Int               // a base-10 integer that fits in int64
	Float             // a decimal number, as strconv.ParseFloat accepts, but not NaN or Inf
	Bool              // a value strconv.ParseBool accepts: 1, t, true, 0, f, false, ...
	Date              // a date or time in Column.Layout (time.DateOnly by default)
)

func (t Type) String() string {
	switch t {
	case Text:
		return "text"
	case Int:
		return "int"
	case Float:
		return "float"
	case Bool:
		return "bool"
	case Date:
		return "date"
	}
	return "Type(" + strconv.Itoa(int(t)) + ")"
}

// A Schema describes the columns a Reader expects. Set the Reader's Schema
// field before the first Read.
//
// With a schema, Read checks every field and returns an error wrapping a
// [*FieldError] for the first field that fails, with the field's position.
// Such errors are about one record: the Reader stays usable, so a caller
// may skip the bad record and continue.
type Schema struct {
	// Columns lists the expected columns.
	Columns []Column

	// Header says the first record is a header row. Read checks it and does
	// not return it. Columns are then matched by name (case-insensitive,
	// ignoring surrounding spaces) in any order, and Read returns fields in
	// the order of Columns, so record[i] is always Columns[i]. A header
	// missing a column, or naming one twice, is an [ErrHeader] error, which
	// is sticky.
	//
	// Without a header, columns are matched by position and every record
	// must have exactly len(Columns) fields. (Spreadsheet rows, which omit
	// trailing empty cells, are padded first.)
	Header bool

	// AllowExtraColumns lets the header name columns that are not in
	// Columns. Their fields are dropped. Only used with Header.
	AllowExtraColumns bool
}

// A Column describes one column of a Schema. An empty field passes every
// check unless Required is set.
type Column struct {
	// Name is the column's name in the header row. Required with Header.
	Name string
	// Type is the kind of value the column holds.
	Type Type
	// Layout is the time.Parse layout for a Date column. The default is
	// time.DateOnly ("2006-01-02").
	Layout string
	// Required rejects empty fields.
	Required bool
	// Optional lets the column be missing from the header; its field then
	// reads as empty. Only used with Header.
	Optional bool
	// MaxLen caps the field's length in characters (runes). Zero means no
	// limit beyond the Reader's MaxFieldBytes.
	MaxLen int
	// Allowed, if not empty, lists the only values the field may take.
	Allowed []string
	// Pattern, if set, must match the field. It is not anchored for you:
	// write ^...$ to match the whole field.
	Pattern *regexp.Regexp
	// AllowControl lets a Text field contain control characters other than
	// tab, CR and LF, and Unicode bidirectional formatting characters.
	// These are rejected by default: they can hide or reorder text in
	// terminals, logs and editors.
	AllowControl bool
	// Validate, if set, runs last, after every other check passed.
	Validate func(string) error
}

// ErrFieldCount is encoding/csv's error for a record with the wrong number
// of fields; schema reuses it so errors.Is works across packages.
var ErrFieldCount = csv.ErrFieldCount

// Schema errors. Use [errors.Is] to test for them.
var (
	ErrHeader       = errors.New("safefile: header does not match schema")
	ErrRequired     = fields.ErrRequired
	ErrType         = fields.ErrType
	ErrTooLong      = fields.ErrTooLong
	ErrNotAllowed   = fields.ErrNotAllowed
	ErrRange        = fields.ErrRange
	ErrEmail        = fields.ErrEmail
	ErrPattern      = errors.New("field does not match pattern")
	ErrControlChars = errors.New("field contains control or bidi characters")
)

// A FieldError reports which column failed a check. It is wrapped in an
// error that gives the position (a csv ParseError, an xlsx CellError). The
// field's value is left out on purpose: it is untrusted and may be large.
type FieldError struct {
	Column string // the Column's Name, or its 1-based position if unnamed
	Err    error
}

func (e *FieldError) Error() string { return fmt.Sprintf("column %s: %v", e.Column, e.Err) }
func (e *FieldError) Unwrap() error { return e.Err }

// A State is a Reader's view of its Schema once the header is known.
type State struct {
	s      *Schema
	Header bool     // header row still to be read
	Order  []int    // Order[i] is the input index of Columns[i], or -1 if absent
	Names  []string // the header row, trimmed
	Width  int      // expected input record length
	buf    []string
}

// NewState checks s and returns a State for reading with it.
func NewState(s *Schema) (*State, error) {
	seen := map[string]bool{}
	for i, c := range s.Columns {
		if s.Header {
			k := fields.NormName(c.Name)
			if k == "" {
				return nil, fmt.Errorf("safefile: schema column %d has no Name", i+1)
			}
			if seen[k] {
				return nil, fmt.Errorf("safefile: schema names column %q twice", c.Name)
			}
			seen[k] = true
		}
		if c.Type < Text || c.Type > Date {
			return nil, fmt.Errorf("safefile: schema column %d has unknown %v", i+1, c.Type)
		}
	}
	st := &State{s: s, Header: s.Header, Width: len(s.Columns)}
	if !s.Header {
		st.Order = make([]int, len(s.Columns))
		for i := range st.Order {
			st.Order[i] = i
		}
	}
	return st, nil
}

// ReadHeader maps schema columns to positions in the header record.
func (st *State) ReadHeader(rec []string) error {
	pos := map[string]int{}
	for i, h := range rec {
		k := fields.NormName(h)
		if _, dup := pos[k]; dup {
			return fmt.Errorf("%w: column %q appears twice", ErrHeader, strings.TrimSpace(h))
		}
		pos[k] = i
	}
	st.Order = make([]int, len(st.s.Columns))
	used := 0
	for i, c := range st.s.Columns {
		j, ok := pos[fields.NormName(c.Name)]
		if !ok {
			if c.Optional {
				st.Order[i] = -1
				continue
			}
			return fmt.Errorf("%w: missing column %q", ErrHeader, c.Name)
		}
		st.Order[i] = j
		used++
	}
	if used < len(rec) && !st.s.AllowExtraColumns {
		for _, h := range rec {
			if !slices.ContainsFunc(st.s.Columns, func(c Column) bool { return fields.NormName(c.Name) == fields.NormName(h) }) {
				return fmt.Errorf("%w: unexpected column %q", ErrHeader, strings.TrimSpace(h))
			}
		}
	}
	st.Names = make([]string, len(rec))
	for i, h := range rec {
		st.Names[i] = strings.TrimSpace(h)
	}
	st.Width = len(rec)
	st.Header = false
	return nil
}

// Apply checks rec against the schema and returns its fields in schema
// order. bad is the input index of the failing field, or -1 for a
// whole-record error. With reuse, the returned slice is reused by the next
// call.
func (st *State) Apply(rec []string, reuse bool) (out []string, bad int, err error) {
	if len(rec) != st.Width {
		return nil, -1, fmt.Errorf("%w: want %d fields, got %d", ErrFieldCount, st.Width, len(rec))
	}
	if reuse {
		out = st.buf[:0]
	}
	for i, c := range st.s.Columns {
		j := st.Order[i]
		v := ""
		if j >= 0 {
			v = rec[j]
		}
		if err := c.check(v); err != nil {
			name := c.Name
			if name == "" {
				name = strconv.Itoa(i + 1)
			}
			return nil, j, &FieldError{Column: name, Err: err}
		}
		out = append(out, v)
	}
	if reuse {
		st.buf = out
	}
	return out, -1, nil
}

func (c *Column) check(v string) error {
	if v == "" {
		if c.Required {
			return ErrRequired
		}
		return nil
	}
	if c.MaxLen > 0 && utf8.RuneCountInString(v) > c.MaxLen {
		return ErrTooLong
	}
	switch c.Type {
	case Text:
		if !c.AllowControl && textcheck.HasUnsafe(v) {
			return ErrControlChars
		}
	case Int:
		if _, err := strconv.ParseInt(v, 10, 64); err != nil {
			return fmt.Errorf("%w: want %v", ErrType, c.Type)
		}
	case Float:
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("%w: want %v", ErrType, c.Type)
		}
	case Bool:
		if _, err := strconv.ParseBool(v); err != nil {
			return fmt.Errorf("%w: want %v", ErrType, c.Type)
		}
	case Date:
		layout := c.Layout
		if layout == "" {
			layout = time.DateOnly
		}
		if _, err := time.Parse(layout, v); err != nil {
			return fmt.Errorf("%w: want %v (%s)", ErrType, c.Type, layout)
		}
	}
	if len(c.Allowed) > 0 && !slices.Contains(c.Allowed, v) {
		return ErrNotAllowed
	}
	if c.Pattern != nil && !c.Pattern.MatchString(v) {
		return ErrPattern
	}
	if c.Validate != nil {
		return c.Validate(v)
	}
	return nil
}

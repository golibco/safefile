package csv

import "github.com/golibco/safefile/internal/schema"

// A Schema describes the columns a Reader expects. Set [Reader.Schema]
// before the first Read.
//
// With a schema, Read checks every field and returns a [*ParseError]
// wrapping a [*FieldError] for the first field that fails. Such errors are
// about one record: the Reader stays usable, so a caller may skip the bad
// record and continue.
//
// With Header, the header row is checked and not returned, columns are
// matched by name in any order, and Read returns fields in the order of
// Columns. See the field docs for details.
type Schema = schema.Schema

// A Column describes one column of a Schema.
type Column = schema.Column

// A Type is the kind of value a Column holds.
type Type = schema.Type

// Column types.
const (
	Text  = schema.Text  // any text (the default)
	Int   = schema.Int   // a base-10 integer that fits in int64
	Float = schema.Float // a decimal number, but not NaN or Inf
	Bool  = schema.Bool  // 1, t, true, 0, f, false, ...
	Date  = schema.Date  // a date in Column.Layout (2006-01-02 by default)
)

// A FieldError reports which column failed a check. It is wrapped in a
// [*ParseError] that gives the line and column. The field's value is left
// out on purpose: it is untrusted and may be large.
type FieldError = schema.FieldError

// Schema and validation errors. Use [errors.Is] to test for them.
var (
	ErrHeader       = schema.ErrHeader
	ErrRequired     = schema.ErrRequired
	ErrType         = schema.ErrType
	ErrTooLong      = schema.ErrTooLong
	ErrNotAllowed   = schema.ErrNotAllowed
	ErrRange        = schema.ErrRange
	ErrEmail        = schema.ErrEmail
	ErrPattern      = schema.ErrPattern
	ErrControlChars = schema.ErrControlChars
)

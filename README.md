# safefile

Safe CSV and Excel (.xlsx) reading for Go, with the same API as the standard
library.

A CSV file cannot run code while you parse it. It becomes dangerous when its
contents reach something that *does* run them: a database, a spreadsheet, the
filesystem. `safefile` makes the safe choice the default at each of those
points, and keeps the API of `os` and `encoding/csv`, so switching is a change
of import.

```go
import (
	"github.com/golibco/safefile"
	"github.com/golibco/safefile/csv"
)

f, err := safefile.Open("/srv/uploads", userFilename) // "../../etc/passwd" → error
if err != nil {
	return err
}
defer f.Close()

r := csv.NewReader(f) // size, row, field limits and binary checks on by default
for {
	rec, err := r.Read()
	if err == io.EOF {
		break
	}
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx,
		"INSERT INTO contacts (name, email) VALUES ($1, $2)", rec[0], rec[1])
	if err != nil {
		return err
	}
}
```

Or decode straight into structs, with validation, in one call:

```go
type Contact struct {
	Name  string `csv:"name"  validate:"required,max=100"`
	Email string `csv:"email" validate:"required,email"`
	Age   *int   `csv:"age"   validate:"min=0,max=150"`
	Plan  string `csv:"plan"  validate:"oneof=free pro"`
}

var contacts []Contact
err := csv.ReadFile("/srv/uploads", userFilename, &contacts)
```

Requires Go 1.24 or later (for `os.Root`).

## What safefile offers

One package covers the whole path from a user-supplied file name to typed,
validated values, and back out to a spreadsheet, with the safe behaviour on
by default.

- **Safe file opening.** `safefile.Open` and `csv.ReadFile` keep file names
  inside a base directory using `os.Root`.
- **Limits on by default.** Total size, rows, fields per row, field length,
  and memory per record.
- **Spoofed and binary files rejected.** An `.exe`, `.xlsx`, `.pdf` or HTML
  file renamed to `.csv` fails before parsing; so do NUL bytes and invalid
  UTF-8.
- **Validation.** Per-column rules with a `validate` struct tag or a
  `Schema`: type, required, length, range, allowed values, pattern, email,
  custom checks. Control and bidi ("Trojan Source") characters are rejected.
- **Excel too.** `xlsx` reads .xlsx workbooks with the same API as `csv`,
  guarding against zip bombs, zip tricks, XML entity attacks and macros.
- **Structs.** Decode rows into typed structs and encode them back.
- **Safe export.** Cells a spreadsheet would run as a formula are escaped,
  including formulas hidden after `;` or another separator inside a cell.
- **Familiar API.** `csv.NewReader`, `Read`, `ReadAll`, `NewWriter`, `Write`
  and `Flush` match `encoding/csv`. `Unmarshal`, `NewDecoder`/`Decode`,
  `Marshal`, `NewEncoder`/`Encode` and `DisallowUnknownFields` match
  `encoding/json`.
- **Fails closed.** An unknown `validate` rule is an error, not a silently
  skipped check. Going past a limit is an error, not a silent truncation.
- **Bounded memory per record.** `encoding/csv` holds a whole field in
  memory, so one unterminated quote can exhaust memory
  ([golang/go#20169](https://github.com/golang/go/issues/20169)).
  `MaxRecordBytes` stops reading as soon as one record passes the limit.

## What it protects against

| Threat | Where | What safefile does |
|---|---|---|
| Path traversal (`../`, absolute paths, symlinks out) | `safefile.Open` | Resolves the name inside a directory with `os.Root`; refuses non-regular files (FIFOs, devices, directories) |
| Huge files | `csv.Reader` | `MaxBytes` (50 MiB default). Overflow is an **error**, not a silent truncation as with `io.LimitReader` |
| One huge or unterminated field | `csv.Reader` | `MaxRecordBytes` (1 MiB) is enforced while reading, before the record is built |
| Row / column bombs | `csv.Reader` | `MaxRecords` (1M), `MaxFields` (1000), `MaxFieldBytes` (64 KiB) |
| File-type spoofing (`.exe`, `.xlsx`, `.pdf`, HTML renamed `.csv`) | `csv.Reader` | Sniffs magic bytes, rejects NUL bytes and invalid UTF-8 (`ErrBinary`, `ErrInvalidUTF8`) |
| Bad or hostile values (wrong type, too long, escape sequences, bidi tricks) | `csv.Reader.Schema` | Checks every field: type, required, length, allowed values, pattern, custom func; rejects control and bidi characters in text |
| Ragged or malformed rows | `csv.Reader` | Strict quoting and a consistent field count (the `encoding/csv` defaults); never returns a partial record |
| Formula injection in exported CSV | `csv.Writer`, `csv.Encoder` | Prefixes cells starting with `= + - @ \t \r \n` (and full-width forms) with `'`, or a tab with `Escape: csv.EscapeTab`. Also escapes formulas after an inner `, ; "` or line break, which a spreadsheet using another separator would split into a new cell (`John;=cmd` → `John;'=cmd`). Plain numbers like `-12.5` are left alone |

For each limit, `0` means the default and a negative value means no limit.
Stream-level errors (size, row count, binary data, I/O) are sticky, so a
caller that ignores one cannot then get `io.EOF` and treat a cut-off file as
complete. Per-row errors (`*csv.ParseError`) leave the reader usable, as in
`encoding/csv`.

## Excel (.xlsx)

The `xlsx` package has the same API as `csv`: swap the import.

```go
import "github.com/golibco/safefile/xlsx"

var contacts []Contact // same struct and tags as for CSV
err := xlsx.ReadFile("/srv/uploads", userFilename, &contacts)

// Or row by row, from a chosen sheet:
r := xlsx.NewReader(f)
r.Sheet = "Contacts" // default: the first worksheet
for {
	rec, err := r.Read()
	if err == io.EOF {
		break
	}
	if err != nil {
		return err // a *xlsx.CellError names the sheet and cell, e.g. B7
	}
	// use rec
}
```

| Threat | What `xlsx` does |
|---|---|
| Zip bomb | `MaxUnzippedBytes` (256 MiB) counts bytes as they are decompressed; a size claimed in the zip is never trusted |
| Ambiguous zip | Duplicate entries (compared case-insensitively, as Office does) are refused, so two tools cannot read different content |
| Links out of the file | Every internal link must stay inside the package; external links are refused. Nothing is written to disk |
| XML entity attacks (XXE, billion laughs) | DTDs are refused; `encoding/xml` never expands custom entities or fetches anything |
| Macros | Macro-enabled workbooks (.xlsm, .xltm, .xlam, or any with a VBA project) are refused unless `AllowMacros` |
| Formulas | Never evaluated: a formula cell reads as the value Excel saved |
| Legacy and encrypted files | .xls, password-protected workbooks and .xlsb are refused with a clear error (`ErrLegacyFormat`, `ErrNotXLSX`) |
| Sparse-sheet memory bombs | One cell at `XFD1048576` cannot create a huge row: `MaxFields` applies to the column of any non-empty cell |
| Oversized input | `MaxBytes` (50 MiB), `MaxRecords`, `MaxFieldBytes` as in `csv` |

Cells read as text the way Excel shows them in the General format: numbers
with at most 15 significant digits, dates as `2006-01-02` or
`2006-01-02 15:04:05` (from the cell's number format, in the 1900 or 1904
date system), booleans as `TRUE`/`FALSE`, errors as `#N/A` and the like.
Empty rows are skipped and trailing empty cells dropped; `FieldPos` gives the
real row and column.

## Structs

```go
// All at once: all or nothing, the slice is untouched on error.
var contacts []Contact
err := csv.Unmarshal(data, &contacts)

// Streaming: skip bad rows and keep going.
dec := csv.NewDecoder(f)
dec.MaxBytes = 10 << 20 // limits and format come from the embedded Reader
for {
	var c Contact
	err := dec.Decode(&c)
	if err == io.EOF {
		break
	}
	var fe *csv.FieldError
	if errors.As(err, &fe) {
		log.Printf("skipping: %v", err) // line, column and column name; never the value
		continue
	}
	if err != nil {
		return err
	}
	// use c
}

// Export: header row first, formulas escaped.
b, err := csv.Marshal(contacts)
```

- Columns match fields by `csv` tag or field name, case-insensitively and in
  any order. `csv:"-"` skips a field. Extra columns are ignored unless you
  call `dec.DisallowUnknownFields()`. A required field's column must be in
  the header.
- Field types: `string`, `bool`, integers, floats, `time.Time`, anything
  implementing `encoding.TextUnmarshaler` (`netip.Addr`, your own types), and
  pointers to these. An empty cell leaves the zero value, or `nil`.
- `validate` rules: `required`, `min`, `max`, `len` (characters for text,
  value for numbers), `oneof`, `email`, `allowcontrol`.
- `time.Time` takes RFC 3339 or `2006-01-02`, or set `layout:"..."`.
- A struct with a `Validate() error` method has it called after each row,
  for checks across fields.

## Schema validation

Without structs, set `Schema` on a `Reader` to check every field:

```go
r := csv.NewReader(f)
r.Schema = &csv.Schema{
	Header: true, // match columns by name, in any order
	Columns: []csv.Column{
		{Name: "name", Required: true, MaxLen: 100},
		{Name: "email", Required: true, Pattern: regexp.MustCompile(`^[^@\s]+@[^@\s]+$`)},
		{Name: "age", Type: csv.Int},
		{Name: "joined", Type: csv.Date}, // 2006-01-02 unless Layout is set
		{Name: "plan", Allowed: []string{"free", "pro"}},
	},
}
for {
	rec, err := r.Read() // rec is always [name email age joined plan]
	if err == io.EOF {
		break
	}
	var fe *csv.FieldError
	if errors.As(err, &fe) {
		log.Printf("skipping bad row: %v", err) // line, column and column name; never the value
		continue
	}
	if err != nil {
		return err
	}
	// ...
}
```

- With `Header`, the header row is checked and consumed, and records come
  back in schema order. Missing, duplicate or (unless `AllowExtraColumns`)
  unknown columns are an `ErrHeader` error, which is sticky.
- Without `Header`, columns match by position and each row must have exactly
  `len(Columns)` fields.
- Types: `Text` (default), `Int`, `Float` (no NaN/Inf), `Bool`, `Date`.
- `Text` fields reject control characters other than tab/CR/LF, and Unicode
  bidirectional overrides ("Trojan Source"), unless `AllowControl` is set.
- An empty field passes every check unless `Required` is set.
- `Pattern` is not anchored for you: write `^...$`.
- A failing field gives a `*csv.ParseError` wrapping a `*csv.FieldError`.
  The reader stays usable, so you can skip the row.

## What it cannot do for you

- **SQL injection** happens where values meet the database, not in the
  parser. Always use placeholders (`$1`, `?`) or a query builder such as sqlc;
  never `fmt.Sprintf` values into SQL.
- **Business rules** beyond the schema (uniqueness, cross-field checks) are
  yours; `Column.Validate` is the hook for per-field ones.
- **Output escaping**: escape HTML in views and quote shell arguments.
- `os.Root` stops escape *from* the directory, not access to other files
  *inside* it. Store uploads under names you generate.
- Quote-prefixing is a mitigation: some spreadsheets drop the quote when the
  file is saved and reopened. For spreadsheet exports, `.xlsx` with typed
  text cells is stronger.

## Layout

```
safefile/          safefile.Open: os.Root-confined file opening
├── csv/           CSV: Reader, Writer, Schema, Decoder, Encoder
├── xlsx/          Excel: Reader, Schema, Decoder
└── internal/      shared building blocks, not importable from outside
    ├── limit/       byte and per-record limits
    ├── sniff/       binary detection, BOM handling
    ├── formula/     spreadsheet formula escaping
    ├── textcheck/   control and bidi character checks
    ├── fields/      struct tags, conversion, validate rules
    ├── schema/      column checks shared by csv and xlsx
    └── decode/      struct decoding shared by csv and xlsx
```

New formats go next to `csv/` and `xlsx/` and reuse `internal/`.

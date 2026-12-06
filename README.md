# safefile

Safe file reading for Go, with the same API as the standard library.

A CSV file cannot run code while you parse it. It becomes dangerous when its
contents reach something that *does* run them: a database, a spreadsheet, the
filesystem. `safefile` makes the safe choice the default at each of those
points, and keeps the API of `os` and `encoding/csv`, so switching is a change
of import.

```go
import (
	"github.com/golibco/safefile"
	"github.com/golibco/safefile/csv" // instead of "encoding/csv"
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

Requires Go 1.24 or later (for `os.Root`).

## What it protects against

| Threat | Where | What safefile does |
|---|---|---|
| Path traversal (`../`, absolute paths, symlinks out) | `safefile.Open` | Resolves the name inside a directory with `os.Root`; refuses non-regular files (FIFOs, devices, directories) |
| Huge files | `csv.Reader` | `MaxBytes` (50 MiB default). Overflow is an **error**, not a silent truncation as with `io.LimitReader` |
| Row / column bombs | `csv.Reader` | `MaxRecords` (1M), `MaxFields` (1000), `MaxFieldBytes` (64 KiB) |
| File-type spoofing (`.exe`, `.xlsx`, `.pdf`, HTML renamed `.csv`) | `csv.Reader` | Sniffs magic bytes, rejects NUL bytes and invalid UTF-8 (`ErrBinary`, `ErrInvalidUTF8`) |
| Bad or hostile values (wrong type, too long, escape sequences, bidi tricks) | `csv.Reader.Schema` | Checks every field: type, required, length, allowed values, pattern, custom func; rejects control and bidi characters in text |
| Ragged or malformed rows | `csv.Reader` | Strict quoting and a consistent field count (the `encoding/csv` defaults); never returns a partial record |
| Formula injection in exported CSV | `csv.Writer` | Prefixes cells starting with `= + - @ \t \r \n` (and full-width forms) with `'`. Plain numbers like `-12.5` are left alone |

For each limit, `0` means the default and a negative value means no limit.
Stream-level errors (size, row count, binary data, I/O) are sticky, so a
caller that ignores one cannot then get `io.EOF` and treat a cut-off file as
complete. Per-row errors (`*csv.ParseError`) leave the reader usable, as in
`encoding/csv`.

## Schema validation

Set `Schema` to check every field before your code sees it:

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

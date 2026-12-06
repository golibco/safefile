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
| Ragged or malformed rows | `csv.Reader` | Strict quoting and a consistent field count (the `encoding/csv` defaults); never returns a partial record |
| Formula injection in exported CSV | `csv.Writer` | Prefixes cells starting with `= + - @ \t \r \n` (and full-width forms) with `'`. Plain numbers like `-12.5` are left alone |

For each limit, `0` means the default and a negative value means no limit.
Stream-level errors (size, row count, binary data, I/O) are sticky, so a
caller that ignores one cannot then get `io.EOF` and treat a cut-off file as
complete. Per-row errors (`*csv.ParseError`) leave the reader usable, as in
`encoding/csv`.

## What it cannot do for you

- **SQL injection** happens where values meet the database, not in the
  parser. Always use placeholders (`$1`, `?`) or a query builder such as sqlc;
  never `fmt.Sprintf` values into SQL.
- **Schema validation**: check each field's type, length and allowed
  characters before you use it.
- **Output escaping**: escape HTML in views and quote shell arguments.
- `os.Root` stops escape *from* the directory, not access to other files
  *inside* it. Store uploads under names you generate.
- Quote-prefixing is a mitigation: some spreadsheets drop the quote when the
  file is saved and reopened. For spreadsheet exports, `.xlsx` with typed
  text cells is stronger.

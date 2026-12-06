# safefile

[![CI](https://github.com/golibco/safefile/actions/workflows/ci.yml/badge.svg)](https://github.com/golibco/safefile/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/golibco/safefile.svg)](https://pkg.go.dev/github.com/golibco/safefile)
[![Go Report Card](https://goreportcard.com/badge/github.com/golibco/safefile)](https://goreportcard.com/report/github.com/golibco/safefile)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Safe CSV and Excel (.xlsx) reading and writing for Go, with the same API as
the standard library. Limits, validation and file checks are on by default.

```sh
go get github.com/golibco/safefile
```

Requires Go 1.24 or later.

## Quick start

Decode a user's upload into validated structs in one call:

```go
type Contact struct {
	Name  string `csv:"name"  validate:"required,max=100"`
	Email string `csv:"email" validate:"required,email"`
	Age   *int   `csv:"age"   validate:"min=0,max=150"`
	Plan  string `csv:"plan"  validate:"oneof=free pro"`
}

var contacts []Contact
err := csv.ReadFile("/srv/uploads", userFilename, &contacts)  // or xlsx.ReadFile
```

Or stream rows, exactly as with `encoding/csv`:

```go
r := csv.NewReader(f) // or xlsx.NewReader(f)
for {
	rec, err := r.Read()
	if err == io.EOF {
		break
	}
	if err != nil {
		return err
	}
	// use rec
}
```

And export safely:

```go
b, err := xlsx.Marshal(contacts) // text cells: =HYPERLINK(...) is shown, never run
b, err := csv.Marshal(contacts)  // or CSV, with formula-like cells escaped
```

## What you get

| Threat | Protection |
|---|---|
| Path traversal | `safefile.Open` and `ReadFile` keep names inside the base directory (`os.Root`) |
| Huge input | Limits on total size, rows, fields, field length and memory per record, enforced while reading. Going past one is an error, never a silent truncation |
| Spoofed files | Binary data, NUL bytes and invalid UTF-8 are refused; an `.exe` or `.pdf` renamed `.csv` fails fast |
| Bad values | `validate` tags or a `Schema`: type, required, length, range, allowed values, pattern, email, custom checks. Control and bidi ("Trojan Source") characters are refused |
| Formula injection on export | .xlsx: every string is a text cell, never a formula, stored exactly as given. CSV: cells starting with `= + - @`, tab or line breaks are escaped, including after an inner `;` or `,` |
| Zip bombs (.xlsx) | Decompressed size is counted while reading, never taken from the zip headers |
| Zip and XML tricks (.xlsx) | Duplicate entries, links outside the file and DTDs are refused |
| Macros (.xlsx) | Macro-enabled workbooks are refused unless `AllowMacros` |
| Legacy formats | .xls, encrypted workbooks and .xlsb are refused with a clear error |

Formulas are never evaluated and nothing is written to disk.

## API

| | `csv` | `xlsx` |
|---|---|---|
| Rows | `NewReader`, `Read`, `ReadAll`, `FieldPos` | same, plus `Sheets` and `Sheet` |
| Structs | `Unmarshal`, `NewDecoder`/`Decode`, `ReadFile` | same |
| Export | `NewWriter`, `Marshal`, `NewEncoder`/`Encode` | same, plus `Close` |
| Checks | `Schema`, `validate` tags | same |

Struct fields match columns by `csv` tag or name, in any order. Supported
types: strings, bools, integers, floats, `time.Time`, `encoding.TextUnmarshaler`
and pointers to these. `validate` rules: `required`, `min`, `max`, `len`,
`oneof`, `email`, `allowcontrol`; an unknown rule is an error. A struct with a
`Validate() error` method gets it called for each row.

Limits are fields on the reader, for example `r.MaxBytes = 10 << 20`. Zero
means the default and a negative value means no limit. Errors give the
position: line and column for CSV, sheet and cell (`B7`) for Excel.

## Still your job

- Pass values to SQL only as query parameters (`$1`, `?`), never with
  `fmt.Sprintf`.
- Escape values for where they go next: HTML, shell, logs.
- Store uploads under names you generate, not names users choose.

## Security

Found a way around a protection? Please report it privately: see
[SECURITY.md](SECURITY.md).

## License

MIT. See [LICENSE](LICENSE).

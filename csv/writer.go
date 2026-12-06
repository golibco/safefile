package csv

import (
	"encoding/csv"
	"io"
	"strings"
	"unicode/utf8"
)

// A Writer writes records using CSV encoding, like [encoding/csv.Writer],
// escaping any field that a spreadsheet would run as a formula. See
// [EscapeFormula].
//
// Writes are buffered: call [Writer.Flush] when done and check
// [Writer.Error].
type Writer struct {
	Comma   rune // Field delimiter (set to ',' by NewWriter)
	UseCRLF bool // True to use \r\n as the line terminator

	// DisableFormulaEscaping turns escaping off. Set it only when the
	// output will never be opened in a spreadsheet.
	DisableFormulaEscaping bool

	w   *csv.Writer
	buf []string
}

// NewWriter returns a new Writer that writes to w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{Comma: ',', w: csv.NewWriter(w)}
}

// Write writes a single CSV record. It does not modify record.
func (w *Writer) Write(record []string) error {
	w.w.Comma = w.Comma
	w.w.UseCRLF = w.UseCRLF
	if w.DisableFormulaEscaping {
		return w.w.Write(record)
	}
	w.buf = w.buf[:0]
	for _, f := range record {
		w.buf = append(w.buf, EscapeFormula(f))
	}
	return w.w.Write(w.buf)
}

// WriteAll writes multiple CSV records using Write and then calls Flush.
func (w *Writer) WriteAll(records [][]string) error {
	for _, rec := range records {
		if err := w.Write(rec); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// Flush writes any buffered data to the underlying io.Writer.
func (w *Writer) Flush() { w.w.Flush() }

// Error reports any error from a previous Write or Flush.
func (w *Writer) Error() error { return w.w.Error() }

// EscapeFormula makes s safe to place in a spreadsheet cell. If s (after
// leading spaces) starts with a character that spreadsheets treat as the
// start of a formula, it is prefixed with a single quote, as OWASP
// recommends. The characters are = + - @, tab, CR, LF, and their full-width
// and small-form variants.
//
// Plain decimal numbers such as "-12.5" or "+3e4" are left as they are:
// they are not formulas, and escaping them would turn numbers into text.
//
// Quote-prefixing is a mitigation, not a guarantee: some spreadsheets drop
// the quote when a file is saved and opened again. If the file is meant for
// spreadsheets, exporting .xlsx with typed text cells is stronger.
func EscapeFormula(s string) string {
	t := strings.TrimLeft(s, " ")
	if t == "" {
		return s
	}
	c, _ := utf8.DecodeRuneInString(t)
	switch c {
	case '=', '+', '-', '@', '\t', '\r', '\n',
		'＝', '＋', '－', '＠', // full-width U+FF1D U+FF0B U+FF0D U+FF20
		'﹦', '﹢', '﹣': // small forms U+FE66 U+FE62 U+FE63
	default:
		return s
	}
	if (c == '-' || c == '+') && isDecimal(t) {
		return s
	}
	return "'" + s
}

// isDecimal reports whether s is a plain signed decimal number such as
// "-1", "+2.5" or "-3e-4".
func isDecimal(s string) bool {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := func() int {
		n := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			n++
		}
		return n
	}
	n := digits()
	if i < len(s) && s[i] == '.' {
		i++
		n += digits()
	}
	if n == 0 {
		return false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if digits() == 0 {
			return false
		}
	}
	return i == len(s)
}

package csv

import (
	"encoding/csv"
	"io"
	"strings"
	"unicode/utf8"
)

// Escape says how a Writer neutralises cells that a spreadsheet would run
// as a formula.
type Escape int

const (
	// EscapeQuote prefixes a dangerous cell with a single quote ('), as
	// OWASP and CWE-1236 recommend. Spreadsheets show the cell as text.
	EscapeQuote Escape = iota
	// EscapeTab prefixes a dangerous cell with a tab. OWASP calls this
	// variant more resistant to Excel re-saving the file, which can drop a
	// leading quote. The tab stays in the data.
	EscapeTab
	// EscapeNone writes cells as they are. Use it only when the output will
	// never be opened in a spreadsheet.
	EscapeNone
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

	// Escape picks how formula-like cells are neutralised. The default is
	// EscapeQuote.
	Escape Escape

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
	var prefix string
	switch w.Escape {
	case EscapeNone:
		return w.w.Write(record)
	case EscapeTab:
		prefix = "\t"
	default:
		prefix = "'"
	}
	w.buf = w.buf[:0]
	for _, f := range record {
		w.buf = append(w.buf, escape(f, prefix))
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

// EscapeFormula makes s safe to place in a spreadsheet cell, using a
// single-quote prefix.
//
// A spreadsheet runs a cell as a formula when it starts with = + - @, tab,
// CR or LF, or their full-width and small-form variants (＝ ＋ － ＠). OWASP
// lists these. EscapeFormula puts a single quote before such a cell.
//
// It also checks the text after each separator, quote or line break inside
// the cell (, ; " tab CR LF). A spreadsheet that splits on a different
// separator, such as Excel in locales that use ";", would otherwise turn
// "John;=cmd|..." into a second cell that starts with "=". Each such
// segment is prefixed too, giving "John;'=cmd|...".
//
// Plain decimal numbers such as "-12.5" or "+3e4" are left alone: they are
// not formulas, and escaping them would turn numbers into text.
//
// Prefixing is a mitigation, not a guarantee: Excel may drop the quote when
// a file is saved and opened again. For spreadsheet users, .xlsx with typed
// text cells is stronger.
func EscapeFormula(s string) string { return escape(s, "'") }

func escape(s, prefix string) string {
	var at []int // byte offsets to insert prefix at
	start := 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) && !isBoundary(s[i]) {
			continue
		}
		if dangerous(s[start:i]) {
			at = append(at, start)
		}
		start = i + 1
	}
	// A cell that starts with a boundary character (tab, CR, LF) is itself
	// dangerous; the loop above only saw the empty segment before it.
	if len(s) > 0 && (s[0] == '\t' || s[0] == '\r' || s[0] == '\n') && (len(at) == 0 || at[0] != 0) {
		at = append([]int{0}, at...)
	}
	if len(at) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + len(at)*len(prefix))
	last := 0
	for _, i := range at {
		b.WriteString(s[last:i])
		b.WriteString(prefix)
		last = i
	}
	b.WriteString(s[last:])
	return b.String()
}

func isBoundary(c byte) bool {
	switch c {
	case ',', ';', '"', '\t', '\r', '\n':
		return true
	}
	return false
}

// dangerous reports whether seg, after leading spaces, starts like a formula.
func dangerous(seg string) bool {
	t := strings.TrimLeft(seg, " ")
	if t == "" {
		return false
	}
	c, _ := utf8.DecodeRuneInString(t)
	switch c {
	case '=', '+', '-', '@',
		'＝', '＋', '－', '＠', // full-width U+FF1D U+FF0B U+FF0D U+FF20
		'﹦', '﹢', '﹣': // small forms U+FE66 U+FE62 U+FE63
	default:
		return false
	}
	return !((c == '-' || c == '+') && isDecimal(t))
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

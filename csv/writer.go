package csv

import (
	"encoding/csv"
	"io"

	"github.com/golibco/safefile/internal/formula"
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
		w.buf = append(w.buf, formula.Escape(f, prefix))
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
func EscapeFormula(s string) string { return formula.Escape(s, "'") }

package csv

import (
	"bytes"
	stdcsv "encoding/csv"
	"reflect"
	"strings"
	"testing"
)

func TestEscapeFormula(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", ""},
		{"hello", "hello"},
		{"a=b", "a=b"},
		{"=1+1", "'=1+1"},
		{"=HYPERLINK(\"http://evil\",\"x\")", "'=HYPERLINK(\"http://evil\",\"x\")"},
		{"+cmd|' /C calc'!A0", "'+cmd|' /C calc'!A0"},
		{"-2+3+cmd|' /C calc'!A0", "'-2+3+cmd|' /C calc'!A0"},
		{"@SUM(A1:A2)", "'@SUM(A1:A2)"},
		{"\t=1", "'\t'=1"},
		{"\r=1", "'\r'=1"},
		{"\n=1", "'\n'=1"},
		{"  =1", "'  =1"},
		{"＝1+1", "'＝1+1"},
		{"＋1", "'＋1"},
		{"－1", "'－1"},
		{"＠x", "'＠x"},
		{"﹦1", "'﹦1"},
		{"+1-555-0100", "'+1-555-0100"}, // not a plain number
		{"-", "'-"},
		// Plain numbers stay numbers.
		{"-12", "-12"},
		{"+12", "+12"},
		{"-12.50", "-12.50"},
		{"-.5", "-.5"},
		{"-1e5", "-1e5"},
		{"-1.5E-3", "-1.5E-3"},
		{"-1e", "'-1e"},
		{"-.", "'-."},
		{"-0x10", "'-0x10"},
		{"-Inf", "'-Inf"},
		// Formulas after an inner separator, quote or line break.
		{"John;=cmd|' /C calc'!A0", "John;'=cmd|' /C calc'!A0"},
		{"a,=1", "a,'=1"},
		{"a, @x", "a,' @x"},
		{"a\"=1", "a\"'=1"},
		{"a\n=1", "a\n'=1"},
		{"=1;=2", "'=1;'=2"},
		{"1;-5;+2.5", "1;-5;+2.5"},
		{"\t", "'\t"},
		{"x\t", "x\t"},
		{"a;b,c", "a;b,c"},
	}
	for _, tt := range tests {
		if got := EscapeFormula(tt.in); got != tt.want {
			t.Errorf("EscapeFormula(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestWriter(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	rec := []string{"Alice", "=1+1", "-5", "a,b"}
	if err := w.WriteAll([][]string{{"name", "note", "n", "csv"}, rec}); err != nil {
		t.Fatal(err)
	}
	if rec[1] != "=1+1" {
		t.Fatal("Write modified the caller's record")
	}
	want := "name,note,n,csv\nAlice,'=1+1,-5,\"a,b\"\n"
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
}

func TestWriterEscapeTab(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.Escape = EscapeTab
	w.WriteAll([][]string{{"=1+2", "ok", "-3"}})
	// The tab-prefixed cell is quoted, as OWASP's example shows.
	if got, want := buf.String(), "\"\t=1+2\",ok,-3\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestWriterOptions(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.Comma = ';'
	w.UseCRLF = true
	w.Escape = EscapeNone
	w.Write([]string{"=1", "x"})
	w.Flush()
	if err := w.Error(); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "=1;x\r\n" {
		t.Fatalf("got %q", got)
	}
}

// FuzzWriter checks that no field written by Writer can be read back by a
// spreadsheet as a formula, and that escaping round-trips through
// encoding/csv.
func FuzzWriter(f *testing.F) {
	for _, s := range []string{"=1+1", "-5", " @x", "＝", "\t", "a\"b", "-1e"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if strings.ContainsRune(s, '\r') {
			// encoding/csv normalises \r\n inside quoted fields to \n.
			t.Skip()
		}
		var buf bytes.Buffer
		w := NewWriter(&buf)
		if err := w.WriteAll([][]string{{s}}); err != nil {
			t.Fatal(err)
		}
		got, err := stdcsv.NewReader(&buf).ReadAll()
		if err != nil {
			if s == "" || strings.TrimSpace(s) == "" {
				return // blank lines are skipped by encoding/csv
			}
			t.Fatalf("read back %q: %v", buf.String(), err)
		}
		if len(got) == 0 {
			return
		}
		cell := got[0][0]
		if !reflect.DeepEqual(cell, EscapeFormula(s)) {
			t.Fatalf("round trip: got %q, want %q", cell, EscapeFormula(s))
		}
		if again := EscapeFormula(cell); again != cell {
			t.Fatalf("escaping is not idempotent: %q -> %q", cell, again)
		}
	})
}

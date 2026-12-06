package xlsx

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"math"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"
)

// sheetXML returns the worksheet part of a workbook.
func sheetXML(t *testing.T, data []byte) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "xl/worksheets/sheet1.xml" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			return string(b)
		}
	}
	t.Fatal("no sheet part")
	return ""
}

func TestWriterRoundTrip(t *testing.T) {
	records := [][]string{
		{"name", "note"},
		{"Mallory", `=HYPERLINK("http://evil","click")`},
		{"=1+1", "+cmd|' /C calc'!A0"},
		{"-2+3", "@SUM(A1:A2)"},
		{"  padded  ", "multi\nline\ttab"},
		{"<b>&amp;", "名前 ✓ 😀"},
		{"", "empty first"},
	}
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.Sheet = "Contacts"
	if err := w.WriteAll(records); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()

	r := NewReader(bytes.NewReader(data))
	if names, err := r.Sheets(); err != nil || !reflect.DeepEqual(names, []string{"Contacts"}) {
		t.Fatalf("Sheets = %q, %v", names, err)
	}
	got, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, records) {
		t.Fatalf("got  %q\nwant %q", got, records)
	}

	// Formula-like text is stored as text: no formula element anywhere,
	// and every cell is an inline string.
	sx := sheetXML(t, data)
	if strings.Contains(sx, "<f>") || strings.Contains(sx, "<f ") {
		t.Fatal("sheet contains a formula element")
	}
	if n, m := strings.Count(sx, "<c "), strings.Count(sx, `t="inlineStr"`); n != m {
		t.Fatalf("%d cells but %d inline strings", n, m)
	}
}

func TestWriterRejectsBadCells(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.Write([]string{"ok"})
	for _, tt := range []struct {
		cell string
		want error
	}{
		{"bell\x07", ErrInvalidChar},
		{"nul\x00", ErrInvalidChar},
		{"\xff\xfe", ErrInvalidChar},
		{"￾", ErrInvalidChar},
		{strings.Repeat("x", maxCellChars+1), ErrCellTooLong},
		{strings.Repeat("😀", maxCellChars/2+1), ErrCellTooLong}, // UTF-16 units
	} {
		err := w.Write([]string{"fine", tt.cell})
		var ce *CellError
		if !errors.Is(err, tt.want) || !errors.As(err, &ce) || ce.Cell() != "B2" {
			t.Errorf("%.20q: got %v, want %v at B2", tt.cell, err, tt.want)
		}
	}
	// A rejected row is not half-written, and the Writer goes on.
	w.Write([]string{"after"})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := readAll(t, buf.Bytes(), nil)
	if err != nil || !reflect.DeepEqual(got, [][]string{{"ok"}, {"after"}}) {
		t.Fatalf("got %q, %v", got, err)
	}
	if strings.Count(sheetXML(t, buf.Bytes()), "<row") != 2 {
		t.Fatal("a rejected row left a row in the file")
	}
}

func TestWriterSheetNames(t *testing.T) {
	for _, name := range []string{"a/b", "a:b", "[x]", "'quoted'", strings.Repeat("x", 32), "History", "bad\x01"} {
		var buf bytes.Buffer
		w := NewWriter(&buf)
		w.Sheet = name
		if err := w.Write([]string{"x"}); !errors.Is(err, ErrSheetName) {
			t.Errorf("%q: got %v, want ErrSheetName", name, err)
		}
	}
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.Sheet = `Q&A "2026" <draft>`
	w.WriteAll([][]string{{"x"}})
	if names, err := NewReader(bytes.NewReader(buf.Bytes())).Sheets(); err != nil || names[0] != w.Sheet {
		t.Fatalf("Sheets = %q, %v", names, err)
	}
}

func TestWriterLifecycle(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := w.Write([]string{"x"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Write after Close: %v", err)
	}
	if got, err := readAll(t, buf.Bytes(), nil); err != nil || len(got) != 0 {
		t.Fatalf("empty workbook: %q, %v", got, err)
	}

	w = NewWriter(io.Discard)
	if err := w.Write(make([]string, maxExcelCols+1)); !errors.Is(err, ErrTooManyCells) {
		t.Fatalf("too many cells: %v", err)
	}
}

type export struct {
	Name    string     `csv:"name"`
	Note    string     `csv:"note"`
	Age     int        `csv:"age"`
	Score   float64    `csv:"score"`
	Active  bool       `csv:"active"`
	Joined  time.Time  `csv:"joined"`
	At      time.Time  `csv:"at"`
	Big     int64      `csv:"big"`
	Missing *int       `csv:"missing"`
	IP      netip.Addr `csv:"ip"`
}

func TestMarshalRoundTrip(t *testing.T) {
	in := []export{
		{Name: "Alice", Note: `=HYPERLINK("http://evil")`, Age: 30, Score: 0.1 + 0.2, Active: true,
			Joined: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC),
			At:     time.Date(2026, 12, 6, 13, 45, 30, 0, time.UTC),
			Big:    1 << 60, IP: netip.MustParseAddr("10.0.0.1")},
		{Name: "Bob", Age: -5, Score: 1e-7,
			Joined: time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC),
			At:     time.Date(1900, 3, 1, 6, 0, 0, 0, time.UTC)},
	}
	data, err := Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out []export
	if err := Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	in[0].Score = 0.3 // Excel keeps 15 significant digits
	if !reflect.DeepEqual(out, in) {
		t.Fatalf("got  %+v\nwant %+v", out, in)
	}

	// The cells are typed.
	rows, _ := readAll(t, data, nil)
	if want := []string{"Alice", `=HYPERLINK("http://evil")`, "30", "0.3", "TRUE", "2026-12-06", "2026-12-06 13:45:30", "1152921504606846976", "", "10.0.0.1"}; !reflect.DeepEqual(rows[1], want) {
		t.Fatalf("row 2 = %q\nwant    %q", rows[1], want)
	}
	sx := sheetXML(t, data)
	for _, frag := range []string{`<c r="C2"><v>30</v>`, `<c r="E2" t="b"><v>1</v>`, `<c r="F2" s="1">`, `<c r="G2" s="2">`, `<c r="H2" t="inlineStr">`} {
		if !strings.Contains(sx, frag) {
			t.Errorf("sheet lacks %s", frag)
		}
	}
	if strings.Contains(sx, "<f") {
		t.Error("sheet contains a formula element")
	}
}

func TestMarshalEmptyAndErrors(t *testing.T) {
	data, err := Marshal([]export{})
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := readAll(t, data, nil); err != nil || len(rows) != 1 || rows[0][0] != "name" {
		t.Fatalf("header-only: %q, %v", rows, err)
	}
	type nan struct{ F float64 }
	if _, err := Marshal([]nan{{math.NaN()}}); !errors.Is(err, ErrType) {
		t.Fatalf("NaN: got %v, want ErrType", err)
	}
	var buf bytes.Buffer
	enc := NewEncoder(&buf)
	enc.Encode(export{Name: "x"})
	if err := enc.Encode(nan{}); err == nil {
		t.Fatal("Encode of a second type: want error")
	}
}

func FuzzWriter(f *testing.F) {
	for _, s := range []string{"=1+1", "a\nb", "<&>", "😀", "\x01", " x "} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var buf bytes.Buffer
		w := NewWriter(&buf)
		err := w.Write([]string{"k", s})
		if err != nil {
			if !errors.Is(err, ErrInvalidChar) && !errors.Is(err, ErrCellTooLong) {
				t.Fatalf("unexpected error %v", err)
			}
			return
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		got, err := NewReader(bytes.NewReader(buf.Bytes())).ReadAll()
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		want := []string{"k", s}
		if s == "" {
			want = []string{"k"}
		}
		if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Fatalf("round trip: got %q, want %q", got, want)
		}
	})
}

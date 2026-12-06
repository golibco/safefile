package csv

import (
	"bytes"
	stdcsv "encoding/csv"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func TestReadMatchesEncodingCSV(t *testing.T) {
	inputs := []string{
		"",
		"a,b,c\n1,2,3\n",
		"a,b\r\n\"x,y\",\"he said \"\"hi\"\"\"\r\n",
		"\"multi\nline\",2\n",
		"# comment\na;b\n",
		"name,email\nAlice,alice@example.com\nBob,\"bob@example.com\"\n",
		"no trailing newline,x",
	}
	for _, in := range inputs {
		want, wantErr := stdcsv.NewReader(strings.NewReader(in)).ReadAll()
		got, gotErr := NewReader(strings.NewReader(in)).ReadAll()
		if (wantErr == nil) != (gotErr == nil) || !reflect.DeepEqual(got, want) {
			t.Errorf("ReadAll(%q) = %q, %v; encoding/csv gives %q, %v", in, got, gotErr, want, wantErr)
		}
	}
}

func TestReaderOptions(t *testing.T) {
	r := NewReader(strings.NewReader("# skip\n a; b\n"))
	r.Comma = ';'
	r.Comment = '#'
	r.TrimLeadingSpace = true
	got, err := r.ReadAll()
	if err != nil || !reflect.DeepEqual(got, [][]string{{"a", "b"}}) {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestReadLoop(t *testing.T) {
	r := NewReader(strings.NewReader("a,b\nc,d\n"))
	var n int
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(rec) != 2 {
			t.Fatalf("record %q", rec)
		}
		n++
	}
	if n != 2 {
		t.Fatalf("read %d records, want 2", n)
	}
}

func TestBOMStripped(t *testing.T) {
	r := NewReader(strings.NewReader("\xEF\xBB\xBFname,age\nx,1\n"))
	rec, err := r.Read()
	if err != nil || rec[0] != "name" {
		t.Fatalf("got %q, %v", rec, err)
	}
	if off := r.InputOffset(); off != int64(len("\xEF\xBB\xBFname,age\n")) {
		t.Errorf("InputOffset = %d", off)
	}
}

func TestMaxBytes(t *testing.T) {
	in := strings.Repeat("aaaa,bbbb\n", 100) // 1000 bytes

	r := NewReader(strings.NewReader(in))
	r.MaxBytes = 1000
	if _, err := r.ReadAll(); err != nil {
		t.Fatalf("exactly at limit: %v", err)
	}

	r = NewReader(strings.NewReader(in))
	r.MaxBytes = 999
	if _, err := r.ReadAll(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over limit: got %v, want ErrTooLarge", err)
	}
	// Sticky: a caller who ignores the error must not then see io.EOF.
	if _, err := r.Read(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("second Read: got %v, want ErrTooLarge", err)
	}

	r = NewReader(strings.NewReader(in))
	r.MaxBytes = -1
	if _, err := r.ReadAll(); err != nil {
		t.Fatalf("unlimited: %v", err)
	}
}

func TestMaxBytesSlowReader(t *testing.T) {
	r := NewReader(iotest.OneByteReader(strings.NewReader("a,b\nc,d\n")))
	r.MaxBytes = 5
	if _, err := r.ReadAll(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
}

func TestMaxRecords(t *testing.T) {
	r := NewReader(strings.NewReader("a\nb\nc\n"))
	r.MaxRecords = 2
	if _, err := r.ReadAll(); !errors.Is(err, ErrTooManyRecords) {
		t.Fatalf("got %v, want ErrTooManyRecords", err)
	}
}

func TestMaxFields(t *testing.T) {
	r := NewReader(strings.NewReader("a,b,c\n"))
	r.MaxFields = 2
	_, err := r.Read()
	var pe *ParseError
	if !errors.Is(err, ErrTooManyFields) || !errors.As(err, &pe) || pe.Line != 1 {
		t.Fatalf("got %v, want ErrTooManyFields on line 1", err)
	}
}

func TestMaxFieldBytes(t *testing.T) {
	r := NewReader(strings.NewReader("ok,toolong\nok,longer\n"))
	r.MaxFieldBytes = 4
	_, err := r.Read()
	var pe *ParseError
	if !errors.Is(err, ErrFieldTooLong) || !errors.As(err, &pe) || pe.Column != 4 {
		t.Fatalf("got %#v, want ErrFieldTooLong at column 4", err)
	}
	// A per-record error leaves the reader usable, as in encoding/csv.
	r.FieldsPerRecord = -1
	if _, err := r.Read(); !errors.Is(err, ErrFieldTooLong) {
		t.Fatalf("second record: %v", err)
	}
}

func TestNoPartialRecordOnError(t *testing.T) {
	r := NewReader(strings.NewReader("a,b\nc\n"))
	r.Read()
	rec, err := r.Read()
	if !errors.Is(err, ErrFieldCount) || rec != nil {
		t.Fatalf("got %q, %v; want nil, ErrFieldCount", rec, err)
	}
}

func TestStrictQuotesByDefault(t *testing.T) {
	_, err := NewReader(strings.NewReader("a\"b,c\n")).Read()
	if !errors.Is(err, ErrBareQuote) {
		t.Fatalf("got %v, want ErrBareQuote", err)
	}
}

func TestRejectsBinary(t *testing.T) {
	cases := map[string][]byte{
		"zip/xlsx":    append([]byte("PK\x03\x04"), make([]byte, 40)...),
		"exe":         append([]byte("MZ\x90\x00\x03\x00\x00\x00"), make([]byte, 40)...),
		"elf":         []byte("\x7fELF\x02\x01\x01\x00\x00\x00"),
		"pdf":         []byte("%PDF-1.7\n1 0 obj\n"),
		"png":         []byte("\x89PNG\r\n\x1a\n\x00\x00"),
		"html":        []byte("<html><script>alert(1)</script></html>"),
		"nul in head": []byte("a,b\nc,\x00d\n"),
	}
	for name, in := range cases {
		_, err := NewReader(bytes.NewReader(in)).ReadAll()
		if !errors.Is(err, ErrBinary) {
			t.Errorf("%s: got %v, want ErrBinary", name, err)
		}
	}

	// NUL past the sniffed prefix is caught per field, and is sticky.
	in := strings.Repeat("abc,def\n", 200) + "x,\x00\n" + "y,z\n"
	r := NewReader(strings.NewReader(in))
	if _, err := r.ReadAll(); !errors.Is(err, ErrBinary) {
		t.Fatalf("late NUL: got %v, want ErrBinary", err)
	}
	if _, err := r.Read(); !errors.Is(err, ErrBinary) {
		t.Fatalf("late NUL not sticky: %v", err)
	}
}

func TestRejectsInvalidUTF8(t *testing.T) {
	in := strings.Repeat("abc,def\n", 200) + "x,\xff\xfe\n"
	_, err := NewReader(strings.NewReader(in)).ReadAll()
	if !errors.Is(err, ErrInvalidUTF8) {
		t.Fatalf("got %v, want ErrInvalidUTF8", err)
	}
}

func TestUnicodeAccepted(t *testing.T) {
	got, err := NewReader(strings.NewReader("名前,メール\nJosé,ñ@例え.jp\n")).ReadAll()
	if err != nil || got[1][0] != "José" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func FuzzReader(f *testing.F) {
	for _, s := range []string{"a,b\n", "\"x\"\"y\",z\r\n", "\xEF\xBB\xBF=1+1,@SUM(A1)\n", "PK\x03\x04"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		r := NewReader(bytes.NewReader(in))
		r.FieldsPerRecord = -1
		for range 1000 {
			rec, err := r.Read()
			if err == io.EOF {
				return
			}
			if err != nil {
				if rec != nil {
					t.Fatalf("partial record %q with error %v", rec, err)
				}
				continue
			}
			for _, field := range rec {
				if strings.IndexByte(field, 0) >= 0 {
					t.Fatalf("NUL in field %q", field)
				}
			}
		}
	})
}

// A control byte must give the same result wherever it falls, inside or
// past the sniffed prefix.
func TestControlByteConsistent(t *testing.T) {
	early := "a\x07b,c\n" + strings.Repeat("abc,def\n", 200)
	late := strings.Repeat("abc,def\n", 200) + "a\x07b,c\n"
	for _, in := range []string{early, late} {
		if _, err := NewReader(strings.NewReader(in)).ReadAll(); err != nil {
			t.Errorf("no schema: %v", err)
		}
		r := NewReader(strings.NewReader(in))
		r.Schema = &Schema{Columns: []Column{{}, {}}}
		if _, err := r.ReadAll(); !errors.Is(err, ErrControlChars) {
			t.Errorf("schema: got %v, want ErrControlChars", err)
		}
	}
}

func TestMaxRecordBytes(t *testing.T) {
	// One unterminated quoted field: memory must stay bounded, long
	// before MaxBytes.
	big := "a,\"" + strings.Repeat("x", 200<<10)
	r := NewReader(strings.NewReader(big))
	r.MaxRecordBytes = 64 << 10
	if _, err := r.Read(); !errors.Is(err, ErrRecordTooLarge) {
		t.Fatalf("got %v, want ErrRecordTooLarge", err)
	}

	// Many records, each under the limit, are fine.
	r = NewReader(strings.NewReader(strings.Repeat("abc,def\n", 100<<10)))
	r.MaxRecordBytes = 64
	if _, err := r.ReadAll(); err != nil {
		t.Fatalf("small records: %v", err)
	}
}

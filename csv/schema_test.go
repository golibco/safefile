package csv

import (
	"errors"
	"io"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var contacts = &Schema{
	Header: true,
	Columns: []Column{
		{Name: "name", Required: true, MaxLen: 10},
		{Name: "email", Required: true, Pattern: regexp.MustCompile(`^[^@\s]+@[^@\s]+$`)},
		{Name: "age", Type: Int},
		{Name: "plan", Allowed: []string{"free", "pro"}},
	},
}

func readSchema(t *testing.T, s *Schema, in string) ([][]string, error) {
	t.Helper()
	r := NewReader(strings.NewReader(in))
	r.Schema = s
	return r.ReadAll()
}

func TestSchemaHeaderReorders(t *testing.T) {
	in := "Plan, EMAIL ,age,name\npro,a@x.io,30,Alice\nfree,b@x.io,,Bob\n"
	got, err := readSchema(t, contacts, in)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"Alice", "a@x.io", "30", "pro"}, {"Bob", "b@x.io", "", "free"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSchemaFieldPos(t *testing.T) {
	r := NewReader(strings.NewReader("email,name,age,plan\na@x.io,Alice,1,pro\n"))
	r.Schema = contacts
	if _, err := r.Read(); err != nil {
		t.Fatal(err)
	}
	// Column 0 of the result is "name", the second field on line 2.
	if line, col := r.FieldPos(0); line != 2 || col != 8 {
		t.Fatalf("FieldPos(0) = %d,%d; want 2,8", line, col)
	}
}

func TestSchemaHeaderErrors(t *testing.T) {
	for _, in := range []string{
		"name,email,age\n",            // missing plan
		"name,email,age,plan,extra\n", // unexpected column
		"name,email,age,plan,Name\n",  // duplicate
		"",                            // no header at all: plain EOF, checked below
	} {
		_, err := readSchema(t, contacts, in)
		if in == "" {
			if err != nil {
				t.Errorf("empty input: %v", err)
			}
			continue
		}
		if !errors.Is(err, ErrHeader) {
			t.Errorf("%q: got %v, want ErrHeader", in, err)
		}
	}

	s := *contacts
	s.AllowExtraColumns = true
	got, err := readSchema(t, &s, "extra,name,email,age,plan\nzzz,Al,a@x.io,1,pro\n")
	if err != nil || !reflect.DeepEqual(got, [][]string{{"Al", "a@x.io", "1", "pro"}}) {
		t.Fatalf("AllowExtraColumns: got %q, %v", got, err)
	}

	// A bad header is sticky: no rows are read against an unknown layout.
	r := NewReader(strings.NewReader("name\nAlice\n"))
	r.Schema = contacts
	r.Read()
	if _, err := r.Read(); !errors.Is(err, ErrHeader) {
		t.Fatalf("second Read after bad header: %v", err)
	}
}

func TestSchemaFieldErrors(t *testing.T) {
	head := "name,email,age,plan\n"
	tests := []struct {
		row    string
		want   error
		column string
		col    int
	}{
		{",a@x.io,1,pro", ErrRequired, "name", 1},
		{"Alexandria the Great,a@x.io,1,pro", ErrTooLong, "name", 1},
		{"Al,not-an-email,1,pro", ErrPattern, "email", 4},
		{"Al,a@x.io,thirty,pro", ErrType, "age", 11},
		{"Al,a@x.io,1.5,pro", ErrType, "age", 11},
		{"Al,a@x.io,1,gold", ErrNotAllowed, "plan", 13},
		{"Al\x1b[2J,a@x.io,1,pro", ErrControlChars, "name", 1},
		{"Al‮evil,a@x.io,1,pro", ErrControlChars, "name", 1},
	}
	for _, tt := range tests {
		_, err := readSchema(t, contacts, head+tt.row+"\n")
		var pe *ParseError
		var fe *FieldError
		if !errors.Is(err, tt.want) || !errors.As(err, &pe) || !errors.As(err, &fe) {
			t.Errorf("%q: got %v, want %v", tt.row, err, tt.want)
			continue
		}
		if fe.Column != tt.column || pe.Line != 2 || pe.Column != tt.col {
			t.Errorf("%q: got column %q at %d:%d, want %q at 2:%d", tt.row, fe.Column, pe.Line, pe.Column, tt.column, tt.col)
		}
		if strings.Contains(err.Error(), "evil") || strings.Contains(err.Error(), "Alexandria") {
			t.Errorf("%q: error leaks the value: %v", tt.row, err)
		}
	}
}

func TestSchemaSkipBadRows(t *testing.T) {
	r := NewReader(strings.NewReader("name,email,age,plan\nAl,a@x.io,x,pro\nBo,b@x.io,2,free\n"))
	r.Schema = contacts
	var good [][]string
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		var fe *FieldError
		if errors.As(err, &fe) {
			continue // per-record: skip and keep going
		}
		if err != nil {
			t.Fatal(err)
		}
		good = append(good, rec)
	}
	if !reflect.DeepEqual(good, [][]string{{"Bo", "b@x.io", "2", "free"}}) {
		t.Fatalf("got %q", good)
	}
}

func TestSchemaPositional(t *testing.T) {
	s := &Schema{Columns: []Column{{Type: Int}, {Type: Bool}, {Type: Date}, {Type: Float}}}
	got, err := readSchema(t, s, "1,true,2026-12-06,-1.5\n2,0,2026-01-31,3e2\n")
	if err != nil || len(got) != 2 {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, row := range []string{"1,true,2026-12-06\n", "1,yes,2026-12-06,1\n", "1,1,12/06/2026,1\n", "1,1,2026-12-06,NaN\n", "1,1,2026-12-06,Inf\n"} {
		if _, err := readSchema(t, s, row); err == nil {
			t.Errorf("%q: want error", row)
		}
	}
	if _, err := readSchema(t, s, "1,1,2026-12-06\n"); !errors.Is(err, ErrFieldCount) {
		t.Errorf("short row: got %v, want ErrFieldCount", err)
	}
	var fe *FieldError
	if _, err := readSchema(t, s, "x,1,2026-12-06,1\n"); !errors.As(err, &fe) || fe.Column != "1" {
		t.Errorf("unnamed column: got %v", err)
	}
}

func TestSchemaDateLayoutAndValidate(t *testing.T) {
	even := errors.New("odd")
	s := &Schema{Columns: []Column{
		{Type: Date, Layout: "01/02/2006"},
		{Type: Int, Validate: func(v string) error {
			if v[len(v)-1]%2 != 0 {
				return even
			}
			return nil
		}},
	}}
	if _, err := readSchema(t, s, "12/06/2026,4\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := readSchema(t, s, "12/06/2026,3\n"); !errors.Is(err, even) {
		t.Fatalf("got %v, want custom error", err)
	}
}

func TestSchemaAllowControl(t *testing.T) {
	s := &Schema{Columns: []Column{{AllowControl: true}, {}}}
	if _, err := readSchema(t, s, "a\x07b,\"tab\there\"\n"); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaInvalid(t *testing.T) {
	for _, s := range []*Schema{
		{Header: true, Columns: []Column{{Name: ""}}},
		{Header: true, Columns: []Column{{Name: "a"}, {Name: " A "}}},
		{Columns: []Column{{Type: Type(99)}}},
	} {
		if _, err := readSchema(t, s, "a\n1\n"); err == nil {
			t.Errorf("schema %+v: want error", s)
		}
	}
}

func TestSchemaReuseRecord(t *testing.T) {
	r := NewReader(strings.NewReader("name,email,age,plan\nA,a@x.io,1,pro\nB,b@x.io,2,free\n"))
	r.Schema = contacts
	r.ReuseRecord = true
	a, _ := r.Read()
	first := a[0]
	b, err := r.Read()
	if err != nil || first != "A" || b[0] != "B" {
		t.Fatalf("got %q then %q, %v", first, b, err)
	}
}

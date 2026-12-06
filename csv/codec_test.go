package csv

import (
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type contact struct {
	Name   string     `csv:"name" validate:"required,max=10"`
	Email  string     `csv:"email" validate:"required,email"`
	Age    *int       `csv:"age" validate:"min=0,max=150"`
	Plan   string     `csv:"plan" validate:"oneof=free pro"`
	Joined time.Time  `csv:"joined" layout:"2006-01-02"`
	IP     netip.Addr `csv:"ip"`
	Notes  string     `csv:"-"`
}

func intp(n int) *int { return &n }

func TestUnmarshal(t *testing.T) {
	in := "IP,email,name,age,plan,joined,extra\n" +
		"10.0.0.1,a@x.io,Alice,30,pro,2026-12-06,zzz\n" +
		",b@x.io,Bob,,,,\n"
	var got []contact
	if err := Unmarshal([]byte(in), &got); err != nil {
		t.Fatal(err)
	}
	want := []contact{
		{Name: "Alice", Email: "a@x.io", Age: intp(30), Plan: "pro",
			Joined: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), IP: netip.MustParseAddr("10.0.0.1")},
		{Name: "Bob", Email: "b@x.io"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}

	var ptrs []*contact
	if err := Unmarshal([]byte(in), &ptrs); err != nil || len(ptrs) != 2 || ptrs[1].Name != "Bob" {
		t.Fatalf("[]*T: %v, %v", ptrs, err)
	}
}

func TestUnmarshalAllOrNothing(t *testing.T) {
	got := []contact{{Name: "keep"}}
	err := Unmarshal([]byte("name,email\nAl,a@x.io\nBo,nope\n"), &got)
	var fe *FieldError
	if !errors.As(err, &fe) || fe.Column != "email" || !errors.Is(err, ErrEmail) {
		t.Fatalf("got %v", err)
	}
	if len(got) != 1 || got[0].Name != "keep" {
		t.Fatalf("slice changed on error: %+v", got)
	}
}

func TestDecodeErrors(t *testing.T) {
	head := "name,email,age,plan,joined,ip\n"
	tests := []struct {
		row  string
		want error
		col  string
	}{
		{",a@x.io,,,,", ErrRequired, "name"},
		{"Alexandria the Great,a@x.io,,,,", ErrTooLong, "name"},
		{"Al,Al <a@x.io>,,,,", ErrEmail, "email"},
		{"Al,a@x.io,old,,,", ErrType, "age"},
		{"Al,a@x.io,-1,,,", ErrRange, "age"},
		{"Al,a@x.io,99999999999999999999,,,", ErrType, "age"},
		{"Al,a@x.io,,gold,,", ErrNotAllowed, "plan"},
		{"Al,a@x.io,,,12/06/2026,", ErrType, "joined"},
		{"Al,a@x.io,,,,not-an-ip", ErrType, "ip"},
		{"Al‮,a@x.io,,,,", ErrControlChars, "name"},
	}
	for _, tt := range tests {
		dec := NewDecoder(strings.NewReader(head + tt.row + "\n"))
		var c contact
		err := dec.Decode(&c)
		var fe *FieldError
		var pe *ParseError
		if !errors.Is(err, tt.want) || !errors.As(err, &fe) || !errors.As(err, &pe) || fe.Column != tt.col || pe.Line != 2 {
			t.Errorf("%q: got %v, want %v in column %s on line 2", tt.row, err, tt.want, tt.col)
		}
	}
}

func TestDecodeMissingRequiredColumn(t *testing.T) {
	var got []contact
	if err := Unmarshal([]byte("name,age\nAl,3\n"), &got); !errors.Is(err, ErrHeader) {
		t.Fatalf("got %v, want ErrHeader", err)
	}
}

func TestDisallowUnknownFields(t *testing.T) {
	dec := NewDecoder(strings.NewReader("name,email,extra\nAl,a@x.io,1\n"))
	dec.DisallowUnknownFields()
	var c contact
	if err := dec.Decode(&c); !errors.Is(err, ErrHeader) {
		t.Fatalf("got %v, want ErrHeader", err)
	}
}

func TestDecoderStreamSkipsBadRows(t *testing.T) {
	dec := NewDecoder(strings.NewReader("name,email\nAl,a@x.io\nBo,bad\nCy,c@x.io\n"))
	dec.MaxRecords = 10 // limits come from the embedded Reader
	var names []string
	for {
		var c contact
		err := dec.Decode(&c)
		if err == io.EOF {
			break
		}
		var fe *FieldError
		if errors.As(err, &fe) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, c.Name)
	}
	if !reflect.DeepEqual(names, []string{"Al", "Cy"}) {
		t.Fatalf("got %q", names)
	}
	if h := dec.Header(); !reflect.DeepEqual(h, []string{"name", "email"}) {
		t.Fatalf("Header = %q", h)
	}
}

func TestDecodeResetsFields(t *testing.T) {
	dec := NewDecoder(strings.NewReader("name,email,age\nAl,a@x.io,5\nBo,b@x.io,\n"))
	var c contact
	dec.Decode(&c)
	if err := dec.Decode(&c); err != nil || c.Age != nil {
		t.Fatalf("stale field from previous row: %+v, %v", c, err)
	}
}

type window struct {
	From time.Time `csv:"from"`
	To   time.Time `csv:"to"`
}

func (w *window) Validate() error {
	if w.To.Before(w.From) {
		return errors.New("to is before from")
	}
	return nil
}

func TestRowValidate(t *testing.T) {
	var got []window
	err := Unmarshal([]byte("from,to\n2026-01-02,2026-01-01T00:00:00Z\n"), &got)
	var pe *ParseError
	if err == nil || !errors.As(err, &pe) || pe.Line != 2 || !strings.Contains(err.Error(), "before") {
		t.Fatalf("got %v", err)
	}
}

func TestBadStructs(t *testing.T) {
	type unknownRule struct {
		A string `validate:"requried"`
	}
	type badType struct{ A []string }
	type dup struct {
		A string `csv:"x"`
		B string `csv:"X"`
	}
	type badLayout struct {
		A int `layout:"2006"`
	}
	type emailInt struct {
		A int `validate:"email"`
	}
	for _, v := range []any{&[]unknownRule{}, &[]badType{}, &[]dup{}, &[]badLayout{}, &[]emailInt{}} {
		if err := Unmarshal([]byte("A\n1\n"), v); err == nil {
			t.Errorf("%T: want error", v)
		}
	}
	if err := Unmarshal([]byte("A\n1\n"), []contact{}); err == nil {
		t.Error("non-pointer: want error")
	}
	var c contact
	if err := NewDecoder(strings.NewReader("")).Decode(c); err == nil {
		t.Error("Decode of non-pointer: want error")
	}
}

type Base struct {
	ID int `csv:"id"`
}

type withEmbed struct {
	Base
	Name string `csv:"name"`
}

func TestEmbedded(t *testing.T) {
	var got []withEmbed
	if err := Unmarshal([]byte("name,id\nAl,7\n"), &got); err != nil || got[0].ID != 7 {
		t.Fatalf("got %+v, %v", got, err)
	}
	b, err := Marshal(got)
	if err != nil || string(b) != "id,name\n7,Al\n" {
		t.Fatalf("Marshal = %q, %v", b, err)
	}
}

func TestMarshalRoundTrip(t *testing.T) {
	in := []contact{
		{Name: "=evil()", Email: "a@x.io", Age: intp(-0), Plan: "pro",
			Joined: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), IP: netip.MustParseAddr("::1")},
		{Name: "Bo", Email: "b@x.io"},
	}
	b, err := Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	want := "name,email,age,plan,joined,ip\n'=evil(),a@x.io,0,pro,2026-12-06,::1\nBo,b@x.io,,,,\n"
	if string(b) != want {
		t.Fatalf("got %q\nwant %q", b, want)
	}
}

func TestEncoderOptions(t *testing.T) {
	var buf strings.Builder
	enc := NewEncoder(&buf)
	enc.Comma = ';'
	enc.Escape = EscapeNone
	if err := enc.Encode(withEmbed{Base{1}, "=x"}); err != nil {
		t.Fatal(err)
	}
	if err := enc.Encode(&withEmbed{Base{2}, "y"}); err != nil {
		t.Fatal(err)
	}
	if err := enc.Encode(contact{}); err == nil {
		t.Fatal("Encode of a second type: want error")
	}
	enc.Flush()
	if got := buf.String(); got != "id;name\n1;=x\n2;y\n" {
		t.Fatalf("got %q", got)
	}
}

func TestReadFile(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "c.csv"), []byte("name,email\nAl,a@x.io\n"), 0o644)
	var got []contact
	if err := ReadFile(dir, "c.csv", &got); err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := ReadFile(dir, "../c.csv", &got); err == nil {
		t.Fatal("traversal: want error")
	}
}

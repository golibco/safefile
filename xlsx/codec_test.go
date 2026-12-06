package xlsx

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

type contact struct {
	Name   string    `csv:"name" validate:"required,max=20"`
	Email  string    `csv:"email" validate:"required,email"`
	Age    *int      `csv:"age" validate:"min=0,max=150"`
	Joined time.Time `csv:"joined"`
	Active bool      `csv:"active"`
}

var contactsSheet = book{
	sheets: []sheet{{"Sheet1", `
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c><c r="D1" t="s"><v>3</v></c><c r="E1" t="s"><v>4</v></c></row>
<row r="2"><c r="A2" t="s"><v>5</v></c><c r="B2" t="s"><v>6</v></c><c r="C2"><v>30</v></c><c r="D2" s="1"><v>46362</v></c><c r="E2" t="b"><v>1</v></c></row>
<row r="3"><c r="A3" t="s"><v>7</v></c><c r="B3" t="s"><v>8</v></c></row>
`}},
	shared: []string{"Email", "Name", "Age", "Joined", "Active", "a@x.io", "Alice", "b@x.io", "Bob"},
	xfs:    []int{0, 14},
}

func TestUnmarshal(t *testing.T) {
	var got []contact
	if err := Unmarshal(contactsSheet.bytes(t), &got); err != nil {
		t.Fatal(err)
	}
	age := 30
	want := []contact{
		{Name: "Alice", Email: "a@x.io", Age: &age, Joined: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), Active: true},
		{Name: "Bob", Email: "b@x.io"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestDecodeErrorPosition(t *testing.T) {
	b := contactsSheet
	b.shared = append([]string(nil), b.shared...)
	b.shared[7] = "not-an-email"
	dec := NewDecoder(bytes.NewReader(b.bytes(t)))
	var c contact
	if err := dec.Decode(&c); err != nil {
		t.Fatal(err)
	}
	err := dec.Decode(&c)
	var ce *CellError
	var fe *FieldError
	if !errors.Is(err, ErrEmail) || !errors.As(err, &ce) || !errors.As(err, &fe) || ce.Cell() != "A3" || fe.Column != "email" {
		t.Fatalf("got %v, want email error at A3", err)
	}
	want := `xlsx: sheet "Sheet1", cell A3: column email: field is not an email address`
	if err.Error() != want {
		t.Fatalf("message %q, want %q", err.Error(), want)
	}
	if err := dec.Decode(&c); err != io.EOF {
		t.Fatalf("after bad row: got %v, want EOF", err)
	}
	if h := dec.Header(); !reflect.DeepEqual(h, []string{"Email", "Name", "Age", "Joined", "Active"}) {
		t.Fatalf("Header = %q", h)
	}
}

func TestDecodeDateTime(t *testing.T) {
	type event struct {
		At time.Time `csv:"at"`
	}
	b := oneSheet(`<row r="1"><c r="A1" t="inlineStr"><is><t>at</t></is></c></row><row r="2"><c r="A2" s="1"><v>46362.57326388889</v></c></row>`)
	b.xfs, b.numFmts = []int{0, 164}, map[int]string{164: "yyyy-mm-dd hh:mm:ss"}
	var got []event
	if err := Unmarshal(b.bytes(t), &got); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 12, 6, 13, 45, 30, 0, time.UTC); !got[0].At.Equal(want) {
		t.Fatalf("got %v, want %v", got[0].At, want)
	}
}

func TestReadFile(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "c.xlsx"), contactsSheet.bytes(t), 0o644)
	var got []contact
	if err := ReadFile(dir, "c.xlsx", &got); err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := ReadFile(dir, "../c.xlsx", &got); err == nil {
		t.Fatal("traversal: want error")
	}
}

package xlsx

import (
	"errors"
	"strings"
	"testing"
)

// withPart returns b with the body of one part replaced.
func withPart(b book, name, body string) book {
	prev := b.override
	b.override = func(n, s string) string {
		if prev != nil {
			s = prev(n, s)
		}
		if n == name {
			return body
		}
		return s
	}
	return b
}

// TestSharedStringBomb checks that a shared-string table of many empty
// entries, a few bytes each in the file but a string header each in
// memory, is refused within MaxUnzippedBytes. Before the fix, a 284 KB file
// of 40M such entries made the Reader use 2.1 GB with no error.
func TestSharedStringBomb(t *testing.T) {
	const entries = 2_000_000 // 10 MB of "<si/>", under the 16 MiB limit
	const limit = 16 << 20
	sst := `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
		strings.Repeat("<si/>", entries) + `</sst>`
	data := withPart(oneSheet(`<row r="1"><c r="A1" t="s"><v>0</v></c></row>`), "xl/sharedStrings.xml", sst).bytes(t)

	if _, err := readAll(t, data, func(r *Reader) { r.MaxUnzippedBytes = limit }); !errors.Is(err, ErrUnzippedTooLarge) {
		t.Fatalf("got %v, want ErrUnzippedTooLarge", err)
	}

	// With room for it, the table is read, and its memory is charged:
	// the budget spent covers the XML plus a string header per entry.
	p, err := openPackage(data, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	start := p.budget
	table, err := readSharedStrings(p, "xl/sharedStrings.xml")
	if err != nil {
		t.Fatal(err)
	}
	if table.n != entries {
		t.Fatalf("read %d entries, want %d", table.n, entries)
	}
	if spent, want := start-p.budget, int64(len(sst)+entries*stringOverhead); spent < want {
		t.Fatalf("budget spent %d, want at least %d", spent, want)
	}
}

// TestSharedStringsWithinBudget checks that the charge for each entry does
// not refuse an ordinary table.
func TestSharedStringsWithinBudget(t *testing.T) {
	shared := make([]string, 50_000)
	var data strings.Builder
	for i := range shared {
		shared[i] = "value"
	}
	data.WriteString(`<row r="1"><c r="A1" t="s"><v>49999</v></c></row>`)
	got, err := readAll(t, oneSheet(data.String(), shared...).bytes(t), func(r *Reader) { r.MaxUnzippedBytes = 4 << 20 })
	if err != nil || len(got) != 1 || got[0][0] != "value" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// TestMetaPartCap checks that the parts read whole (here styles) are
// capped on their own, since they decode into several times their size.
func TestMetaPartCap(t *testing.T) {
	styles := `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cellXfs>` +
		strings.Repeat("<xf/>", maxMetaPart/5+1) + `</cellXfs></styleSheet>`
	b := withPart(oneSheet(`<row r="1"><c r="A1"><v>1</v></c></row>`), "xl/styles.xml", styles)
	if _, err := readAll(t, b.bytes(t), nil); !errors.Is(err, ErrUnzippedTooLarge) {
		t.Fatalf("got %v, want ErrUnzippedTooLarge", err)
	}
}

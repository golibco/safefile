package xlsx

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestReadValues(t *testing.T) {
	b := book{
		sheets: []sheet{{"Sheet1", `
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c></row>
<row r="2"><c r="A2" t="inlineStr"><is><t>inline</t></is></c><c r="B2"><v>0.30000000000000004</v></c><c r="C2" t="b"><v>1</v></c></row>
<row r="3" spans="1:3"><c r="A3" s="1"><v>46362</v></c><c r="B3" s="2"><v>46362.57326388889</v></c><c r="C3" s="3"><v>0.5</v></c></row>
<row r="5"><c r="A5" t="e"><f>1/0</f><v>#DIV/0!</v></c><c r="C5" t="str"><f>"=x"</f><v>=x</v></c></row>
<row r="6"><c r="A6" s="1"/><c r="B6" s="1"/></row>
<row r="7"><c r="B7"><v>1E-3</v></c><c r="D7" s="1"/></row>
<row r="8"><c r="A8"><v>123456789012345678</v></c><c r="B8" t="e"><v>#N/A</v></c><c r="C8" s="4"><v>42</v></c></row>
`}},
		shared:  []string{"name", `<r><t>rich </t></r><r><rPr><b/></rPr><t>text</t></r><rPh><t>ignored</t></rPh>`, "=SUM(A1)"},
		numFmts: map[int]string{164: "yyyy-mm-dd hh:mm", 165: `0.00" days"`},
		xfs:     []int{0, 14, 164, 21, 165},
	}
	got, err := readAll(t, b.bytes(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"name", "rich text", "=SUM(A1)"},
		{"inline", "0.3", "TRUE"},
		{"2026-12-06", "2026-12-06 13:45:30", "12:00:00"},
		{"#DIV/0!", "", "=x"},
		// row 6 has only styled empty cells: skipped
		{"", "0.001"},
		{"123456789012346000", "#N/A", "42"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestFieldPosAndSkippedRows(t *testing.T) {
	r := NewReader(bytes.NewReader(oneSheet(`<row r="4"><c r="C4" t="inlineStr"><is><t>x</t></is></c></row>`).bytes(t)))
	rec, err := r.Read()
	if err != nil || !reflect.DeepEqual(rec, []string{"", "", "x"}) {
		t.Fatalf("got %q, %v", rec, err)
	}
	if row, col := r.FieldPos(2); row != 4 || col != 3 {
		t.Fatalf("FieldPos = %d,%d", row, col)
	}
	if _, err := r.Read(); err != io.EOF {
		t.Fatalf("got %v, want EOF", err)
	}
}

func TestDate1904(t *testing.T) {
	b := oneSheet(`<row r="1"><c r="A1" s="1"><v>44900</v></c></row>`)
	b.xfs, b.date1904 = []int{0, 14}, true
	got, err := readAll(t, b.bytes(t), nil)
	if err != nil || got[0][0] != "2026-12-06" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestSheets(t *testing.T) {
	b := book{sheets: []sheet{
		{"First", `<row r="1"><c r="A1" t="inlineStr"><is><t>one</t></is></c></row>`},
		{"Contacts", `<row r="1"><c r="A1" t="inlineStr"><is><t>two</t></is></c></row>`},
	}}
	data := b.bytes(t)
	r := NewReader(bytes.NewReader(data))
	names, err := r.Sheets()
	if err != nil || !reflect.DeepEqual(names, []string{"First", "Contacts"}) {
		t.Fatalf("Sheets = %q, %v", names, err)
	}
	r.Sheet = "contacts"
	if rec, err := r.Read(); err != nil || rec[0] != "two" {
		t.Fatalf("got %q, %v", rec, err)
	}
	if _, err := readAll(t, data, func(r *Reader) { r.Sheet = "Nope" }); !errors.Is(err, ErrNoSheet) {
		t.Fatalf("got %v, want ErrNoSheet", err)
	}
}

func TestRejectsFormats(t *testing.T) {
	ole := append([]byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1"), make([]byte, 600)...)
	cases := map[string]struct {
		data []byte
		want error
	}{
		"xls":        {ole, ErrLegacyFormat},
		"csv":        {[]byte("a,b\n1,2\n"), ErrNotXLSX},
		"empty":      {nil, ErrNotXLSX},
		"other zip":  {zipOf(t, map[string]string{"readme.txt": "hi"}), ErrInvalid},
		"xlsb":       {book{sheets: []sheet{{"S", ""}}, mainType: ctBinaryWorkbook}.bytes(t), ErrNotXLSX},
		"docx":       {book{sheets: []sheet{{"S", ""}}, mainType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"}.bytes(t), ErrNotXLSX},
		"xlsm":       {book{sheets: []sheet{{"S", ""}}, mainType: "application/vnd.ms-excel.sheet.macroEnabled.main+xml"}.bytes(t), ErrMacros},
		"vba hidden": {book{sheets: []sheet{{"S", ""}}, extra: map[string]string{"xl/vbaProject.bin": "x"}}.bytes(t), ErrMacros},
	}
	for name, c := range cases {
		if _, err := readAll(t, c.data, nil); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	xlsm := book{sheets: []sheet{{"S", `<row r="1"><c r="A1"><v>1</v></c></row>`}}, mainType: "application/vnd.ms-excel.sheet.macroEnabled.main+xml"}.bytes(t)
	if got, err := readAll(t, xlsm, func(r *Reader) { r.AllowMacros = true }); err != nil || got[0][0] != "1" {
		t.Errorf("AllowMacros: got %q, %v", got, err)
	}
}

func TestZipBomb(t *testing.T) {
	// 8 MiB of zeros in a cell compresses to a few KiB.
	big := `<row r="1"><c r="A1" t="inlineStr"><is><t>` + strings.Repeat("0", 8<<20) + `</t></is></c></row>`
	data := oneSheet(big).bytes(t)
	if len(data) > 100<<10 {
		t.Fatalf("test file is %d bytes; expected high compression", len(data))
	}
	if _, err := readAll(t, data, func(r *Reader) { r.MaxUnzippedBytes = 1 << 20 }); !errors.Is(err, ErrUnzippedTooLarge) {
		t.Fatalf("got %v, want ErrUnzippedTooLarge", err)
	}
}

// rawSheetZip builds the workbook with the sheet entry's header claiming
// the given uncompressed size.
func rawSheetZip(t *testing.T, claimed uint64) []byte {
	files := oneSheet(`<row r="1"><c r="A1" t="inlineStr"><is><t>` + strings.Repeat("0", 4<<20) + `</t></is></c></row>`).files()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		if f.name != "xl/worksheets/sheet1.xml" {
			w, _ := zw.Create(f.name)
			w.Write([]byte(f.body))
			continue
		}
		var comp bytes.Buffer
		fw := zip.NewWriter(&comp) // deflate via a scratch zip
		w, _ := fw.Create("x")
		w.Write([]byte(f.body))
		fw.Close()
		zr, _ := zip.NewReader(bytes.NewReader(comp.Bytes()), int64(comp.Len()))
		raw, _ := zr.File[0].OpenRaw()
		rawBytes, _ := io.ReadAll(raw)
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate, CRC32: zr.File[0].CRC32,
			CompressedSize64: uint64(len(rawBytes)), UncompressedSize64: claimed}
		rw, err := zw.CreateRaw(h)
		if err != nil {
			t.Fatal(err)
		}
		rw.Write(rawBytes)
	}
	zw.Close()
	return buf.Bytes()
}

func TestZipLyingHeaders(t *testing.T) {
	// Claims to be tiny: archive/zip stops at the claimed size.
	if _, err := readAll(t, rawSheetZip(t, 100), nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("understated size: got %v, want ErrInvalid", err)
	}
	// Claims to be huge: refused before decompressing anything.
	if _, err := readAll(t, rawSheetZip(t, 1<<40), func(r *Reader) { r.MaxUnzippedBytes = 1 << 20 }); !errors.Is(err, ErrUnzippedTooLarge) {
		t.Errorf("overstated size: got %v, want ErrUnzippedTooLarge", err)
	}
}

func TestDuplicateEntries(t *testing.T) {
	files := oneSheet(`<row r="1"><c r="A1"><v>1</v></c></row>`).files()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		w, _ := zw.Create(f.name)
		w.Write([]byte(f.body))
	}
	w, _ := zw.Create("XL/Worksheets/Sheet1.xml") // same part, other case
	w.Write([]byte("<worksheet><sheetData/></worksheet>"))
	zw.Close()
	if _, err := readAll(t, buf.Bytes(), nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v, want ErrInvalid", err)
	}
}

func TestRejectsDTD(t *testing.T) {
	b := oneSheet(`<row r="1"><c r="A1" t="s"><v>0</v></c></row>`, "x")
	b.override = func(name, body string) string {
		if name == "xl/sharedStrings.xml" || name == "xl/worksheets/sheet1.xml" {
			return strings.Replace(body, "?>", `?><!DOCTYPE x [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;">]>`, 1)
		}
		return body
	}
	if _, err := readAll(t, b.bytes(t), nil); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "DTD") {
		t.Fatalf("got %v, want DTD error", err)
	}
}

func TestRejectsEscapingTargets(t *testing.T) {
	for _, target := range []string{"../../etc/passwd", "/../secret.xml", `worksheets\sheet1.xml`, "http://evil/x.xml"} {
		b := oneSheet(`<row r="1"><c r="A1"><v>1</v></c></row>`)
		b.override = func(name, body string) string {
			if name == "xl/_rels/workbook.xml.rels" {
				body = strings.Replace(body, `Target="worksheets/sheet1.xml"`, `Target="`+target+`"`, 1)
				if strings.HasPrefix(target, "http") {
					body = strings.Replace(body, `Target="http`, `TargetMode="External" Target="http`, 1)
				}
			}
			return body
		}
		if _, err := readAll(t, b.bytes(t), nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: got %v, want ErrInvalid", target, err)
		}
	}
}

func TestLimits(t *testing.T) {
	far := oneSheet(`<row r="1"><c r="A1"><v>1</v></c><c r="XFD1"><v>2</v></c></row>`).bytes(t)
	if got, err := readAll(t, far, nil); err != nil || len(got[0]) != 16384 {
		t.Errorf("XFD1 within Excel's limit: got %v", err)
	}
	_, err := readAll(t, far, func(r *Reader) { r.MaxFields = 100 })
	var ce *CellError
	if !errors.Is(err, ErrTooManyFields) || !errors.As(err, &ce) || ce.Cell() != "XFD1" {
		t.Errorf("far cell: got %v", err)
	}
	styledFar := oneSheet(`<row r="1"><c r="A1"><v>1</v></c><c r="XFD1" s="0"/></row>`).bytes(t)
	if got, err := readAll(t, styledFar, func(r *Reader) { r.MaxFields = 100 }); err != nil || len(got[0]) != 1 {
		t.Errorf("styled empty far cell: got %d fields, %v", len(got[0]), err)
	}

	rows := oneSheet(`<row r="1"><c r="A1"><v>1</v></c></row><row r="2"><c r="A2"><v>2</v></c></row>`).bytes(t)
	if _, err := readAll(t, rows, func(r *Reader) { r.MaxRecords = 1 }); !errors.Is(err, ErrTooManyRecords) {
		t.Errorf("MaxRecords: got %v", err)
	}
	if _, err := readAll(t, rows, func(r *Reader) { r.MaxBytes = 100 }); !errors.Is(err, ErrTooLarge) {
		t.Errorf("MaxBytes: got %v", err)
	}
	long := oneSheet(`<row r="1"><c r="A1" t="inlineStr"><is><t>abcdef</t></is></c></row>`).bytes(t)
	r := NewReader(bytes.NewReader(long))
	r.MaxFieldBytes = 3
	if _, err := r.Read(); !errors.Is(err, ErrFieldTooLong) {
		t.Errorf("MaxFieldBytes: got %v", err)
	}
}

func TestMalformedSheets(t *testing.T) {
	for name, data := range map[string]string{
		"rows out of order":    `<row r="2"><c r="A2"><v>1</v></c></row><row r="1"><c r="A1"><v>1</v></c></row>`,
		"cells out of order":   `<row r="1"><c r="B1"><v>1</v></c><c r="A1"><v>1</v></c></row>`,
		"ref in wrong row":     `<row r="1"><c r="A2"><v>1</v></c></row>`,
		"bad shared index":     `<row r="1"><c r="A1" t="s"><v>99</v></c></row>`,
		"bad number":           `<row r="1"><c r="A1"><v>abc</v></c></row>`,
		"row past Excel limit": `<row r="1048577"><c r="A1048577"><v>1</v></c></row>`,
		"unknown cell type":    `<row r="1"><c r="A1" t="zzz"><v>1</v></c></row>`,
	} {
		r := NewReader(bytes.NewReader(oneSheet(data).bytes(t)))
		_, err := r.ReadAll()
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
		if _, err2 := r.Read(); !errors.Is(err2, ErrInvalid) {
			t.Errorf("%s: not sticky: %v", name, err2)
		}
	}
}

func TestSchema(t *testing.T) {
	data := oneSheet(`
<row r="1"><c r="A1" t="inlineStr"><is><t>Email</t></is></c><c r="B1" t="inlineStr"><is><t>Name</t></is></c></row>
<row r="2"><c r="A2" t="inlineStr"><is><t>a@x.io</t></is></c><c r="B2" t="inlineStr"><is><t>Al</t></is></c></row>
<row r="3"><c r="A3" t="inlineStr"><is><t>b@x.io</t></is></c></row>
<row r="4"><c r="A4" t="inlineStr"><is><t>c@x.io</t></is></c><c r="B4" t="inlineStr"><is><t>Cy&#x202E;</t></is></c></row>
`).bytes(t)
	r := NewReader(bytes.NewReader(data))
	r.Schema = &Schema{Header: true, Columns: []Column{{Name: "name", Required: true}, {Name: "email"}}}
	rec, err := r.Read()
	if err != nil || !reflect.DeepEqual(rec, []string{"Al", "a@x.io"}) {
		t.Fatalf("got %q, %v", rec, err)
	}
	_, err = r.Read()
	var ce *CellError
	if !errors.Is(err, ErrRequired) || !errors.As(err, &ce) || ce.Cell() != "B3" {
		t.Fatalf("row 3: got %v, want ErrRequired at B3", err)
	}
	if _, err = r.Read(); !errors.Is(err, ErrControlChars) {
		t.Fatalf("row 4: got %v, want ErrControlChars", err)
	}
}

func TestDateFormats(t *testing.T) {
	for code, want := range map[string]dateKind{
		"yyyy-mm-dd":              dateOnly,
		"d/m/yy":                  dateOnly,
		"mmm yyyy":                dateOnly,
		"[$-409]mmmm d, yyyy":     dateOnly,
		"yyyy-mm-dd hh:mm:ss":     dateTime,
		"h:mm AM/PM":              dateTime,
		"[h]:mm:ss":               notDate,
		"0.00":                    notDate,
		`0.00" days"`:             notDate,
		`#,##0;[Red]-#,##0`:       notDate,
		"General":                 notDate,
		`\d\a\y 0`:                notDate,
		`yyyy-mm-dd;@`:            dateOnly,
		`_(* #,##0_);_(* (#,##0)`: notDate,
	} {
		if got := formatKind(code); got != want {
			t.Errorf("formatKind(%q) = %v, want %v", code, got, want)
		}
	}
	for _, tt := range []struct {
		serial float64
		kind   dateKind
		d1904  bool
		want   string
	}{
		{1, dateOnly, false, "1900-01-01"},
		{59, dateOnly, false, "1900-02-28"},
		{61, dateOnly, false, "1900-03-01"},
		{46362, dateOnly, false, "2026-12-06"},
		{46362.99999999, dateOnly, false, "2026-12-07"}, // rounds to the second
		{0.75, dateTime, false, "18:00:00"},
		{0, dateOnly, true, "1904-01-01"},
	} {
		if got, ok := formatDate(tt.serial, tt.kind, tt.d1904); !ok || got != tt.want {
			t.Errorf("formatDate(%v) = %q, %v; want %q", tt.serial, got, ok, tt.want)
		}
	}
	if _, ok := formatDate(-1, dateOnly, false); ok {
		t.Error("negative serial should not be a date")
	}
}

func TestCellRefs(t *testing.T) {
	for _, ref := range []string{"A1", "Z9", "AA10", "AZ1", "XFD1048576"} {
		c, r, ok := parseRef(ref)
		if !ok || cellRef(c, r) != ref {
			t.Errorf("%s: parsed %d,%d,%v -> %s", ref, c, r, ok, cellRef(c, r))
		}
	}
	for _, bad := range []string{"", "1", "A", "a1", "A0", "A-1", "A+1", "A01", "XFE1", "AAAAAAAAAAAAAAAAAAAAA1"} {
		if _, _, ok := parseRef(bad); ok {
			t.Errorf("parseRef(%q) accepted", bad)
		}
	}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

func FuzzReader(f *testing.F) {
	f.Add(oneSheet(`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" s="1"><v>46362</v></c></row>`, "x").bytes(f))
	f.Add([]byte("PK\x03\x04"))
	f.Fuzz(func(t *testing.T, data []byte) {
		r := NewReader(bytes.NewReader(data))
		r.MaxUnzippedBytes = 1 << 20
		for range 100 {
			rec, err := r.Read()
			if err == io.EOF {
				return
			}
			if err != nil && rec != nil {
				t.Fatalf("record with error: %q, %v", rec, err)
			}
		}
	})
}

func TestCellErrorMessage(t *testing.T) {
	_, err := readAll(t, oneSheet(`<row r="1"><c r="A1"><v>abc</v></c></row>`).bytes(t), nil)
	if want := `xlsx: sheet "Sheet1", cell A1: malformed workbook: number "abc"`; err == nil || err.Error() != want {
		t.Fatalf("got %q, want %q", err, want)
	}
}

// Quirks found in workbooks from other tools, each read the way Excel does.

func TestBackslashEntryNames(t *testing.T) {
	files := oneSheet(`<row r="1"><c r="A1" t="s"><v>0</v></c></row>`, "hi").files()
	build := func(extra string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, f := range files {
			w, _ := zw.CreateHeader(&zip.FileHeader{Name: strings.ReplaceAll(f.name, "/", `\`), Method: zip.Deflate})
			w.Write([]byte(f.body))
		}
		if extra != "" {
			w, _ := zw.Create(extra) // same part as a backslash entry
			w.Write([]byte("<x/>"))
		}
		zw.Close()
		return buf.Bytes()
	}
	if got, err := readAll(t, build(""), nil); err != nil || got[0][0] != "hi" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := readAll(t, build("xl/sharedStrings.xml"), nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("slash and backslash duplicate: got %v, want ErrInvalid", err)
	}
}

func TestContentTypeFromDefault(t *testing.T) {
	b := oneSheet(`<row r="1"><c r="A1"><v>7</v></c></row>`)
	b.override = func(name, body string) string {
		if name != "[Content_Types].xml" {
			return body
		}
		body = strings.Replace(body, `<Override PartName="/xl/workbook.xml" ContentType="`+ctWorkbook+`"/>`, "", 1)
		return strings.Replace(body, `<Default Extension="xml" ContentType="application/xml"/>`,
			`<Default Extension="xml" ContentType="`+ctWorkbook+`"/>`, 1)
	}
	if got, err := readAll(t, b.bytes(t), nil); err != nil || got[0][0] != "7" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestPaddedAndEmptyValues(t *testing.T) {
	data := oneSheet(`<row r="1"><c r="A1" t="s"><v>1 </v></c><c r="B1" t="s"><v/></c><c r="C1"><v> 2.5 </v></c><c r="D1" t="b"><v> 1</v></c></row>`, "zero", "one").bytes(t)
	got, err := readAll(t, data, nil)
	if err != nil || !reflect.DeepEqual(got, [][]string{{"one", "", "2.5", "TRUE"}}) {
		t.Fatalf("got %q, %v", got, err)
	}
}

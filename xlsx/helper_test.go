package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
	"testing"
)

// book describes a workbook to build, laid out the way Excel writes one.
type book struct {
	sheets   []sheet
	shared   []string
	numFmts  map[int]string // custom number formats by id
	xfs      []int          // numFmtId of each cell style, by style index
	date1904 bool
	mainType string            // workbook content type; default .xlsx
	extra    map[string]string // more zip entries
	override func(name, body string) string
}

type sheet struct {
	name string
	data string // the <sheetData> rows
}

func (b book) files() []struct{ name, body string } {
	mainType := b.mainType
	if mainType == "" {
		mainType = ctWorkbook
	}
	var ct, wbSheets, wbRels strings.Builder
	ct.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>`)
	fmt.Fprintf(&ct, `<Override PartName="/xl/workbook.xml" ContentType="%s"/>`, mainType)
	var out []struct{ name, body string }
	for i, s := range b.sheets {
		n := i + 1
		fmt.Fprintf(&ct, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)
		fmt.Fprintf(&wbSheets, `<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, s.name, n, n)
		fmt.Fprintf(&wbRels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, n, n)
		out = append(out, struct{ name, body string }{fmt.Sprintf("xl/worksheets/sheet%d.xml", n),
			`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><dimension ref="A1"/><sheetViews><sheetView workbookViewId="0"/></sheetViews><sheetFormatPr defaultRowHeight="15"/><sheetData>` + s.data + `</sheetData><pageMargins left="0.7" right="0.7" top="0.75" bottom="0.75" header="0.3" footer="0.3"/></worksheet>`})
	}
	fmt.Fprintf(&wbRels, `<Relationship Id="rIdS" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/>`)
	fmt.Fprintf(&wbRels, `<Relationship Id="rIdT" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`)
	ct.WriteString(`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/></Types>`)

	var ss strings.Builder
	fmt.Fprintf(&ss, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="%d" uniqueCount="%d">`, len(b.shared), len(b.shared))
	for _, s := range b.shared {
		if strings.HasPrefix(s, "<") { // raw rich text
			ss.WriteString("<si>" + s + "</si>")
		} else {
			ss.WriteString("<si><t>" + s + "</t></si>")
		}
	}
	ss.WriteString("</sst>")

	var st strings.Builder
	st.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	if len(b.numFmts) > 0 {
		fmt.Fprintf(&st, `<numFmts count="%d">`, len(b.numFmts))
		for id, code := range b.numFmts {
			var esc strings.Builder
			xml.EscapeText(&esc, []byte(code))
			fmt.Fprintf(&st, `<numFmt numFmtId="%d" formatCode="%s"/>`, id, strings.ReplaceAll(esc.String(), `"`, "&quot;"))
		}
		st.WriteString(`</numFmts>`)
	}
	xfs := b.xfs
	if len(xfs) == 0 {
		xfs = []int{0}
	}
	fmt.Fprintf(&st, `<fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts><cellXfs count="%d">`, len(xfs))
	for _, id := range xfs {
		fmt.Fprintf(&st, `<xf numFmtId="%d" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>`, id)
	}
	st.WriteString(`</cellXfs></styleSheet>`)

	pr := ""
	if b.date1904 {
		pr = `<workbookPr date1904="1"/>`
	}
	out = append(out,
		struct{ name, body string }{"[Content_Types].xml", ct.String()},
		struct{ name, body string }{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		struct{ name, body string }{"xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` + pr + `<sheets>` + wbSheets.String() + `</sheets></workbook>`},
		struct{ name, body string }{"xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + wbRels.String() + `</Relationships>`},
		struct{ name, body string }{"xl/sharedStrings.xml", ss.String()},
		struct{ name, body string }{"xl/styles.xml", st.String()},
	)
	for name, body := range b.extra {
		out = append(out, struct{ name, body string }{name, body})
	}
	if b.override != nil {
		for i := range out {
			out[i].body = b.override(out[i].name, out[i].body)
		}
	}
	return out
}

func (b book) bytes(t testing.TB) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range b.files() {
		w, err := zw.Create(f.name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(f.body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// oneSheet is a workbook with a single sheet named "Sheet1".
func oneSheet(data string, shared ...string) book {
	return book{sheets: []sheet{{"Sheet1", data}}, shared: shared}
}

func readAll(t testing.TB, data []byte, setup func(*Reader)) ([][]string, error) {
	t.Helper()
	r := NewReader(bytes.NewReader(data))
	if setup != nil {
		setup(r)
	}
	return r.ReadAll()
}

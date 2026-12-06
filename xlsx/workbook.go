package xlsx

import (
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// Relationship types end with these; the prefix differs between the
// transitional and strict OOXML namespaces.
const (
	relOfficeDocument = "/officeDocument"
	relWorksheet      = "/worksheet"
	relSharedStrings  = "/sharedStrings"
	relStyles         = "/styles"
)

// Content types of the workbook part.
const (
	ctWorkbook       = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"
	ctTemplate       = "application/vnd.openxmlformats-officedocument.spreadsheetml.template.main+xml"
	ctMacroWorkbook  = "application/vnd.ms-excel.sheet.macroenabled.main+xml"
	ctMacroTemplate  = "application/vnd.ms-excel.template.macroenabled.main+xml"
	ctMacroAddin     = "application/vnd.ms-excel.addin.macroenabled.main+xml"
	ctBinaryWorkbook = "application/vnd.ms-excel.sheet.binary.macroenabled.main"
	ctVBAProject     = "application/vnd.ms-office.vbaproject"
)

type relationships struct {
	Rels []struct {
		ID     string `xml:"Id,attr"`
		Type   string `xml:"Type,attr"`
		Target string `xml:"Target,attr"`
		Mode   string `xml:"TargetMode,attr"`
	} `xml:"Relationship"`
}

type contentTypes struct {
	Defaults []struct {
		Ext  string `xml:"Extension,attr"`
		Type string `xml:"ContentType,attr"`
	} `xml:"Default"`
	Overrides []struct {
		Part string `xml:"PartName,attr"`
		Type string `xml:"ContentType,attr"`
	} `xml:"Override"`
}

type workbookXML struct {
	Pr struct {
		Date1904 string `xml:"date1904,attr"`
	} `xml:"workbookPr"`
	Sheets []struct {
		Name  string `xml:"name,attr"`
		RID   string `xml:"id,attr"` // r:id, in either namespace
		State string `xml:"state,attr"`
	} `xml:"sheets>sheet"`
}

type styleSheet struct {
	NumFmts []struct {
		ID   int    `xml:"numFmtId,attr"`
		Code string `xml:"formatCode,attr"`
	} `xml:"numFmts>numFmt"`
	Xfs []struct {
		NumFmtID int `xml:"numFmtId,attr"`
	} `xml:"cellXfs>xf"`
}

// richText is a shared string (<si>) or an inline string (<is>): plain
// text, or runs of formatted text. Phonetic hints (<rPh>) are left out.
type richText struct {
	T    string `xml:"t"`
	Runs []struct {
		T string `xml:"t"`
	} `xml:"r"`
}

func (r *richText) String() string {
	if len(r.Runs) == 0 {
		return r.T
	}
	var b strings.Builder
	b.WriteString(r.T)
	for _, run := range r.Runs {
		b.WriteString(run.T)
	}
	return b.String()
}

type sheetInfo struct {
	name string
	part string
}

// workbook is what a Reader needs from the package to read sheets.
type workbook struct {
	pkg      *pkg
	sheets   []sheetInfo // worksheets only, in workbook order
	shared   *stringTable
	styles   []dateKind // by cell style (xf) index
	date1904 bool
}

func loadWorkbook(p *pkg, allowMacros bool) (*workbook, error) {
	var ct contentTypes
	if err := p.readXML("[Content_Types].xml", &ct); err != nil {
		return nil, err
	}
	var root relationships
	if err := p.readXML("_rels/.rels", &root); err != nil {
		return nil, err
	}
	main := ""
	for _, r := range root.Rels {
		if strings.HasSuffix(r.Type, relOfficeDocument) {
			var err error
			if main, err = resolve("", r.Target, r.Mode); err != nil {
				return nil, err
			}
			break
		}
	}
	if main == "" {
		return nil, fmt.Errorf("%w: no workbook part", ErrInvalid)
	}

	// A part's content type comes from an Override for its name, or else a
	// Default for its extension.
	mainType := ""
	if i := strings.LastIndexByte(main, '.'); i >= 0 {
		for _, d := range ct.Defaults {
			if strings.EqualFold(d.Ext, main[i+1:]) {
				mainType = strings.ToLower(d.Type)
			}
		}
	}
	macros := false
	for _, o := range ct.Overrides {
		t := strings.ToLower(o.Type)
		if strings.EqualFold(strings.TrimPrefix(o.Part, "/"), main) {
			mainType = t
		}
		if t == ctVBAProject {
			macros = true
		}
	}
	for _, d := range ct.Defaults {
		if strings.ToLower(d.Type) == ctVBAProject {
			macros = true
		}
	}
	for name := range p.parts {
		if strings.HasSuffix(name, "vbaproject.bin") {
			macros = true
		}
	}
	switch mainType {
	case ctWorkbook, ctTemplate:
	case ctMacroWorkbook, ctMacroTemplate, ctMacroAddin:
		macros = true
	case ctBinaryWorkbook:
		return nil, fmt.Errorf("%w: binary workbook (.xlsb)", ErrNotXLSX)
	default:
		return nil, fmt.Errorf("%w: workbook content type %q", ErrNotXLSX, mainType)
	}
	if macros && !allowMacros {
		return nil, ErrMacros
	}

	var wbx workbookXML
	if err := p.readXML(main, &wbx); err != nil {
		return nil, err
	}
	var rels relationships
	if p.has(relsPath(main)) {
		if err := p.readXML(relsPath(main), &rels); err != nil {
			return nil, err
		}
	}
	wb := &workbook{pkg: p, date1904: wbx.Pr.Date1904 == "1" || wbx.Pr.Date1904 == "true"}
	targets := map[string]string{} // worksheet rel id -> part
	for _, r := range rels.Rels {
		switch {
		case strings.HasSuffix(r.Type, relWorksheet):
			part, err := resolve(main, r.Target, r.Mode)
			if err != nil {
				return nil, err
			}
			targets[r.ID] = part
		case strings.HasSuffix(r.Type, relSharedStrings):
			part, err := resolve(main, r.Target, r.Mode)
			if err != nil {
				return nil, err
			}
			if wb.shared, err = readSharedStrings(p, part); err != nil {
				return nil, err
			}
		case strings.HasSuffix(r.Type, relStyles):
			part, err := resolve(main, r.Target, r.Mode)
			if err != nil {
				return nil, err
			}
			var ss styleSheet
			if err := p.readXML(part, &ss); err != nil {
				return nil, err
			}
			wb.styles = dateStyles(&ss)
		}
	}
	for _, s := range wbx.Sheets {
		if part, ok := targets[s.RID]; ok { // chartsheets and dialogs have no rows
			wb.sheets = append(wb.sheets, sheetInfo{name: s.Name, part: part})
		}
	}
	if len(wb.sheets) == 0 {
		return nil, fmt.Errorf("%w: no worksheets", ErrInvalid)
	}
	return wb, nil
}

// stringOverhead is what one entry of the shared-string table costs in
// memory beyond its text: a string header. It is charged to the
// decompression budget, so a table of millions of empty strings, a few
// bytes each in the file, cannot use far more memory than MaxUnzippedBytes.
const stringOverhead = 16

// stringTable holds shared strings in fixed-size chunks, so growing it
// never copies the whole table.
type stringTable struct {
	chunks [][]string
	n      int
}

const stringChunk = 1 << 16

func (t *stringTable) add(s string) {
	if t.n%stringChunk == 0 {
		t.chunks = append(t.chunks, nil)
	}
	last := &t.chunks[len(t.chunks)-1]
	*last = append(*last, s)
	t.n++
}

func (t *stringTable) get(i int) (string, bool) {
	if i < 0 || i >= t.n {
		return "", false
	}
	return t.chunks[i/stringChunk][i%stringChunk], true
}

// readSharedStrings streams the shared-string table. Each <si> is the text
// of its <t> elements, plain or in runs; phonetic hints (<rPh>) are left
// out.
func readSharedStrings(p *pkg, part string) (*stringTable, error) {
	rc, err := p.open(part)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	s := newDecoder(rc)
	table := &stringTable{}
	var text strings.Builder
	inSI, inT, inRPh := false, 0, 0
	for {
		tok, err := s.token()
		if err == io.EOF {
			return table, nil
		}
		if err != nil {
			return nil, err
		}
		switch e := tok.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "si":
				inSI, inT, inRPh = true, 0, 0
				text.Reset()
			case "rPh":
				inRPh++
			case "t":
				if inSI && inRPh == 0 {
					inT++
				}
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "si":
				if inSI {
					if err := p.charge(int64(text.Len()) + stringOverhead); err != nil {
						return nil, err
					}
					table.add(text.String())
					inSI = false
				}
			case "rPh":
				if inRPh > 0 {
					inRPh--
				}
			case "t":
				if inT > 0 {
					inT--
				}
			}
		case xml.CharData:
			if inT > 0 {
				text.Write(e)
			}
		}
	}
}

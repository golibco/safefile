package xlsx

import (
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Excel's own limits.
const (
	maxExcelRows = 1 << 20 // 1,048,576
	maxExcelCols = 1 << 14 // 16,384 (column XFD)
)

// sheetReader streams rows from a worksheet part.
type sheetReader struct {
	wb      *workbook
	name    string
	rc      io.Closer
	s       *xmlStream
	lastRow int
	done    bool
}

func openSheet(wb *workbook, info sheetInfo) (*sheetReader, error) {
	rc, err := wb.pkg.open(info.part)
	if err != nil {
		return nil, err
	}
	return &sheetReader{wb: wb, name: info.name, rc: rc, s: newDecoder(rc)}, nil
}

type cellXML struct {
	R  string    `xml:"r,attr"`
	T  string    `xml:"t,attr"`
	S  int       `xml:"s,attr"`
	V  string    `xml:"v"`
	Is *richText `xml:"is"`
}

// next returns the next row's number and its cells, indexed from column A.
// Cells with no value are "". maxFields caps the column of a non-empty
// cell; a negative value means no limit.
func (sr *sheetReader) next(maxFields int) (row int, cells []string, err error) {
	if sr.done {
		return 0, nil, io.EOF
	}
	for {
		t, err := sr.s.token()
		if err == io.EOF {
			sr.finish()
			return 0, nil, io.EOF
		}
		if err != nil {
			return 0, nil, err
		}
		switch t := t.(type) {
		case xml.StartElement:
			if t.Name.Local == "row" {
				return sr.row(t, maxFields)
			}
		case xml.EndElement:
			if t.Name.Local == "sheetData" {
				sr.finish()
				return 0, nil, io.EOF
			}
		}
	}
}

func (sr *sheetReader) finish() {
	sr.done = true
	sr.rc.Close()
}

func (sr *sheetReader) row(start xml.StartElement, maxFields int) (int, []string, error) {
	row := sr.lastRow + 1
	for _, a := range start.Attr {
		if a.Name.Local == "r" {
			n, err := strconv.Atoi(a.Value)
			if err != nil {
				return 0, nil, fmt.Errorf("%w: row number %q", ErrInvalid, a.Value)
			}
			row = n
		}
	}
	if row <= sr.lastRow || row > maxExcelRows {
		return 0, nil, fmt.Errorf("%w: row %d out of order or range", ErrInvalid, row)
	}
	sr.lastRow = row

	var cells []string
	col := 0
	for {
		t, err := sr.s.token()
		if err != nil {
			if err == io.EOF {
				err = fmt.Errorf("%w: sheet ends inside row %d", ErrInvalid, row)
			}
			return 0, nil, err
		}
		switch t := t.(type) {
		case xml.EndElement:
			if t.Name.Local == "row" {
				return row, cells, nil
			}
		case xml.StartElement:
			if t.Name.Local != "c" {
				if err := sr.s.d.Skip(); err != nil {
					return 0, nil, fmt.Errorf("%w: %v", ErrInvalid, err)
				}
				continue
			}
			var c cellXML
			if err := sr.s.decode(&c, &t); err != nil {
				return 0, nil, err
			}
			next := col + 1
			if c.R != "" {
				cc, rr, ok := parseRef(c.R)
				if !ok || rr != row {
					return 0, nil, fmt.Errorf("%w: cell reference %q in row %d", ErrInvalid, c.R, row)
				}
				next = cc
			}
			if next <= col || next > maxExcelCols {
				return 0, nil, fmt.Errorf("%w: cell %s out of order or range", ErrInvalid, cellRef(next, row))
			}
			col = next
			v, err := sr.value(&c)
			if err != nil {
				return 0, nil, &CellError{Sheet: sr.name, Row: row, Col: col, Err: err}
			}
			if v == "" {
				continue // styled but empty: does not widen the row
			}
			if maxFields >= 0 && col > maxFields {
				return 0, nil, &CellError{Sheet: sr.name, Row: row, Col: col, Err: ErrTooManyFields}
			}
			for len(cells) < col-1 {
				cells = append(cells, "")
			}
			cells = append(cells, v)
		}
	}
}

// value returns the text of a cell. Formulas are never evaluated: a
// formula cell reads as the result Excel saved.
func (sr *sheetReader) value(c *cellXML) (string, error) {
	switch c.T {
	case "s":
		v := strings.TrimSpace(c.V)
		if v == "" {
			return "", nil // <v/>: no string
		}
		i, err := strconv.Atoi(v)
		if err != nil {
			return "", fmt.Errorf("%w: shared string %q", ErrInvalid, c.V)
		}
		s, ok := sr.wb.shared.get(i)
		if !ok {
			return "", fmt.Errorf("%w: shared string %q", ErrInvalid, c.V)
		}
		return s, nil
	case "inlineStr":
		if c.Is == nil {
			return "", nil
		}
		return c.Is.String(), nil
	case "str", "e", "d":
		return c.V, nil
	case "b":
		switch strings.TrimSpace(c.V) {
		case "":
			return "", nil
		case "0":
			return "FALSE", nil
		case "1":
			return "TRUE", nil
		}
		return "", fmt.Errorf("%w: boolean %q", ErrInvalid, c.V)
	case "", "n":
		v := strings.TrimSpace(c.V)
		if v == "" {
			return "", nil
		}
		if c.S >= 0 && c.S < len(sr.wb.styles) {
			if kind := sr.wb.styles[c.S]; kind != notDate {
				f, err := strconv.ParseFloat(v, 64)
				if err != nil {
					return "", fmt.Errorf("%w: number %q", ErrInvalid, c.V)
				}
				if s, ok := formatDate(f, kind, sr.wb.date1904); ok {
					return s, nil
				}
			}
		}
		s, ok := formatNumber(v)
		if !ok {
			return "", fmt.Errorf("%w: number %q", ErrInvalid, c.V)
		}
		return s, nil
	}
	return "", fmt.Errorf("%w: cell type %q", ErrInvalid, c.T)
}

// parseRef parses a cell reference such as "B7" into column 2, row 7.
func parseRef(ref string) (col, row int, ok bool) {
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		col = col*26 + int(ref[i]-'A'+1)
		i++
		if col > maxExcelCols {
			return 0, 0, false
		}
	}
	if i == 0 || i == len(ref) {
		return 0, 0, false
	}
	row, err := strconv.Atoi(ref[i:])
	if err != nil || row < 1 || ref[i] == '+' || ref[i] == '0' {
		return 0, 0, false
	}
	return col, row, true
}

// cellRef formats column 2, row 7 as "B7".
func cellRef(col, row int) string {
	var b []byte
	for c := col; c > 0; c = (c - 1) / 26 {
		b = append([]byte{byte('A' + (c-1)%26)}, b...)
	}
	return string(b) + strconv.Itoa(row)
}

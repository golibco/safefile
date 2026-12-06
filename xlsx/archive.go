package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

// maxParts caps the number of entries in the zip. Real workbooks have tens
// to a few thousand.
const maxParts = 10000

// maxMetaPart caps each small part read whole: content types,
// relationships, the workbook and styles. These are decoded into slices
// that take several times their XML size, so they get their own cap. The
// largest seen in real workbooks is a styles part of about 550 KiB.
const maxMetaPart = 4 << 20

var (
	zipMagic = []byte("PK\x03\x04")
	// oleMagic starts a Compound File: legacy .xls, and encrypted or
	// password-protected .xlsx.
	oleMagic = []byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1")
)

// pkg is an opened OOXML package (the zip container of a workbook).
type pkg struct {
	parts  map[string]*zip.File // by lower-case part name, without leading "/"
	budget int64                // decompressed bytes left; negative means no limit
}

func openPackage(data []byte, maxUnzipped int64) (*pkg, error) {
	switch {
	case bytes.HasPrefix(data, oleMagic):
		return nil, ErrLegacyFormat
	case !bytes.HasPrefix(data, zipMagic):
		return nil, ErrNotXLSX
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotXLSX, err)
	}
	if len(zr.File) > maxParts {
		return nil, fmt.Errorf("%w: %d zip entries", ErrInvalid, len(zr.File))
	}
	p := &pkg{parts: make(map[string]*zip.File, len(zr.File)), budget: maxUnzipped}
	for _, f := range zr.File {
		// Some Windows tools write "xl\workbook.xml"; Excel reads it as
		// "xl/workbook.xml". Nothing is extracted, so this only affects
		// lookups, and duplicates are checked after it.
		name := strings.ReplaceAll(f.Name, `\`, "/")
		if strings.HasSuffix(name, "/") {
			continue // directory entry
		}
		// Part names are case-insensitive. Two entries with the same name
		// could be read differently by different tools, so refuse them.
		key := strings.ToLower(strings.TrimPrefix(name, "/"))
		if _, dup := p.parts[key]; dup {
			return nil, fmt.Errorf("%w: duplicate zip entry %q", ErrInvalid, f.Name)
		}
		p.parts[key] = f
	}
	return p, nil
}

// charge takes n bytes from the budget for memory a part's contents use
// once decoded, beyond the bytes decompressed to read them.
func (p *pkg) charge(n int64) error {
	if p.budget < 0 {
		return nil
	}
	if n > p.budget {
		p.budget = 0
		return ErrUnzippedTooLarge
	}
	p.budget -= n
	return nil
}

func (p *pkg) has(name string) bool {
	_, ok := p.parts[strings.ToLower(name)]
	return ok
}

// open returns a reader for the named part. Its decompressed bytes count
// against the package's budget, whatever size the zip header claims.
func (p *pkg) open(name string) (io.ReadCloser, error) {
	f, ok := p.parts[strings.ToLower(name)]
	if !ok {
		return nil, fmt.Errorf("%w: missing part %q", ErrInvalid, name)
	}
	if p.budget >= 0 && f.UncompressedSize64 > uint64(p.budget) {
		return nil, ErrUnzippedTooLarge
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return &budgetReader{rc: rc, p: p}, nil
}

type budgetReader struct {
	rc io.ReadCloser
	p  *pkg
}

func (b *budgetReader) Read(buf []byte) (int, error) {
	if b.p.budget < 0 {
		return b.rc.Read(buf)
	}
	if b.p.budget == 0 {
		// Check whether anything is left before calling it a bomb.
		var one [1]byte
		if n, _ := b.rc.Read(one[:]); n > 0 {
			return 0, ErrUnzippedTooLarge
		}
		return b.rc.Read(buf)
	}
	if int64(len(buf)) > b.p.budget {
		buf = buf[:b.p.budget]
	}
	n, err := b.rc.Read(buf)
	b.p.budget -= int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		err = fmt.Errorf("%w: %v", ErrInvalid, err) // e.g. a bad checksum
	}
	return n, err
}

func (b *budgetReader) Close() error { return b.rc.Close() }

// readXML decodes a small part into v. It refuses DTDs, so no entity
// tricks are possible even in theory (encoding/xml does not expand custom
// entities in any case).
func (p *pkg) readXML(name string, v any) error {
	if f, ok := p.parts[strings.ToLower(name)]; ok && f.UncompressedSize64 > maxMetaPart {
		return fmt.Errorf("%w: %s is over %d MiB", ErrUnzippedTooLarge, name, maxMetaPart>>20)
	}
	rc, err := p.open(name)
	if err != nil {
		return err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxMetaPart+1))
	if err != nil {
		return err
	}
	if len(data) > maxMetaPart {
		return fmt.Errorf("%w: %s is over %d MiB", ErrUnzippedTooLarge, name, maxMetaPart>>20)
	}
	if err := noDTD(data); err != nil {
		return err
	}
	if err := xml.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrInvalid, name, err)
	}
	return nil
}

func noDTD(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	for {
		t, err := d.RawToken()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if _, ok := t.(xml.Directive); ok {
			return fmt.Errorf("%w: DTD not allowed", ErrInvalid)
		}
		if _, ok := t.(xml.StartElement); ok {
			return nil // a DTD can only come before the root element
		}
	}
}

// newDecoder returns a streaming XML decoder for a part, refusing DTDs.
func newDecoder(r io.Reader) *xmlStream {
	return &xmlStream{d: xml.NewDecoder(r)}
}

type xmlStream struct {
	d *xml.Decoder
}

func (s *xmlStream) token() (xml.Token, error) {
	t, err := s.d.Token()
	if err != nil {
		if err == io.EOF {
			return nil, err
		}
		if errors.Is(err, ErrUnzippedTooLarge) || errors.Is(err, ErrInvalid) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if _, ok := t.(xml.Directive); ok {
		return nil, fmt.Errorf("%w: DTD not allowed", ErrInvalid)
	}
	return t, nil
}

func (s *xmlStream) decode(v any, start *xml.StartElement) error {
	if err := s.d.DecodeElement(v, start); err != nil {
		if errors.Is(err, ErrUnzippedTooLarge) || errors.Is(err, ErrInvalid) {
			return err
		}
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return nil
}

// resolve turns a relationship target into a part name. Targets are
// relative to the source part's folder, or absolute from the package root.
// A target outside the package is refused.
func resolve(source, target, mode string) (string, error) {
	if strings.EqualFold(mode, "External") {
		return "", fmt.Errorf("%w: external target %q", ErrInvalid, target)
	}
	var p string
	if strings.HasPrefix(target, "/") {
		p = path.Clean(target[1:])
	} else {
		p = path.Clean(path.Join(path.Dir(source), target))
	}
	if p == "." || p == ".." || strings.HasPrefix(p, "../") || strings.Contains(target, `\`) {
		return "", fmt.Errorf("%w: target %q leaves the package", ErrInvalid, target)
	}
	return p, nil
}

// relsPath is where a part's relationships are stored.
func relsPath(part string) string {
	dir, file := path.Split(part)
	return dir + "_rels/" + file + ".rels"
}

// Package sniff tells text input from binary input.
package sniff

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"
)

var (
	ErrBinary      = errors.New("safefile: input is binary, not text")
	ErrInvalidUTF8 = errors.New("safefile: input is not valid UTF-8")
)

// BOM is the UTF-8 byte order mark, which spreadsheet exports often add.
var BOM = []byte("\xEF\xBB\xBF")

// Head checks the first bytes of an input (512 is enough) and returns
// ErrBinary if they are a recognised non-text format (zip, exe, pdf, html,
// images, ...) or contain a NUL byte.
//
// http.DetectContentType calls any control byte
// "application/octet-stream"; Head rejects that only for NUL, which no text
// file contains. Other control characters are left to field validation, so
// the result does not depend on whether they fall in the first 512 bytes.
func Head(head []byte) error {
	switch ct := http.DetectContentType(head); {
	case strings.HasPrefix(ct, "text/plain"):
	case ct == "application/octet-stream" && bytes.IndexByte(head, 0) < 0:
	default:
		return ErrBinary
	}
	return nil
}

// Field returns ErrBinary if s contains a NUL byte and ErrInvalidUTF8 if it
// is not valid UTF-8.
func Field(s string) error {
	if strings.IndexByte(s, 0) >= 0 {
		return ErrBinary
	}
	if !utf8.ValidString(s) {
		return ErrInvalidUTF8
	}
	return nil
}

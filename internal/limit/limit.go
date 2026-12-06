// Package limit caps how many bytes a parser may read, in total and per
// record.
package limit

import (
	"errors"
	"io"
)

var (
	ErrTooLarge       = errors.New("safefile: input exceeds MaxBytes")
	ErrRecordTooLarge = errors.New("safefile: record exceeds MaxRecordBytes")
)

// ReadAhead is the buffer size parsers should wrap a Reader in. The
// per-record limit allows this much slack for read-ahead.
const ReadAhead = 4096

// A Reader enforces a total and a per-record byte limit on r.
//
// For the total it reads at most max bytes, then returns ErrTooLarge if
// more remain. Unlike io.LimitReader it reports the overflow instead of
// silently truncating, so a cut-off file can never look complete.
//
// For the per-record limit, the parser calls StartRecord before each
// record; past the limit (plus ReadAhead) Read returns ErrRecordTooLarge.
type Reader struct {
	r         io.Reader
	n         int64 // bytes allowed plus one; negative means no limit
	window    int64
	windowMax int64 // negative means no limit
}

// NewReader returns a Reader over r. A negative limit means no limit.
func NewReader(r io.Reader, maxBytes, maxRecordBytes int64) *Reader {
	m := &Reader{r: r, n: -1, windowMax: -1}
	if maxBytes >= 0 {
		m.n = maxBytes + 1
	}
	if maxRecordBytes >= 0 {
		m.windowMax = maxRecordBytes + ReadAhead
	}
	return m
}

// StartRecord resets the per-record count.
func (m *Reader) StartRecord() { m.window = 0 }

func (m *Reader) Read(p []byte) (int, error) {
	if m.windowMax >= 0 && m.window > m.windowMax {
		return 0, ErrRecordTooLarge
	}
	if m.n < 0 {
		n, err := m.r.Read(p)
		m.window += int64(n)
		return n, err
	}
	if m.n == 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > m.n {
		p = p[:m.n]
	}
	n, err := m.r.Read(p)
	m.n -= int64(n)
	m.window += int64(n)
	if m.n == 0 {
		return n - 1, ErrTooLarge
	}
	return n, err
}

// Or returns def when v is zero, and v otherwise. Limits use zero for
// "the default" and a negative value for "no limit".
func Or[T int | int64](v, def T) T {
	if v == 0 {
		return def
	}
	return v
}

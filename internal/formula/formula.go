// Package formula neutralises spreadsheet formulas in cell text
// (CSV/formula injection, CWE-1236).
package formula

import (
	"strings"
	"unicode/utf8"
)

// Escape puts prefix before every place in s that a spreadsheet would read
// as the start of a formula: the start of s, and the start of each segment
// after an inner , ; " tab CR or LF, which a spreadsheet using a different
// separator would split into a new cell. A segment is a formula if, after
// leading spaces, it starts with = + - @ (or their full-width and
// small-form variants) and is not a plain decimal number. A cell that
// starts with tab, CR or LF is also prefixed.
func Escape(s, prefix string) string {
	var at []int // byte offsets to insert prefix at
	start := 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) && !isBoundary(s[i]) {
			continue
		}
		if dangerous(s[start:i]) {
			at = append(at, start)
		}
		start = i + 1
	}
	// A cell that starts with a boundary character (tab, CR, LF) is itself
	// dangerous; the loop above only saw the empty segment before it.
	if len(s) > 0 && (s[0] == '\t' || s[0] == '\r' || s[0] == '\n') && (len(at) == 0 || at[0] != 0) {
		at = append([]int{0}, at...)
	}
	if len(at) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + len(at)*len(prefix))
	last := 0
	for _, i := range at {
		b.WriteString(s[last:i])
		b.WriteString(prefix)
		last = i
	}
	b.WriteString(s[last:])
	return b.String()
}

func isBoundary(c byte) bool {
	switch c {
	case ',', ';', '"', '\t', '\r', '\n':
		return true
	}
	return false
}

// dangerous reports whether seg, after leading spaces, starts like a formula.
func dangerous(seg string) bool {
	t := strings.TrimLeft(seg, " ")
	if t == "" {
		return false
	}
	c, _ := utf8.DecodeRuneInString(t)
	switch c {
	case '=', '+', '-', '@',
		'＝', '＋', '－', '＠', // full-width U+FF1D U+FF0B U+FF0D U+FF20
		'﹦', '﹢', '﹣': // small forms U+FE66 U+FE62 U+FE63
	default:
		return false
	}
	return !((c == '-' || c == '+') && IsDecimal(t))
}

// IsDecimal reports whether s is a plain signed decimal number such as
// "-1", "+2.5" or "-3e-4".
func IsDecimal(s string) bool {
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := func() int {
		n := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			n++
		}
		return n
	}
	n := digits()
	if i < len(s) && s[i] == '.' {
		i++
		n += digits()
	}
	if n == 0 {
		return false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if digits() == 0 {
			return false
		}
	}
	return i == len(s)
}

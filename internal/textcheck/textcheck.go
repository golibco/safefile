// Package textcheck finds characters that can hide or reorder text.
package textcheck

import "strings"

// Unsafe reports control characters other than tab, CR and LF, and Unicode
// bidirectional formatting characters (CVE-2021-42574, "Trojan Source").
func Unsafe(r rune) bool {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return false
	case r < 0x20 || (r >= 0x7f && r <= 0x9f):
		return true
	case r == 0x061c || r == 0x200e || r == 0x200f,
		r >= 0x202a && r <= 0x202e,
		r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

// HasUnsafe reports whether s contains an Unsafe character.
func HasUnsafe(s string) bool { return strings.ContainsFunc(s, Unsafe) }

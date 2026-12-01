// Package display renders untrusted text (from files, registries and the
// network) for the terminal, so it cannot inject escape sequences, fake lines
// or reorder what is shown.
package display

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Unsafe reports whether r must not reach the terminal raw: every rune
// unicode.IsPrint rejects, which covers C0 and C1 controls, DEL, format
// characters such as bidirectional overrides and zero-width spaces, separators
// other than the ASCII space, and unassigned or private-use runes. Which runes
// are unassigned follows the Unicode tables of the Go release bz is built with.
func Unsafe(r rune) bool {
	return !unicode.IsPrint(r)
}

// Printable reports whether s is valid UTF-8 with no Unsafe rune.
func Printable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, Unsafe)
}

// Escape returns s with every Unsafe rune written as \xNN, \uNNNN or
// \UNNNNNNNN and every byte of invalid UTF-8 as \xNN. Printable text is
// returned unchanged.
func Escape(s string) string {
	return escape(s, func(rune) bool { return false })
}

// EscapeKeepLayout is Escape except that newline and tab pass through, for
// multi-line output such as print().
func EscapeKeepLayout(s string) string {
	return escape(s, func(r rune) bool { return r == '\n' || r == '\t' })
}

func escape(s string, keep func(rune) bool) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return Unsafe(r) && !keep(r) }) {
		return s
	}
	var b strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[0])
		case !Unsafe(r) || keep(r):
			b.WriteString(s[:size])
		case r < 0x100:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
		s = s[size:]
	}
	return b.String()
}

// EscapeJSON rewrites, in JSON produced by encoding/json, the Unsafe runes it
// leaves raw (DEL and everything non-ASCII, such as C1 controls and format
// characters) as \u escapes. encoding/json already escapes the C0 controls and
// turns invalid UTF-8 into U+FFFD. The rewritten runes occur only inside
// strings, where the escapes decode to the same text.
func EscapeJSON(b []byte) []byte {
	var out bytes.Buffer
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		switch {
		case r < 0x7f || !Unsafe(r):
			// ASCII below DEL is JSON syntax, or text encoding/json escaped.
			out.Write(b[:size])
		case r > 0xffff:
			r1, r2 := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, r1, r2)
		default:
			fmt.Fprintf(&out, `\u%04x`, r)
		}
		b = b[size:]
	}
	return out.Bytes()
}

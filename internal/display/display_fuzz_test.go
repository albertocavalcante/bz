package display

import (
	"encoding/json"
	"strings"
	"testing"
)

var seeds = []string{"plain", "\x1b[31mred\x1b[0m", "a\nb\tc\x7f", "a\u009bb\u202ec", "a\xffb", "\U000E0001", "\\x1b"}

// FuzzEscape checks that Escape output never contains an Unsafe rune or
// invalid UTF-8, and leaves printable text alone.
func FuzzEscape(f *testing.F) {
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := Escape(s)
		if !Printable(got) {
			t.Fatalf("Escape(%q) = %q, not printable", s, got)
		}
		if Printable(s) != (got == s) {
			t.Fatalf("Escape(%q) = %q: printable input must be unchanged, and only it", s, got)
		}
	})
}

// FuzzEscapeJSON checks that EscapeJSON leaves no raw Unsafe rune and decodes
// to the same value as the JSON it rewrote.
func FuzzEscapeJSON(f *testing.F) {
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		b, err := json.Marshal([]string{s, "k\n"})
		if err != nil {
			t.Fatal(err)
		}
		got := EscapeJSON(b)
		if strings.ContainsFunc(string(got), Unsafe) {
			t.Fatalf("EscapeJSON left an unsafe rune: %q", got)
		}
		var want, back []string
		if err := json.Unmarshal(b, &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(got, &back); err != nil {
			t.Fatalf("EscapeJSON output is not JSON: %v: %q", err, got)
		}
		if strings.Join(want, "\x00") != strings.Join(back, "\x00") {
			t.Fatalf("EscapeJSON changed the value: %q -> %q", want, back)
		}
	})
}

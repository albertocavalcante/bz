package display

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEscape(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain", "café ✓ <ok> \\x1b", `café ✓ <ok> \x1b`},
		{"ANSI sequence", "\x1b[31mred\x1b[0m", `\x1b[31mred\x1b[0m`},
		{"newline and tab", "a\nb\tc", `a\x0ab\x09c`},
		{"DEL", "a\x7fb", `a\x7fb`},
		{"C1 control", "a\u009bb", `a\x9bb`},
		{"no-break space", "a\u00a0b", `a\xa0b`},
		{"bidi override", "a\u202eb", `a\u202eb`},
		{"line separator", "a\u2028b", `a\u2028b`},
		{"invalid UTF-8", "a\xffb", `a\xffb`},
		{"tag character", "a\U000E0001b", `a\U000e0001b`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Escape(tt.in))
		})
	}
}

func TestEscapeJSON(t *testing.T) {
	const raw = "a\u009bb\u202ec\U000E0001d\x1be\x7ff"
	b, err := json.Marshal(map[string]string{"s": raw})
	require.NoError(t, err)

	got := EscapeJSON(b)

	// encoding/json has already escaped ESC.
	assert.Equal(t, `{"s":"a\u009bb\u202ec\udb40\udc01d\u001be\u007ff"}`, string(got))
	var back map[string]string
	require.NoError(t, json.Unmarshal(got, &back))
	assert.Equal(t, raw, back["s"])
}

// encoding/json turns invalid UTF-8 into U+FFFD; Go releases differ on
// whether it is written raw or as \ufffd, so only the decoded text is checked.
func TestEscapeJSON_InvalidUTF8(t *testing.T) {
	b, err := json.Marshal(map[string]string{"s": "a\xffb"})
	require.NoError(t, err)

	var back map[string]string
	require.NoError(t, json.Unmarshal(EscapeJSON(b), &back))
	assert.Equal(t, "a\ufffdb", back["s"])
}

func TestEscapeJSON_KeepsSyntax(t *testing.T) {
	b, err := json.MarshalIndent(map[string]any{"a": []string{"x", "y"}, "b": 1}, "", "  ")
	require.NoError(t, err)

	assert.Equal(t, string(b), string(EscapeJSON(b)))
}

func TestEscapeKeepLayout(t *testing.T) {
	t.Parallel()
	got := EscapeKeepLayout("a\x1b[2Jb\nc\td\r\u202e")
	if want := "a\\x1b[2Jb\nc\td\\x0d\\u202e"; got != want {
		t.Fatalf("EscapeKeepLayout() = %q, want %q", got, want)
	}
	if got := EscapeKeepLayout("plain\n\ttext"); got != "plain\n\ttext" {
		t.Fatalf("printable text changed: %q", got)
	}
}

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
	const raw = "a\u009bb\u202ec\U000E0001d\x1be\x7ff\xffg"
	b, err := json.Marshal(map[string]string{"s": raw})
	require.NoError(t, err)

	got := EscapeJSON(b)

	// encoding/json has already escaped ESC and turned the invalid byte into U+FFFD.
	assert.Equal(t, `{"s":"a\u009bb\u202ec\udb40\udc01d\u001be\u007ff`+"\ufffd"+`g"}`, string(got))
	var back map[string]string
	require.NoError(t, json.Unmarshal(got, &back))
	assert.Equal(t, "a\u009bb\u202ec\U000E0001d\x1be\x7ff\ufffdg", back["s"])
}

func TestEscapeJSON_KeepsSyntax(t *testing.T) {
	b, err := json.MarshalIndent(map[string]any{"a": []string{"x", "y"}, "b": 1}, "", "  ")
	require.NoError(t, err)

	assert.Equal(t, string(b), string(EscapeJSON(b)))
}

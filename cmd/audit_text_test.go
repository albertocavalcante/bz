package cmd

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTerminalSafe(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain", "café ✓ <ok>", "café ✓ <ok>"},
		{"ANSI sequence", "\x1b[31mred\x1b[0m", `\x1b[31mred\x1b[0m`},
		{"newline and tab", "a\nb\tc", `a\x0ab\x09c`},
		{"C1 control", "a\u009bb", `a\x9bb`},
		{"bidi override", "a\u202eb", `a\u202eb`},
		{"invalid UTF-8", "a\xffb", `a\xffb`},
		{"tag character", "a\U000E0001b", `a\U000e0001b`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, terminalSafe(tt.in))
		})
	}
}

func TestEscapeJSONInvisible(t *testing.T) {
	const raw = "a\u009bb\u202ec\U000E0001d\x1be"
	b, err := json.Marshal(map[string]string{"s": raw})
	require.NoError(t, err)

	got := escapeJSONInvisible(b)

	assert.Equal(t, `{"s":"a\u009bb\u202ec\udb40\udc01d\u001be"}`, string(got))
	var back map[string]string
	require.NoError(t, json.Unmarshal(got, &back))
	assert.Equal(t, raw, back["s"])
}

func TestAudit_FailedQueryReasonIsEscaped(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.9.0")
`)
	osvServer(t, http.StatusBadGateway, "upstream \x1b[2J down")

	stdout, _, code := runCLI(t, "audit", "--ecosystem=Go")

	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, `  - rules_go@0.9.0: query failed: OSV API returned status 502: upstream \x1b[2J down`+"\n")
	assert.NotContains(t, stdout, "\x1b")
}

func TestAudit_SummaryIsEscaped(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.9.0")
`)
	osvServer(t, http.StatusOK, `{"vulns":[{"id":"GHSA-aaaa-bbbb-cccc","summary":"Title with \u001b]8;;https://evil.example\u0007a link\u001b]8;;\u0007 and more words"}]}`)

	stdout, _, code := runCLI(t, "audit", "--ecosystem=Go")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Module    Version  ID                   Severity  Summary\n"+
		"------    -------  --                   --------  -------\n"+
		`rules_go  0.9.0    GHSA-aaaa-bbbb-cccc  UNKNOWN   Title with \x1b]8;;https://evil.example\x07a link\x1b]8;;\x07…`+"\n"+
		"\n"+
		"Queried 1 of 1 direct dependency as a Go package named after the module.\n", stdout)
}

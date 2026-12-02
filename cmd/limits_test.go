package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// --limit and --depth take 0 (no limit) or more; --paths takes shortest or
// all; -n and --all are gone and name their replacements.
func TestLimitFlags_Errors(t *testing.T) {
	tests := []struct {
		path, extra, flag, want string
	}{
		{"mod search", "x", "--limit=-1", `invalid --limit "-1": want 0 (all) or more`},
		{"mod search", "x", "-L=-1", `invalid --limit "-1": want 0 (all) or more`},
		{"mod search", "x", "--limit=x", `invalid --limit "x": want a whole number`},
		{"mod why", "x", "--limit=-1", `invalid --limit "-1": want 0 (all) or more`},
		{"mod why", "x", "--paths=longest", `invalid --paths "longest": want shortest or all`},
		{"mod graph", "", "--depth=-1", `invalid --depth "-1": want 0 (no limit) or more`},
		{"mod search", "x", "-n", "unknown shorthand flag: 'n' in -n\nhelp: use -L (--limit)"},
		{"mod why", "x", "--all", "unknown flag: --all\nhelp: use --paths=all"},
	}
	for _, tt := range tests {
		t.Run(tt.path+" "+tt.flag, func(t *testing.T) {
			args := append(strings.Fields(tt.path+" "+tt.extra), tt.flag)
			stdout, stderr, code := runCLI(t, args...)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: "+tt.want+"\nRun 'bz "+tt.path+" --help' for usage.\n", stderr)
		})
	}
}

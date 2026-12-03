package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A --dev-dependencies value other than include or exclude is refused on every
// command that has the flag.
func TestDevDependenciesFlag_Errors(t *testing.T) {
	const invalid = `invalid --dev-dependencies "no": want include or exclude`
	tests := []struct {
		path, extra, flag, want string
	}{
		{"mod graph", "", "--dev-dependencies=no", invalid},
		{"mod why", "x", "--dev-dependencies=no", invalid},
		{"mod stats", "", "--dev-dependencies=no", invalid},
		{"sbom", "", "--dev-dependencies=no", invalid},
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

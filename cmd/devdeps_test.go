package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// --dev-dependencies replaces --ignore-dev-dependency and --include-dev: the
// removed flags name it, and a value other than include or exclude is refused
// on every command that has it.
func TestDevDependenciesFlag_Errors(t *testing.T) {
	const ignoreDev = "unknown flag: --ignore-dev-dependency\nhelp: use --dev-dependencies=exclude (Bazel's --ignore_dev_dependency)"
	const invalid = `invalid --dev-dependencies "no": want include or exclude`
	tests := []struct {
		path, extra, flag, want string
	}{
		{"mod graph", "", "--ignore-dev-dependency", ignoreDev},
		{"mod why", "x", "--ignore-dev-dependency", ignoreDev},
		{"sbom", "", "--include-dev", "unknown flag: --include-dev\nhelp: use --dev-dependencies=include"},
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

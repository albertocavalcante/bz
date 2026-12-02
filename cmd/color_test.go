package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestRemovedNoColorFlagHasAHint(t *testing.T) {
	const want = "Error: unknown flag: --no-color\nhelp: use --color=never\nRun 'bz mod list --help' for usage.\n"
	for _, args := range [][]string{{"--no-color", "mod", "list"}, {"mod", "list", "--no-color"}} {
		stdout, stderr, code := runCLI(t, args...)

		assert.Equal(t, 1, code, args)
		assert.Empty(t, stdout, args)
		assert.Equal(t, want, stderr, args)
	}
}

func TestColorFlagRejectsOtherValues(t *testing.T) {
	_, stderr, code := runCLI(t, "--color=red", "version")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: invalid --color \"red\": want auto, always or never\nRun 'bz version --help' for usage.\n", stderr)

	_, stderr, code = runCLI(t, "version", "--color=NEVER")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: invalid --color \"NEVER\": want auto, always or never\nhelp: did you mean never?\nRun 'bz version --help' for usage.\n", stderr)
}

// Color is for people reading a terminal: forcing it must not change one byte of
// the output that scripts parse.
func TestColorAlwaysDoesNotChangeMachineOutput(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte("module(name = \"m\", version = \"1.0\")\n"), 0o644))
	t.Chdir(dir)
	registry := testutil.SetupTestRegistry(t, nil)
	// --color sets lipgloss's process-wide profile; put it back for other tests.
	prev := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	for _, args := range [][]string{
		{"version", "--format=json"},
		{"mod", "list", "--format=json"},
		{"mod", "graph", "--format=json"},
		{"mod", "graph", "--format=dot"},
		{"mod", "graph", "--format=mermaid"},
		{"mod", "stats", "--format=json"},
		{"sbom", "--format=spdx"},
		{"sbom", "--format=cyclonedx"},
	} {
		t.Run(args[0]+" "+args[len(args)-1], func(t *testing.T) {
			full := append([]string{"--registry", registry, "--offline"}, args...)
			plain, plainErr, plainCode := runCLI(t, append([]string{"--color=never"}, full...)...)
			colored, coloredErr, coloredCode := runCLI(t, append([]string{"--color=always"}, full...)...)

			require.Equal(t, 0, plainCode, plainErr)
			require.Equal(t, 0, coloredCode, coloredErr)
			assert.NotEmpty(t, plain)
			assert.Equal(t, plain, colored, "--color=always changed the output")
			assert.NotContains(t, colored, "\x1b[")
		})
	}
}

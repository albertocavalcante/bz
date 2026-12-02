package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRootVersionHasNoShorthand(t *testing.T) {
	stdout, stderr, code := runCLI(t, "-v")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: unknown shorthand flag: 'v' in -v\nhelp: use --version, or bz version\nRun 'bz --help' for usage.\n", stderr)

	stdout, stderr, code = runCLI(t, "--version")
	assert.Equal(t, 0, code, stderr)
	assert.NotEmpty(t, stdout)

	// -v still means --verbose where a command defines it, and is only a hint-less error elsewhere.
	_, stderr, code = runCLI(t, "mod", "list", "-v")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: unknown shorthand flag: 'v' in -v\nRun 'bz mod list --help' for usage.\n", stderr)
}

func TestDryRunShorthandOnEveryMutatingCommand(t *testing.T) {
	Configure()
	for _, path := range []string{"mod add", "mod rm", "mod update", "mod sync"} {
		cmd, _, err := rootCmd.Find(strings.Fields(path))
		require.NoError(t, err)
		f := cmd.Flags().ShorthandLookup("n")
		require.NotNil(t, f, path)
		assert.Equal(t, "dry-run", f.Name, path)
	}
}

func TestDryRunShorthandPreviewsWithoutWriting(t *testing.T) {
	dir := t.TempDir()
	const module = "module(name = \"m\", version = \"1.0\")\nbazel_dep(name = \"rules_go\", version = \"0.50.1\")\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte(module), 0o644))
	t.Chdir(dir)

	stdout, stderr, code := runCLI(t, "mod", "add", "--no-verify", "-n", "gazelle@0.38.0")
	assert.Equal(t, 0, code, stderr)
	assert.Equal(t, "Would add gazelle@0.38.0 to MODULE.bazel\n", stdout)

	stdout, stderr, code = runCLI(t, "mod", "rm", "-n", "rules_go")
	assert.Equal(t, 0, code, stderr)
	assert.Equal(t, "Would remove rules_go (line 2)\n", stdout)

	got, err := os.ReadFile(filepath.Join(dir, "MODULE.bazel"))
	require.NoError(t, err)
	assert.Equal(t, module, string(got), "-n must not write")
}

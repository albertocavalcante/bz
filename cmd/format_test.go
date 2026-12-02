package cmd

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/testutil"
)

// Every command that had --json rejects it and points at --format=json.
// mod search never had --json, but its --format includes json, so the hint
// applies there too.
func TestFormat_JSONFlagGivesHint(t *testing.T) {
	for _, path := range []string{
		"audit",
		"cache clear",
		"cache download",
		"cache stats",
		"cache verify",
		"doctor",
		"mod graph",
		"mod info",
		"mod licenses",
		"mod list",
		"mod outdated",
		"mod search",
		"mod stats",
		"mod why",
		"registry ping",
		"version",
	} {
		t.Run(path, func(t *testing.T) {
			stdout, stderr, code := runCLI(t, append(strings.Fields(path), "--json")...)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: unknown flag: --json\nhelp: use --format=json\nRun 'bz "+path+" --help' for usage.\n", stderr)
		})
	}
}

func TestFormat_InvalidValues(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{
			[]string{"mod", "list", "--format=yaml"},
			"Error: invalid --format \"yaml\": want text or json\nRun 'bz mod list --help' for usage.\n",
		},
		{
			[]string{"mod", "search", "rules", "--format=JSON"},
			"Error: invalid --format \"JSON\": want text or json\nhelp: did you mean json?\nRun 'bz mod search --help' for usage.\n",
		},
		{
			[]string{"mod", "graph", "--format=ascii"},
			"Error: invalid --format \"ascii\": want text, json, dot or mermaid\nhelp: the ASCII tree is --format=text\nRun 'bz mod graph --help' for usage.\n",
		},
		{
			[]string{"mod", "graph", "--format=yaml"},
			"Error: invalid --format \"yaml\": want text, json, dot or mermaid\nRun 'bz mod graph --help' for usage.\n",
		},
		{
			[]string{"version", "--format=yaml"},
			"Error: invalid --format \"yaml\": want text or json\nRun 'bz version --help' for usage.\n",
		},
		{
			[]string{"sbom", "--format=json"},
			"Error: invalid --format \"json\": want spdx or cyclonedx\nhelp: both formats are JSON documents\nRun 'bz sbom --help' for usage.\n",
		},
		{
			[]string{"sbom", "--format=SPDX"},
			"Error: invalid --format \"SPDX\": want spdx or cyclonedx\nhelp: did you mean spdx?\nRun 'bz sbom --help' for usage.\n",
		},
		{
			[]string{"sbom", "--format=xml"},
			"Error: invalid --format \"xml\": want spdx or cyclonedx\nRun 'bz sbom --help' for usage.\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.args[len(tt.args)-1], func(t *testing.T) {
			stdout, stderr, code := runCLI(t, tt.args...)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Equal(t, tt.want, stderr)
		})
	}
}

func TestFormat_Completion(t *testing.T) {
	for path, want := range map[string]string{
		"mod list":  "text\njson\n:4\n",
		"mod graph": "text\njson\ndot\nmermaid\n:4\n",
		"sbom":      "spdx\ncyclonedx\n:4\n",
		"version":   "text\njson\n:4\n",
	} {
		t.Run(path, func(t *testing.T) {
			args := append(append([]string{"__complete"}, strings.Fields(path)...), "--format", "")
			stdout, stderr, code := runCLI(t, args...)

			require.Equal(t, 0, code, stderr)
			assert.Equal(t, want, stdout)
		})
	}
}

// --format=json always lists every section, so --all would be silently
// ignored; it is refused instead.
func TestFormat_ModListAllWithJSON(t *testing.T) {
	writeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"app\", version = \"1.0\")\n"})

	stdout, stderr, code := runCLI(t, "mod", "list", "--all", "--format=json")

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: --all has no effect with --format=json, which always lists every section\nhelp: drop --all\n", stderr)
}

// Forcing a color profile, as --color=always will, must not change one byte
// of machine output. The text control proves the profile does color output.
func TestFormat_ColorStaysOutOfMachineOutput(t *testing.T) {
	reg := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1", "0.51.0"}},
	})
	writeWorkspace(t, map[string]string{
		"MODULE.bazel": "module(name = \"app\", version = \"1.0\")\nbazel_dep(name = \"rules_go\", version = \"0.50.1\")\n",
	})
	cacheDir := t.TempDir()
	t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
	t.Setenv("NO_COLOR", "")
	require.NoError(t, os.Unsetenv("NO_COLOR"))
	oldProfile := lipgloss.ColorProfile()
	t.Cleanup(func() { lipgloss.SetColorProfile(oldProfile) })

	colored := func(args ...string) string {
		t.Helper()
		lipgloss.SetColorProfile(termenv.TrueColor)
		stdout, stderr, code := runCLI(t, args...)
		require.Equal(t, 0, code, stderr)
		return stdout
	}

	require.Contains(t, colored("mod", "outdated", "--registry", reg), "\x1b[", "control: the forced profile must color text output")
	colored("cache", "download", "--registry", reg, "--cache-dir", cacheDir)

	for _, args := range [][]string{
		{"mod", "graph", "--registry", reg, "--format=json"},
		{"mod", "graph", "--registry", reg, "--format=dot"},
		{"mod", "graph", "--registry", reg, "--format=mermaid"},
		{"mod", "info", "rules_go", "--registry", reg, "--format=json"},
		{"mod", "licenses", "--registry", reg, "--format=json"},
		{"mod", "list", "--format=json"},
		{"mod", "outdated", "--registry", reg, "--format=json"},
		{"mod", "search", "rules", "--registry", reg, "--format=json"},
		{"mod", "stats", "--registry", reg, "--format=json"},
		{"mod", "why", "rules_go", "--registry", reg, "--format=json"},
		{"cache", "stats", "--cache-dir", cacheDir, "--format=json"},
		{"cache", "verify", "--cache-dir", cacheDir, "--format=json"},
		{"sbom", "--registry", reg, "--format=spdx"},
		{"sbom", "--registry", reg, "--format=cyclonedx"},
		{"version", "--format=json"},
	} {
		name := slices.DeleteFunc(slices.Clone(args), func(a string) bool {
			return a == "--registry" || a == reg || a == "--cache-dir" || a == cacheDir
		})
		t.Run(strings.Join(name, " "), func(t *testing.T) {
			got := colored(args...)
			plain, stderr, code := runCLI(t, append(args, "--no-color")...)
			require.Equal(t, 0, code, stderr)

			assert.NotContains(t, got, "\x1b")
			assert.Equal(t, plain, got)
		})
	}
}

package cmd

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cmdutil"
)

// flagTestRoot is a small tree wired like the real one: bz > mod > list, with
// the real flag error function.
func flagTestRoot(t *testing.T) (root *cobra.Command, run func(args ...string) error) {
	t.Helper()
	var format string
	var limit int
	var offline *bool
	root = &cobra.Command{Use: "bz", SilenceErrors: true, SilenceUsage: true}
	root.SetFlagErrorFunc(flagError)
	mod := &cobra.Command{Use: "mod"}
	list := &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return nil }}
	require.NoError(t, cmdutil.AddEnum(list, list.Flags(), cmdutil.NewEnum(&format, "text", "text", "json"), "format", "", "Output format"))
	list.Flags().Var(cmdutil.NewMinInt(&limit, 20, 0, "no limit"), "limit", "Most results")
	root.PersistentFlags().Var(cmdutil.NewOptionalBool(&offline), "offline", "Use no network")
	mod.AddCommand(list)
	root.AddCommand(mod)
	return root, func(args ...string) error {
		root.SetArgs(args)
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		return root.Execute()
	}
}

func TestFlagError_InvalidValues(t *testing.T) {
	const usage = "\nRun 'bz mod list --help' for usage."
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"enum, no near match", []string{"--format=yaml"}, `invalid --format "yaml": want text or json` + usage},
		{"enum, wrong case", []string{"--format=JSON"}, `invalid --format "JSON": want text or json` + "\nhelp: did you mean json?" + usage},
		{"enum, typo", []string{"--format", "jsno"}, `invalid --format "jsno": want text or json` + "\nhelp: did you mean json?" + usage},
		{"enum, edit distance 2 still suggests", []string{"--format=jsnoo"}, `invalid --format "jsnoo": want text or json` + "\nhelp: did you mean json?" + usage},
		{"enum, edit distance 3 does not", []string{"--format=jsonxyz"}, `invalid --format "jsonxyz": want text or json` + usage},
		{"enum, empty", []string{"--format="}, `invalid --format "": want text or json` + usage},
		{"limit, negative", []string{"--limit=-1"}, `invalid --limit "-1": want 0 (no limit) or more` + usage},
		{"limit, not a number", []string{"--limit=many"}, `invalid --limit "many": want a whole number` + usage},
		{"optional bool", []string{"--offline=maybe"}, `invalid --offline "maybe": want true or false` + usage},
		{"missing value", []string{"--format"}, `flag needs an argument: --format` + usage},
		{"unknown flag", []string{"--nope"}, `unknown flag: --nope` + usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, run := flagTestRoot(t)
			err := run(append([]string{"mod", "list"}, tt.args...)...)
			require.EqualError(t, err, tt.want)
		})
	}
}

// An enum's own hint for a value, such as a former name, replaces the
// did-you-mean suggestion.
func TestFlagError_ValueHint(t *testing.T) {
	var format string
	root := &cobra.Command{Use: "bz", SilenceErrors: true, SilenceUsage: true}
	root.SetFlagErrorFunc(flagError)
	graph := &cobra.Command{Use: "graph", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return nil }}
	enum := cmdutil.NewEnum(&format, "text", "text", "json", "dot").WithHints(map[string]string{
		"ascii": "the ASCII tree is --format=text",
		"jsno":  "a hint wins over did-you-mean",
	})
	require.NoError(t, cmdutil.AddEnum(graph, graph.Flags(), enum, "format", "", "Output format"))
	root.AddCommand(graph)
	const usage = "\nRun 'bz graph --help' for usage."
	for value, want := range map[string]string{
		"ascii": `invalid --format "ascii": want text, json or dot` + "\nhelp: the ASCII tree is --format=text" + usage,
		"jsno":  `invalid --format "jsno": want text, json or dot` + "\nhelp: a hint wins over did-you-mean" + usage,
		"JSON":  `invalid --format "JSON": want text, json or dot` + "\nhelp: did you mean json?" + usage,
	} {
		root.SetArgs([]string{"graph", "--format=" + value})
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		assert.EqualError(t, root.Execute(), want, value)
	}
}

func TestFlagError_RemovedFlagHints(t *testing.T) {
	old := removedFlags
	t.Cleanup(func() { removedFlags = old })
	removedFlags = map[removedFlag]string{
		{"mod list", "--all-of-it"}: "use --limit=0",
		{"*", "--no-color"}:         "use --color=never",
		{"*", "-q"}:                 "the quiet flag was removed",
	}
	const usage = "\nRun 'bz mod list --help' for usage."
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"command-specific", []string{"mod", "list", "--all-of-it"}, "unknown flag: --all-of-it\nhelp: use --limit=0" + usage},
		{"every command", []string{"mod", "list", "--no-color"}, "unknown flag: --no-color\nhelp: use --color=never" + usage},
		{"shorthand", []string{"mod", "list", "-q"}, "unknown shorthand flag: 'q' in -q\nhelp: the quiet flag was removed" + usage},
		{"removed shorthand first in a group", []string{"mod", "list", "-qz"}, "unknown shorthand flag: 'q' in -qz\nhelp: the quiet flag was removed" + usage},
		{"hint is for the unknown letter, not its neighbour", []string{"mod", "list", "-zq"}, "unknown shorthand flag: 'z' in -zq" + usage},
		{"--json when --format has json", []string{"mod", "list", "--json"}, "unknown flag: --json\nhelp: use --format=json" + usage},
		{"unrelated unknown flag", []string{"mod", "list", "--zzz"}, "unknown flag: --zzz" + usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, run := flagTestRoot(t)
			require.EqualError(t, run(tt.args...), tt.want)
		})
	}
}

func TestFlagError_JSONHintNeedsAFormatFlagWithJSON(t *testing.T) {
	root := &cobra.Command{Use: "bz", SilenceErrors: true, SilenceUsage: true}
	root.SetFlagErrorFunc(flagError)
	var format string
	cmd := &cobra.Command{Use: "plain", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return nil }}
	cmd.Flags().Var(cmdutil.NewEnum(&format, "dot", "dot", "mermaid"), "format", "Graph format")
	root.AddCommand(cmd)
	root.SetArgs([]string{"plain", "--json"})

	require.EqualError(t, root.Execute(), "unknown flag: --json\nRun 'bz plain --help' for usage.")
}

func TestRemovedGlobalFlags(t *testing.T) {
	flags := []removedGlobalFlag{
		{name: "prefer-offline", hint: "use --offline, or set BZ_OFFLINE=0 to force online"},
		{name: "quiet", shorthand: "q", hint: "the spinner is off when stderr is not a terminal"},
	}
	build := func() (*cobra.Command, *bool) {
		ran := false
		root := &cobra.Command{
			Use: "bz", SilenceErrors: true, SilenceUsage: true,
			PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
				return checkRemovedGlobalFlags(cmd, flags)
			},
		}
		root.SetFlagErrorFunc(flagError)
		registerRemovedGlobalFlags(root, flags)
		list := &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { ran = true; return nil }}
		root.AddCommand(&cobra.Command{Use: "mod"})
		root.Commands()[0].AddCommand(list)
		return root, &ran
	}

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"before the subcommand", []string{"--prefer-offline", "mod", "list"}, "unknown flag: --prefer-offline\nhelp: use --offline, or set BZ_OFFLINE=0 to force online\nRun 'bz mod list --help' for usage."},
		{"after the subcommand", []string{"mod", "list", "--prefer-offline"}, "unknown flag: --prefer-offline\nhelp: use --offline, or set BZ_OFFLINE=0 to force online\nRun 'bz mod list --help' for usage."},
		{"shorthand before the subcommand", []string{"-q", "mod", "list"}, "unknown flag: --quiet (-q)\nhelp: the spinner is off when stderr is not a terminal\nRun 'bz mod list --help' for usage."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, ran := build()
			root.SetArgs(tt.args)
			require.EqualError(t, root.Execute(), tt.want)
			assert.False(t, *ran, "the command must not run")
		})
	}

	t.Run("hidden from help", func(t *testing.T) {
		root, _ := build()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs([]string{"--help"})
		require.NoError(t, root.Execute())
		assert.NotContains(t, out.String(), "prefer-offline")
		assert.NotContains(t, out.String(), "quiet")
	})

	t.Run("a command without the flag runs", func(t *testing.T) {
		root, ran := build()
		root.SetArgs([]string{"mod", "list"})
		require.NoError(t, root.Execute())
		assert.True(t, *ran)
	})
}

// The real root wires checkRemovedGlobalFlags into its PersistentPreRunE; this
// uses the real tree, treating the existing --offline flag as removed.
func TestRealRootRejectsRemovedGlobalFlagsBeforeAndAfterTheSubcommand(t *testing.T) {
	old := removedGlobalFlags
	t.Cleanup(func() { removedGlobalFlags = old })
	removedGlobalFlags = []removedGlobalFlag{{name: "offline", hint: "x"}}

	for _, args := range [][]string{{"--offline", "mod", "list"}, {"mod", "list", "--offline"}} {
		stdout, stderr, code := runCLI(t, args...)

		assert.Equal(t, 1, code, args)
		assert.Empty(t, stdout, args)
		assert.Equal(t, "Error: unknown flag: --offline\nhelp: x\nRun 'bz mod list --help' for usage.\n", stderr, args)
	}
}

func TestQuietWasRemoved(t *testing.T) {
	const want = "Error: unknown flag: --quiet (-q)\n" +
		"help: --quiet was removed; the spinner shows only on a terminal, and TERM=dumb turns it off there\n" +
		"Run 'bz mod list --help' for usage.\n"
	for _, args := range [][]string{
		{"--quiet", "mod", "list"},
		{"-q", "mod", "list"},
		{"mod", "list", "--quiet"},
		{"mod", "list", "-q"},
	} {
		stdout, stderr, code := runCLI(t, args...)

		assert.Equal(t, 1, code, args)
		assert.Empty(t, stdout, args)
		assert.Equal(t, want, stderr, args)
	}
}

// The real tree: -v and --verbose on mod search became --details.
func TestFlagError_SearchVerboseIsNowDetails(t *testing.T) {
	for _, spelled := range []string{"--verbose", "-v"} {
		resetFlags()
		rootCmd.SetOut(&bytes.Buffer{})
		rootCmd.SetErr(&bytes.Buffer{})
		rootCmd.SetArgs([]string{"mod", "search", "rules", spelled})

		err := rootCmd.Execute()

		want := "unknown flag: --verbose"
		if spelled == "-v" {
			want = "unknown shorthand flag: 'v' in -v"
		}
		require.EqualError(t, err, want+"\nhelp: use --details\nRun 'bz mod search --help' for usage.", spelled)
	}
}

// --cache-dir is gone from every cache command; the error says where the
// directory comes from now.
func TestCacheDirFlagIsRemoved(t *testing.T) {
	const want = "unknown flag: --cache-dir\nhelp: --cache-dir was removed; set BZ_CACHE_DIR or [cache] dir in your user config (bz cache stats shows the directory in use)"
	for _, sub := range []string{"clear", "download", "stats", "verify"} {
		t.Run(sub, func(t *testing.T) {
			_, stderr, code := runCLI(t, "cache", sub, "--cache-dir", "/tmp/x")
			assert.Equal(t, 1, code)
			assert.Contains(t, stderr, want)
		})
	}
}

// --yes (-y) replaces --force (-f) on cache clear.
func TestCacheClearForceIsRemoved(t *testing.T) {
	for spelled, want := range map[string]string{
		"--force": "unknown flag: --force",
		"-f":      "unknown shorthand flag: 'f' in -f",
	} {
		_, stderr, code := runCLI(t, "cache", "clear", spelled)
		assert.Equal(t, 1, code, spelled)
		assert.Equal(t, "Error: "+want+"\nhelp: use --yes (-y)\nRun 'bz cache clear --help' for usage.\n", stderr, spelled)
	}
}

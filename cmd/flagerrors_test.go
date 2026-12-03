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

func TestFlagError_UnknownFlag(t *testing.T) {
	const usage = "\nRun 'bz mod list --help' for usage."
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"long", []string{"mod", "list", "--zzz"}, "unknown flag: --zzz" + usage},
		{"shorthand", []string{"mod", "list", "-z"}, "unknown shorthand flag: 'z' in -z" + usage},
		{"first unknown letter in a group", []string{"mod", "list", "-zq"}, "unknown shorthand flag: 'z' in -zq" + usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, run := flagTestRoot(t)
			require.EqualError(t, run(tt.args...), tt.want)
		})
	}
}

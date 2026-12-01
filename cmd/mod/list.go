package mod

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/module"
)

var (
	listJSON bool
	listAll  bool
)

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List dependencies in MODULE.bazel",
	Long: `List all bazel_dep entries in your MODULE.bazel file.

Use --all to also show extensions, overrides, and toolchains.

Examples:
  bz mod list
  bz mod list --all
  bz mod list --json`,
	Args: noPositionalArgs,
	RunE: runList,
}

// noPositionalArgs rejects arguments for commands that take only flags, so a
// typo such as "bz mod list protobuf" is not silently ignored.
func noPositionalArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return fmt.Errorf("unexpected argument %q: %q takes no arguments\nhelp: run '%s --help' for usage", args[0], cmd.CommandPath(), cmd.CommandPath())
}

func configureListCmd() {
	listCmd.Flags().BoolVar(&listJSON, "json", false, "Output as JSON")
	listCmd.Flags().BoolVarP(&listAll, "all", "a", false, "Show all contents (extensions, overrides, etc.)")
	Cmd.AddCommand(listCmd)
}

func runList(cmd *cobra.Command, args []string) error {
	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	if listJSON {
		return f.WriteJSON(out)
	}

	if listAll {
		return writeFullTable(out, f)
	}

	return writeDepsTable(out, f)
}

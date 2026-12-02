package cmd

import (
	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cmdutil"
	itu "github.com/albertocavalcante/bz/internal/tui"
)

var runTUI = itu.Run

var tuiCmd = &cobra.Command{
	Use:   "tui",
	Args:  cmdutil.NoArgs,
	Short: "Launch interactive terminal UI",
	Long: `Launches the interactive terminal UI for browsing local dependencies
and registry search results.

If MODULE.bazel is missing, use the in-app prompt (press n) to create it.
For scripts, use bz mod list --format=json.`,
	RunE:          runTUICommand,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func runTUICommand(_ *cobra.Command, _ []string) error {
	return runTUI()
}

func configureTUICmd() {
	rootCmd.AddCommand(tuiCmd)
}

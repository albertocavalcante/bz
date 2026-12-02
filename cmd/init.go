package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/module"
)

var (
	initName    string
	initVersion string
	initForce   bool
)

var initCmd = &cobra.Command{
	Use:   "init",
	Args:  cmdutil.NoArgs,
	Short: "Initialize a new Bazel module project",
	Long: `Initialize a new Bazel module by creating a MODULE.bazel file.

If no --name is provided, the current directory name is used (sanitized).

Examples:
  bz init                          # use directory name as module name
  bz init --name=my_module         # set module name
  bz init --name=foo --version=1.0.0
  bz init --force                  # overwrite existing MODULE.bazel`,
	RunE:          runInit,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configureInitCmd() {
	initCmd.Flags().StringVar(&initName, "name", "", "Module name (defaults to directory name)")
	initCmd.Flags().StringVar(&initVersion, "version", "0.0.0", "Initial module version")
	initCmd.Flags().BoolVar(&initForce, "force", false, "Overwrite existing MODULE.bazel")
	rootCmd.AddCommand(initCmd)
}

func runInit(cmd *cobra.Command, args []string) error {
	if err := cli.CheckCommandAllowed("init"); err != nil {
		return err
	}

	wd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("failed to get working directory: %w", err)
	}

	_, name, err := module.InitInDir(wd, initName, initVersion, initForce)
	if err != nil {
		return withInitHelp(err)
	}

	version := initVersion
	if version == "" {
		version = module.DefaultModuleVersion
	}

	fmt.Fprintf(cmd.OutOrStdout(), "Created MODULE.bazel for module %q (version %s)\n", name, version)
	return nil
}

// withInitHelp appends a help line naming the flag that fixes the refusal.
func withInitHelp(err error) error {
	switch {
	case errors.Is(err, module.ErrModuleFileExists):
		return fmt.Errorf("%w\nhelp: pass --force to overwrite it, or edit the existing file", err)
	case errors.Is(err, module.ErrModuleFileNotRegular):
		return fmt.Errorf("%w\nhelp: remove or move it, then run bz init again", err)
	case errors.Is(err, module.ErrNameFromDir):
		return fmt.Errorf("%w\nhelp: pass --name to choose a valid module name", err)
	case errors.Is(err, coord.ErrInvalidModuleName):
		return fmt.Errorf("%w\nhelp: pass a --name such as my_module", err)
	case errors.Is(err, coord.ErrInvalidVersion):
		return fmt.Errorf("%w\nhelp: pass a --version such as 1.0.0 or 1.0.0-rc1, or omit it to use %s", err, module.DefaultModuleVersion)
	}
	return err
}

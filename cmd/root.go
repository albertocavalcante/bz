package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/cmd/cache"
	"github.com/albertocavalcante/bz/cmd/mod"
	"github.com/albertocavalcante/bz/cmd/registry"
	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	registrylib "github.com/albertocavalcante/bz/internal/registry"
)

var showVersion bool
var configureRootOnce sync.Once

var rootCmd = &cobra.Command{
	Use:   "bz",
	Short: "CLI for Bzlmod - Bazel's module system",
	Long: `bz is a CLI tool for managing Bazel modules (Bzlmod).

It helps you manage MODULE.bazel dependencies, query the Bazel Central Registry,
and streamline your Bazel module workflow.

Air-gapped use:
  --offline          use no network: bz's cache and local registries only
  --offline=false    allow the network when BZ_OFFLINE or a config file sets offline mode
  --registry URL     use another registry

Environment:
  BZ_OFFLINE=1|0     same as --offline / --offline=false
  BZ_REGISTRY=<url>  same as --registry`,
	// Enable typo suggestions with minimum edit distance of 2
	SuggestionsMinimumDistance: 2,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if err := checkRemovedRootShorthand(cmd); err != nil {
			return err
		}
		if err := checkRemovedGlobalFlags(cmd, removedGlobalFlags); err != nil {
			return err
		}
		if err := checkRegistryFlag(cmd); err != nil {
			return err
		}
		// Configure lipgloss color profile based on --color and NO_COLOR
		cli.ConfigureLipgloss()
		return applyConfig(cmd)
	},
	Run: func(cmd *cobra.Command, args []string) {
		if showVersion {
			versionCmd.Run(cmd, args)
			return
		}
		_ = cmd.Help()
	},
}

// Execute runs the root command and exits non-zero on failure.
func Execute() {
	if code := run(os.Args[1:], os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

// run executes the CLI with the given arguments and returns the exit status.
// Errors are written to stderr exactly once; stdout is left untouched so
// machine-readable output stays parseable.
func run(args []string, stdout, stderr io.Writer) int {
	Configure()
	rootCmd.SetArgs(args)
	rootCmd.SetOut(stdout)
	rootCmd.SetErr(stderr)

	err := rootCmd.Execute()
	if err == nil {
		return 0
	}
	if !cmdutil.IsAlreadyReported(err) {
		printError(stderr, err)
	}
	return 1
}

// printError writes err to w as an "Error: ..." line, followed by any
// suggestions carried by the error type. A NetworkError says what happened
// once, then names the registry and lists what to do; its text is not
// repeated.
func printError(w io.Writer, err error) {
	var netErr *registrylib.NetworkError
	if errors.As(err, &netErr) {
		// The wrapper's own text (such as "search failed: ") precedes the
		// NetworkError's; text after it is kept as part of the line.
		prefix, after, found := strings.Cut(err.Error(), netErr.Error())
		if found {
			fmt.Fprintf(w, "Error: %s%s%s\n%s", prefix, netErr.Operation, after, netErr.Help())
			return
		}
	}
	fmt.Fprintf(w, "Error: %s\n", formatError(err))
}

// formatError renders err for one "Error:" line. Several configuration
// problems (bzconfig.Problems), alone or wrapped with %w, become a count and
// an indented list so no item reads as an unrelated message.
func formatError(err error) string {
	msg := strings.TrimRight(err.Error(), "\n")
	var problems bzconfig.Problems
	if !errors.As(err, &problems) || len(problems) < 2 {
		return msg
	}
	prefix, ok := strings.CutSuffix(err.Error(), problems.Error())
	if !ok {
		return msg // a wrapper that adds text after the list
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s%d problems:", prefix, len(problems))
	for _, p := range problems {
		text := strings.TrimRight(p.Error(), "\n")
		b.WriteString("\n  - " + strings.ReplaceAll(text, "\n", "\n    "))
	}
	return b.String()
}

// applyConfig loads the effective configuration once for this invocation,
// prints its warnings and enforces [commands] disabled for cmd. A
// configuration that fails to load stops the command (fail closed), so a
// bad value cannot silently drop settings such as [commands] disabled.
// Help, version and completion keep working with a broken config file so
// users can still diagnose it; for them the error is a warning.
// checkRegistryFlag refuses an explicitly empty --registry, which the flag
// layer would otherwise skip as unset.
func checkRegistryFlag(cmd *cobra.Command) error {
	if f := cmd.Flags().Lookup("registry"); f == nil || !f.Changed {
		return nil
	}
	return bzconfig.ValidateRegistry("flag --registry", cli.Global.Registry)
}

func applyConfig(cmd *cobra.Command) error {
	errOut := cmd.ErrOrStderr()
	path := commandPathWithoutRoot(cmd)
	protected := bzconfig.IsProtectedCommand(path)

	eff, warnings, err := cli.LoadEffective()
	printWarnings(errOut, warnings)
	if ignored := cli.IgnoredSystemConfig(); ignored != "" && cmd != doctorCmd {
		// doctor reports it in its "config" check instead.
		printWarnings(errOut, []string{ignoredSystemConfigWarning(ignored)})
	}
	if err != nil {
		switch {
		case cmd == doctorCmd:
			return nil // doctor reports it as its "config" check
		case protected || cmd.HasSubCommands():
			// Help and bare group commands only print help, so they stay usable.
			printWarnings(errOut, []string{err.Error()})
			return nil
		}
		return err
	}

	warnings, err = cli.CheckCommandEnabled(eff, path, commandPaths(cmd.Root()))
	printWarnings(errOut, warnings)
	if err != nil && protected {
		printWarnings(errOut, []string{err.Error()})
		return nil
	}
	return err
}

// ignoredSystemConfigWarning says that a Windows system config file is
// no longer read, so settings such as offline mode are not lost silently.
func ignoredSystemConfigWarning(ignored string) string {
	msg := fmt.Sprintf("system config %s is no longer read on Windows; move its settings to your user config", bzconfig.DisplayPath(ignored))
	if user := cli.UserConfigPath(); user != "" {
		msg += " " + bzconfig.DisplayPath(user)
	}
	return msg
}

func printWarnings(w io.Writer, warnings []string) {
	for _, msg := range warnings {
		fmt.Fprintf(w, "Warning: %s\n", msg)
	}
}

// commandPathWithoutRoot returns cmd's path below the root, e.g.
// "registry ping" for "bz registry ping", and "" for the root itself.
func commandPathWithoutRoot(cmd *cobra.Command) string {
	if !cmd.HasParent() {
		return ""
	}
	return strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
}

// commandPaths lists every command path below root.
func commandPaths(root *cobra.Command) []string {
	var paths []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, child := range c.Commands() {
			paths = append(paths, commandPathWithoutRoot(child))
			walk(child)
		}
	}
	walk(root)
	return paths
}

// Configure wires all root and subcommands once.
func Configure() {
	configureRootOnce.Do(func() {
		cache.Configure()
		mod.Configure()
		registry.Configure()

		configureRootCmd()
		configureAuditCmd()
		configureCompletionCmd()
		configureCompletionOptions()
		configureDoctorCmd()
		configureInitCmd()
		configureSBOMCmd()
		configureTUICmd()
		configureVersionCmd()
	})
}

func configureRootCmd() {
	rootCmd.CompletionOptions.HiddenDefaultCmd = true

	// Errors are printed once by run(); cobra must neither print them itself
	// nor append usage text to runtime failures.
	rootCmd.SilenceErrors = true
	rootCmd.SilenceUsage = true
	rootCmd.SetFlagErrorFunc(flagError)
	registerRemovedGlobalFlags(rootCmd, removedGlobalFlags)

	// Global flags
	color := cmdutil.NewEnum(&cli.Global.Color, "auto", "auto", "always", "never")
	rootCmd.PersistentFlags().Var(color, "color", "When to color output; auto colors a terminal unless NO_COLOR is set")
	_ = rootCmd.RegisterFlagCompletionFunc("color", color.Complete)

	// Network/offline flags for air-gapped environments
	rootCmd.PersistentFlags().Var(cmdutil.NewOptionalBool(&cli.Global.Offline), "offline", "Use no network: read only bz's cache and local registries; --offline=false forces online, overriding BZ_OFFLINE and config files")
	rootCmd.PersistentFlags().StringVar(&cli.Global.Registry, "registry", "", "Registry to read modules from: an https:// or http:// URL, a file:// URL or an absolute path; beats BZ_REGISTRY and [network] registry in config files (default https://bcr.bazel.build). Maps to Bazel's --registry, which can repeat; bz takes one")

	// Version flag as shorthand alias for 'bz version'
	rootCmd.Flags().BoolVar(&showVersion, "version", false, "Print version information")

	rootCmd.AddCommand(cache.Cmd)
	rootCmd.AddCommand(mod.Cmd)
	rootCmd.AddCommand(registry.Cmd)
	addRemovedRootShorthand(rootCmd)
}

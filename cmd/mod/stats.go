package mod

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/resolve"
)

var (
	statsFormat       string
	statsDevDeps      string
	statsBazelVersion string
)

var statsCmd = &cobra.Command{
	Use:   "stats",
	Args:  cmdutil.NoArgs,
	Short: "Show dependency statistics",
	Long: `Display statistics about module dependencies.

The figures describe the graph bz mod graph shows: your MODULE.bazel resolved
the way Bazel does, with minimal version selection and your overrides, so each
module counts at the version Bazel selects. Your module's dev_dependency
modules take part, as in Bazel; --dev-dependencies=exclude leaves them out,
like Bazel's --ignore_dev_dependency. The modules Bazel's built-in
bazel_tools requires take part only when bz knows the Bazel release
(--bazel-version, USE_BAZEL_VERSION, .bazeliskrc or .bazelversion). Both flags work as in
bz mod graph, so the figures describe the graph it shows with the same flags.

  Direct dependencies      bazel_dep calls; one module under two repo names
                           counts twice
  Transitive dependencies  modules in the graph that your module does not
                           depend on directly
  Total modules            modules in the graph, as name and version pairs
  Max depth                the longest shortest path from your module
  Dev dependencies         bazel_dep calls with dev_dependency = True

The direct and dev figures count declarations, whatever --dev-dependencies
says. A git_override or archive_override module is not fetched: it counts as
a module, but its dependencies are unknown, so it is listed as overridden and
named in a note on stderr. A module the registry cannot serve fails the
command, as it fails Bazel.

Examples:
  bz mod stats
  bz mod stats --format=json
  bz mod stats --dev-dependencies=exclude
  bz mod stats --bazel-version=8.4.0
  bz mod stats --registry=/path/to/registry`,
	RunE: runStats,
}

func configureStatsCmd() {
	cmdutil.AddFormatFlag(statsCmd, &statsFormat)
	addResolutionFlags(statsCmd, &statsDevDeps, &statsBazelVersion)
	Cmd.AddCommand(statsCmd)
}

// Stats holds dependency statistics.
type Stats struct {
	DirectDeps     int `json:"direct_dependencies"`
	TransitiveDeps int `json:"transitive_dependencies"`
	TotalModules   int `json:"total_modules"`
	MaxDepth       int `json:"max_depth"`
	DevDeps        int `json:"dev_dependencies"`
	// Overridden lists, as "name (kind)", the git_override and
	// archive_override modules, which bz does not fetch: they count as
	// modules, but their dependencies are unknown.
	Overridden []string `json:"overridden"`
}

func runStats(cmd *cobra.Command, args []string) error {
	// Check if command is disabled
	if err := cli.CheckCommandAllowed("stats"); err != nil {
		return err
	}

	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}
	registryURL, err := resolvedRegistryURL()
	if err != nil {
		return err
	}

	var result *resolve.Result
	err = cli.WithSpinner("Calculating statistics...", func() error {
		var err error
		result, err = resolve.Run(cmdutil.CommandContext(cmd), f, resolve.Options{
			Command:          "mod stats",
			RegistryURL:      registryURL,
			ExplicitRegistry: registryFlag != "" || cli.GetRegistry() != "",
			RedirectHelp:     redirectHelp,
			IncludeDev:       statsDevDeps == cmdutil.DevDependenciesInclude,
			BazelVersion:     statsBazelVersion,
			BazelVersionFlag: "--bazel-version",
		})
		return err
	})
	if err != nil {
		return err
	}
	fmt.Fprint(cmd.ErrOrStderr(), result.BazelNote+unfetchedNote(result.UnfetchedOverrides, "counted"))
	stats := calculateStats(f, result)

	out := cmd.OutOrStdout()

	if statsFormat == cmdutil.FormatJSON {
		return printStatsJSON(out, stats)
	}

	return printStatsTable(out, stats)
}

// calculateStats counts the resolved graph. A module's depth is its shortest
// path from the root, so depth 1 is a direct dependency.
func calculateStats(f *module.File, result *resolve.Result) *Stats {
	stats := &Stats{DirectDeps: len(f.Deps), TotalModules: len(result.Modules), Overridden: []string{}}
	for _, dep := range f.Deps {
		if dep.DevDependency {
			stats.DevDeps++
		}
	}
	for i := range result.Modules {
		depth := result.Modules[i].Depth
		stats.MaxDepth = max(stats.MaxDepth, depth)
		if depth > 1 {
			stats.TransitiveDeps++
		}
	}
	for _, name := range result.UnfetchedOverrides {
		ov, _ := f.VersionOverride(name)
		stats.Overridden = append(stats.Overridden, fmt.Sprintf("%s (%s)", name, ov.Kind()))
	}
	return stats
}

func printStatsTable(w io.Writer, stats *Stats) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)

	fmt.Fprintln(tw)
	fmt.Fprintln(tw, "Dependency Statistics:")
	fmt.Fprintf(tw, "  Direct dependencies:\t%d\n", stats.DirectDeps)
	fmt.Fprintf(tw, "  Transitive dependencies:\t%d\n", stats.TransitiveDeps)
	fmt.Fprintf(tw, "  Total modules:\t%d\n", stats.TotalModules)
	fmt.Fprintf(tw, "  Max depth:\t%d\n", stats.MaxDepth)
	fmt.Fprintf(tw, "  Dev dependencies:\t%d\n", stats.DevDeps)
	if len(stats.Overridden) > 0 {
		fmt.Fprintf(tw, "  Overridden, dependencies unknown:\t%s\n", strings.Join(stats.Overridden, ", "))
	}

	return tw.Flush()
}

func printStatsJSON(w io.Writer, stats *Stats) error {
	return cmdutil.WriteJSON(w, stats)
}

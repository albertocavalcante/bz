package mod

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/depgraph"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

var (
	statsJSON bool
)

var statsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Show dependency statistics",
	Long: `Display statistics about module dependencies.

Shows counts of direct and transitive dependencies, total modules,
maximum dependency depth, and dev dependencies.

Direct dependencies counts bazel_dep calls; total modules counts distinct
name and version pairs, so one module under two repo names is two direct
dependencies and one module.

A root dependency whose override takes the module from somewhere other than the
registry (git, archive, local_path, or an override that names a registry), or
that has no known version, is listed as overridden and left out of every figure
except the direct count. A single_version_override that sets "version" is
analyzed at that version.

Examples:
  bz mod stats
  bz mod stats --json
  bz mod stats --registry=/path/to/registry`,
	RunE: runStats,
}

func configureStatsCmd() {
	statsCmd.Flags().BoolVar(&statsJSON, "json", false, "Output as JSON")
	Cmd.AddCommand(statsCmd)
}

// Stats holds dependency statistics.
type Stats struct {
	DirectDeps     int `json:"direct_dependencies"`
	TransitiveDeps int `json:"transitive_dependencies"`
	TotalModules   int `json:"total_modules"`
	MaxDepth       int `json:"max_depth"`
	DevDeps        int `json:"dev_dependencies"`
	// Overridden lists root dependencies, as "name (kind)", whose module does
	// not come from the registry bz queries. They are counted in
	// DirectDeps but excluded from the other figures.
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

	ctx := cmdutil.CommandContext(cmd)

	// Create network-aware registry
	reg, err := createNetworkAwareRegistry()
	if err != nil {
		return err
	}

	var stats *Stats
	err = cli.WithSpinner("Calculating statistics...", func() error {
		stats = calculateStats(ctx, reg, f)
		return nil
	})
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	if statsJSON {
		return printStatsJSON(out, stats)
	}

	return printStatsTable(out, stats)
}

func calculateStats(ctx context.Context, reg registry.Registry, f *module.File) *Stats {
	stats := &Stats{Overridden: []string{}}

	// Count direct dependencies
	stats.DirectDeps = len(f.Deps)

	// Count dev dependencies
	for _, dep := range f.Deps {
		if dep.DevDependency {
			stats.DevDeps++
		}
	}

	// If no dependencies, return early
	if stats.DirectDeps == 0 {
		return stats
	}

	// Track all modules we've seen (to avoid counting duplicates)
	allModules := make(map[depgraph.ModuleRef]bool)

	// Add direct deps to all modules set
	var roots []depgraph.ModuleRef
	seenOverridden := make(map[string]bool)
	for _, dep := range f.Deps {
		name, version := dep.Name.String(), dep.VersionArg.Value
		if ov, ok := f.VersionOverride(name); ok {
			resolved, lookup := ov.LookupVersion(version)
			if !lookup {
				label := fmt.Sprintf("%s (%s)", name, ov.Kind())
				if !seenOverridden[label] {
					seenOverridden[label] = true
					stats.Overridden = append(stats.Overridden, label)
				}
				continue
			}
			version = resolved
		}
		key := depgraph.ModuleRef{Name: name, Version: version}
		allModules[key] = true
		roots = append(roots, key)
	}

	distinctDirect := len(allModules)

	// Calculate max depth and find all transitive deps
	maxDepth := 0
	visited := make(map[depgraph.ModuleRef]bool)

	for _, key := range roots {
		depth := resolveTransitiveDeps(ctx, reg, key, allModules, visited, 1)
		if depth > maxDepth {
			maxDepth = depth
		}
	}

	stats.MaxDepth = maxDepth
	stats.TotalModules = len(allModules)

	// Several bazel_dep calls can name the same module and version under
	// different repo names, so subtract distinct modules, not declarations.
	stats.TransitiveDeps = stats.TotalModules - distinctDirect

	return stats
}

// resolveTransitiveDeps recursively resolves dependencies and returns the max depth.
func resolveTransitiveDeps(
	ctx context.Context,
	reg registry.Registry,
	key depgraph.ModuleRef,
	allModules map[depgraph.ModuleRef]bool,
	visited map[depgraph.ModuleRef]bool,
	currentDepth int,
) int {
	// Avoid infinite loops for circular dependencies
	if visited[key] {
		return currentDepth
	}
	visited[key] = true

	deps, err := depgraph.FetchDeps(ctx, reg, key)
	if err != nil {
		return currentDepth
	}

	// No dependencies means we're at a leaf
	if len(deps) == 0 {
		return currentDepth
	}

	maxDepth := currentDepth

	for _, depKey := range deps {
		// Track this module
		allModules[depKey] = true

		// Recursively resolve
		depth := resolveTransitiveDeps(ctx, reg, depKey, allModules, visited, currentDepth+1)
		if depth > maxDepth {
			maxDepth = depth
		}
	}

	return maxDepth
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
		fmt.Fprintf(tw, "  Not analyzed (overridden):\t%s\n", strings.Join(stats.Overridden, ", "))
	}

	return tw.Flush()
}

func printStatsJSON(w io.Writer, stats *Stats) error {
	return cmdutil.WriteJSON(w, stats)
}

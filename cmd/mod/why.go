package mod

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/depgraph"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

var (
	whyJSON bool
	whyAll  bool
)

var whyCmd = &cobra.Command{
	Use:   "why <module>",
	Short: "Explain why a module is a dependency",
	Long: `Show the dependency path(s) that bring a module into your project.

This command traces through your dependency graph to show why a particular
module is included, whether as a direct or transitive dependency.

Examples:
  bz mod why protobuf
  bz mod why protobuf --all
  bz mod why protobuf --json`,
	RunE: runWhy,
}

func configureWhyCmd() {
	whyCmd.Flags().BoolVar(&whyJSON, "json", false, "Output as JSON")
	whyCmd.Flags().BoolVar(&whyAll, "all", false, "Show all paths (default: shortest paths only)")
	Cmd.AddCommand(whyCmd)
}

// WhyResult represents the result of finding dependency paths.
type WhyResult struct {
	Module string     `json:"module"`
	Found  bool       `json:"found"`
	Paths  [][]string `json:"paths"`
	// Incomplete is set when some modules could not be fetched, so a missing
	// path does not prove the module is absent.
	Incomplete  bool     `json:"incomplete,omitempty"`
	Unreachable []string `json:"unreachable,omitempty"`
	// Overridden lists root dependencies, as "name (kind)", that an override
	// takes from somewhere other than the registry. Their dependencies are
	// not expanded, so they never appear as unreachable.
	Overridden []string `json:"overridden,omitempty"`
}

// whySearch records how complete a dependency search was.
type whySearch struct {
	attempted   int
	unreachable []string
	overridden  []string
	seen        []string
}

// depNode represents a node in the dependency graph for path finding.
type depNode struct {
	name    string
	version string
}

func (n depNode) String() string {
	if n.version != "" {
		return n.name + "@" + n.version
	}
	return n.name
}

func runWhy(cmd *cobra.Command, args []string) error {
	// Check if command is disabled
	if err := cli.CheckCommandAllowed("why"); err != nil {
		return err
	}

	if len(args) == 0 {
		return fmt.Errorf("module name required")
	}

	targetModule := args[0]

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

	// Get root module name
	rootName := f.Name()
	if rootName == "" {
		rootName = "root"
	}

	// Build dependency graph and find paths to target
	paths, search := findDependencyPaths(ctx, reg, f, rootName, targetModule)

	result := WhyResult{
		Module:     targetModule,
		Found:      len(paths) > 0,
		Paths:      paths,
		Overridden: search.overridden,
	}
	if !result.Found && len(search.unreachable) > 0 {
		result.Incomplete = true
		result.Unreachable = search.unreachable
	}

	out := cmd.OutOrStdout()

	if whyJSON {
		if err := printWhyJSON(out, result); err != nil {
			return err
		}
		if !result.Found {
			err := notFoundError(targetModule, rootName, search)
			fmt.Fprintln(cmd.ErrOrStderr(), "Error: "+err.Error())
			return cmdutil.AlreadyReported(err)
		}
		return nil
	}

	if !result.Found {
		return notFoundError(targetModule, rootName, search)
	}
	return printWhyText(out, result)
}

// notFoundError reports a module the search did not reach. Only a complete
// search may claim the module is not a dependency.
func notFoundError(target, rootName string, search whySearch) error {
	var sb strings.Builder
	if len(search.unreachable) > 0 {
		shown := search.unreachable
		if len(shown) > 5 {
			shown = append(slices.Clone(shown[:5]), fmt.Sprintf("and %d more", len(search.unreachable)-5))
		}
		fmt.Fprintf(&sb, "could not determine whether %q is a dependency: %d of %d modules unreachable (%s)\n"+
			"note: the search is incomplete, so %s may be required through a module that could not be fetched\n"+
			"help: check --registry and your network connection, then retry",
			target, len(search.unreachable), search.attempted, strings.Join(shown, ", "), target)
		return errors.New(sb.String())
	}

	if len(search.overridden) > 0 {
		fmt.Fprintf(&sb, "could not determine whether %q is a dependency: %d overridden %s not expanded (%s)\n"+
			"note: an overridden module's dependencies come from its override, which bz does not read, so %s may be required through it\n"+
			"help: run 'bazel mod explain %s' for the resolved graph",
			target, len(search.overridden), pluralVerb(len(search.overridden), "dependency was", "dependencies were"),
			strings.Join(search.overridden, ", "), target, target)
		return errors.New(sb.String())
	}

	fmt.Fprintf(&sb, "%q is not a dependency of %s", target, rootName)
	if s := registry.FindSuggestions(target, search.seen, 3); len(s) > 0 {
		fmt.Fprintf(&sb, "\nhelp: did you mean %s?", strings.Join(s, ", "))
	}
	sb.WriteString("\nhelp: run 'bz mod list' to see the declared dependencies")
	return errors.New(sb.String())
}

// findDependencyPaths finds all paths from root to target module using BFS.
func findDependencyPaths(ctx context.Context, reg registry.Registry, f *module.File, rootName, targetModule string) ([][]string, whySearch) {
	var allPaths [][]string
	var search whySearch
	seenNames := make(map[string]bool)
	noteSeen := func(name string) {
		if !seenNames[name] {
			seenNames[name] = true
			search.seen = append(search.seen, name)
		}
	}

	// Check if target is a direct dependency
	for _, dep := range f.Deps {
		if dep.Name.String() == targetModule {
			version := dep.Version.String()
			if ov, ok := f.VersionOverride(targetModule); ok {
				version = ov.ResolvedVersion(version)
			}
			path := []string{rootName, depNode{name: dep.Name.String(), version: version}.String()}
			allPaths = append(allPaths, path)
		}
	}

	// If direct dependency found and not showing all paths, return early
	if len(allPaths) > 0 && !whyAll {
		return allPaths, search
	}

	// BFS to find paths through transitive dependencies
	// Each queue item is a path from root to current node
	type queueItem struct {
		path    []string
		current depNode
	}

	// Start with direct dependencies
	var queue []queueItem
	visited := make(map[string]bool)

	for _, dep := range f.Deps {
		node := depNode{name: dep.Name.String(), version: dep.Version.String()}
		noteSeen(node.name)
		if ov, ok := f.VersionOverride(node.name); ok {
			node.version = ov.ResolvedVersion(node.version)
			if !ov.FromDefaultRegistry() || node.version == "" {
				search.overridden = append(search.overridden, fmt.Sprintf("%s (%s)", node.name, ov.Kind()))
				continue
			}
		}
		path := []string{rootName, node.String()}
		queue = append(queue, queueItem{path: path, current: node})
	}

	// BFS
	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]

		nodeKey := item.current.name + "@" + item.current.version

		// Skip if already visited (to avoid cycles)
		if visited[nodeKey] {
			continue
		}
		visited[nodeKey] = true

		depRefs, err := depgraph.FetchDeps(ctx, reg, depgraph.ModuleRef{
			Name:    item.current.name,
			Version: item.current.version,
		})
		search.attempted++
		if err != nil {
			search.unreachable = append(search.unreachable, nodeKey)
			continue
		}

		// Check each dependency
		for _, ref := range depRefs {
			depName := ref.Name
			depVersion := ref.Version
			noteSeen(depName)
			depNode := depNode{name: depName, version: depVersion}

			newPath := make([]string, len(item.path)+1)
			copy(newPath, item.path)
			newPath[len(item.path)] = depNode.String()

			// Check if this is our target
			if depName == targetModule {
				allPaths = append(allPaths, newPath)

				// If not showing all paths and we found one, we can stop
				// But we should continue BFS at current level to find shortest paths
				if !whyAll && len(allPaths) > 0 {
					// For shortest paths only, find all paths of same length
					continue
				}
			}

			// Add to queue for further exploration
			queue = append(queue, queueItem{path: newPath, current: depNode})
		}
	}

	// If showing only shortest paths, filter to minimum length
	if !whyAll && len(allPaths) > 1 {
		minLen := len(allPaths[0])
		for _, p := range allPaths {
			if len(p) < minLen {
				minLen = len(p)
			}
		}

		var shortestPaths [][]string
		for _, p := range allPaths {
			if len(p) == minLen {
				shortestPaths = append(shortestPaths, p)
			}
		}
		return shortestPaths, search
	}

	return allPaths, search
}

func printWhyJSON(w io.Writer, result WhyResult) error {
	return cmdutil.WriteJSON(w, result)
}

func printWhyText(w io.Writer, result WhyResult) error {
	// Check if it's a direct dependency (path length of 2: root -> target)
	isDirect := false
	for _, path := range result.Paths {
		if len(path) == 2 {
			isDirect = true
			break
		}
	}

	if isDirect {
		fmt.Fprintf(w, "%s is a direct dependency\n", result.Module)
		fmt.Fprintln(w)
	}

	fmt.Fprintf(w, "%s is required by:\n", result.Module)
	for _, path := range result.Paths {
		fmt.Fprintf(w, "  %s\n", formatPath(path))
	}
	if len(result.Overridden) > 0 {
		fmt.Fprintf(w, "\nnote: overridden, so their dependencies were not searched: %s\n", strings.Join(result.Overridden, ", "))
	}

	return nil
}

// formatPath formats a path as "a -> b -> c"
func formatPath(path []string) string {
	if len(path) == 0 {
		return ""
	}

	var result strings.Builder
	result.WriteString(path[0])
	for i := 1; i < len(path); i++ {
		result.WriteString(" -> " + path[i])
	}
	return result.String()
}

func pluralVerb(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

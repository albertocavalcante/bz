package mod

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	ast "github.com/albertocavalcante/go-bzlmod-ast"
	"github.com/albertocavalcante/go-bzlmod/graph"
	bazelversion "github.com/albertocavalcante/go-bzlmod/selection/version"
	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/resolve"
)

var (
	whyJSON         bool
	whyAll          bool
	whyIgnoreDev    bool
	whyBazelVersion string
)

// whyPathLimit bounds the paths listed: a graph can have exponentially many.
const whyPathLimit = 100

var whyCmd = &cobra.Command{
	Use:   "why <module>",
	Short: "Explain why a module is a dependency",
	Long: `Show the dependency path(s) that bring a module into your project.

This command resolves your MODULE.bazel the way bz mod graph does and lists
the paths from your module to the selected version of the given module,
shortest first. --all lists longer paths too, up to 100. Your module's
dev_dependency modules take part, as in bazel mod explain;
--ignore-dev-dependency leaves them out, like Bazel's --ignore_dev_dependency.
A selected version its registry yanked, on which a Bazel build fails, is
named in a note on stderr unless BZLMOD_ALLOW_YANKED_VERSIONS allows it, as
in Bazel.

Examples:
  bz mod why protobuf
  bz mod why protobuf --all
  bz mod why protobuf --json
  bz mod why protobuf --ignore-dev-dependency`,
	RunE: runWhy,
}

func configureWhyCmd() {
	whyCmd.Flags().BoolVar(&whyJSON, "json", false, "Output as JSON")
	whyCmd.Flags().BoolVar(&whyAll, "all", false, "Show all paths, up to 100 (default: shortest paths only)")
	whyCmd.Flags().BoolVar(&whyIgnoreDev, "ignore-dev-dependency", false,
		"Leave out the root module's dev_dependency modules, like Bazel's --ignore_dev_dependency")
	whyCmd.Flags().StringVar(&whyBazelVersion, "bazel-version", "",
		"Bazel release whose built-in module dependencies take part in resolution (default: USE_BAZEL_VERSION, then .bazelversion)")
	Cmd.AddCommand(whyCmd)
}

// WhyResult represents the result of finding dependency paths.
type WhyResult struct {
	Module string     `json:"module"`
	Found  bool       `json:"found"`
	Paths  [][]string `json:"paths"`
	// Truncated is set when some selected version has more paths than the
	// ones listed.
	Truncated bool `json:"truncated,omitempty"`
	// Overridden lists, as "name (kind)", the git_override and
	// archive_override modules bz does not fetch. Their dependencies are
	// unknown, so no path through them can be found.
	Overridden []string `json:"overridden,omitempty"`
}

func runWhy(cmd *cobra.Command, args []string) error {
	// Check if command is disabled
	if err := cli.CheckCommandAllowed("why"); err != nil {
		return err
	}

	if len(args) == 0 {
		return fmt.Errorf("module name required")
	}
	target := args[0]

	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}
	registryURL, err := resolvedRegistryURL()
	if err != nil {
		return err
	}
	allowedYanked, err := resolve.ParseAllowedYankedVersions(os.Getenv(resolve.AllowYankedEnv), nil, "")
	if err != nil {
		return err
	}

	var resolved *resolve.Result
	err = cli.WithSpinner("Resolving dependency graph...", func() error {
		var err error
		resolved, err = resolve.Run(cmdutil.CommandContext(cmd), f, resolve.Options{
			Command:               "mod why",
			RegistryURL:           registryURL,
			ExplicitRegistry:      registryFlag != "" || cli.GetRegistry() != "",
			RedirectHelp:          redirectHelp,
			IncludeDev:            !whyIgnoreDev,
			BazelVersion:          whyBazelVersion,
			BazelVersionFlag:      "--bazel-version",
			Yanked:                resolve.YankedNoted,
			AllowedYankedVersions: allowedYanked,
		})
		return err
	})
	if err != nil {
		return err
	}
	fmt.Fprint(cmd.ErrOrStderr(), resolved.BazelNote+resolved.YankedNote())

	rootName := f.Name()
	if rootName == "" {
		rootName = "root"
	}
	paths, truncated := whyPaths(resolved.Graph, rootName, target)
	var overridden []string
	for _, name := range resolved.UnfetchedOverrides {
		ov, _ := f.VersionOverride(name)
		overridden = append(overridden, fmt.Sprintf("%s (%s)", name, ov.Kind()))
	}
	result := WhyResult{Module: target, Found: len(paths) > 0, Paths: paths, Truncated: truncated, Overridden: overridden}

	out := cmd.OutOrStdout()
	if whyJSON {
		if err := printWhyJSON(out, result); err != nil {
			return err
		}
		if !result.Found {
			err := notFoundError(f, resolved.Graph, target, rootName, overridden)
			fmt.Fprintln(cmd.ErrOrStderr(), "Error: "+err.Error())
			return cmdutil.AlreadyReported(err)
		}
		return nil
	}

	if !result.Found {
		return notFoundError(f, resolved.Graph, target, rootName, overridden)
	}
	return printWhyText(out, result)
}

// whyPaths lists the paths from the root to every selected version of
// target, shortest first and then by module name and version. Each version
// gets its own AllPathsLimit search; without --all only its shortest paths
// are kept. At most whyPathLimit paths are listed in all, but every version
// keeps at least its shortest one. truncated reports that some version lost
// paths.
func whyPaths(g *graph.Graph, rootName, target string) (paths [][]string, truncated bool) {
	var keys []graph.ModuleKey
	for key := range g.Modules {
		if key.Name == target && key != g.Root {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, compareModuleKeys)
	var first, rest [][]graph.ModuleKey
	for _, key := range keys {
		p, complete := g.AllPathsLimit(g.Root, key, whyPathLimit)
		if len(p) == 0 {
			continue
		}
		slices.SortStableFunc(p, comparePaths)
		if !whyAll {
			if longer := slices.IndexFunc(p, func(q []graph.ModuleKey) bool { return len(q) > len(p[0]) }); longer >= 0 {
				// A longer path was found, so every shortest one was too.
				p, complete = p[:longer], true
			}
		}
		truncated = truncated || !complete
		first, rest = append(first, p[0]), append(rest, p[1:]...)
	}
	slices.SortFunc(rest, comparePaths)
	if room := max(whyPathLimit-len(first), 0); len(rest) > room {
		rest, truncated = rest[:room], true
	}
	found := slices.Concat(first, rest)
	slices.SortFunc(found, comparePaths)
	for _, p := range found {
		path := []string{rootName}
		for _, key := range p[1:] {
			if key.Version == "" {
				path = append(path, key.Name)
			} else {
				path = append(path, key.Name+"@"+key.Version)
			}
		}
		paths = append(paths, path)
	}
	return paths, truncated
}

// comparePaths orders paths shortest first, then by their modules' names and
// versions.
func comparePaths(a, b []graph.ModuleKey) int {
	return cmp.Or(cmp.Compare(len(a), len(b)), slices.CompareFunc(a, b, compareModuleKeys))
}

// compareModuleKeys orders modules by name, then by Bazel's version order.
func compareModuleKeys(a, b graph.ModuleKey) int {
	return cmp.Or(strings.Compare(a.Name, b.Name), bazelversion.Compare(a.Version, b.Version))
}

// notFoundError reports a module no path reaches. With modules whose
// dependencies are unknown, it may not claim the module is absent.
func notFoundError(f *module.File, g *graph.Graph, target, rootName string, overridden []string) error {
	var sb strings.Builder
	if len(overridden) > 0 {
		fmt.Fprintf(&sb, "could not determine whether %q is a dependency: %d overridden %s not expanded (%s)\n"+
			"note: an overridden module's dependencies come from its override, which bz does not read, so %s may be required through it\n"+
			"help: run 'bazel mod explain %s' for the resolved graph",
			target, len(overridden), pluralVerb(len(overridden), "dependency was", "dependencies were"),
			strings.Join(overridden, ", "), target, target)
		return errors.New(sb.String())
	}

	fmt.Fprintf(&sb, "%q is not a dependency of %s", target, rootName)
	var names []string
	for key := range g.Modules {
		if key != g.Root {
			names = append(names, key.Name)
		}
	}
	slices.Sort(names)
	if s := registry.FindSuggestions(target, slices.Compact(names), 3); len(s) > 0 {
		fmt.Fprintf(&sb, "\nhelp: did you mean %s?", strings.Join(s, ", "))
	}
	if whyIgnoreDev && slices.ContainsFunc(f.Deps, func(d *ast.BazelDep) bool { return d.DevDependency }) {
		sb.WriteString("\nhelp: --ignore-dev-dependency leaves out dev_dependency modules; drop it to search them too")
	}
	sb.WriteString("\nhelp: run 'bz mod list' to see the declared dependencies")
	return errors.New(sb.String())
}

func printWhyJSON(w io.Writer, result WhyResult) error {
	return cmdutil.WriteJSON(w, result)
}

func printWhyText(w io.Writer, result WhyResult) error {
	if slices.ContainsFunc(result.Paths, func(p []string) bool { return len(p) == 2 }) {
		fmt.Fprintf(w, "%s is a direct dependency\n", result.Module)
		fmt.Fprintln(w)
	}

	fmt.Fprintf(w, "%s is required by:\n", result.Module)
	for _, path := range result.Paths {
		fmt.Fprintf(w, "  %s\n", strings.Join(path, " -> "))
	}
	if result.Truncated {
		fmt.Fprintf(w, "\nnote: more paths exist than the %d shown\n", len(result.Paths))
	}
	if len(result.Overridden) > 0 {
		fmt.Fprintf(w, "\nnote: overridden, so their dependencies were not searched: %s\n", strings.Join(result.Overridden, ", "))
	}
	return nil
}

func pluralVerb(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

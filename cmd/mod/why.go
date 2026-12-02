package mod

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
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
	whyFormat       string
	whyPathMode     string
	whyLimit        int
	whyDevDeps      string
	whyBazelVersion string
)

// Values of --paths.
const (
	PathsShortest = "shortest"
	PathsAll      = "all"
)

var whyCmd = &cobra.Command{
	Use:   "why <module>",
	Args:  cmdutil.ExactlyOne("module", "bz mod why protobuf"),
	Short: "Explain why a module is a dependency",
	Long: `Show the dependency path(s) that bring a module into your project.

This command resolves your MODULE.bazel the way bz mod graph does and lists
the paths from your module to the selected version of the given module,
shortest first. --paths=all lists longer paths too, as bazel mod all_paths
does. --limit caps the paths listed for each selected version; a graph can
have exponentially many. Your module's dev_dependency modules take part, as
in bazel mod explain;
--dev-dependencies=exclude leaves them out, like Bazel's
--ignore_dev_dependency.
A selected version its registry yanked, on which a Bazel build fails, is
named in a note on stderr unless BZLMOD_ALLOW_YANKED_VERSIONS allows it, as
in Bazel.

Examples:
  bz mod why protobuf
  bz mod why protobuf --paths=all --limit=10
  bz mod why protobuf --format=json
  bz mod why protobuf --dev-dependencies=exclude`,
	RunE: runWhy,
}

func configureWhyCmd() {
	cmdutil.AddFormatFlag(whyCmd, &whyFormat)
	paths := cmdutil.NewEnum(&whyPathMode, PathsShortest, PathsShortest, PathsAll)
	cobra.CheckErr(cmdutil.AddEnum(whyCmd, whyCmd.Flags(), paths, "paths", "",
		"Which paths to list: the shortest ones, or every path (as bazel mod all_paths)"))
	whyCmd.Flags().VarP(cmdutil.NewMinInt(&whyLimit, 100, 0, "all"), "limit", "L",
		"Maximum number of paths for each selected version; 0 lists all, which can take long on large graphs")
	addResolutionFlags(whyCmd, &whyDevDeps, &whyBazelVersion)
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
	// TruncatedVersions names those versions, for the note.
	TruncatedVersions []string `json:"-"`
	// Overridden lists, as "name (kind)", the git_override and
	// archive_override modules bz does not fetch. Their dependencies are
	// unknown, so no path through them can be found.
	Overridden []string `json:"overridden,omitempty"`
}

func runWhy(cmd *cobra.Command, args []string) error {
	target := args[0]

	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}
	registryURL, err := resolvedRegistryURL()
	if err != nil {
		return err
	}
	allowedYanked, err := resolve.AllowedYankedVersions(nil, "")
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
			IncludeDev:            whyDevDeps == cmdutil.DevDependenciesInclude,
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
	paths, truncated := whyPaths(resolved.Graph, rootName, target, whyPathMode, whyLimit)
	var overridden []string
	for _, name := range resolved.UnfetchedOverrides {
		ov, _ := f.VersionOverride(name)
		overridden = append(overridden, fmt.Sprintf("%s (%s)", name, ov.Kind()))
	}
	result := WhyResult{Module: target, Found: len(paths) > 0, Paths: paths, Truncated: len(truncated) > 0, TruncatedVersions: truncated, Overridden: overridden}

	out := cmd.OutOrStdout()
	if whyFormat == cmdutil.FormatJSON {
		if err := printWhyJSON(out, result); err != nil {
			return err
		}
		if !result.Found {
			err := notFoundError(f, resolved.Graph, target, rootName, overridden, whyDevDeps)
			fmt.Fprintln(cmd.ErrOrStderr(), "Error: "+err.Error())
			return cmdutil.AlreadyReported(err)
		}
		return nil
	}

	if !result.Found {
		return notFoundError(f, resolved.Graph, target, rootName, overridden, whyDevDeps)
	}
	return printWhyText(out, result, whyLimit)
}

// whyPaths lists the paths from the root to every selected version of
// target, shortest first and then by module name and version. Each version
// gets at most limit paths (0 lists all): its shortest ones, or with
// PathsAll the shortest first and then longer ones. truncated names each
// version that has more paths than were listed.
func whyPaths(g *graph.Graph, rootName, target, mode string, limit int) (paths [][]string, truncated []string) {
	var keys []graph.ModuleKey
	for key := range g.Modules {
		if key.Name == target && key != g.Root {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, compareModuleKeys)
	found := make([][]graph.ModuleKey, 0, len(keys))
	for _, key := range keys {
		var p [][]graph.ModuleKey
		var complete bool
		if mode == PathsAll {
			// AllPathsLimit counts a limit below 1 as 1.
			p, complete = g.AllPathsLimit(g.Root, key, cmp.Or(limit, math.MaxInt))
		} else {
			p, complete = g.ShortestPaths(g.Root, key, limit)
		}
		if !complete {
			truncated = append(truncated, moduleLabel(key))
		}
		found = append(found, p...)
	}
	slices.SortFunc(found, comparePaths)
	for _, p := range found {
		path := []string{rootName}
		for _, key := range p[1:] {
			path = append(path, moduleLabel(key))
		}
		paths = append(paths, path)
	}
	return paths, truncated
}

// moduleLabel renders a module as name@version, or just the name when it has
// no version.
func moduleLabel(key graph.ModuleKey) string {
	if key.Version == "" {
		return key.Name
	}
	return key.Name + "@" + key.Version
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
func notFoundError(f *module.File, g *graph.Graph, target, rootName string, overridden []string, devDeps string) error {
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
	if devDeps == cmdutil.DevDependenciesExclude && slices.ContainsFunc(f.Deps, func(d *ast.BazelDep) bool { return d.DevDependency }) {
		sb.WriteString("\nhelp: --dev-dependencies=exclude leaves out dev_dependency modules; pass --dev-dependencies=include to search them too")
	}
	sb.WriteString("\nhelp: run 'bz mod list' to see the declared dependencies")
	return errors.New(sb.String())
}

func printWhyJSON(w io.Writer, result WhyResult) error {
	return cmdutil.WriteJSON(w, result)
}

func printWhyText(w io.Writer, result WhyResult, limit int) error {
	if slices.ContainsFunc(result.Paths, func(p []string) bool { return len(p) == 2 }) {
		fmt.Fprintf(w, "%s is a direct dependency\n", result.Module)
		fmt.Fprintln(w)
	}

	fmt.Fprintf(w, "%s is required by:\n", result.Module)
	for _, path := range result.Paths {
		fmt.Fprintf(w, "  %s\n", strings.Join(path, " -> "))
	}
	if result.Truncated {
		fmt.Fprintln(w)
		for _, v := range result.TruncatedVersions {
			fmt.Fprintf(w, "note: more paths exist than the %d shown for %s\n", limit, v)
		}
		fmt.Fprintln(w, "help: pass --limit=0 to list all")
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

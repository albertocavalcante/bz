package mod

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/albertocavalcante/go-bzlmod/graph"
	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/resolve"
)

var (
	graphFormat       string
	graphJSON         bool
	graphDepth        int
	graphIgnoreDev    bool
	graphBazelVersion string
)

const (
	graphFormatASCII   = "ascii"
	graphFormatDOT     = "dot"
	graphFormatJSON    = "json"
	graphFormatMermaid = "mermaid"
)

var graphCmd = &cobra.Command{
	Use:   "graph",
	Short: "Display module dependency graph",
	Long: `Display the dependency graph of your Bazel module.

This command resolves your MODULE.bazel the way Bazel does, with minimal
version selection and your overrides, and prints the selected version of
every module, in the layout bazel mod graph uses. A module whose version
selection raised shows the version its parent asked for as "(was X)"; a
module expanded elsewhere is marked "(*)" and an edge back up the tree
"(cycle)". The modules Bazel's built-in bazel_tools requires take part only when
bz knows the Bazel release (--bazel-version, USE_BAZEL_VERSION or
.bazelversion). Your module's dev_dependency modules take part, as in Bazel;
--ignore-dev-dependency leaves them out, like Bazel's --ignore_dev_dependency.
A selected version its registry yanked, on which a Bazel build fails, is
named in a note on stderr unless BZLMOD_ALLOW_YANKED_VERSIONS allows it, as
in Bazel.

Output formats:
  - ascii (default): ASCII art tree
  - dot: Graphviz DOT format
  - json: JSON structure
  - mermaid: Mermaid diagram format

Examples:
  bz mod graph
  bz mod graph --format=dot | dot -Tpng -o deps.png
  bz mod graph --format=json
  bz mod graph --json
  bz mod graph --depth=2
  bz mod graph --format=mermaid
  bz mod graph --ignore-dev-dependency
  bz mod graph --bazel-version=8.4.0`,
	RunE: runGraph,
}

func configureGraphCmd() {
	graphCmd.Flags().StringVar(&graphFormat, "format", graphFormatASCII, "Output format (ascii, dot, json, mermaid)")
	graphCmd.Flags().BoolVar(&graphJSON, "json", false, "Output as JSON (shortcut for --format=json)")
	graphCmd.Flags().IntVar(&graphDepth, "depth", 0, "Maximum depth to traverse (0 = unlimited)")
	// Bazel's --ignore_dev_dependency (RepositoryOptions, Bazel 9.3.3): dev
	// dependencies take part unless it is set.
	graphCmd.Flags().BoolVar(&graphIgnoreDev, "ignore-dev-dependency", false,
		"Leave out the root module's dev_dependency modules, like Bazel's --ignore_dev_dependency")
	graphCmd.Flags().StringVar(&graphBazelVersion, "bazel-version", "",
		"Bazel release whose built-in module dependencies take part in resolution (default: USE_BAZEL_VERSION, then .bazelversion)")
	Cmd.AddCommand(graphCmd)
}

// GraphNode represents a node in the dependency graph.
type GraphNode struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	// RequestedVersion is the version the parent's bazel_dep asks for, when
	// selection or an override chose another.
	RequestedVersion string       `json:"requested_version,omitempty"`
	Dependencies     []*GraphNode `json:"dependencies,omitempty"`
	IsCycle          bool         `json:"is_cycle,omitempty"`
	// Repeated marks an occurrence of a module that is not expanded here;
	// its dependencies, if any, are listed where it is expanded.
	Repeated bool `json:"repeated,omitempty"`
	// DevDependency marks a module that only the root module's
	// dev_dependency modules require.
	DevDependency bool `json:"dev_dependency,omitempty"`
	// Override is the kind of root override that applies to this module. A
	// git or archive override's dependencies are unknown, so it has no
	// children.
	Override string `json:"override,omitempty"`
}

// GraphOutput is the JSON output structure.
type GraphOutput struct {
	Root *GraphNode `json:"root"`
}

func runGraph(cmd *cobra.Command, args []string) error {
	// Check if command is disabled
	if err := cli.CheckCommandAllowed("graph"); err != nil {
		return err
	}

	format := graphFormat
	if graphJSON {
		format = graphFormatJSON
	}
	switch format {
	case graphFormatASCII, graphFormatDOT, graphFormatJSON, graphFormatMermaid:
	default:
		return fmt.Errorf("unknown format: %s (valid formats: ascii, dot, json, mermaid)", format)
	}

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

	var result *resolve.Result
	err = cli.WithSpinner("Resolving dependency graph...", func() error {
		var err error
		result, err = resolve.Run(cmdutil.CommandContext(cmd), f, resolve.Options{
			Command:               "mod graph",
			RegistryURL:           registryURL,
			ExplicitRegistry:      registryFlag != "" || cli.GetRegistry() != "",
			RedirectHelp:          redirectHelp,
			IncludeDev:            !graphIgnoreDev,
			BazelVersion:          graphBazelVersion,
			BazelVersionFlag:      "--bazel-version",
			Yanked:                resolve.YankedNoted,
			AllowedYankedVersions: allowedYanked,
		})
		return err
	})
	if err != nil {
		return err
	}
	fmt.Fprint(cmd.ErrOrStderr(), result.BazelNote+graphUnfetchedNote(result.UnfetchedOverrides)+result.YankedNote())
	root := graphTree(f, result.Graph)

	out := cmd.OutOrStdout()
	switch format {
	case graphFormatDOT:
		return printDOTGraph(out, root)
	case graphFormatJSON:
		return printJSONGraph(out, root)
	case graphFormatMermaid:
		return printMermaidGraph(out, root)
	default:
		return printASCIITree(out, root)
	}
}

// graphUnfetchedNote names the git_override and archive_override modules
// whose dependencies are not shown.
func graphUnfetchedNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	count := "1 module uses"
	if len(names) > 1 {
		count = fmt.Sprintf("%d modules use", len(names))
	}
	return fmt.Sprintf("note: %s git_override or archive_override, which bz does not fetch: %s\n"+
		"  their dependencies are not shown, and other modules may be shown at lower versions than Bazel selects\n",
		count, strings.Join(names, ", "))
}

// graphTree turns the resolved graph into the printed tree the way bazel mod
// graph does (ModExecutor.expandAndPrune and its ResultGraphPruner, Bazel
// 9.3.3). A breadth-first walk over children sorted by name and version
// picks, for each module, the one edge its dependencies are expanded under:
// the first that reaches it, so the alphabetically first parent on a
// shortest path. Every other occurrence is marked repeated, and an edge back
// to a module on the current path is a cycle. --depth drops the children
// below it, but not cycles, which are found first. Children are listed
// cycles first, then repeated ones, then expanded ones, each by name and
// version (ResultNode.getChildrenSortedByEdgeType). The resolver already
// maps a dependency on the root module's name to the root, as Bazel does.
func graphTree(f *module.File, g *graph.Graph) *GraphNode {
	rootName := f.Name()
	if rootName == "" {
		rootName = "root"
	}
	type edge struct{ from, to graph.ModuleKey }
	sortedDeps := func(key graph.ModuleKey) []graph.ModuleKey {
		deps := slices.Clone(g.Modules[key].Dependencies)
		slices.SortFunc(deps, compareModuleKeys)
		return slices.Compact(deps)
	}
	expands := make(map[edge]bool)
	visited := map[graph.ModuleKey]bool{g.Root: true}
	queue := sortedDeps(g.Root)
	for _, key := range queue {
		visited[key], expands[edge{g.Root, key}] = true, true
	}
	for ; len(queue) > 0; queue = queue[1:] {
		for _, dep := range sortedDeps(queue[0]) {
			if !visited[dep] {
				visited[dep], expands[edge{queue[0], dep}] = true, true
				queue = append(queue, dep)
			}
		}
	}

	onPath := map[graph.ModuleKey]bool{g.Root: true}
	var children func(parent graph.ModuleKey, level int) []*GraphNode
	children = func(parent graph.ModuleKey, level int) []*GraphNode {
		var cycles, repeated, expanded []*GraphNode
		for _, key := range sortedDeps(parent) {
			node := &GraphNode{Name: key.Name, Version: key.Version}
			if n := g.Modules[key]; n != nil {
				if requested := n.RequestedVersions[parent]; requested != "" && requested != key.Version {
					node.RequestedVersion = requested
				}
				node.DevDependency = n.DevDependency
			}
			if ov, ok := f.VersionOverride(key.Name); ok {
				node.Override = ov.Kind()
			}
			switch {
			case onPath[key]:
				node.IsCycle = true
				cycles = append(cycles, node)
			case graphDepth > 0 && level > graphDepth:
			case !expands[edge{parent, key}]:
				node.Repeated = true
				repeated = append(repeated, node)
			default:
				onPath[key] = true
				node.Dependencies = children(key, level+1)
				onPath[key] = false
				expanded = append(expanded, node)
			}
		}
		return slices.Concat(cycles, repeated, expanded)
	}
	return &GraphNode{Name: rootName, Version: f.Version(), Dependencies: children(g.Root, 1)}
}

// printASCIITree prints the graph as an ASCII tree.
func printASCIITree(w io.Writer, root *GraphNode) error {
	fmt.Fprintln(w, root.Name)
	printASCIIChildren(w, root.Dependencies, "")
	return nil
}

func printASCIIChildren(w io.Writer, children []*GraphNode, prefix string) {
	for i, child := range children {
		isLast := i == len(children)-1

		// Print connector
		connector := "├── "
		if isLast {
			connector = "└── "
		}

		// Format node name
		nodeName := child.Name
		if child.Version != "" {
			nodeName += "@" + child.Version
		}
		if child.RequestedVersion != "" {
			nodeName += " (was " + child.RequestedVersion + ")"
		}
		if child.Override != "" {
			nodeName += " [overridden (" + child.Override + ")]"
		}
		if child.DevDependency {
			nodeName += " (dev)"
		}
		switch {
		case child.IsCycle:
			nodeName += " (cycle)"
		case child.Repeated:
			nodeName += " (*)"
		}

		fmt.Fprintf(w, "%s%s%s\n", prefix, connector, nodeName)

		// Print children with updated prefix
		childPrefix := prefix
		if isLast {
			childPrefix += "    "
		} else {
			childPrefix += "│   "
		}
		printASCIIChildren(w, child.Dependencies, childPrefix)
	}
}

// printDOTGraph prints the graph in Graphviz DOT format.
func printDOTGraph(w io.Writer, root *GraphNode) error {
	fmt.Fprintln(w, "digraph dependencies {")
	fmt.Fprintln(w, "    rankdir=TB;")
	fmt.Fprintln(w, "    node [shape=box];")
	fmt.Fprintln(w)

	// Track edges to avoid duplicates
	edges := make(map[string]bool)
	printDOTNode(w, root, edges)

	fmt.Fprintln(w, "}")
	return nil
}

func printDOTNode(w io.Writer, node *GraphNode, edges map[string]bool) {
	nodeName := formatNodeName(node)
	nodeID := sanitizeGraphID(nodeName)

	for _, child := range node.Dependencies {
		childName := formatNodeName(child)
		childID := sanitizeGraphID(childName)

		edgeKey := nodeID + "->" + childID
		if !edges[edgeKey] {
			edges[edgeKey] = true
			style := ""
			if child.IsCycle {
				style = " [style=dashed, color=red]"
			}
			fmt.Fprintf(w, "    \"%s\" -> \"%s\"%s;\n", nodeName, childName, style)
		}

		if !child.IsCycle {
			printDOTNode(w, child, edges)
		}
	}
}

func formatNodeName(node *GraphNode) string {
	name := node.Name
	if node.Version != "" {
		name += "@" + node.Version
	}
	if node.Override != "" {
		name += " [overridden (" + node.Override + ")]"
	}
	return name
}

// printJSONGraph prints the graph as JSON.
func printJSONGraph(w io.Writer, root *GraphNode) error {
	output := GraphOutput{Root: root}
	return cmdutil.WriteJSON(w, output)
}

// printMermaidGraph prints the graph in Mermaid format.
func printMermaidGraph(w io.Writer, root *GraphNode) error {
	fmt.Fprintln(w, "graph TD")

	// Track edges to avoid duplicates
	edges := make(map[string]bool)
	printMermaidNode(w, root, edges)

	return nil
}

func printMermaidNode(w io.Writer, node *GraphNode, edges map[string]bool) {
	nodeName := formatNodeName(node)
	nodeID := sanitizeGraphID(nodeName)

	for _, child := range node.Dependencies {
		childName := formatNodeName(child)
		childID := sanitizeGraphID(childName)

		edgeKey := nodeID + "-->" + childID
		if !edges[edgeKey] {
			edges[edgeKey] = true
			fmt.Fprintf(w, "    %s[\"%s\"] --> %s[\"%s\"]\n", nodeID, nodeName, childID, childName)
		}

		if !child.IsCycle {
			printMermaidNode(w, child, edges)
		}
	}
}

func sanitizeGraphID(s string) string {
	// Replace special characters for diagram node IDs.
	s = strings.ReplaceAll(s, "@", "_")
	s = strings.ReplaceAll(s, ".", "_")
	s = strings.ReplaceAll(s, "-", "_")
	return s
}

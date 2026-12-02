package mod

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/resolve"
	"github.com/albertocavalcante/bz/internal/testutil"
)

// runGraphOn writes files as the workspace, serves mods from a file
// registry and returns bz mod graph's stdout and stderr.
func runGraphOn(t *testing.T, mods map[string]testutil.TestModule, files map[string]string, set func()) (stdout, stderr string) {
	t.Helper()
	useRegistry(t, mods)
	includeWorkspace(t, files)
	t.Setenv("USE_BAZEL_VERSION", "")
	graphFormat, graphJSON, graphDepth, graphIgnoreDev, graphBazelVersion = graphFormatASCII, false, 0, false, ""
	t.Cleanup(func() {
		graphFormat, graphJSON, graphDepth, graphIgnoreDev, graphBazelVersion = graphFormatASCII, false, 0, false, ""
		graphCmd.SetOut(os.Stdout)
		graphCmd.SetErr(os.Stderr)
	})
	if set != nil {
		set()
	}
	var out, errOut bytes.Buffer
	graphCmd.SetOut(&out)
	graphCmd.SetErr(&errOut)
	require.NoError(t, graphCmd.RunE(graphCmd, nil))
	return out.String(), errOut.String()
}

// The graph shows the versions selection picks, not the ones each module
// asks for.
func TestGraph_ShowsSelectedVersions(t *testing.T) {
	out, _ := runGraphOn(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0", "2.0.0"}},
		"b": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"a@2.0.0"}}},
	}, map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "a", version = "1.0.0")
bazel_dep(name = "b", version = "1.0.0")
`}, nil)
	assert.Equal(t, "m\n├── a@2.0.0 (was 1.0.0)\n└── b@1.0.0\n    └── a@2.0.0 (*)\n", out)
}

// A module reached by a long and a short route is expanded at the short
// one, so --depth cannot hide what sits within it, and an occurrence at the
// depth cut is still marked.
func TestGraph_DepthCountsEachPath(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"b@1.0.0"}}},
		"b": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"c@1.0.0"}}},
		"c": {Versions: []string{"1.0.0"}},
	}
	files := map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "a", version = "1.0.0")
bazel_dep(name = "b", version = "1.0.0")
`}
	out, _ := runGraphOn(t, mods, files, nil)
	assert.Equal(t, "m\n├── a@1.0.0\n│   └── b@1.0.0 (*)\n└── b@1.0.0\n    └── c@1.0.0\n", out)

	out, _ = runGraphOn(t, mods, files, func() { graphDepth = 2 })
	assert.Equal(t, "m\n├── a@1.0.0\n│   └── b@1.0.0 (*)\n└── b@1.0.0\n    └── c@1.0.0\n", out)
}

func TestGraph_DevDependencies(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"a":      {Versions: []string{"1.0.0"}},
		"tool":   {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"helper@1.0.0"}}},
		"helper": {Versions: []string{"1.0.0"}},
	}
	files := map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "a", version = "1.0.0")
bazel_dep(name = "tool", version = "1.0.0", dev_dependency = True)
`}
	out, _ := runGraphOn(t, mods, files, nil)
	assert.Equal(t, "m\n├── a@1.0.0\n└── tool@1.0.0 (dev)\n    └── helper@1.0.0 (dev)\n", out)

	out, _ = runGraphOn(t, mods, files, func() { graphIgnoreDev = true })
	assert.Equal(t, "m\n└── a@1.0.0\n", out)
}

// Dev dependencies take part in selection by default, as in bazel mod graph,
// so one can raise a version; --ignore-dev-dependency leaves them out, as
// Bazel's --ignore_dev_dependency does.
func TestGraph_DevDependenciesTakePartInSelection(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"vv": {Versions: []string{"1.0", "2.0"}},
		"dd": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"vv@2.0"}}},
	}
	files := map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "vv", version = "1.0")
bazel_dep(name = "dd", version = "1.0", dev_dependency = True)
`}
	out, _ := runGraphOn(t, mods, files, nil)
	assert.Equal(t, "m\n├── dd@1.0 (dev)\n│   └── vv@2.0 (*)\n└── vv@2.0 (was 1.0)\n", out)

	out, _ = runGraphOn(t, mods, files, func() { graphIgnoreDev = true })
	assert.Equal(t, "m\n└── vv@1.0\n", out)
}

func TestGraph_FollowsIncludes(t *testing.T) {
	out, _ := runGraphOn(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0"}},
		"b": {Versions: []string{"1.0.0"}},
	}, map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0.0\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1.0.0\")\n",
	}, nil)
	assert.Equal(t, "m\n├── a@1.0.0\n└── b@1.0.0\n", out)
}

func TestGraph_JSONMarksSelectionRepeatsAndDev(t *testing.T) {
	out, _ := runGraphOn(t, map[string]testutil.TestModule{
		"a":    {Versions: []string{"1.0.0", "2.0.0"}, Deps: map[string][]string{"2.0.0": {"leaf@1.0.0"}}},
		"b":    {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"a@2.0.0"}}},
		"leaf": {Versions: []string{"1.0.0"}},
		"tool": {Versions: []string{"1.0.0"}},
	}, map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "a", version = "1.0.0")
bazel_dep(name = "b", version = "1.0.0")
bazel_dep(name = "tool", version = "1.0.0", dev_dependency = True)
`}, func() { graphJSON = true })
	assert.JSONEq(t, `{"root": {"name": "m", "dependencies": [
		{"name": "a", "version": "2.0.0", "requested_version": "1.0.0", "dependencies": [{"name": "leaf", "version": "1.0.0"}]},
		{"name": "b", "version": "1.0.0", "dependencies": [{"name": "a", "version": "2.0.0", "repeated": true}]},
		{"name": "tool", "version": "1.0.0", "dev_dependency": true}
	]}}`, out)
	var parsed GraphOutput
	require.NoError(t, json.Unmarshal([]byte(out), &parsed))
}

func TestGraph_UnknownBazelVersionFlag(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\n"})
	graphFormat, graphJSON, graphDepth, graphIgnoreDev, graphBazelVersion = graphFormatASCII, false, 0, false, "1.0.0"
	t.Cleanup(func() { graphBazelVersion = "" })

	err := graphCmd.RunE(graphCmd, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), `--bazel-version names Bazel "1.0.0", for which bz has no MODULE.tools data`)
}

// Each module's dependencies are printed once, so a graph with exponentially
// many paths prints a tree that grows with the number of modules.
func TestGraph_OutputStaysBoundedOnDiamonds(t *testing.T) {
	const layers = 20
	mods := map[string]testutil.TestModule{}
	for i := range layers {
		var deps []string
		if i < layers-1 {
			deps = []string{fmt.Sprintf("x%d@1.0.0", i+1), fmt.Sprintf("y%d@1.0.0", i+1)}
		}
		for _, side := range []string{"x", "y"} {
			mods[fmt.Sprintf("%s%d", side, i)] = testutil.TestModule{Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": deps}}
		}
	}
	files := map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"x0\", version = \"1.0.0\")\nbazel_dep(name = \"y0\", version = \"1.0.0\")\n"}

	out, _ := runGraphOn(t, mods, files, nil)

	// The root, its two dependencies, and two children for each module that
	// has dependencies (every layer but the last); 2^20 paths otherwise.
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	assert.Len(t, lines, 3+4*(layers-1))
	assert.Equal(t, []string{"m", "├── x0@1.0.0", "│   ├── x1@1.0.0", "│   │   ├── x2@1.0.0"}, lines[:4])
	// x_i expands both modules of the next layer, so y_i lists both as
	// repeated, the last layer's leaves included.
	assert.Equal(t, 2*(layers-1), strings.Count(out, " (*)\n"))
}

// A dependency on the root module's name is the root, whatever version it
// asks for (Discovery.applyOverrides, Bazel 9.3.3), and the edge shows the
// version asked for.
func TestGraph_DependencyOnTheRootIsACycle(t *testing.T) {
	out, _ := runGraphOn(t, map[string]testutil.TestModule{
		"a":    {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"m@0.9.0"}}},
		"m":    {Versions: []string{"0.9.0"}, Deps: map[string][]string{"0.9.0": {"leaf@1.0.0"}}},
		"leaf": {Versions: []string{"1.0.0"}},
	}, map[string]string{"MODULE.bazel": "module(name = \"m\", version = \"1.0.0\")\nbazel_dep(name = \"a\", version = \"1.0.0\")\n"}, nil)
	assert.Equal(t, "m\n└── a@1.0.0\n    └── m@1.0.0 (was 0.9.0) (cycle)\n", out)
}

// The layout follows bazel mod graph: a module is expanded under its
// alphabetically first parent on a shortest path, so the edge from mid back
// to alpha is a cycle; children list cycles, then repeated modules, then
// expanded ones, each by name; and a cycle below --depth is still shown.
func TestGraph_MatchesBazelLayout(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"zeta":  {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"mid@1.0"}}},
		"alpha": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"mid@1.0"}}},
		"mid":   {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"leaf@1.0", "alpha@1.0"}}},
		"leaf":  {Versions: []string{"1.0"}},
	}
	files := map[string]string{"MODULE.bazel": "module(name = \"m\")\n" +
		"bazel_dep(name = \"zeta\", version = \"1.0\")\nbazel_dep(name = \"alpha\", version = \"1.0\")\nbazel_dep(name = \"leaf\", version = \"1.0\")\n"}

	out, _ := runGraphOn(t, mods, files, nil)
	assert.Equal(t, "m\n"+
		"├── alpha@1.0\n"+
		"│   └── mid@1.0\n"+
		"│       ├── alpha@1.0 (cycle)\n"+
		"│       └── leaf@1.0 (*)\n"+
		"├── leaf@1.0\n"+
		"└── zeta@1.0\n"+
		"    └── mid@1.0 (*)\n", out)

	out, _ = runGraphOn(t, mods, files, func() { graphDepth = 2 })
	assert.Equal(t, "m\n"+
		"├── alpha@1.0\n"+
		"│   └── mid@1.0\n"+
		"│       └── alpha@1.0 (cycle)\n"+
		"├── leaf@1.0\n"+
		"└── zeta@1.0\n"+
		"    └── mid@1.0 (*)\n", out)
}

// A repeated child comes before an expanded one, whatever their names.
func TestGraph_RepeatedChildrenComeBeforeExpanded(t *testing.T) {
	out, _ := runGraphOn(t, map[string]testutil.TestModule{
		"p": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"x@1.0", "y@1.0"}}},
		"x": {Versions: []string{"1.0"}},
		"y": {Versions: []string{"1.0"}},
	}, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"p\", version = \"1.0\")\nbazel_dep(name = \"y\", version = \"1.0\")\n"}, nil)
	assert.Equal(t, "m\n├── p@1.0\n│   ├── y@1.0 (*)\n│   └── x@1.0\n└── y@1.0\n", out)
}

const yankedHelp = "  help: depend on a newer version, or allow yanked versions with BZLMOD_ALLOW_YANKED_VERSIONS or Bazel's --allow_yanked_versions\n"

// A selected yanked version is named on stderr, since a Bazel build fails on
// it, and the graph is still shown; BZLMOD_ALLOW_YANKED_VERSIONS allows it.
func TestGraph_NotesYankedVersions(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0"}, YankedVersions: map[string]string{"1.0.0": "broken build"}},
		"b": {Versions: []string{"1.0.0"}, YankedVersions: map[string]string{"1.0.0": ""}},
	}
	files := map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "a", version = "1.0.0")
bazel_dep(name = "b", version = "1.0.0")
`}
	t.Setenv(resolve.AllowYankedEnv, "")

	out, stderr := runGraphOn(t, mods, files, nil)
	assert.Equal(t, "m\n├── a@1.0.0\n└── b@1.0.0\n", out)
	assert.Equal(t, "note: 2 selected versions are yanked, so a Bazel build fails:\n"+
		"  a@1.0.0: broken build\n  b@1.0.0: no reason given\n"+yankedHelp, stderr)

	t.Setenv(resolve.AllowYankedEnv, "a@1.0.0")
	_, stderr = runGraphOn(t, mods, files, nil)
	assert.Equal(t, "note: 1 selected version is yanked, so a Bazel build fails:\n  b@1.0.0: no reason given\n"+yankedHelp, stderr)
}

// A malformed BZLMOD_ALLOW_YANKED_VERSIONS fails the command with Bazel's
// parse error, as bazel mod graph does, before any registry access.
func TestGraph_MalformedAllowYankedEnvFails(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"a": {Versions: []string{"1.0.0"}}})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0.0\")\n"})
	t.Setenv(resolve.AllowYankedEnv, "a")
	graphCmd.SetOut(&bytes.Buffer{})
	t.Cleanup(func() { graphCmd.SetOut(os.Stdout) })

	err := graphCmd.RunE(graphCmd, nil)

	require.EqualError(t, err, "parsing environment variable BZLMOD_ALLOW_YANKED_VERSIONS=a failed, "+
		"module versions must be of the form '<module name>@<version>'")
}

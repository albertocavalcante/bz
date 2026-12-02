package mod

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/resolve"
	"github.com/albertocavalcante/bz/internal/testutil"
)

// runWhyOn writes files as the workspace, serves mods from a file registry
// and runs bz mod why target.
func runWhyOn(t *testing.T, mods map[string]testutil.TestModule, files map[string]string, target string, set func()) (stdout string, err error) {
	t.Helper()
	useRegistry(t, mods)
	includeWorkspace(t, files)
	t.Setenv("USE_BAZEL_VERSION", "")
	whyFormat, whyPathMode, whyLimit, whyDevDeps, whyBazelVersion = "text", PathsShortest, 100, "include", ""
	t.Cleanup(func() {
		whyFormat, whyPathMode, whyLimit, whyDevDeps, whyBazelVersion = "text", PathsShortest, 100, "include", ""
		whyCmd.SetOut(os.Stdout)
		whyCmd.SetErr(os.Stderr)
	})
	if set != nil {
		set()
	}
	var out bytes.Buffer
	whyCmd.SetOut(&out)
	whyCmd.SetErr(&bytes.Buffer{})
	err = whyCmd.RunE(whyCmd, []string{target})
	return out.String(), err
}

// Paths end at the version selection picks, and edges selection creates
// count: b's request raises a, so a is reached through b at 2.0.0 too.
func TestWhy_UsesSelectedVersions(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0", "2.0.0"}},
		"b": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"a@2.0.0"}}},
	}
	files := map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0.0\")\nbazel_dep(name = \"b\", version = \"1.0.0\")\n"}

	out, err := runWhyOn(t, mods, files, "a", nil)
	require.NoError(t, err)
	assert.Equal(t, "a is a direct dependency\n\na is required by:\n  m -> a@2.0.0\n", out)

	out, err = runWhyOn(t, mods, files, "a", func() { whyPathMode = PathsAll })
	require.NoError(t, err)
	assert.Equal(t, "a is a direct dependency\n\na is required by:\n  m -> a@2.0.0\n  m -> b@1.0.0 -> a@2.0.0\n", out)
}

// Shortest paths come first, in order of their module keys.
func TestWhy_ShortestPathsInKeyOrder(t *testing.T) {
	out, err := runWhyOn(t, map[string]testutil.TestModule{
		"y":    {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"leaf@1.0.0"}}},
		"x":    {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"z@1.0.0", "leaf@1.0.0"}}},
		"z":    {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"leaf@1.0.0"}}},
		"leaf": {Versions: []string{"1.0.0"}},
	}, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"y\", version = \"1.0.0\")\nbazel_dep(name = \"x\", version = \"1.0.0\")\n"}, "leaf", nil)
	require.NoError(t, err)
	assert.Equal(t, "leaf is required by:\n  m -> x@1.0.0 -> leaf@1.0.0\n  m -> y@1.0.0 -> leaf@1.0.0\n", out)
}

// A graph with exponentially many paths lists at most 100 and says so.
func TestWhy_PathsAreBounded(t *testing.T) {
	const layers = 12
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
	target := fmt.Sprintf("x%d", layers-1)

	out, err := runWhyOn(t, mods, files, target, nil)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	require.Len(t, lines, 1+100+3)
	assert.Equal(t, "  m -> x0@1.0.0 -> x1@1.0.0 -> x2@1.0.0 -> x3@1.0.0 -> x4@1.0.0 -> x5@1.0.0 -> x6@1.0.0 -> "+
		"x7@1.0.0 -> x8@1.0.0 -> x9@1.0.0 -> x10@1.0.0 -> x11@1.0.0", lines[1], "lexically first")
	assert.Equal(t, []string{"note: more paths exist than the 100 shown for x11@1.0.0", "help: pass --limit=0 to list all"}, lines[len(lines)-2:])

	out, err = runWhyOn(t, mods, files, target, func() { whyFormat = "json" })
	require.NoError(t, err)
	assert.Contains(t, out, `"truncated": true`)
}

// When a shorter path exists, every shortest path is listed even though the
// longer ones run past the bound, so nothing is reported as left out.
func TestWhy_ShortestPathIsCompleteDespiteManyLongerOnes(t *testing.T) {
	const layers = 12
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
	files := map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"x0\", version = \"1.0.0\")\n" +
		"bazel_dep(name = \"y0\", version = \"1.0.0\")\nbazel_dep(name = \"x11\", version = \"1.0.0\")\n"}

	out, err := runWhyOn(t, mods, files, "x11", nil)
	require.NoError(t, err)
	assert.Equal(t, "x11 is a direct dependency\n\nx11 is required by:\n  m -> x11@1.0.0\n", out)
}

// The root module is not a dependency of itself.
func TestWhy_RootIsNotADependency(t *testing.T) {
	_, err := runWhyOn(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"1.0.0"}}},
		map[string]string{"MODULE.bazel": "module(name = \"my_project\")\nbazel_dep(name = \"rules_go\", version = \"1.0.0\")\n"}, "my_project", nil)
	require.EqualError(t, err, "\"my_project\" is not a dependency of my_project\nhelp: run 'bz mod list' to see the declared dependencies")
}

func TestWhy_DevDependencies(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"a":      {Versions: []string{"1.0.0"}},
		"tool":   {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"helper@1.0.0"}}},
		"helper": {Versions: []string{"1.0.0"}},
	}
	files := map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0.0\")\n" +
		"bazel_dep(name = \"tool\", version = \"1.0.0\", dev_dependency = True)\n"}

	out, err := runWhyOn(t, mods, files, "helper", nil)
	require.NoError(t, err)
	assert.Equal(t, "helper is required by:\n  m -> tool@1.0.0 -> helper@1.0.0\n", out)

	_, err = runWhyOn(t, mods, files, "helper", func() { whyDevDeps = "exclude" })
	require.EqualError(t, err, "\"helper\" is not a dependency of m\n"+
		"help: --dev-dependencies=exclude leaves out dev_dependency modules; pass --dev-dependencies=include to search them too\n"+
		"help: run 'bz mod list' to see the declared dependencies")
}

func TestWhy_FollowsIncludes(t *testing.T) {
	out, err := runWhyOn(t, map[string]testutil.TestModule{"b": {Versions: []string{"1.0.0"}}}, map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1.0.0\")\n",
	}, "b", nil)
	require.NoError(t, err)
	assert.Equal(t, "b is a direct dependency\n\nb is required by:\n  m -> b@1.0.0\n", out)
}

func TestWhy_JSON(t *testing.T) {
	out, err := runWhyOn(t, map[string]testutil.TestModule{
		"a":    {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"leaf@1.0.0"}}},
		"leaf": {Versions: []string{"1.0.0"}},
	}, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0.0\")\n"}, "leaf", func() { whyFormat = "json" })
	require.NoError(t, err)
	assert.JSONEq(t, `{"module": "leaf", "found": true, "paths": [["m", "a@1.0.0", "leaf@1.0.0"]]}`, out)
}

// Each selected version keeps its own shortest paths, so a version farther
// from the root still appears (bazel mod explain marks both).
func TestWhy_EveryVersionKeepsItsShortestPath(t *testing.T) {
	out, err := runWhyOn(t, map[string]testutil.TestModule{
		"xx": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"tt@1.0"}}},
		"yy": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"mm@1.0"}}},
		"mm": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"tt@2.0"}}},
		"tt": {Versions: []string{"1.0", "2.0"}},
	}, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"xx\", version = \"1.0\")\n" +
		"bazel_dep(name = \"yy\", version = \"1.0\")\nmultiple_version_override(module_name = \"tt\", versions = [\"1.0\", \"2.0\"])\n"}, "tt", nil)
	require.NoError(t, err)
	assert.Equal(t, "tt is required by:\n  m -> xx@1.0 -> tt@1.0\n  m -> yy@1.0 -> mm@1.0 -> tt@2.0\n", out)
}

// Paths of one length are ordered by module name, then version, neither by
// the selected version they lead to nor by its version string: one case
// puts tt@1.9 after tt@1.10 as strings, the other before it in version
// order, and a comes first in both.
func TestWhy_EqualLengthPathsInNameOrder(t *testing.T) {
	for _, tc := range []struct{ viaA, viaB string }{{"1.9", "1.10"}, {"1.10", "1.9"}} {
		out, err := runWhyOn(t, map[string]testutil.TestModule{
			"a":  {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"tt@" + tc.viaA}}},
			"b":  {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"tt@" + tc.viaB}}},
			"tt": {Versions: []string{"1.9", "1.10"}},
		}, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"b\", version = \"1.0\")\n" +
			"bazel_dep(name = \"a\", version = \"1.0\")\nmultiple_version_override(module_name = \"tt\", versions = [\"1.9\", \"1.10\"])\n"}, "tt", nil)
		require.NoError(t, err)
		assert.Equal(t, "tt is required by:\n  m -> a@1.0 -> tt@"+tc.viaA+"\n  m -> b@1.0 -> tt@"+tc.viaB+"\n", out)
	}
}

// diamond: m reaches d through a and b (two shortest paths) and through c and
// e (one longer path).
var diamond = map[string]testutil.TestModule{
	"a": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"d@1.0"}}},
	"b": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"d@1.0"}}},
	"c": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"e@1.0"}}},
	"e": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"d@1.0"}}},
	"d": {Versions: []string{"1.0"}},
}

const diamondModule = "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0\")\nbazel_dep(name = \"b\", version = \"1.0\")\nbazel_dep(name = \"c\", version = \"1.0\")\n"

func TestWhy_PathsAndLimit(t *testing.T) {
	const help = "help: pass --limit=0 to list all\n"
	const head = "d is required by:\n"
	const viaA, viaB, viaC = "  m -> a@1.0 -> d@1.0\n", "  m -> b@1.0 -> d@1.0\n", "  m -> c@1.0 -> e@1.0 -> d@1.0\n"
	tests := []struct {
		name  string
		mode  string
		limit int
		want  string
	}{
		{"shortest, default", PathsShortest, 100, head + viaA + viaB},
		{"shortest, 0", PathsShortest, 0, head + viaA + viaB},
		{"shortest, 1", PathsShortest, 1, head + viaA + "\nnote: more paths exist than the 1 shown for d@1.0\n" + help},
		{"all, default", PathsAll, 100, head + viaA + viaB + viaC},
		{"all, 0", PathsAll, 0, head + viaA + viaB + viaC},
		{"all, 2", PathsAll, 2, head + viaA + viaB + "\nnote: more paths exist than the 2 shown for d@1.0\n" + help},
		{"all, 3", PathsAll, 3, head + viaA + viaB + viaC},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := runWhyOn(t, diamond, map[string]string{"MODULE.bazel": diamondModule}, "d", func() { whyPathMode, whyLimit = tt.mode, tt.limit })
			require.NoError(t, err)
			assert.Equal(t, tt.want, out)
		})
	}
}

// --limit counts the paths to each selected version, so limit 1 lists one
// path to each and names both versions in the note.
func TestWhy_LimitIsPerSelectedVersion(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"ww": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"tt@2.0"}}},
		"xx": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"tt@1.0"}}},
		"yy": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"tt@1.0"}}},
		"zz": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"tt@2.0"}}},
		"tt": {Versions: []string{"1.0", "2.0"}},
	}
	files := map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"ww\", version = \"1.0\")\nbazel_dep(name = \"xx\", version = \"1.0\")\n" +
		"bazel_dep(name = \"yy\", version = \"1.0\")\nbazel_dep(name = \"zz\", version = \"1.0\")\n" +
		"multiple_version_override(module_name = \"tt\", versions = [\"1.0\", \"2.0\"])\n"}

	out, err := runWhyOn(t, mods, files, "tt", func() { whyLimit = 1 })
	require.NoError(t, err)
	assert.Equal(t, "tt is required by:\n  m -> ww@1.0 -> tt@2.0\n  m -> xx@1.0 -> tt@1.0\n\n"+
		"note: more paths exist than the 1 shown for tt@1.0\nnote: more paths exist than the 1 shown for tt@2.0\n"+
		"help: pass --limit=0 to list all\n", out)

	out, err = runWhyOn(t, mods, files, "tt", func() { whyLimit, whyFormat = 1, "json" })
	require.NoError(t, err)
	assert.JSONEq(t, `{"module": "tt", "found": true, "truncated": true, "paths": [["m", "ww@1.0", "tt@2.0"], ["m", "xx@1.0", "tt@1.0"]]}`, out)

	out, err = runWhyOn(t, mods, files, "tt", func() { whyLimit = 2 })
	require.NoError(t, err)
	assert.Equal(t, "tt is required by:\n  m -> ww@1.0 -> tt@2.0\n  m -> xx@1.0 -> tt@1.0\n  m -> yy@1.0 -> tt@1.0\n  m -> zz@1.0 -> tt@2.0\n", out)
}

// why notes selected yanked versions as graph does.
func TestWhy_NotesYankedVersions(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0"}, YankedVersions: map[string]string{"1.0.0": "broken build"}},
	})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0.0\")\n"})
	t.Setenv("USE_BAZEL_VERSION", "")
	t.Setenv(resolve.AllowYankedEnv, "")
	whyFormat, whyPathMode, whyLimit, whyDevDeps, whyBazelVersion = "text", PathsShortest, 100, "include", ""
	var out, stderr bytes.Buffer
	whyCmd.SetOut(&out)
	whyCmd.SetErr(&stderr)
	t.Cleanup(func() { whyCmd.SetOut(os.Stdout); whyCmd.SetErr(os.Stderr) })

	require.NoError(t, whyCmd.RunE(whyCmd, []string{"a"}))

	assert.Contains(t, out.String(), "a@1.0.0")
	assert.Equal(t, "note: 1 selected version is yanked, so a Bazel build fails:\n  a@1.0.0: broken build\n"+yankedHelp, stderr.String())
}

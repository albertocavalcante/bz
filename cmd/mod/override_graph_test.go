package mod

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/testutil"
)

// The overridden module "forked" is absent from the registry, as it would be
// for a git or local override of a module that is not published there.
const graphOverrideRoot = `module(name = "m")
bazel_dep(name = "forked")
bazel_dep(name = "plain", version = "1.0.0")
git_override(module_name = "forked", remote = "https://example.com/f.git", commit = "0123456789abcdef")
`

func setupGraphOverrides(t *testing.T) {
	t.Helper()
	useRegistry(t, map[string]testutil.TestModule{
		"plain": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"leaf@1.0.0"}}},
		"leaf":  {Versions: []string{"1.0.0"}},
	})
	includeWorkspace(t, map[string]string{"MODULE.bazel": graphOverrideRoot})
	graphFormat, graphDepth = "text", 0
	whyFormat, whyPathMode, whyLimit = "text", PathsShortest, 100
	t.Cleanup(func() { graphFormat, whyFormat = "text", "text" })
}

func TestGraph_OverriddenDependencyHasNoInventedEdges(t *testing.T) {
	setupGraphOverrides(t)
	var buf bytes.Buffer
	graphCmd.SetOut(&buf)
	t.Cleanup(func() { graphCmd.SetOut(os.Stdout) })

	require.NoError(t, graphCmd.RunE(graphCmd, nil))
	assert.Equal(t, "m\n├── forked [overridden (git)]\n└── plain@1.0.0\n    └── leaf@1.0.0\n", buf.String())

	buf.Reset()
	graphFormat = "json"
	require.NoError(t, graphCmd.RunE(graphCmd, nil))
	var got GraphOutput
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	require.Len(t, got.Root.Dependencies, 2)
	assert.Equal(t, &GraphNode{Name: "forked", Override: "git"}, got.Root.Dependencies[0])
}

func TestWhy_OverriddenDirectDependencyIsFoundWithoutRegistry(t *testing.T) {
	setupGraphOverrides(t)
	var buf bytes.Buffer
	whyCmd.SetOut(&buf)
	t.Cleanup(func() { whyCmd.SetOut(os.Stdout) })

	require.NoError(t, whyCmd.RunE(whyCmd, []string{"forked"}))
	assert.Equal(t, "forked is a direct dependency\n\nforked is required by:\n  m -> forked\n\n"+
		"note: overridden, so their dependencies were not searched: forked (git)\n", buf.String())
}

func TestWhy_OverriddenModuleIsNotExpandedAndAbsenceIsNotClaimed(t *testing.T) {
	setupGraphOverrides(t)
	var out bytes.Buffer
	whyCmd.SetOut(&out)
	t.Cleanup(func() { whyCmd.SetOut(os.Stdout) })

	const want = `could not determine whether "abseil" is a dependency: 1 overridden dependency was not expanded (forked (git))` + "\n" +
		`note: an overridden module's dependencies come from its override, which bz does not read, so abseil may be required through it` + "\n" +
		`help: run 'bazel mod explain abseil' for the resolved graph`
	require.EqualError(t, whyCmd.RunE(whyCmd, []string{"abseil"}), want)

	whyFormat = "json"
	var stderr bytes.Buffer
	whyCmd.SetErr(&stderr)
	t.Cleanup(func() { whyCmd.SetErr(os.Stderr) })
	out.Reset()
	err := whyCmd.RunE(whyCmd, []string{"abseil"})
	require.Error(t, err)
	assert.True(t, cmdutil.IsAlreadyReported(err))
	assert.Equal(t, "Error: "+want+"\n", stderr.String())
	assert.JSONEq(t, `{"module":"abseil","found":false,"paths":null,"overridden":["forked (git)"]}`, out.String())
}

func TestWhy_PathsStillFoundThroughRegistryDependencies(t *testing.T) {
	setupGraphOverrides(t)
	var buf bytes.Buffer
	whyCmd.SetOut(&buf)
	t.Cleanup(func() { whyCmd.SetOut(os.Stdout) })

	require.NoError(t, whyCmd.RunE(whyCmd, []string{"leaf"}))
	assert.Equal(t, "leaf is required by:\n  m -> plain@1.0.0 -> leaf@1.0.0\n\nnote: overridden, so their dependencies were not searched: forked (git)\n", buf.String())
}

func TestGraphAndWhy_RegistryOverridesAreStillExpanded(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{
		"pinned": {Versions: []string{"1.0.0", "2.0.0"}, Deps: map[string][]string{"2.0.0": {"leaf@1.0.0", "multi@2.0.0"}}},
		"multi":  {Versions: []string{"1.0.0", "2.0.0"}, Deps: map[string][]string{"1.0.0": {"leaf@1.0.0"}}},
		"leaf":   {Versions: []string{"1.0.0"}},
	})
	includeWorkspace(t, map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "pinned", version = "1.0.0")
bazel_dep(name = "multi", version = "1.0.0")
single_version_override(module_name = "pinned", version = "2.0.0")
multiple_version_override(module_name = "multi", versions = ["1.0.0", "2.0.0"])
`})
	graphFormat, graphDepth, whyFormat, whyPathMode, whyLimit = "text", 0, "text", PathsShortest, 100
	var buf bytes.Buffer
	graphCmd.SetOut(&buf)
	whyCmd.SetOut(&buf)
	t.Cleanup(func() { graphCmd.SetOut(os.Stdout); whyCmd.SetOut(os.Stdout) })

	require.NoError(t, graphCmd.RunE(graphCmd, nil))
	assert.Equal(t, "m\n├── multi@1.0.0 [overridden (multiple_version)]\n│   └── leaf@1.0.0\n"+
		"└── pinned@2.0.0 (was 1.0.0) [overridden (single_version)]\n    ├── leaf@1.0.0 (*)\n    └── multi@2.0.0 [overridden (multiple_version)]\n", buf.String())

	buf.Reset()
	require.NoError(t, whyCmd.RunE(whyCmd, []string{"leaf"}))
	assert.Equal(t, "leaf is required by:\n  m -> multi@1.0.0 -> leaf@1.0.0\n  m -> pinned@2.0.0 -> leaf@1.0.0\n", buf.String())
}

func TestGraph_DOTLabelsOverriddenNodes(t *testing.T) {
	setupGraphOverrides(t)
	graphFormat = graphFormatDOT
	var buf bytes.Buffer
	graphCmd.SetOut(&buf)
	t.Cleanup(func() { graphCmd.SetOut(os.Stdout) })

	require.NoError(t, graphCmd.RunE(graphCmd, nil))
	assert.Contains(t, buf.String(), `"m" -> "forked [overridden (git)]";`)
}

func TestWhy_PinnedDirectDependencyShowsThePinnedVersion(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"pinned": {Versions: []string{"1.0.0", "2.0.0"}}})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"pinned\", version = \"1.0.0\")\nsingle_version_override(module_name = \"pinned\", version = \"2.0.0\")\n"})
	whyFormat, whyPathMode, whyLimit = "text", PathsShortest, 100
	var buf bytes.Buffer
	whyCmd.SetOut(&buf)
	t.Cleanup(func() { whyCmd.SetOut(os.Stdout) })

	require.NoError(t, whyCmd.RunE(whyCmd, []string{"pinned"}))
	assert.Equal(t, "pinned is a direct dependency\n\npinned is required by:\n  m -> pinned@2.0.0\n", buf.String())
}

// A multiple_version_override gives a versionless bazel_dep no version, so
// Bazel fails (Discovery.applyOverrides and ModuleFileFunction.getModuleFile,
// Bazel 9.3.3) and bz refuses it before resolution.
const versionlessMultiError = "MODULE.bazel:2:1: bad bazel_dep on module 'multi' with no version. " +
	"Did you forget to specify a version, or a non-registry override?\n" +
	"help: add a version, or override the module with git_override, archive_override, local_path_override " +
	"or a single_version_override that sets version"

func TestGraphAndWhy_VersionlessMultipleVersionOverrideIsNotExpanded(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"multi": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"leaf@1.0.0"}}}, "leaf": {Versions: []string{"1.0.0"}}})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"multi\")\nmultiple_version_override(module_name = \"multi\", versions = [\"1.0.0\", \"2.0.0\"])\n"})
	graphFormat, graphDepth, whyFormat, whyPathMode, whyLimit = "text", 0, "text", PathsShortest, 100
	var buf bytes.Buffer
	graphCmd.SetOut(&buf)
	t.Cleanup(func() { graphCmd.SetOut(os.Stdout) })

	require.EqualError(t, graphCmd.RunE(graphCmd, nil), versionlessMultiError)
	assert.Empty(t, buf.String())

	whyCmd.SetOut(&bytes.Buffer{})
	t.Cleanup(func() { whyCmd.SetOut(os.Stdout) })
	require.EqualError(t, whyCmd.RunE(whyCmd, []string{"leaf"}), versionlessMultiError)
}

func TestGraph_VersionlessOverriddenDependencyIsNeverLookedUp(t *testing.T) {
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	old := cli.Global.Registry
	cli.Global.Registry = srv.URL
	t.Cleanup(func() { cli.Global.Registry = old })
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"multi\")\nmultiple_version_override(module_name = \"multi\", versions = [\"1.0.0\", \"2.0.0\"])\n"})
	graphFormat, graphDepth = "text", 0
	var buf bytes.Buffer
	graphCmd.SetOut(&buf)
	t.Cleanup(func() { graphCmd.SetOut(os.Stdout) })

	require.EqualError(t, graphCmd.RunE(graphCmd, nil), versionlessMultiError)
	assert.Empty(t, buf.String())
	assert.Empty(t, requests, "no registry request for a module with no known version")
}

package mod

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/testutil"
)

const overrideRoot = `module(name = "m")
bazel_dep(name = "pinned", version = "1.0.0")
bazel_dep(name = "gitdep", version = "1.0.0")
bazel_dep(name = "localdep", version = "1.0.0")
bazel_dep(name = "patched", version = "1.0.0")
bazel_dep(name = "included", version = "1.0.0")
bazel_dep(name = "plain", version = "1.0.0")
single_version_override(module_name = "pinned", version = "1.0.0")
git_override(module_name = "gitdep", remote = "https://example.com/g.git", commit = "0123456789abcdef")
local_path_override(module_name = "localdep", path = "../localdep")
single_version_override(module_name = "patched", patches = ["//p:x.patch"], patch_strip = 1)
include("//d:x.MODULE.bazel")
`

func setupOverrideWorkspace(t *testing.T) string {
	t.Helper()
	mods := map[string]testutil.TestModule{}
	for _, n := range []string{"pinned", "gitdep", "localdep", "patched", "included", "plain"} {
		mods[n] = testutil.TestModule{Versions: []string{"1.0.0", "2.0.0"}}
	}
	useRegistry(t, mods)
	return includeWorkspace(t, map[string]string{
		"MODULE.bazel":     overrideRoot,
		"d/x.MODULE.bazel": "archive_override(module_name = \"included\", urls = [\"https://example.com/i.tar.gz\"], integrity = \"sha256-AAAA\")\n",
	})
}

func TestOutdated_OverriddenModulesAreNotComparedWithRegistry(t *testing.T) {
	setupOverrideWorkspace(t)
	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	t.Cleanup(func() { outdatedCmd.SetOut(os.Stdout); outdatedFormat = "text" })

	require.NoError(t, outdatedCmd.RunE(outdatedCmd, nil))
	assert.Equal(t, "Module    Current  Latest  Update\n"+
		"------    -------  ------  ------\n"+
		"pinned    1.0.0    -       overridden (single_version)\n"+
		"gitdep    1.0.0    -       overridden (git)\n"+
		"localdep  1.0.0    -       overridden (local_path)\n"+
		"patched   1.0.0    2.0.0   major\n"+
		"included  1.0.0    -       overridden (archive)\n"+
		"plain     1.0.0    2.0.0   major\n", buf.String())

	buf.Reset()
	outdatedFormat = "json"
	require.NoError(t, outdatedCmd.RunE(outdatedCmd, nil))
	assert.JSONEq(t, `{"total":6,"outdated":2,"failed":0,"dependencies":[
		{"name":"pinned","current":"1.0.0","latest":"","update_type":4,"override":"single_version"},
		{"name":"gitdep","current":"1.0.0","latest":"","update_type":4,"override":"git"},
		{"name":"localdep","current":"1.0.0","latest":"","update_type":4,"override":"local_path"},
		{"name":"patched","current":"1.0.0","latest":"2.0.0","update_type":3},
		{"name":"included","current":"1.0.0","latest":"","update_type":4,"override":"archive"},
		{"name":"plain","current":"1.0.0","latest":"2.0.0","update_type":3}]}`, buf.String())
}

func TestOutdated_FullyOverriddenWorkspaceNeverClaimsUpToDate(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"b": {Versions: []string{"1.0.0", "2.0.0"}}})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"b\", version = \"1.0.0\")\nlocal_path_override(module_name = \"b\", path = \"../b\")\n"})
	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	t.Cleanup(func() { outdatedCmd.SetOut(os.Stdout) })

	require.NoError(t, outdatedCmd.RunE(outdatedCmd, nil))
	assert.Equal(t, "Module  Current  Latest  Update\n------  -------  ------  ------\nb       1.0.0    -       overridden (local_path)\n\nNo verified dependency updates found.\n", buf.String())
}

func TestUpdate_SkipsOverriddenModulesUnlessNamed(t *testing.T) {
	dir := setupOverrideWorkspace(t)
	var out bytes.Buffer
	updateCmd.SetOut(&out)
	t.Cleanup(func() { updateCmd.SetOut(os.Stdout) })

	require.NoError(t, updateCmd.RunE(updateCmd, nil))

	assert.Equal(t, "Skipping pinned: overridden (single_version) at MODULE.bazel:8:1; the bazel_dep version has no effect\n"+
		"Skipping gitdep: overridden (git) at MODULE.bazel:9:1; Bazel does not take it from the registry\n"+
		"Skipping localdep: overridden (local_path) at MODULE.bazel:10:1; Bazel does not take it from the registry\n"+
		"Skipping included: overridden (archive) at d/x.MODULE.bazel:1:1; Bazel does not take it from the registry\n"+
		"Updated patched: 1.0.0 -> 2.0.0 (major)\n"+
		"Updated plain: 1.0.0 -> 2.0.0 (major)\n", out.String())

	assert.Equal(t, strings.NewReplacer(
		`bazel_dep(name = "patched", version = "1.0.0")`, `bazel_dep(name = "patched", version = "2.0.0")`,
		`bazel_dep(name = "plain", version = "1.0.0")`, `bazel_dep(name = "plain", version = "2.0.0")`,
	).Replace(overrideRoot), readRel(t, dir, "MODULE.bazel"))
}

func TestUpdate_OnlyOverriddenModulesNeverClaimsUpToDate(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"b": {Versions: []string{"1.0.0", "2.0.0"}}})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"b\", version = \"1.0.0\")\nlocal_path_override(module_name = \"b\", path = \"../b\")\n"})
	var out bytes.Buffer
	updateCmd.SetOut(&out)
	t.Cleanup(func() { updateCmd.SetOut(os.Stdout) })

	require.NoError(t, updateCmd.RunE(updateCmd, nil))
	assert.Equal(t, "Skipping b: overridden (local_path) at MODULE.bazel:3:1; Bazel does not take it from the registry\nNo verified dependency updates found.\n", out.String())
}

func TestUpdate_NamedOverriddenModuleIsRefusedWithExplanation(t *testing.T) {
	dir := setupOverrideWorkspace(t)
	before := readRel(t, dir, "MODULE.bazel")

	err := updateCmd.RunE(updateCmd, []string{"plain", "pinned"})
	require.EqualError(t, err, "cannot update pinned: it is pinned to 1.0.0 by single_version_override\n"+
		"note: the override is at MODULE.bazel:8:1; Bazel ignores the bazel_dep version for a module pinned this way, so a bump would have no effect\n"+
		"help: change `version` in the single_version_override at MODULE.bazel:8:1; bz does not edit overrides")
	assert.Equal(t, before, readRel(t, dir, "MODULE.bazel"), "nothing is written when a named module is refused")

	err = updateCmd.RunE(updateCmd, []string{"gitdep"})
	require.EqualError(t, err, "cannot update gitdep: it is taken from git_override (0123456789ab), not from the registry\n"+
		"note: the override is at MODULE.bazel:9:1; Bazel ignores the bazel_dep version for an overridden module, so a bump would have no effect\n"+
		"help: update `commit` (or `tag`, `branch`) in the git_override at MODULE.bazel:9:1; bz does not edit overrides")

	err = updateCmd.RunE(updateCmd, []string{"included"})
	require.EqualError(t, err, "cannot update included: it is taken from archive_override (https://example.com/i.tar.gz), not from the registry\n"+
		"note: the override is at d/x.MODULE.bazel:1:1; Bazel ignores the bazel_dep version for an overridden module, so a bump would have no effect\n"+
		"help: update `urls` and `integrity` in the archive_override at d/x.MODULE.bazel:1:1; bz does not edit overrides")
}

func TestUpdate_SingleVersionOverrideWithRegistryIsNotQueried(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"b": {Versions: []string{"1.0.0", "2.0.0"}}})
	const root = "module(name = \"m\")\nbazel_dep(name = \"b\", version = \"1.0.0\")\nsingle_version_override(module_name = \"b\", registry = \"https://example.com/reg\")\n"
	dir := includeWorkspace(t, map[string]string{"MODULE.bazel": root})
	var out bytes.Buffer
	updateCmd.SetOut(&out)
	t.Cleanup(func() { updateCmd.SetOut(os.Stdout) })

	require.NoError(t, updateCmd.RunE(updateCmd, nil))
	assert.Equal(t, "Skipping b: overridden (single_version_registry) at MODULE.bazel:3:1; bz queries only its own registry, not the override's\nNo verified dependency updates found.\n", out.String())

	require.EqualError(t, updateCmd.RunE(updateCmd, []string{"b"}),
		"cannot update b: it is fetched from its own registry https://example.com/reg by single_version_override\n"+
			"note: the override is at MODULE.bazel:3:1; bz queries only its own registry, so it cannot tell what is newer there\n"+
			"help: set the version in bazel_dep by hand; bz does not edit overrides")
	assert.Equal(t, root, readRel(t, dir, "MODULE.bazel"))
}

func TestUpdate_VersionlessDependencyWithOverrideIsSkippedNotRefused(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"b": {Versions: []string{"1.0.0"}}})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"b\")\ngit_override(module_name = \"b\", remote = \"https://example.com/b.git\", commit = \"abc\")\n"})
	var out bytes.Buffer
	updateCmd.SetOut(&out)
	t.Cleanup(func() { updateCmd.SetOut(os.Stdout) })

	require.NoError(t, updateCmd.RunE(updateCmd, []string{"b"}))
	assert.Equal(t, "Skipping b: no version argument in bazel_dep (version is managed elsewhere)\nNo verified dependency updates found.\n", out.String())
}

func TestOverrideNotesDoNotPassRawEscapes(t *testing.T) {
	err := overrideRefusal("b", module.Override{Type: "git", Detail: "tag\x1b[31m", Line: 1, Column: 1}, "MODULE.bazel")
	assert.EqualError(t, err, "cannot update b: it is taken from git_override (\"tag\\x1b[31m\"), not from the registry\n"+
		"note: the override is at MODULE.bazel:1:1; Bazel ignores the bazel_dep version for an overridden module, so a bump would have no effect\n"+
		"help: update `commit` (or `tag`, `branch`) in the git_override at MODULE.bazel:1:1; bz does not edit overrides")
}

func TestOverrideRefusalRedactsRegistryCredentialsAndNamesMVORegistry(t *testing.T) {
	err := overrideRefusal("b", module.Override{Type: "single_version", Registry: "https://user:secret@example.com/reg", Line: 3, Column: 1}, "MODULE.bazel")
	assert.EqualError(t, err, "cannot update b: it is fetched from its own registry https://xxxxx@example.com/reg by single_version_override\n"+
		"note: the override is at MODULE.bazel:3:1; bz queries only its own registry, so it cannot tell what is newer there\n"+
		"help: set the version in bazel_dep by hand; bz does not edit overrides")

	err = overrideRefusal("b", module.Override{Type: "multiple_version", Detail: "1.0.0, 2.0.0", Registry: "https://user:secret@example.com/reg", Line: 3, Column: 1}, "MODULE.bazel")
	assert.EqualError(t, err, "cannot update b: it is resolved by multiple_version_override (1.0.0, 2.0.0) from registry https://xxxxx@example.com/reg\n"+
		"note: the override is at MODULE.bazel:3:1; the module still comes from the registry; dependents move up to the nearest allowed version and a requirement above all of them fails resolution\n"+
		"help: add the new version to `versions` in the multiple_version_override at MODULE.bazel:3:1 and set the bazel_dep version yourself; bz does not edit overrides")
}

func TestOutdated_RegistryOnlySingleVersionOverrideHasItsOwnKind(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"b": {Versions: []string{"1.0.0", "2.0.0"}}})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"b\", version = \"1.0.0\")\nsingle_version_override(module_name = \"b\", registry = \"https://example.com/reg\")\n"})
	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	t.Cleanup(func() { outdatedCmd.SetOut(os.Stdout); outdatedFormat = "text" })

	require.NoError(t, outdatedCmd.RunE(outdatedCmd, nil))
	assert.Equal(t, "Module  Current  Latest  Update\n------  -------  ------  ------\nb       1.0.0    -       overridden (single_version_registry)\n\nNo verified dependency updates found.\n", buf.String())

	buf.Reset()
	outdatedFormat = "json"
	require.NoError(t, outdatedCmd.RunE(outdatedCmd, nil))
	assert.JSONEq(t, `{"total":1,"outdated":0,"failed":0,"dependencies":[{"name":"b","current":"1.0.0","latest":"","update_type":4,"override":"single_version_registry"}]}`, buf.String())
}

func TestOverrideKindDistinguishesPinnedFromRegistryOnly(t *testing.T) {
	assert.Equal(t, "single_version", module.Override{Type: "single_version", Pins: true, Registry: "https://example.com"}.Kind())
	assert.Equal(t, "single_version_registry", module.Override{Type: "single_version", Registry: "https://example.com"}.Kind())
	assert.Equal(t, "single_version", module.Override{Type: "single_version"}.Kind())
}

package mod

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/testutil"
)

const statsOverrideRoot = `module(name = "m")
bazel_dep(name = "plain", version = "1.0.0")
bazel_dep(name = "forked")
bazel_dep(name = "viareg", version = "1.0.0")
bazel_dep(name = "pinned", version = "1.0.0")
bazel_dep(name = "multi", version = "1.0.0")
git_override(module_name = "forked", remote = "https://example.com/f.git", commit = "0123456789abcdef")
single_version_override(module_name = "viareg", registry = "https://example.com/reg")
single_version_override(module_name = "pinned", version = "2.0.0")
multiple_version_override(module_name = "multi", versions = ["1.0.0"])
`

func setupStatsLicensesOverrides(t *testing.T) {
	t.Helper()
	useRegistry(t, map[string]testutil.TestModule{
		"plain":  {Versions: []string{"1.0.0"}, License: "MIT"},
		"viareg": {Versions: []string{"1.0.0"}, License: "MIT"},
		"pinned": {Versions: []string{"1.0.0", "2.0.0"}, License: "Apache-2.0", Deps: map[string][]string{"2.0.0": {"leaf@1.0.0"}}},
		"multi":  {Versions: []string{"1.0.0"}, License: "BSD-3-Clause"},
		"leaf":   {Versions: []string{"1.0.0"}},
	})
	includeWorkspace(t, map[string]string{"MODULE.bazel": statsOverrideRoot})
	statsFormat = "text"
	t.Cleanup(func() { statsFormat = "text" })
}

// Overridden modules count as resolution leaves them: a registry override is
// read from its registry, a version pin raises the module, and a git_override
// counts as a module whose dependencies are unknown.
func TestStats_CountsOverriddenModulesAsResolved(t *testing.T) {
	setupStatsLicensesOverrides(t)
	other := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"viareg": {Versions: []string{"1.0.0"}}})
	root := strings.Replace(statsOverrideRoot, "https://example.com/reg", (&url.URL{Scheme: "file", Path: filepath.ToSlash(other)}).String(), 1)
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(root), 0o644))
	var buf, stderr bytes.Buffer
	statsCmd.SetOut(&buf)
	statsCmd.SetErr(&stderr)
	t.Cleanup(func() { statsCmd.SetOut(os.Stdout); statsCmd.SetErr(os.Stderr) })

	require.NoError(t, statsCmd.RunE(statsCmd, nil))
	assert.Equal(t, "note: 1 module uses git_override or archive_override, which bz does not fetch: forked\n"+
		"  their dependencies are not counted, and other modules may be counted at lower versions than Bazel selects\n", stderr.String())
	assert.Equal(t, "\nDependency Statistics:\n"+
		"  Direct dependencies:               5\n"+
		"  Transitive dependencies:           1\n"+
		"  Total modules:                     6\n"+
		"  Max depth:                         2\n"+
		"  Dev dependencies:                  0\n"+
		"  Overridden, dependencies unknown:  forked (git)\n", buf.String())

	buf.Reset()
	statsFormat = "json"
	require.NoError(t, statsCmd.RunE(statsCmd, nil))
	assert.JSONEq(t, `{"direct_dependencies":5,"transitive_dependencies":1,"total_modules":6,"max_depth":2,"dev_dependencies":0,"overridden":["forked (git)"]}`, buf.String())
}

func TestLicenses_OverriddenRootDependenciesAreReportedApart(t *testing.T) {
	setupStatsLicensesOverrides(t)
	var buf bytes.Buffer
	licensesCmd.SetOut(&buf)
	t.Cleanup(func() { licensesCmd.SetOut(os.Stdout) })

	require.NoError(t, licensesCmd.RunE(licensesCmd, nil))
	assert.Equal(t, "Module  Version  License\n"+
		"------  -------  -------\n"+
		"forked           overridden (git)\n"+
		"multi   1.0.0    BSD-3-Clause\n"+
		"pinned  1.0.0    Apache-2.0\n"+
		"plain   1.0.0    MIT\n"+
		"viareg  1.0.0    overridden (single_version_registry)\n\n"+
		"Summary: 1 Apache-2.0, 1 BSD-3-Clause, 1 MIT\n\n"+
		"overridden: source not from the registry, so no license was read:\n"+
		"  forked (git)\n"+
		"  viareg (single_version_registry)\n", buf.String())

	buf.Reset()
	licensesFormat = "json"
	t.Cleanup(func() { licensesFormat = "text" })
	require.NoError(t, licensesCmd.RunE(licensesCmd, nil))
	assert.JSONEq(t, `{"modules":[
		{"name":"forked","version":"","license":"","override":"git"},
		{"name":"multi","version":"1.0.0","license":"BSD-3-Clause"},
		{"name":"pinned","version":"1.0.0","license":"Apache-2.0"},
		{"name":"plain","version":"1.0.0","license":"MIT"},
		{"name":"viareg","version":"1.0.0","license":"","override":"single_version_registry"}],
		"summary":{"Apache-2.0":1,"BSD-3-Clause":1,"MIT":1},"unchecked":0,"overridden":2}`, buf.String())
}

func TestLicenses_CheckFailsOnOverriddenModulesEvenWithAllowUnknown(t *testing.T) {
	setupStatsLicensesOverrides(t)
	licensesCmd.SetOut(&bytes.Buffer{})
	licensesCheck, licensesAllow, licensesAllowUnknown = true, []string{"MIT", "Apache-2.0", "BSD-3-Clause"}, true
	t.Cleanup(func() {
		licensesCmd.SetOut(os.Stdout)
		licensesCheck, licensesAllow, licensesAllowUnknown = false, nil, false
	})

	err := licensesCmd.RunE(licensesCmd, nil)
	require.EqualError(t, err, "license policy violation: 2 of 5 modules failed the check\n"+
		"  - forked: overridden: source not from the registry\n"+
		"  - viareg@1.0.0: overridden: source not from the registry\n"+
		"help: licenses are read from registry source.json; an overridden module's source is elsewhere, so bz cannot check it; pass --allow-overridden to accept them unchecked")
}

func TestLicenses_AllowOverriddenAcceptsThemAndSaysHowMany(t *testing.T) {
	setupStatsLicensesOverrides(t)
	var buf bytes.Buffer
	licensesCmd.SetOut(&buf)
	licensesCheck, licensesAllow, licensesAllowOverridden = true, []string{"MIT", "Apache-2.0", "BSD-3-Clause"}, true
	t.Cleanup(func() {
		licensesCmd.SetOut(os.Stdout)
		licensesCheck, licensesAllow, licensesAllowOverridden, licensesFormat = false, nil, false, "text"
	})

	require.NoError(t, licensesCmd.RunE(licensesCmd, nil))
	assert.Equal(t, "\u2713 3 of 5 module licenses satisfy the policy; 2 overridden accepted by --allow-overridden\n", buf.String())

	buf.Reset()
	licensesFormat = "json"
	require.NoError(t, licensesCmd.RunE(licensesCmd, nil))
	assert.Contains(t, buf.String(), `"check": {`)
	assert.Contains(t, buf.String(), `"overridden_accepted": 2`)
	assert.Contains(t, buf.String(), `"unknown_accepted": 0`)
}

func TestStatsAndLicenses_VersionlessOverrides(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{
		"multi":  {Versions: []string{"1.0.0"}, License: "MIT"},
		"pinned": {Versions: []string{"2.0.0"}, License: "Apache-2.0", Deps: map[string][]string{"2.0.0": {"leaf@1.0.0"}}},
		"leaf":   {Versions: []string{"1.0.0"}},
	})
	includeWorkspace(t, map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "multi")
bazel_dep(name = "pinned")
multiple_version_override(module_name = "multi", versions = ["1.0.0"])
single_version_override(module_name = "pinned", version = "2.0.0")
`})
	var buf bytes.Buffer
	statsCmd.SetOut(&buf)
	licensesCmd.SetOut(&buf)
	statsFormat = "json"
	t.Cleanup(func() {
		statsCmd.SetOut(os.Stdout)
		licensesCmd.SetOut(os.Stdout)
		statsFormat, licensesFormat = "text", "text"
	})

	// A multiple_version_override does not give a version, so Bazel rejects
	// the versionless bazel_dep, and so does stats.
	require.ErrorContains(t, statsCmd.RunE(statsCmd, nil), "bad bazel_dep on module 'multi' with no version")

	buf.Reset()
	licensesFormat = "json"
	require.NoError(t, licensesCmd.RunE(licensesCmd, nil))
	assert.JSONEq(t, `{"modules":[
		{"name":"multi","version":"","license":"","override":"multiple_version"},
		{"name":"pinned","version":"","license":"Apache-2.0"}],
		"summary":{"Apache-2.0":1},"unchecked":0,"overridden":1}`, buf.String())
}

func TestStats_OverriddenModuleUnderTwoRepoNamesIsListedOnce(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{})
	includeWorkspace(t, map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "forked", repo_name = "one")
bazel_dep(name = "forked", repo_name = "two")
git_override(module_name = "forked", remote = "https://example.com/f.git", commit = "0123456789abcdef")
`})
	var buf bytes.Buffer
	statsCmd.SetOut(&buf)
	statsFormat = "json"
	t.Cleanup(func() { statsCmd.SetOut(os.Stdout); statsFormat = "text" })

	require.NoError(t, statsCmd.RunE(statsCmd, nil))
	assert.JSONEq(t, `{"direct_dependencies":2,"transitive_dependencies":0,"total_modules":1,"max_depth":1,"dev_dependencies":0,"overridden":["forked (git)"]}`, buf.String())
}

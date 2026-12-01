package mod

import (
	"bytes"
	"os"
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
	statsJSON = false
	t.Cleanup(func() { statsJSON = false })
}

func TestStats_OverriddenRootDependenciesAreNotAnalyzed(t *testing.T) {
	setupStatsLicensesOverrides(t)
	var buf bytes.Buffer
	statsCmd.SetOut(&buf)
	t.Cleanup(func() { statsCmd.SetOut(os.Stdout) })

	require.NoError(t, statsCmd.RunE(statsCmd, nil))
	assert.Equal(t, "\nDependency Statistics:\n"+
		"  Direct dependencies:        5\n"+
		"  Transitive dependencies:    1\n"+
		"  Total modules:              4\n"+
		"  Max depth:                  2\n"+
		"  Dev dependencies:           0\n"+
		"  Not analyzed (overridden):  forked (git), viareg (single_version_registry)\n", buf.String())

	buf.Reset()
	statsJSON = true
	require.NoError(t, statsCmd.RunE(statsCmd, nil))
	assert.JSONEq(t, `{"direct_dependencies":5,"transitive_dependencies":1,"total_modules":4,"max_depth":2,"dev_dependencies":0,"overridden":["forked (git)","viareg (single_version_registry)"]}`, buf.String())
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
	licensesJSON = true
	t.Cleanup(func() { licensesJSON = false })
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
	licensesCheck, licensesAllow, licensesAllowUnknown = true, "MIT,Apache-2.0,BSD-3-Clause", true
	t.Cleanup(func() {
		licensesCmd.SetOut(os.Stdout)
		licensesCheck, licensesAllow, licensesAllowUnknown = false, "", false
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
	licensesCheck, licensesAllow, licensesAllowOverridden = true, "MIT,Apache-2.0,BSD-3-Clause", true
	t.Cleanup(func() {
		licensesCmd.SetOut(os.Stdout)
		licensesCheck, licensesAllow, licensesAllowOverridden, licensesJSON = false, "", false, false
	})

	require.NoError(t, licensesCmd.RunE(licensesCmd, nil))
	assert.Equal(t, "\u2713 3 of 5 module licenses satisfy the policy; 2 overridden accepted by --allow-overridden\n", buf.String())

	buf.Reset()
	licensesJSON = true
	require.NoError(t, licensesCmd.RunE(licensesCmd, nil))
	assert.Contains(t, buf.String(), `"check": {`)
	assert.Contains(t, buf.String(), `"overridden_accepted": 2`)
	assert.Contains(t, buf.String(), `"unknown_accepted": 0`)
}

func TestStatsAndLicenses_VersionlessOverridesFollowTheLookupRule(t *testing.T) {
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
	statsJSON = true
	t.Cleanup(func() {
		statsCmd.SetOut(os.Stdout)
		licensesCmd.SetOut(os.Stdout)
		statsJSON, licensesJSON = false, false
	})

	require.NoError(t, statsCmd.RunE(statsCmd, nil))
	assert.JSONEq(t, `{"direct_dependencies":2,"transitive_dependencies":1,"total_modules":2,"max_depth":2,"dev_dependencies":0,"overridden":["multi (multiple_version)"]}`, buf.String())

	buf.Reset()
	licensesJSON = true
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
	statsJSON = true
	t.Cleanup(func() { statsCmd.SetOut(os.Stdout); statsJSON = false })

	require.NoError(t, statsCmd.RunE(statsCmd, nil))
	assert.JSONEq(t, `{"direct_dependencies":2,"transitive_dependencies":0,"total_modules":0,"max_depth":0,"dev_dependencies":0,"overridden":["forked (git)"]}`, buf.String())
}

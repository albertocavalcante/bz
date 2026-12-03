package mod

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/testutil"
	"github.com/albertocavalcante/bz/internal/version"
)

func TestUpdateCmd_UpdatesAllDependencies(t *testing.T) {
	tmpDir := t.TempDir()

	// Setup registry with newer versions available
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go":     {Versions: []string{"0.46.0", "0.48.0", "0.50.1"}},
		"rules_python": {Versions: []string{"0.30.0", "0.31.0", "1.0.0"}},
	})

	// Setup MODULE.bazel with older versions
	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
bazel_dep(name = "rules_python", version = "0.31.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	err := updateCmd.RunE(updateCmd, []string{})
	require.NoError(t, err)

	// Verify output
	output := buf.String()
	assert.Contains(t, output, "rules_go")
	assert.Contains(t, output, "0.46.0")
	assert.Contains(t, output, "0.50.1")
	assert.Contains(t, output, "rules_python")
	assert.Contains(t, output, "0.31.0")
	assert.Contains(t, output, "1.0.0")

	// Verify MODULE.bazel was updated
	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)
	assert.Contains(t, string(content), `bazel_dep(name = "rules_go", version = "0.50.1")`)
	assert.Contains(t, string(content), `bazel_dep(name = "rules_python", version = "1.0.0")`)
}

func TestInvalidRegistryVersionErrorRedactsMalformedCredentials(t *testing.T) {
	const secret = "S3CR3T"
	err := registryUpgradeError("rules_go", "https://user:"+secret+"@", bzconfig.Source{Layer: bzconfig.LayerFlag, Origin: "--registry"}, errors.New("invalid version"))

	assert.NotContains(t, err.Error(), secret)
	assert.Contains(t, err.Error(), "https://<redacted>")
}

func TestUpdateCmd_UpdatesSpecificDependency(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go":     {Versions: []string{"0.46.0", "0.50.1"}},
		"rules_python": {Versions: []string{"0.30.0", "1.0.0"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
bazel_dep(name = "rules_python", version = "0.30.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	// Update only rules_go
	err := updateCmd.RunE(updateCmd, []string{"rules_go"})
	require.NoError(t, err)

	// Verify MODULE.bazel
	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)

	// rules_go should be updated
	assert.Contains(t, string(content), `bazel_dep(name = "rules_go", version = "0.50.1")`)
	// rules_python should remain unchanged
	assert.Contains(t, string(content), `bazel_dep(name = "rules_python", version = "0.30.0")`)
}

func TestUpdateCmd_UpdatesMultipleSpecificDependencies(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go":     {Versions: []string{"0.46.0", "0.50.1"}},
		"rules_python": {Versions: []string{"0.30.0", "1.0.0"}},
		"rules_java":   {Versions: []string{"7.0.0", "8.0.0"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
bazel_dep(name = "rules_python", version = "0.30.0")
bazel_dep(name = "rules_java", version = "7.0.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	// Update rules_go and rules_java, but not rules_python
	err := updateCmd.RunE(updateCmd, []string{"rules_go", "rules_java"})
	require.NoError(t, err)

	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)

	assert.Contains(t, string(content), `bazel_dep(name = "rules_go", version = "0.50.1")`)
	assert.Contains(t, string(content), `bazel_dep(name = "rules_java", version = "8.0.0")`)
	// rules_python should remain unchanged
	assert.Contains(t, string(content), `bazel_dep(name = "rules_python", version = "0.30.0")`)
}

func TestUpdateCmd_DryRun(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.46.0", "0.50.1"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = true
	defer func() { updateDryRun = false }()

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	err := updateCmd.RunE(updateCmd, []string{})
	require.NoError(t, err)

	// Should show what would be updated
	output := buf.String()
	assert.Contains(t, output, "Would update")
	assert.Contains(t, output, "rules_go")
	assert.Contains(t, output, "0.46.0")
	assert.Contains(t, output, "0.50.1")

	// File should be unchanged
	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)
	assert.Contains(t, string(content), `version = "0.46.0"`)
	assert.NotContains(t, string(content), `version = "0.50.1"`)
}

func TestUpdateCmd_AllUpToDate(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.0", "0.50.1"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	err := updateCmd.RunE(updateCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "All dependencies are up to date")
}

func TestUpdateCmd_SkipsBCRDowngrade(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		t.Run(fmt.Sprintf("dry-run=%t", dryRun), func(t *testing.T) {
			useRegistry(t, map[string]testutil.TestModule{
				"a": {Versions: []string{"1.2.3.bcr.9"}},
			})
			const content = "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.2.3.bcr.10\")\n"
			dir := includeWorkspace(t, map[string]string{"MODULE.bazel": content})
			updateDryRun = dryRun
			var out bytes.Buffer
			updateCmd.SetOut(&out)
			t.Cleanup(func() {
				updateDryRun = false
				updateCmd.SetOut(os.Stdout)
			})

			require.NoError(t, updateCmd.RunE(updateCmd, nil))

			assert.Equal(t, content, readRel(t, dir, "MODULE.bazel"))
			assert.NotContains(t, out.String(), "Updated a")
			assert.NotContains(t, out.String(), "Would update a")
			assert.Contains(t, out.String(), "All dependencies are up to date")
		})
	}
}

func TestModCommandsAgreeOnBazelUpgrades(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.2.3.bcr.10", "2.0.0+build", "1.2.3.bcr.8"}, YankedVersions: map[string]string{"2.0.0": "withdrawn"}},
		"b": {Versions: []string{"1.0.0-rc.10", "1.0.0-rc.9"}},
		"c": {Versions: []string{"1.1.0+other"}},
		"d": {Versions: []string{"1.2.0"}},
	})
	const before = `module(name = "m")
bazel_dep(name = "a", version = "1.2.3.bcr.9")
bazel_dep(name = "b", version = "1.0.0-rc.2")
bazel_dep(name = "c", version = "1.1.0+previous")
bazel_dep(name = "d", version = "1.2")
`
	const after = `module(name = "m")
bazel_dep(name = "a", version = "1.2.3.bcr.10")
bazel_dep(name = "b", version = "1.0.0-rc.10")
bazel_dep(name = "c", version = "1.1.0+previous")
bazel_dep(name = "d", version = "1.2.0")
`
	dir := includeWorkspace(t, map[string]string{"MODULE.bazel": before})

	var out bytes.Buffer
	outdatedCmd.SetOut(&out)
	updateCmd.SetOut(&out)
	outdatedFormat = "json"
	t.Cleanup(func() {
		outdatedCmd.SetOut(os.Stdout)
		updateCmd.SetOut(os.Stdout)
		outdatedFormat = "text"
		updateDryRun = false
	})

	require.NoError(t, outdatedCmd.RunE(outdatedCmd, nil))
	var result struct {
		Outdated int           `json:"outdated"`
		Deps     []OutdatedDep `json:"dependencies"`
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &result))
	assert.Equal(t, 3, result.Outdated)
	assert.Equal(t, []OutdatedDep{
		{Name: "a", Current: "1.2.3.bcr.9", Latest: "1.2.3.bcr.10", UpdateType: version.NonSemVer},
		{Name: "b", Current: "1.0.0-rc.2", Latest: "1.0.0-rc.10", UpdateType: version.Patch},
		{Name: "c", Current: "1.1.0+previous", Latest: "1.1.0+other", UpdateType: version.None},
		{Name: "d", Current: "1.2", Latest: "1.2.0", UpdateType: version.NonSemVer},
	}, result.Deps)

	out.Reset()
	updateDryRun = true
	require.NoError(t, updateCmd.RunE(updateCmd, nil))
	assert.Equal(t, before, readRel(t, dir, "MODULE.bazel"))
	assert.Equal(t, "Would update a: 1.2.3.bcr.9 -> 1.2.3.bcr.10 (non-semver)\n"+
		"Would update b: 1.0.0-rc.2 -> 1.0.0-rc.10 (patch)\n"+
		"Would update d: 1.2 -> 1.2.0 (non-semver)\n", out.String())

	out.Reset()
	updateDryRun = false
	require.NoError(t, updateCmd.RunE(updateCmd, nil))
	assert.Equal(t, after, readRel(t, dir, "MODULE.bazel"))
	assert.Equal(t, "Updated a: 1.2.3.bcr.9 -> 1.2.3.bcr.10 (non-semver)\n"+
		"Updated b: 1.0.0-rc.2 -> 1.0.0-rc.10 (patch)\n"+
		"Updated d: 1.2 -> 1.2.0 (non-semver)\n", out.String())
}

func TestUpdateCmd_NoDeps(t *testing.T) {
	tmpDir := t.TempDir()

	moduleContent := `module(name = "test_module", version = "1.0.0")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	err := updateCmd.RunE(updateCmd, []string{})
	require.NoError(t, err)

	assert.Contains(t, buf.String(), "No dependencies found")
}

func TestUpdateCmd_ModuleNotFound(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	// A module that is not a bazel_dep is an error, not an "up to date" success.
	err := updateCmd.RunE(updateCmd, []string{"nonexistent"})

	require.EqualError(t, err, `cannot update "nonexistent": not a bazel_dep in MODULE.bazel`+"\n"+
		"note: nothing was updated\n"+
		"help: run `bz mod list` to see declared dependencies")
	assert.Empty(t, buf.String(), "no \"All dependencies are up to date!\"")
	assert.Equal(t, moduleContent, readRel(t, tmpDir, "MODULE.bazel"))
}

func TestUpdateCmd_ModuleNotInRegistry(t *testing.T) {
	tmpDir := t.TempDir()

	// Setup registry WITHOUT rules_go
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_python": {Versions: []string{"1.0.0"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	t.Cleanup(func() {
		updateDryRun = false
		updateCmd.SetOut(os.Stdout)
	})
	for _, dryRun := range []bool{true, false} {
		buf.Reset()
		updateDryRun = dryRun
		require.NoError(t, updateCmd.RunE(updateCmd, nil))
		assert.Contains(t, buf.String(), "rules_go: error fetching metadata")
		assert.Contains(t, buf.String(), "No verified dependency updates found.")
		assert.NotContains(t, buf.String(), "All dependencies are up to date")
		assert.Equal(t, moduleContent, readRel(t, tmpDir, "MODULE.bazel"))
	}
}

func TestUpdateCmd_NoModuleFile(t *testing.T) {
	tmpDir := t.TempDir()

	t.Chdir(tmpDir)

	updateDryRun = false

	err := updateCmd.RunE(updateCmd, []string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "MODULE.bazel")
}

func TestUpdateCmd_SkipsPrereleases(t *testing.T) {
	tmpDir := t.TempDir()

	// Registry has a prerelease as the highest version
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.46.0", "0.50.1", "0.51.0-rc1"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	err := updateCmd.RunE(updateCmd, []string{})
	require.NoError(t, err)

	// Should update to 0.50.1, not 0.51.0-rc1
	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)
	assert.Contains(t, string(content), `version = "0.50.1"`)
	assert.NotContains(t, string(content), `0.51.0-rc1`)
}

func TestUpdateCmd_PreservesOtherContent(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.46.0", "0.50.1"}},
	})

	moduleContent := `# This is a comment
module(name = "test_module", version = "1.0.0")

# Dependencies
bazel_dep(name = "rules_go", version = "0.46.0")

# Register toolchains
register_toolchains("@rules_go//go:toolchain")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	err := updateCmd.RunE(updateCmd, []string{})
	require.NoError(t, err)

	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)

	// Comments and other content should be preserved
	assert.Contains(t, string(content), "# This is a comment")
	assert.Contains(t, string(content), "# Dependencies")
	assert.Contains(t, string(content), "register_toolchains")
	// Version should be updated
	assert.Contains(t, string(content), `version = "0.50.1"`)
}

func TestUpdateCmd_PreservesDevDependencyFlag(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"gazelle": {Versions: []string{"0.36.0", "0.38.0"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "gazelle", version = "0.36.0", dev_dependency = True)
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	err := updateCmd.RunE(updateCmd, []string{})
	require.NoError(t, err)

	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)

	// Version should be updated but dev_dependency flag preserved
	assert.Contains(t, string(content), `version = "0.38.0"`)
	assert.Contains(t, string(content), "dev_dependency = True")
}

func TestUpdateCmd_MixedFoundAndNotFound(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.46.0", "0.50.1"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
bazel_dep(name = "missing_from_registry", version = "1.0.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	t.Cleanup(func() {
		updateDryRun = false
		updateCmd.SetOut(os.Stdout)
	})
	for _, dryRun := range []bool{true, false} {
		buf.Reset()
		updateDryRun = dryRun

		err := updateCmd.RunE(updateCmd, []string{"rules_go", "nonexistent", "missing_from_registry"})

		require.EqualError(t, err, `cannot update "nonexistent": not a bazel_dep in MODULE.bazel`+"\n"+
			"note: nothing was updated\n"+
			"help: run `bz mod list` to see declared dependencies")
		assert.Empty(t, buf.String())
		assert.Equal(t, moduleContent, readRel(t, tmpDir, "MODULE.bazel"), "one wrong name stops every update")
	}
}

func TestUpdateCmd_SuggestsTheDeclaredModuleForATypo(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"0.46.0", "0.50.1"}}})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"rules_go\", version = \"0.46.0\")\n"})

	err := updateCmd.RunE(updateCmd, []string{"rules_gp", "rules_go@0.50.1"})

	require.EqualError(t, err, `cannot update "rules_gp": not a bazel_dep in MODULE.bazel`+"\n"+
		"note: nothing was updated\n"+
		`help: did you mean "rules_go" instead of "rules_gp"?`)
	assert.Equal(t, "module(name = \"m\")\nbazel_dep(name = \"rules_go\", version = \"0.46.0\")\n", readRel(t, ".", "MODULE.bazel"))
}

func TestUpdateCmd_DryRunSpecificModule(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go":     {Versions: []string{"0.46.0", "0.50.1"}},
		"rules_python": {Versions: []string{"0.30.0", "1.0.0"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
bazel_dep(name = "rules_python", version = "0.30.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = true
	defer func() { updateDryRun = false }()

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	// Dry run for specific module
	err := updateCmd.RunE(updateCmd, []string{"rules_go"})
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "Would update")
	assert.Contains(t, output, "rules_go")
	// rules_python should not be mentioned since we only requested rules_go
	assert.NotContains(t, output, "rules_python")

	// File should be unchanged
	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)
	assert.Contains(t, string(content), `version = "0.46.0"`)
	assert.Contains(t, string(content), `version = "0.30.0"`)
}

func TestUpdateCmd_MultilineBaselDep(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.46.0", "0.50.1"}},
	})

	// bazel_dep with version on the same line but multiline format
	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0", repo_name = "io_bazel_rules_go")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	err := updateCmd.RunE(updateCmd, []string{})
	require.NoError(t, err)

	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)

	// Version should be updated and repo_name preserved
	assert.Contains(t, string(content), `version = "0.50.1"`)
	assert.Contains(t, string(content), `repo_name = "io_bazel_rules_go"`)
}

func TestUpdateCmd_ShowsUpdateType(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go":     {Versions: []string{"0.46.0", "0.50.1"}}, // minor update
		"rules_python": {Versions: []string{"0.30.0", "1.0.0"}},  // major update
		"rules_java":   {Versions: []string{"7.0.0", "7.0.1"}},   // patch update
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
bazel_dep(name = "rules_python", version = "0.30.0")
bazel_dep(name = "rules_java", version = "7.0.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	err := updateCmd.RunE(updateCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	// Should show update types in output
	assert.Contains(t, output, "minor")
	assert.Contains(t, output, "major")
	assert.Contains(t, output, "patch")
}

func TestUpdateCmd_YankedVersionsSkipped(t *testing.T) {
	tmpDir := t.TempDir()

	// Create registry with yanked version using the testutil
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions:       []string{"0.46.0", "0.50.0", "0.50.1"},
			YankedVersions: map[string]string{"0.50.1": "security issue"},
		},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	err := updateCmd.RunE(updateCmd, []string{})
	require.NoError(t, err)

	// Should update to 0.50.0 (not 0.50.1 which is yanked)
	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)
	assert.Contains(t, string(content), `version = "0.50.0"`)
	assert.NotContains(t, string(content), `version = "0.50.1"`)
}

// TestUpdateCmd_RefusesInvalidRegistryVersion: a version string from the
// registry must never reach MODULE.bazel; the run is all-or-nothing.
func TestUpdateCmd_RefusesInvalidRegistryVersion(t *testing.T) {
	tmpDir := t.TempDir()
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0"}},
		"b": {Versions: []string{"1.0.0", "2.0.0"}},
	})
	meta := `{"versions": ["9.9.9\", repo_name = \"evil", "1.0.0"]}`
	require.NoError(t, os.WriteFile(filepath.Join(registryDir, "modules", "a", "metadata.json"), []byte(meta), 0o644))

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "b", version = "1.0.0")
bazel_dep(name = "a", version = "1.0.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))
	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()
	updateDryRun = false

	var buf bytes.Buffer
	updateCmd.SetOut(&buf)
	defer updateCmd.SetOut(os.Stdout)

	want := `cannot update "a": registry returned invalid module version "9.9.9\", repo_name = \"evil": ` +
		`must match RELEASE[-PRERELEASE][+BUILD] using only A-Z, a-z, 0-9, '.', '-' and '+'` + "\n" +
		fmt.Sprintf("  registry: %q, set by flag --registry\n", registryDir) +
		"  note: nothing was written to MODULE.bazel\n" +
		"  help: check the registry's metadata for \"a\", or update the other modules by name: bz mod update <module>"
	for _, dryRun := range []bool{true, false} {
		updateDryRun = dryRun
		require.EqualError(t, updateCmd.RunE(updateCmd, nil), want)
		assert.Empty(t, buf.String())
		assert.Equal(t, moduleContent, readRel(t, tmpDir, "MODULE.bazel"))
	}
}

func TestUpdateCmd_UpdatesToATextFirstVersionAndTheFileStillLoads(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"2.0.0"}},
		"b": {Versions: []string{"snapshot", "2.0.0"}},
	})
	const content = `module(name = "m")
bazel_dep(name = "a", version = "1.0.0")
bazel_dep(name = "b", version = "1.0.0")
`
	dir := includeWorkspace(t, map[string]string{"MODULE.bazel": content})
	var out bytes.Buffer
	updateCmd.SetOut(&out)
	t.Cleanup(func() {
		updateDryRun = false
		updateCmd.SetOut(os.Stdout)
	})
	updateDryRun = false
	require.NoError(t, updateCmd.RunE(updateCmd, nil))
	assert.Equal(t, strings.NewReplacer(`name = "a", version = "1.0.0"`, `name = "a", version = "2.0.0"`, `name = "b", version = "1.0.0"`, `name = "b", version = "snapshot"`).Replace(content),
		readRel(t, dir, "MODULE.bazel"))
	f, err := module.FindAndLoad()
	require.NoError(t, err)
	require.Len(t, f.Deps, 2)
	assert.Equal(t, "snapshot", f.Deps[1].BazelVersion.String())
}

func TestUpdateCmd_DryRunSkipsUneditableDuplicate(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0", "1.1.0"}},
		"c": {Versions: []string{"1.0.0", "1.1.0"}},
	})
	files := map[string]string{
		"MODULE.bazel": "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": `bazel_dep(name = "a", version = "1.0.0")
bazel_dep(name = "a", repo_name = "a2")
bazel_dep(name = "c", version = "1.0.0", repo_name = "first_c")
bazel_dep(name = "c", version = "", repo_name = "second_c")
`,
	}
	dir := includeWorkspace(t, files)
	var out bytes.Buffer
	updateCmd.SetOut(&out)
	t.Cleanup(func() {
		updateDryRun = false
		updateCmd.SetOut(os.Stdout)
	})

	updateDryRun = true
	require.NoError(t, updateCmd.RunE(updateCmd, nil))
	preview := out.String()
	out.Reset()

	updateDryRun = false
	require.NoError(t, updateCmd.RunE(updateCmd, nil))
	assert.Equal(t, out.String(), preview)
	assert.Equal(t, "Skipping a: no version argument in bazel_dep (version is managed elsewhere) [d/x.MODULE.bazel]\n"+
		"Skipping c: no version argument in bazel_dep (version is managed elsewhere) [d/x.MODULE.bazel]\n", preview)
	for name, want := range files {
		assert.Equal(t, want, readRel(t, dir, name), name)
	}
}

func TestUpdateCmd_RefusesToRewriteUnverifiedDuplicateVersions(t *testing.T) {
	tests := []string{"1.2.3.bcr.11", "1.2.3.bcr.10+build"}
	for _, current := range tests {
		t.Run(current, func(t *testing.T) {
			useRegistry(t, map[string]testutil.TestModule{
				"a": {Versions: []string{"1.2.3.bcr.10"}},
				"b": {Versions: []string{"2.0.0"}},
			})
			content := fmt.Sprintf(`module(name = "m")
bazel_dep(name = "b", version = "1.0.0")
bazel_dep(name = "a", version = "1.2.3.bcr.9", repo_name = "first_a")
bazel_dep(name = "a", version = "%s", repo_name = "second_a")
`, current)
			dir := includeWorkspace(t, map[string]string{"MODULE.bazel": content})
			var out bytes.Buffer
			updateCmd.SetOut(&out)
			t.Cleanup(func() {
				updateDryRun = false
				updateCmd.SetOut(os.Stdout)
			})
			for _, dryRun := range []bool{true, false} {
				updateDryRun = dryRun
				err := updateCmd.RunE(updateCmd, nil)
				require.ErrorContains(t, err, "failed to update a: MODULE.bazel:4")
				assert.ErrorContains(t, err, fmt.Sprintf("has version %q, expected %q", current, "1.2.3.bcr.9"))
				assert.Empty(t, out.String())
				assert.Equal(t, content, readRel(t, dir, "MODULE.bazel"))
			}
		})
	}
}

func TestUpdateCmd_ChosenVersion(t *testing.T) {
	tests := []struct {
		name     string
		versions []string
		yanked   map[string]string
		current  string
		args     []string
		want     string // rules_go version in MODULE.bazel afterwards
		wantOut  string
		wantErr  string // %s is the registry as the error quotes it
	}{
		{"moves to the chosen version", []string{"0.46.0", "0.49.0", "0.50.1"}, nil, "0.46.0",
			[]string{"rules_go@0.49.0"}, "0.49.0", "Updated rules_go: 0.46.0 -> 0.49.0 (minor)\n", ""},
		{"chosen and latest together", []string{"0.46.0", "0.49.0", "0.50.1"}, nil, "0.46.0",
			[]string{"rules_go@0.49.0", "rules_python"}, "0.49.0",
			"Updated rules_go: 0.46.0 -> 0.49.0 (minor)\nUpdated rules_python: 0.30.0 -> 1.0.0 (major)\n", ""},
		{"same version", []string{"0.46.0", "0.50.1"}, nil, "0.46.0",
			[]string{"rules_go@0.46.0"}, "0.46.0", "All dependencies are up to date!\n", ""},
		{"not in the registry", []string{"0.46.0", "0.50.1"}, nil, "0.46.0",
			[]string{"rules_go@0.48.0"}, "0.46.0", "",
			"cannot update rules_go to 0.48.0: the registry has no such version\nnote: registry %s, set by flag --registry\nhelp: the nearest newer versions it has are 0.50.1"},
		{"yanked", []string{"0.46.0", "0.49.0"}, map[string]string{"0.49.0": "broken build"}, "0.46.0",
			[]string{"rules_go@0.49.0"}, "0.46.0", "",
			"cannot update rules_go to 0.49.0: the registry yanked it: broken build\nnote: registry %s, set by flag --registry\nhelp: the registry has no usable version newer than 0.46.0"},
		{"yanked under another build spelling", []string{"0.46.0", "0.49.0+bcr.1"}, map[string]string{"0.49.0": "broken build"}, "0.46.0",
			[]string{"rules_go@0.49.0+bcr.1"}, "0.46.0", "",
			"cannot update rules_go to 0.49.0+bcr.1: the registry yanked it: broken build\nnote: registry %s, set by flag --registry\nhelp: the registry has no usable version newer than 0.46.0"},
		{"older than MODULE.bazel", []string{"0.46.0", "0.49.0"}, nil, "0.49.0",
			[]string{"rules_go@0.46.0"}, "0.49.0", "",
			"cannot update rules_go to 0.46.0: it is older than 0.49.0, declared at MODULE.bazel:3:1, and bz mod update does not downgrade\nhelp: set the version at MODULE.bazel:3:1 by hand"},
		{"older in Bazel order, newer as a string", []string{"0.9.0", "0.10.0"}, nil, "0.10.0",
			[]string{"rules_go@0.9.0"}, "0.10.0", "",
			"cannot update rules_go to 0.9.0: it is older than 0.10.0, declared at MODULE.bazel:3:1, and bz mod update does not downgrade\nhelp: set the version at MODULE.bazel:3:1 by hand"},
		{"prerelease of the current version", []string{"1.0.0-rc1", "1.0.0"}, nil, "1.0.0",
			[]string{"rules_go@1.0.0-rc1"}, "1.0.0", "",
			"cannot update rules_go to 1.0.0-rc1: it is older than 1.0.0, declared at MODULE.bazel:3:1, and bz mod update does not downgrade\nhelp: set the version at MODULE.bazel:3:1 by hand"},
		{"named twice", []string{"0.46.0", "0.50.1"}, nil, "0.46.0",
			[]string{"rules_go@0.50.1", "rules_go@0.46.0"}, "0.46.0", "",
			"rules_go is named more than once in the arguments\nhelp: name each module once, with at most one @version"},
		{"malformed argument", []string{"0.46.0"}, nil, "0.46.0",
			[]string{"rules_go@"}, "0.46.0", "",
			"invalid module argument \"rules_go@\": version is missing\nhelp: write <module> or <module>@<version>, for example rules_go@0.50.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
				"rules_go":     {Versions: tt.versions, YankedVersions: tt.yanked},
				"rules_python": {Versions: []string{"0.30.0", "1.0.0"}},
			})
			modulePath := chosenVersionProject(t, `bazel_dep(name = "rules_go", version = "`+tt.current+`")
bazel_dep(name = "rules_python", version = "0.30.0")
`, registryDir)
			var buf bytes.Buffer
			updateCmd.SetOut(&buf)
			t.Cleanup(func() { updateCmd.SetOut(nil) })

			err := updateCmd.RunE(updateCmd, tt.args)

			if tt.wantErr != "" {
				registryURL, _, rerr := cli.Registry()
				require.NoError(t, rerr)
				require.EqualError(t, err, strings.ReplaceAll(tt.wantErr, "%s", strconv.Quote(registryURL)))
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantOut, buf.String())
			rulesPython := "0.30.0"
			if strings.Contains(tt.wantOut, "rules_python") {
				rulesPython = "1.0.0"
			}
			content, err := os.ReadFile(modulePath)
			require.NoError(t, err)
			assert.Equal(t, `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "`+tt.want+`")
bazel_dep(name = "rules_python", version = "`+rulesPython+`")
`, string(content))
		})
	}
}

// chosenVersionProject writes a MODULE.bazel with deps after the module line,
// points the update command at registryDir and returns the file's path.
func chosenVersionProject(t *testing.T, deps, registryDir string) string {
	t.Helper()
	tmpDir := t.TempDir()
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte("module(name = \"test_module\", version = \"1.0.0\")\n\n"+deps), 0o644))
	t.Chdir(tmpDir)
	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })
	updateDryRun = false
	return modulePath
}

func TestUpdateCmd_ChosenVersionForVersionlessDep(t *testing.T) {
	tests := []struct {
		name, deps, wantErr string
	}{
		{"pinned by an override",
			"bazel_dep(name = \"rules_go\")\n\nsingle_version_override(module_name = \"rules_go\", version = \"0.46.0\")\n",
			"cannot update rules_go: it is pinned to 0.46.0 by single_version_override\n" +
				"note: the override is at MODULE.bazel:5:1; Bazel ignores the bazel_dep version for a module pinned this way, so a bump would have no effect\n" +
				"help: change `version` in the single_version_override at MODULE.bazel:5:1; bz does not edit overrides"},
		{"no override",
			"bazel_dep(name = \"rules_go\")\n",
			"cannot update rules_go to 0.50.1: its bazel_dep at MODULE.bazel:3:1 has no version argument to change\n" +
				"help: add version = \"0.50.1\" to that bazel_dep by hand"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"0.46.0", "0.50.1"}}})
			modulePath := chosenVersionProject(t, tt.deps, registryDir)
			before, err := os.ReadFile(modulePath)
			require.NoError(t, err)

			err = updateCmd.RunE(updateCmd, []string{"rules_go@0.50.1"})

			require.EqualError(t, err, tt.wantErr)
			after, err := os.ReadFile(modulePath)
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after))
		})
	}
}

// The registry is named without credentials, query or fragment, which can
// hold tokens.
func TestChosenUpgrade_RegistryIsShownWithoutSecrets(t *testing.T) {
	oldRegistry := cli.Global.Registry
	cli.Global.Registry = "https://user:s3cret@registry.example/bcr"
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })

	_, _, err := chosenUpgrade("rules_go", "0.46.0", "0.48.0", "MODULE.bazel:3:1", &registry.Metadata{Versions: []string{"0.46.0", "0.50.1"}})

	require.EqualError(t, err, "cannot update rules_go to 0.48.0: the registry has no such version\n"+
		`note: registry "https://xxxxx@registry.example/bcr", set by flag --registry`+"\n"+
		"help: the nearest newer versions it has are 0.50.1")
}

// foo@1.1 is available when the registry lists 1.1+a: build metadata does not
// make a different version.
func TestChosenUpgrade_MatchesVersionsIgnoringBuildMetadata(t *testing.T) {
	meta := &registry.Metadata{Versions: []string{"1.0", "1.1+a"}, YankedVersions: map[string]string{"1.1+a": "broken"}}
	_, _, err := chosenUpgrade("foo", "1.0", "1.1", "MODULE.bazel:1:1", meta)
	require.ErrorContains(t, err, "the registry yanked it: broken")

	meta.YankedVersions = nil
	latest, _, err := chosenUpgrade("foo", "1.0", "1.1", "MODULE.bazel:1:1", meta)
	require.NoError(t, err)
	assert.Equal(t, "1.1", latest)
}

// A registry URL in an update message is masked, and its query, fragment and
// non-ASCII bytes are not printed raw.
func TestUpdateMessages_ShowRegistriesThroughDisplayURL(t *testing.T) {
	err := registryUpgradeError("rules_go", "https://user:pw@example.com/rég?token=abc#frag", bzconfig.Source{Layer: bzconfig.LayerFlag, Origin: "--registry"}, errors.New("invalid version"))
	assert.EqualError(t, err, "cannot update \"rules_go\": registry returned invalid version\n"+
		"  registry: \"https://xxxxx@example.com/r%C3%A9g\", set by flag --registry\n"+
		"  note: nothing was written to MODULE.bazel\n"+
		"  help: check the registry's metadata for \"rules_go\", or update the other modules by name: bz mod update <module>")

	single := module.Override{Type: module.OverrideSingleVersion, Registry: "https://user:pw@example.com/rég?token=abc#frag"}
	assert.EqualError(t, overrideRefusal("b", single, "MODULE.bazel"),
		"cannot update b: it is fetched from its own registry https://xxxxx@example.com/r%C3%A9g by single_version_override\n"+
			"note: the override is at "+single.Location("MODULE.bazel")+"; bz queries only its own registry, so it cannot tell what is newer there\n"+
			"help: set the version in bazel_dep by hand; bz does not edit overrides")

	multiple := module.Override{Type: module.OverrideMultipleVersion, Registry: "https://example.com/rég?token=abc#frag"}
	loc := multiple.Location("MODULE.bazel")
	assert.EqualError(t, overrideRefusal("b", multiple, "MODULE.bazel"),
		"cannot update b: it is resolved by multiple_version_override () from registry https://example.com/r%C3%A9g\n"+
			"note: the override is at "+loc+"; the module still comes from the registry; dependents move up to the nearest allowed version and a requirement above all of them fails resolution\n"+
			"help: add the new version to `versions` in the multiple_version_override at "+loc+" and set the bazel_dep version yourself; bz does not edit overrides")
}

package mod

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestOutdatedCmd_AllUpToDate(t *testing.T) {
	tmpDir := t.TempDir()

	// Setup registry with rules_go having only 0.50.1
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.0", "0.50.1"}},
	})

	// Setup MODULE.bazel with current latest version
	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	// Set registry flag
	oldRegistry := registryFlag
	registryFlag = registryDir
	defer func() { registryFlag = oldRegistry }()

	outdatedFormat = "text"

	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	defer outdatedCmd.SetOut(os.Stdout)

	err := outdatedCmd.RunE(outdatedCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "rules_go")
	assert.Contains(t, output, "0.50.1")
	assert.Contains(t, output, "All dependencies are up to date!")
}

func TestOutdatedCmd_HasUpdates(t *testing.T) {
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
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := registryFlag
	registryFlag = registryDir
	defer func() { registryFlag = oldRegistry }()

	outdatedFormat = "text"

	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	defer outdatedCmd.SetOut(os.Stdout)

	err := outdatedCmd.RunE(outdatedCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	// Should show updates
	assert.Contains(t, output, "rules_go")
	assert.Contains(t, output, "0.46.0")
	assert.Contains(t, output, "0.50.1")
	assert.Contains(t, output, "minor")

	assert.Contains(t, output, "rules_python")
	assert.Contains(t, output, "0.31.0")
	assert.Contains(t, output, "1.0.0")
	assert.Contains(t, output, "major")

	// Should NOT say all up to date
	assert.NotContains(t, output, "All dependencies are up to date!")
}

func TestOutdatedCmd_JSONOutput(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.46.0", "0.50.1"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.46.0")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := registryFlag
	registryFlag = registryDir
	defer func() { registryFlag = oldRegistry }()

	outdatedFormat = "json"
	defer func() { outdatedFormat = "text" }()

	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	defer outdatedCmd.SetOut(os.Stdout)

	err := outdatedCmd.RunE(outdatedCmd, []string{})
	require.NoError(t, err)

	// Parse JSON output
	var result struct {
		Total    int `json:"total"`
		Outdated int `json:"outdated"`
		Deps     []struct {
			Name       string `json:"name"`
			Current    string `json:"current"`
			Latest     string `json:"latest"`
			UpdateType int    `json:"update_type"`
		} `json:"dependencies"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &result))

	assert.Equal(t, 1, result.Total)
	assert.Equal(t, 1, result.Outdated)
	assert.Len(t, result.Deps, 1)
	assert.Equal(t, "rules_go", result.Deps[0].Name)
	assert.Equal(t, "0.46.0", result.Deps[0].Current)
	assert.Equal(t, "0.50.1", result.Deps[0].Latest)
}

func TestOutdatedCmd_NoDeps(t *testing.T) {
	tmpDir := t.TempDir()

	moduleContent := `module(name = "test_module", version = "1.0.0")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	outdatedFormat = "text"

	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	defer outdatedCmd.SetOut(os.Stdout)

	err := outdatedCmd.RunE(outdatedCmd, []string{})
	require.NoError(t, err)

	assert.Contains(t, buf.String(), "No dependencies found")
}

func TestOutdatedCmd_ModuleNotInRegistry(t *testing.T) {
	tmpDir := t.TempDir()

	// Setup registry WITHOUT rules_go
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_python": {Versions: []string{"0.31.0"}},
	})

	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := registryFlag
	registryFlag = registryDir
	defer func() { registryFlag = oldRegistry }()

	outdatedFormat = "text"

	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	defer outdatedCmd.SetOut(os.Stdout)

	var stderr bytes.Buffer
	outdatedCmd.SetErr(&stderr)
	defer outdatedCmd.SetErr(os.Stderr)

	err := outdatedCmd.RunE(outdatedCmd, []string{})
	require.Error(t, err)
	assert.Equal(t, "Error: could not check 1 of 1 dependency: rules_go\n"+
		"note: the registry lookup failed, so it may be outdated\n"+
		"help: check --registry and your network connection, then retry (the table above shows each error)\n", stderr.String())

	output := buf.String()
	assert.Contains(t, output, "rules_go")
	assert.Contains(t, output, "error")
}

func TestOutdatedCmd_NoModuleFile(t *testing.T) {
	tmpDir := t.TempDir()

	t.Chdir(tmpDir)

	outdatedFormat = "text"

	err := outdatedCmd.RunE(outdatedCmd, []string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "MODULE.bazel")
}

func TestOutdatedCmd_InvalidRegistryVersionIsReported(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1..0", "2.0.0"}},
	})
	includeWorkspace(t, map[string]string{
		"MODULE.bazel": `module(name = "m")
bazel_dep(name = "a", version = "1.0.0")
`,
	})
	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	outdatedCmd.SetErr(&bytes.Buffer{})
	outdatedFormat = "json"
	t.Cleanup(func() {
		outdatedCmd.SetOut(os.Stdout)
		outdatedCmd.SetErr(os.Stderr)
		outdatedFormat = "text"
	})

	require.Error(t, outdatedCmd.RunE(outdatedCmd, nil))
	var result struct {
		Outdated int           `json:"outdated"`
		Deps     []OutdatedDep `json:"dependencies"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &result))
	assert.Zero(t, result.Outdated)
	require.Len(t, result.Deps, 1)
	assert.Contains(t, result.Deps[0].Error, "invalid module version")

	buf.Reset()
	outdatedFormat = "text"
	require.Error(t, outdatedCmd.RunE(outdatedCmd, nil))
	assert.NotContains(t, buf.String(), "No verified dependency updates found.")
}

func TestOutdatedCmd_RefusesAVersionBazelRejects(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"b": {Versions: []string{"2.0.0"}}})
	includeWorkspace(t, map[string]string{
		"MODULE.bazel": `module(name = "m")
bazel_dep(name = "b", version = "1.0.0-rc_2")
`,
	})
	outdatedCmd.SetOut(&bytes.Buffer{})
	t.Cleanup(func() { outdatedCmd.SetOut(os.Stdout) })

	err := outdatedCmd.RunE(outdatedCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bazel_dep: invalid version for b: bad version 1.0.0-rc_2: does not match version pattern\n  help: a version is RELEASE[-PRERELEASE][+BUILD] using only A-Z, a-z, 0-9, '.', '-' and '+' ('_' is not allowed)")
}

func TestOutdatedCmd_LookupFailureExitsNonZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	for _, asJSON := range []bool{false, true} {
		name := "text"
		if asJSON {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte(`module(name = "demo", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_python", version = "0.31.0")
`), 0o644))
			t.Chdir(dir)

			oldRegistry := registryFlag
			registryFlag = srv.URL
			outdatedFormat = name
			t.Cleanup(func() { registryFlag, outdatedFormat = oldRegistry, "text" })

			var stdout, stderr bytes.Buffer
			outdatedCmd.SetOut(&stdout)
			outdatedCmd.SetErr(&stderr)
			t.Cleanup(func() { outdatedCmd.SetOut(os.Stdout); outdatedCmd.SetErr(os.Stderr) })

			err := outdatedCmd.RunE(outdatedCmd, nil)
			require.Error(t, err)
			assert.True(t, cmdutil.IsAlreadyReported(err))
			where := "the table above shows each error"
			if asJSON {
				where = `each failed entry has an "error" field`
			}
			assert.Equal(t, "Error: could not check 2 of 2 dependencies: rules_go, rules_python\n"+
				"note: the registry lookup failed, so they may be outdated\n"+
				"help: check --registry and your network connection, then retry ("+where+")\n", stderr.String())
			assert.NotContains(t, stdout.String(), "up to date")
			assert.NotContains(t, stdout.String(), "No verified")

			if asJSON {
				var got struct {
					Total  int `json:"total"`
					Failed int `json:"failed"`
					Deps   []struct {
						Name  string `json:"name"`
						Error string `json:"error"`
					} `json:"dependencies"`
				}
				require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
				assert.Equal(t, 2, got.Total)
				assert.Equal(t, 2, got.Failed)
				require.Len(t, got.Deps, 2)
				assert.NotEmpty(t, got.Deps[0].Error)
				assert.NotEmpty(t, got.Deps[1].Error)
			} else {
				assert.Contains(t, stdout.String(), "rules_go")
				assert.Contains(t, stdout.String(), "error")
			}
		})
	}
}

func TestOutdatedCmd_PartialLookupFailureStillFails(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_python": {Versions: []string{"0.31.0"}},
	})
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte(`module(name = "demo", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_python", version = "0.31.0")
`), 0o644))
	t.Chdir(dir)

	oldRegistry := registryFlag
	registryFlag = registryDir
	outdatedFormat = "text"
	t.Cleanup(func() { registryFlag = oldRegistry })

	var stdout, stderr bytes.Buffer
	outdatedCmd.SetOut(&stdout)
	outdatedCmd.SetErr(&stderr)
	t.Cleanup(func() { outdatedCmd.SetOut(os.Stdout); outdatedCmd.SetErr(os.Stderr) })

	require.Error(t, outdatedCmd.RunE(outdatedCmd, nil))
	assert.Contains(t, stderr.String(), "Error: could not check 1 of 2 dependencies: rules_go\n")
	assert.Contains(t, stderr.String(), "so it may be outdated")
	assert.Contains(t, stdout.String(), "rules_python")
	assert.NotContains(t, stdout.String(), "up to date")
}

func TestOutdatedCmd_ReportsATextFirstCurrentVersionAsWritten(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"a": {Versions: []string{"1.0.0", "snapshot+b"}}})
	includeWorkspace(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"snapshot+b\")\n"})
	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	outdatedFormat = "json"
	t.Cleanup(func() { outdatedCmd.SetOut(os.Stdout); outdatedFormat = "text" })

	require.NoError(t, outdatedCmd.RunE(outdatedCmd, nil))
	assert.JSONEq(t, `{"total":1,"outdated":0,"failed":0,"dependencies":[{"name":"a","current":"snapshot+b","latest":"snapshot+b","update_type":0}]}`, buf.String())
}

func TestOutdatedCmd_OfflineSaysSoOnceAndHelpsAccordingly(t *testing.T) {
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)
	tmpDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte("module(name = \"app\", version = \"1.0\")\nbazel_dep(name = \"rules_go\", version = \"0.50.1\")\n"), 0o644))
	t.Chdir(tmpDir)
	t.Setenv("BZ_OFFLINE", "1")
	outdatedJSON = false
	var stdout, stderr bytes.Buffer
	outdatedCmd.SetOut(&stdout)
	outdatedCmd.SetErr(&stderr)
	defer outdatedCmd.SetOut(os.Stdout)
	defer outdatedCmd.SetErr(os.Stderr)

	err := outdatedCmd.RunE(outdatedCmd, []string{})

	require.Error(t, err)
	assert.Contains(t, stdout.String(), "You are in offline mode but 'rules_go' is not cached.\n")
	assert.NotContains(t, stdout.String(), "bcr.bazel.build")
	assert.Equal(t, "Error: could not check 1 of 1 dependency: rules_go\n"+
		"note: offline mode never asks the registry, so it may be outdated\n"+
		"help: rerun without --offline, or with --prefer-offline (the table above shows each error)\n", stderr.String())
}

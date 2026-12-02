package mod

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestInfoCmd_RequiresModuleArg(t *testing.T) {
	err := runInfo(infoCmd, []string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "module argument required")
}

// useRulesGoRegistry points the command at a local registry holding rules_go,
// so these tests do not depend on the network or on the live registry's content.
func useRulesGoRegistry(t *testing.T) {
	t.Helper()
	useRegistry(t, map[string]testutil.TestModule{
		"rules_go":     {Versions: []string{"0.50.0", "0.50.1"}, Deps: map[string][]string{"0.50.1": {"bazel_skylib@1.5.0"}}},
		"bazel_skylib": {Versions: []string{"1.5.0"}},
	})
}

func TestInfoCmd_ShowsMetadataWithoutVersion(t *testing.T) {
	useRulesGoRegistry(t)
	infoFormat = "text"
	var stdout bytes.Buffer
	infoCmd.SetOut(&stdout)

	require.NoError(t, runInfo(infoCmd, []string{"rules_go"}))

	assert.Equal(t, "Name:      rules_go\nLatest:    0.50.1\nVersions:  2 available\n\nRecent versions:\n  0.50.1\n  0.50.0\n", stdout.String())
}

func TestInfoCmd_FetchesFromRegistry(t *testing.T) {
	useRulesGoRegistry(t)
	infoFormat = "text"
	var stdout bytes.Buffer
	infoCmd.SetOut(&stdout)

	require.NoError(t, runInfo(infoCmd, []string{"rules_go@0.50.1"}))

	assert.Equal(t, "Name:     rules_go\nVersion:  0.50.1\n\nDependencies:\n  bazel_skylib@1.5.0\n", stdout.String())
}

func TestInfoCmd_JSONOutput(t *testing.T) {
	useRulesGoRegistry(t)
	infoFormat = "json"
	defer func() { infoFormat = "text" }()
	var stdout bytes.Buffer
	infoCmd.SetOut(&stdout)

	require.NoError(t, runInfo(infoCmd, []string{"rules_go@0.50.1"}))

	assert.Equal(t, "{\n  \"dependencies\": [\n    {\n      \"name\": \"bazel_skylib\",\n      \"version\": \"1.5.0\"\n    }\n  ],\n  \"name\": \"rules_go\",\n  \"version\": \"0.50.1\"\n}\n", stdout.String())
}

func TestInfoCmd_SuggestsModuleOnTypo(t *testing.T) {
	// Create a local test registry
	root := t.TempDir()
	modulesDir := filepath.Join(root, "modules")

	// Create some test modules
	modules := []string{"rules_go", "rules_python", "gazelle"}
	for _, m := range modules {
		dir := filepath.Join(modulesDir, m)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		metaPath := filepath.Join(dir, "metadata.json")
		require.NoError(t, os.WriteFile(metaPath, []byte(`{"versions": ["1.0.0"]}`), 0o644))
	}

	// Save and restore the registry flag
	oldRegistry := registryFlag
	registryFlag = root
	defer func() { registryFlag = oldRegistry }()

	infoFormat = "text"

	var stdout bytes.Buffer
	infoCmd.SetOut(&stdout)

	// Use a typo that's close to "rules_go"
	err := runInfo(infoCmd, []string{"rule_go"})

	// Should return an error
	require.Error(t, err)

	// Error should be ErrModuleNotFound
	assert.True(t, errors.Is(err, registry.ErrModuleNotFound))

	// Error message should contain the module name and suggestion
	assert.Contains(t, err.Error(), `module "rule_go" not found`)
	assert.Contains(t, err.Error(), "Did you mean")
	assert.Contains(t, err.Error(), "rules_go")
}

func TestInfoCmd_ModuleNotFoundWithoutSuggestions(t *testing.T) {
	// Create a local test registry with no similar modules
	root := t.TempDir()
	modulesDir := filepath.Join(root, "modules")

	// Create a module that's very different from the query
	dir := filepath.Join(modulesDir, "totally_different_name")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	metaPath := filepath.Join(dir, "metadata.json")
	require.NoError(t, os.WriteFile(metaPath, []byte(`{"versions": ["1.0.0"]}`), 0o644))

	// Save and restore the registry flag
	oldRegistry := registryFlag
	registryFlag = root
	defer func() { registryFlag = oldRegistry }()

	infoFormat = "text"

	var stdout bytes.Buffer
	infoCmd.SetOut(&stdout)

	// Query for something very different
	err := runInfo(infoCmd, []string{"rules_go"})

	// Should return an error
	require.Error(t, err)

	// Error should be ErrModuleNotFound
	assert.True(t, errors.Is(err, registry.ErrModuleNotFound))

	// Error message should contain the module name but NOT suggestions
	assert.Contains(t, err.Error(), `module "rules_go" not found`)
	assert.NotContains(t, err.Error(), "Did you mean")
}

func TestInfoCmd_DisabledViaConfig(t *testing.T) {
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)

	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	// Create config that disables info command
	configContent := `
[commands]
disabled = ["info"]
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bzconfig.toml"), []byte(configContent), 0o644))

	infoFormat = "text"

	var stdout bytes.Buffer
	infoCmd.SetOut(&stdout)

	err := runInfo(infoCmd, []string{"rules_go"})
	require.Error(t, err)

	// Error message should indicate command is disabled
	errMsg := err.Error()
	assert.Contains(t, errMsg, "info")
	assert.Contains(t, errMsg, "disabled")
}

func TestInfoCmd_OfflineMode(t *testing.T) {
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)

	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	// Set offline mode via environment variable
	t.Setenv("BZ_OFFLINE", "1")

	infoFormat = "text"

	var stdout bytes.Buffer
	infoCmd.SetOut(&stdout)

	err := runInfo(infoCmd, []string{"rules_go"})
	require.Error(t, err)

	// Error should be a network error (cache miss in offline mode)
	// The error contains "offline mode" in its Operation field
	var netErr *registry.NetworkError
	if errors.As(err, &netErr) {
		assert.Contains(t, netErr.Operation, "offline mode")
	} else {
		// If not a network error, check wrapping
		assert.True(t, errors.Is(err, registry.ErrModuleNotFound), "expected network error or module not found")
	}
}

func TestInfoCmd_RejectsMalformedArgument(t *testing.T) {
	err := runInfo(infoCmd, []string{"a@b@c"})
	require.EqualError(t, err, "invalid module argument \"a@b@c\": more than one '@'\n"+
		"help: write <module> or <module>@<version>, for example rules_go@0.50.1")
}

func TestInfoCmd_LatestIsStableAndNotYanked(t *testing.T) {
	root := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions:       []string{"1.10.0", "1.9.0", "37.0-rc3", "1.11.0"},
			YankedVersions: map[string]string{"1.11.0": "bad"},
		},
	})
	oldRegistry, oldFormat := registryFlag, infoFormat
	registryFlag, infoFormat = root, "text"
	defer func() { registryFlag, infoFormat = oldRegistry, oldFormat }()

	var out bytes.Buffer
	infoCmd.SetOut(&out)
	defer infoCmd.SetOut(os.Stdout)

	require.NoError(t, runInfo(infoCmd, []string{"rules_go"}))
	assert.Regexp(t, `Latest:\s+1\.10\.0\n`, out.String())
}

func TestInfoCmd_RecentVersionsFollowBazelOrder(t *testing.T) {
	root := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions:       []string{"1.10.0", "1.2.0", "1.9.0", "1.11.0", "1.3.0", "1.4.0", "1.1.0"},
			YankedVersions: map[string]string{"1.11.0+b": "bad"},
		},
	})
	oldRegistry, oldFormat := registryFlag, infoFormat
	registryFlag, infoFormat = root, "text"
	defer func() { registryFlag, infoFormat = oldRegistry, oldFormat }()

	var out bytes.Buffer
	infoCmd.SetOut(&out)
	defer infoCmd.SetOut(os.Stdout)

	require.NoError(t, runInfo(infoCmd, []string{"rules_go"}))
	assert.Contains(t, out.String(), "Recent versions:\n  1.11.0 (yanked: bad)\n  1.10.0\n  1.9.0\n  1.4.0\n  1.3.0\n")
}

// Registry metadata is untrusted: no control or invisible formatting
// character reaches the terminal.
func TestInfoCmd_EscapesRegistryText(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "modules", "rules_go")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(`{
  "homepage": "https://example.com/\u001b[2J",
  "repository": ["github:a/b\u0007"],
  "versions": ["1.0.0", "1.1.0"],
  "yanked_versions": {"1.1.0": "bad \u001b]8;;https://evil.example\u0007link"},
  "maintainers": [{"name": "Eve\u202e", "email": "e@example.com\u001b[0m"}, {"github": "mal\u001b[2Jory"}]
}`), 0o644))
	oldRegistry, oldFormat := registryFlag, infoFormat
	registryFlag, infoFormat = root, "text"
	t.Cleanup(func() { registryFlag, infoFormat = oldRegistry, oldFormat })
	var out bytes.Buffer
	infoCmd.SetOut(&out)
	t.Cleanup(func() { infoCmd.SetOut(nil) })

	require.NoError(t, runInfo(infoCmd, []string{"rules_go"}))

	assert.Equal(t, "Name:        rules_go\n"+
		`Homepage:    https://example.com/\x1b[2J`+"\n"+
		`Repository:  github:a/b\x07`+"\n"+
		"Latest:      1.0.0\n"+
		"Versions:    2 available\n"+
		"\n"+
		"Recent versions:\n"+
		`  1.1.0 (yanked: bad \x1b]8;;https://evil.example\x07link)`+"\n"+
		"  1.0.0\n"+
		"\n"+
		"Maintainers:\n"+
		`  Eve\u202e <e@example.com\x1b[0m>`+"\n"+
		`  @mal\x1b[2Jory`+"\n", out.String())

	out.Reset()
	infoFormat = "json"
	require.NoError(t, runInfo(infoCmd, []string{"rules_go"}))
	assert.Contains(t, out.String(), `"name": "Eve\u202e"`)
	assert.NotContains(t, out.String(), "\u202e")
}

func TestInfoCmd_SuggestsOnlyValidModuleNames(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"rules_go", "rules_g\x1bo"} {
		dir := filepath.Join(root, "modules", name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(`{"versions": ["1.0.0"]}`), 0o644))
	}
	oldRegistry, oldFormat := registryFlag, infoFormat
	registryFlag, infoFormat = root, "text"
	t.Cleanup(func() { registryFlag, infoFormat = oldRegistry, oldFormat })

	err := runInfo(infoCmd, []string{"rule_go"})

	require.ErrorIs(t, err, registry.ErrModuleNotFound)
	assert.Equal(t, "module \"rule_go\" not found\nDid you mean: rules_go?", err.Error())
}

func TestInfoCmd_ShowsATextFirstDependencyVersion(t *testing.T) {
	root := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"foo":  {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"snap@snapshot"}}},
		"snap": {Versions: []string{"snapshot"}},
	})
	oldRegistry, oldFormat := registryFlag, infoFormat
	registryFlag, infoFormat = root, "text"
	defer func() { registryFlag, infoFormat = oldRegistry, oldFormat }()

	var out bytes.Buffer
	infoCmd.SetOut(&out)
	defer infoCmd.SetOut(os.Stdout)

	require.NoError(t, runInfo(infoCmd, []string{"foo@1.0.0"}))
	assert.Contains(t, out.String(), "Dependencies:\n  snap@snapshot\n")
}

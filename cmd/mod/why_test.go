package mod

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestWhyCmd_DirectDependency(t *testing.T) {
	tmpDir := t.TempDir()

	// Setup registry: rules_go has no deps
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})

	// Setup MODULE.bazel with direct dependency on rules_go
	moduleContent := `module(name = "my_project", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	whyFormat = "text"
	whyPathMode = PathsShortest

	var buf bytes.Buffer
	whyCmd.SetOut(&buf)
	defer whyCmd.SetOut(os.Stdout)

	err := whyCmd.RunE(whyCmd, []string{"rules_go"})
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "rules_go")
	assert.Contains(t, output, "my_project")
	// Direct dependency path: my_project -> rules_go
	assert.Contains(t, output, "direct dependency")
}

func TestWhyCmd_TransitiveDependency(t *testing.T) {
	tmpDir := t.TempDir()

	// Setup registry:
	// rules_go@0.50.1 depends on protobuf@21.7
	// protobuf@21.7 has no deps
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions: []string{"0.50.1"},
			Deps:     map[string][]string{"0.50.1": {"protobuf@21.7"}},
		},
		"protobuf": {Versions: []string{"21.7"}},
	})

	// Setup MODULE.bazel: my_project -> rules_go -> protobuf
	moduleContent := `module(name = "my_project", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	whyFormat = "text"
	whyPathMode = PathsShortest

	var buf bytes.Buffer
	whyCmd.SetOut(&buf)
	defer whyCmd.SetOut(os.Stdout)

	err := whyCmd.RunE(whyCmd, []string{"protobuf"})
	require.NoError(t, err)

	output := buf.String()
	// Should show transitive path: my_project -> rules_go@0.50.1 -> protobuf@21.7
	assert.Contains(t, output, "my_project")
	assert.Contains(t, output, "rules_go")
	assert.Contains(t, output, "protobuf")
}

func TestWhyCmd_MultiplePaths(t *testing.T) {
	tmpDir := t.TempDir()

	// Setup registry:
	// rules_go@0.50.1 depends on protobuf@21.7
	// rules_python@0.35.0 depends on protobuf@21.7
	// protobuf@21.7 has no deps
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions: []string{"0.50.1"},
			Deps:     map[string][]string{"0.50.1": {"protobuf@21.7"}},
		},
		"rules_python": {
			Versions: []string{"0.35.0"},
			Deps:     map[string][]string{"0.35.0": {"protobuf@21.7"}},
		},
		"protobuf": {Versions: []string{"21.7"}},
	})

	// Setup MODULE.bazel: my_project depends on both rules_go and rules_python
	moduleContent := `module(name = "my_project", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_python", version = "0.35.0")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	whyFormat = "text"
	whyPathMode = PathsAll

	var buf bytes.Buffer
	whyCmd.SetOut(&buf)
	defer whyCmd.SetOut(os.Stdout)

	err := whyCmd.RunE(whyCmd, []string{"protobuf"})
	require.NoError(t, err)

	output := buf.String()
	// Should show both paths
	assert.Contains(t, output, "rules_go")
	assert.Contains(t, output, "rules_python")
	assert.Contains(t, output, "protobuf")
}

func TestWhyCmd_NotADependency(t *testing.T) {
	tmpDir := t.TempDir()

	// Setup registry with rules_go only
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})

	// Setup MODULE.bazel with rules_go only
	moduleContent := `module(name = "my_project", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	whyFormat = "text"
	whyPathMode = PathsShortest

	var buf bytes.Buffer
	whyCmd.SetOut(&buf)
	defer whyCmd.SetOut(os.Stdout)

	err := whyCmd.RunE(whyCmd, []string{"rules_gp"})
	require.EqualError(t, err, "\"rules_gp\" is not a dependency of my_project\n"+
		"help: did you mean rules_go?\n"+
		"help: run 'bz mod list' to see the declared dependencies")
	assert.Empty(t, buf.String())
}

func TestWhyCmd_JSONOutput(t *testing.T) {
	tmpDir := t.TempDir()

	// Setup registry with transitive dep
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions: []string{"0.50.1"},
			Deps:     map[string][]string{"0.50.1": {"protobuf@21.7"}},
		},
		"protobuf": {Versions: []string{"21.7"}},
	})

	moduleContent := `module(name = "my_project", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	whyFormat = "json"
	whyPathMode = PathsShortest
	defer func() { whyFormat = "text" }()

	var buf bytes.Buffer
	whyCmd.SetOut(&buf)
	defer whyCmd.SetOut(os.Stdout)

	err := whyCmd.RunE(whyCmd, []string{"protobuf"})
	require.NoError(t, err)

	// Parse JSON output
	var result struct {
		Module string     `json:"module"`
		Found  bool       `json:"found"`
		Paths  [][]string `json:"paths"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &result))

	assert.Equal(t, "protobuf", result.Module)
	assert.True(t, result.Found)
	assert.NotEmpty(t, result.Paths)
	// First path should be: my_project -> rules_go@0.50.1 -> protobuf@21.7
	assert.Len(t, result.Paths[0], 3)
}

func TestWhyCmd_JSONOutput_NotFound(t *testing.T) {
	tmpDir := t.TempDir()

	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})

	moduleContent := `module(name = "my_project", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	whyFormat = "json"
	whyPathMode = PathsShortest
	defer func() { whyFormat = "text" }()

	var buf bytes.Buffer
	whyCmd.SetOut(&buf)
	defer whyCmd.SetOut(os.Stdout)

	var stderr bytes.Buffer
	whyCmd.SetErr(&stderr)
	defer whyCmd.SetErr(os.Stderr)

	err := whyCmd.RunE(whyCmd, []string{"nonexistent"})
	require.Error(t, err)
	assert.True(t, cmdutil.IsAlreadyReported(err))
	assert.Equal(t, "Error: \"nonexistent\" is not a dependency of my_project\n"+
		"help: run 'bz mod list' to see the declared dependencies\n", stderr.String())

	var result struct {
		Module string     `json:"module"`
		Found  bool       `json:"found"`
		Paths  [][]string `json:"paths"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &result))

	assert.Equal(t, "nonexistent", result.Module)
	assert.False(t, result.Found)
	assert.Empty(t, result.Paths)
}

func TestWhyCmd_NoModuleFile(t *testing.T) {
	tmpDir := t.TempDir()

	t.Chdir(tmpDir)

	whyFormat = "text"

	err := whyCmd.RunE(whyCmd, []string{"protobuf"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "MODULE.bazel")
}

func TestWhyCmd_RequiresExactlyOneModule(t *testing.T) {
	require.EqualError(t, whyCmd.Args(whyCmd, nil),
		"missing module: \"mod why\" takes one module name\nhelp: for example bz mod why protobuf")
	require.EqualError(t, whyCmd.Args(whyCmd, []string{"a", "b"}),
		"unexpected argument \"b\": \"mod why\" takes one module name\nhelp: run 'mod why --help' for usage")
	require.NoError(t, whyCmd.Args(whyCmd, []string{"a"}))
}

func TestWhyCmd_DeepTransitiveDependency(t *testing.T) {
	tmpDir := t.TempDir()

	// Setup registry with a deeper dependency chain:
	// rules_go@0.50.1 -> bazel_skylib@1.5.0 -> platforms@0.0.7
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions: []string{"0.50.1"},
			Deps:     map[string][]string{"0.50.1": {"bazel_skylib@1.5.0"}},
		},
		"bazel_skylib": {
			Versions: []string{"1.5.0"},
			Deps:     map[string][]string{"1.5.0": {"platforms@0.0.7"}},
		},
		"platforms": {Versions: []string{"0.0.7"}},
	})

	moduleContent := `module(name = "my_project", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(moduleContent), 0o644))

	t.Chdir(tmpDir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	defer func() { cli.Global.Registry = oldRegistry }()

	whyFormat = "text"
	whyPathMode = PathsShortest

	var buf bytes.Buffer
	whyCmd.SetOut(&buf)
	defer whyCmd.SetOut(os.Stdout)

	err := whyCmd.RunE(whyCmd, []string{"platforms"})
	require.NoError(t, err)

	output := buf.String()
	// Should show full path: my_project -> rules_go@0.50.1 -> bazel_skylib@1.5.0 -> platforms@0.0.7
	assert.Contains(t, output, "my_project")
	assert.Contains(t, output, "rules_go")
	assert.Contains(t, output, "bazel_skylib")
	assert.Contains(t, output, "platforms")
}

// A module the registry cannot serve fails resolution, as in Bazel, for
// every target: no path is reported from a partial graph.
func TestWhyCmd_MissingModuleFailsResolution(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions: []string{"0.50.1"},
			Deps:     map[string][]string{"0.50.1": {"protobuf@21.7"}},
		},
		"protobuf": {Versions: []string{"21.7"}},
		"gazelle":  {Versions: []string{"0.38.0"}},
	})
	require.NoError(t, os.Remove(filepath.Join(registryDir, "modules", "gazelle", "0.38.0", "MODULE.bazel")))
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte(`module(name = "my_project", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "gazelle", version = "0.38.0")
`), 0o644))
	t.Chdir(dir)
	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	whyFormat, whyPathMode, whyLimit = "text", PathsShortest, 100
	t.Cleanup(func() { cli.Global.Registry, whyFormat = oldRegistry, "text" })
	var out bytes.Buffer
	whyCmd.SetOut(&out)
	defer whyCmd.SetOut(os.Stdout)

	for _, target := range []string{"protobuf", "abseil"} {
		err := whyCmd.RunE(whyCmd, []string{target})
		require.EqualError(t, err, `module "gazelle@0.38.0" is not in registry `+registryDir+"\n"+
			"help: check its version in "+filepath.Join(dir, "MODULE.bazel")+", or in the module that requires it", target)
	}
	assert.Empty(t, out.String())
}

func TestWhyCmd_SuggestsTransitiveModules(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}, Deps: map[string][]string{"0.50.1": {"protobuf@21.7"}}},
		"protobuf": {Versions: []string{"21.7"}},
	})
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte("module(name = \"p\")\nbazel_dep(name = \"rules_go\", version = \"0.50.1\")\n"), 0o644))
	t.Chdir(dir)
	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	whyFormat, whyPathMode, whyLimit = "text", PathsShortest, 100
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })

	err := whyCmd.RunE(whyCmd, []string{"protobu"})
	require.EqualError(t, err, "\"protobu\" is not a dependency of p\nhelp: did you mean protobuf?\nhelp: run 'bz mod list' to see the declared dependencies")
}

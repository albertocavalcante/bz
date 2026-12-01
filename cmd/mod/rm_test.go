package mod

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRmCmd_RemovesSingleDependency(t *testing.T) {
	tmpDir := t.TempDir()
	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_python", version = "0.35.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	err := os.WriteFile(modulePath, []byte(moduleContent), 0o644)
	require.NoError(t, err)

	t.Chdir(tmpDir)

	rmDryRun = false

	err = rmCmd.RunE(rmCmd, []string{"rules_go"})
	require.NoError(t, err)

	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)

	assert.NotContains(t, string(content), "rules_go")
	assert.Contains(t, string(content), "rules_python")
	assert.Contains(t, string(content), "test_module")
}

func TestRmCmd_RemovesMultipleDependencies(t *testing.T) {
	tmpDir := t.TempDir()
	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_python", version = "0.35.0")
bazel_dep(name = "rules_java", version = "7.0.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	err := os.WriteFile(modulePath, []byte(moduleContent), 0o644)
	require.NoError(t, err)

	t.Chdir(tmpDir)

	rmDryRun = false

	err = rmCmd.RunE(rmCmd, []string{"rules_go", "rules_python"})
	require.NoError(t, err)

	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)

	assert.NotContains(t, string(content), "rules_go")
	assert.NotContains(t, string(content), "rules_python")
	assert.Contains(t, string(content), "rules_java")
}

func TestRmCmd_FailsOnNotFound(t *testing.T) {
	tmpDir := t.TempDir()
	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	err := os.WriteFile(modulePath, []byte(moduleContent), 0o644)
	require.NoError(t, err)

	t.Chdir(tmpDir)

	rmDryRun = false

	// Capture output
	var buf bytes.Buffer
	rmCmd.SetOut(&buf)
	defer rmCmd.SetOut(os.Stdout)

	err = rmCmd.RunE(rmCmd, []string{"nonexistent"})
	require.EqualError(t, err, "cannot remove \"nonexistent\": not a bazel_dep in MODULE.bazel\n"+
		"note: nothing was removed\n"+
		"help: run `bz mod list` to see declared dependencies")

	// File should be unchanged
	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)
	assert.Contains(t, string(content), "rules_go")
}

func TestRmCmd_DryRun(t *testing.T) {
	tmpDir := t.TempDir()
	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	err := os.WriteFile(modulePath, []byte(moduleContent), 0o644)
	require.NoError(t, err)

	t.Chdir(tmpDir)

	rmDryRun = true
	defer func() { rmDryRun = false }()

	var buf bytes.Buffer
	rmCmd.SetOut(&buf)
	defer rmCmd.SetOut(os.Stdout)

	err = rmCmd.RunE(rmCmd, []string{"rules_go"})
	require.NoError(t, err)

	assert.Contains(t, buf.String(), "Would remove")
	assert.Contains(t, buf.String(), "rules_go")

	// File should be unchanged
	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)
	assert.Contains(t, string(content), "rules_go")
}

func TestRmCmd_RemovesDevDependency(t *testing.T) {
	tmpDir := t.TempDir()
	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "gazelle", version = "0.38.0", dev_dependency = True)
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	err := os.WriteFile(modulePath, []byte(moduleContent), 0o644)
	require.NoError(t, err)

	t.Chdir(tmpDir)

	rmDryRun = false

	err = rmCmd.RunE(rmCmd, []string{"gazelle"})
	require.NoError(t, err)

	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)

	assert.NotContains(t, string(content), "gazelle")
	assert.Contains(t, string(content), "rules_go")
}

func TestRmCmd_NoModuleFile(t *testing.T) {
	tmpDir := t.TempDir()

	t.Chdir(tmpDir)

	rmDryRun = false

	err := rmCmd.RunE(rmCmd, []string{"rules_go"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "MODULE.bazel")
}

func TestRmCmd_MixedFoundAndNotFoundRemovesNothing(t *testing.T) {
	tmpDir := t.TempDir()
	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_python", version = "0.35.0")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	err := os.WriteFile(modulePath, []byte(moduleContent), 0o644)
	require.NoError(t, err)

	t.Chdir(tmpDir)

	rmDryRun = false

	var buf bytes.Buffer
	rmCmd.SetOut(&buf)
	defer rmCmd.SetOut(os.Stdout)

	// Remove one that exists and one that doesn't
	err = rmCmd.RunE(rmCmd, []string{"rules_go", "nonexistent"})
	require.EqualError(t, err, "cannot remove \"nonexistent\": not a bazel_dep in MODULE.bazel\n"+
		"note: nothing was removed\n"+
		"help: run `bz mod list` to see declared dependencies")

	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)
	assert.Equal(t, moduleContent, string(content))
}

func TestRmCmd_EmptyDepsAfterRemoval(t *testing.T) {
	tmpDir := t.TempDir()
	moduleContent := `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	err := os.WriteFile(modulePath, []byte(moduleContent), 0o644)
	require.NoError(t, err)

	t.Chdir(tmpDir)

	rmDryRun = false

	err = rmCmd.RunE(rmCmd, []string{"rules_go"})
	require.NoError(t, err)

	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)

	// Should still have module declaration
	assert.Contains(t, string(content), "test_module")
	assert.NotContains(t, string(content), "rules_go")
}

func TestRmCmd_PreservesOtherContent(t *testing.T) {
	tmpDir := t.TempDir()
	moduleContent := `# This is a comment
module(name = "test_module", version = "1.0.0")

# Dependencies
bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_python", version = "0.35.0")

# Register toolchains
register_toolchains("@rules_go//go:toolchain")
`
	modulePath := filepath.Join(tmpDir, "MODULE.bazel")
	err := os.WriteFile(modulePath, []byte(moduleContent), 0o644)
	require.NoError(t, err)

	t.Chdir(tmpDir)

	rmDryRun = false

	err = rmCmd.RunE(rmCmd, []string{"rules_go"})
	require.NoError(t, err)

	content, err := os.ReadFile(modulePath)
	require.NoError(t, err)

	// Comments and other content should be preserved
	assert.Contains(t, string(content), "# This is a comment")
	assert.Contains(t, string(content), "# Dependencies")
	assert.Contains(t, string(content), "register_toolchains")
	// The bazel_dep line for rules_go should be gone
	assert.NotContains(t, string(content), `bazel_dep(name = "rules_go"`)
	// But other references (like in register_toolchains) are preserved
	assert.Contains(t, string(content), "@rules_go//go:toolchain")
	assert.Contains(t, string(content), "rules_python")
}

func TestRmCmd_NotFoundMessages(t *testing.T) {
	const moduleContent = `module(name = "test_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	tests := []struct {
		name   string
		args   []string
		dryRun bool
		want   string
	}{
		{
			name: "version suffix points at the declared name",
			args: []string{"rules_go@0.50.1"},
			want: "cannot remove \"rules_go@0.50.1\": not a bazel_dep in MODULE.bazel\n" +
				"note: nothing was removed\n" +
				"help: did you mean \"rules_go\" instead of \"rules_go@0.50.1\"? Name the module without a version",
		},
		{
			name: "typo suggests the declared name",
			args: []string{"rule_go"},
			want: "cannot remove \"rule_go\": not a bazel_dep in MODULE.bazel\n" +
				"note: nothing was removed\n" +
				"help: did you mean \"rules_go\" instead of \"rule_go\"?",
		},
		{
			name: "case difference suggests the declared name",
			args: []string{"Rules_go"},
			want: "cannot remove \"Rules_go\": not a bazel_dep in MODULE.bazel\n" +
				"note: nothing was removed\n" +
				"help: did you mean \"rules_go\" instead of \"Rules_go\"?",
		},
		{
			name: "each hint gets its own help line",
			args: []string{"rule_go", "Rules_go@1"},
			want: "cannot remove \"rule_go\", \"Rules_go@1\": not a bazel_dep in MODULE.bazel\n" +
				"note: nothing was removed\n" +
				"help: did you mean \"rules_go\" instead of \"rule_go\"?\n" +
				"help: did you mean \"rules_go\" instead of \"Rules_go@1\"? Name the module without a version",
		},
		{
			name: "unsuggested name keeps the list help",
			args: []string{"rule_go", "zzz_unrelated"},
			want: "cannot remove \"rule_go\", \"zzz_unrelated\": not a bazel_dep in MODULE.bazel\n" +
				"note: nothing was removed\n" +
				"help: did you mean \"rules_go\" instead of \"rule_go\"?\n" +
				"help: run `bz mod list` to see declared dependencies",
		},
		{
			name:   "dry run also fails",
			args:   []string{"nonexistent"},
			dryRun: true,
			want: "cannot remove \"nonexistent\": not a bazel_dep in MODULE.bazel\n" +
				"note: nothing was removed\n" +
				"help: run `bz mod list` to see declared dependencies",
		},
		{
			name: "repeated names are listed once",
			args: []string{"nonexistent", "nonexistent", "other"},
			want: "cannot remove \"nonexistent\", \"other\": not a bazel_dep in MODULE.bazel\n" +
				"note: nothing was removed\n" +
				"help: run `bz mod list` to see declared dependencies",
		},
		{
			name: "control bytes are escaped",
			args: []string{"\x1b[31mred"},
			want: "cannot remove \"\\x1b[31mred\": not a bazel_dep in MODULE.bazel\n" +
				"note: nothing was removed\n" +
				"help: run `bz mod list` to see declared dependencies",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			modulePath := filepath.Join(tmpDir, "MODULE.bazel")
			require.NoError(t, os.WriteFile(modulePath, []byte(moduleContent), 0o644))
			t.Chdir(tmpDir)
			rmDryRun = tt.dryRun
			defer func() { rmDryRun = false }()

			err := rmCmd.RunE(rmCmd, tt.args)
			require.EqualError(t, err, tt.want)

			got, rerr := os.ReadFile(modulePath)
			require.NoError(t, rerr)
			assert.Equal(t, moduleContent, string(got))
		})
	}
}

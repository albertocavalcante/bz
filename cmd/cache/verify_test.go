package cache

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/registry"
)

// resetVerifyCmd resets the verify command state for testing.
func resetVerifyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           verifyCmd.Use,
		Short:         verifyCmd.Short,
		Long:          verifyCmd.Long,
		RunE:          runVerify,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmdutil.AddFormatFlag(cmd, &verifyFormat)
	cmd.Flags().StringVar(&verifyCacheDir, "cache-dir", "", "Cache directory (default: ~/.cache/bz)")
	return cmd
}

func TestVerifyCmd_Help(t *testing.T) {
	verifyFormat = "text"
	cmd := resetVerifyCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--help"})

	err := cmd.Execute()
	assert.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "verify")
	assert.Contains(t, output, "cache")
}

func TestVerifyCmd_CompleteCache(t *testing.T) {
	// Create a temporary project with MODULE.bazel
	projectDir := t.TempDir()
	moduleBazelPath := filepath.Join(projectDir, "MODULE.bazel")
	moduleBazelContent := `module(name = "test_project", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
`
	require.NoError(t, os.WriteFile(moduleBazelPath, []byte(moduleBazelContent), 0o644))

	// Create cache with the required module
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 100)

	// Change to project directory
	t.Chdir(projectDir)

	verifyFormat = "text"
	cmd := resetVerifyCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir})

	err := cmd.Execute()
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "rules_go@0.50.1")
	assert.Contains(t, output, "COMPLETE")
}

func TestVerifyCmd_IncompleteCache(t *testing.T) {
	// Create a temporary project with MODULE.bazel
	projectDir := t.TempDir()
	moduleBazelPath := filepath.Join(projectDir, "MODULE.bazel")
	moduleBazelContent := `module(name = "test_project", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "gazelle", version = "0.38.0")
`
	require.NoError(t, os.WriteFile(moduleBazelPath, []byte(moduleBazelContent), 0o644))

	// Create cache with only one of the required modules
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 100)
	// gazelle is missing!

	// Change to project directory
	t.Chdir(projectDir)

	verifyFormat = "text"
	cmd := resetVerifyCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir})

	err := cmd.Execute()
	assert.Error(t, err) // Should return error for incomplete cache

	output := stdout.String()
	assert.Contains(t, output, "rules_go@0.50.1")
	assert.Contains(t, output, "gazelle@0.38.0")
	assert.Contains(t, output, "missing")
	assert.Contains(t, output, "INCOMPLETE")
}

func TestVerifyCmd_JSONOutput(t *testing.T) {
	// Create a temporary project with MODULE.bazel
	projectDir := t.TempDir()
	moduleBazelPath := filepath.Join(projectDir, "MODULE.bazel")
	moduleBazelContent := `module(name = "test_project", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
`
	require.NoError(t, os.WriteFile(moduleBazelPath, []byte(moduleBazelContent), 0o644))

	// Create cache with the required module
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 100)

	// Change to project directory
	t.Chdir(projectDir)

	verifyFormat = "text"
	cmd := resetVerifyCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--format=json"})

	err := cmd.Execute()
	require.NoError(t, err)

	// Parse JSON output
	var result verifyResult
	err = json.Unmarshal(stdout.Bytes(), &result)
	require.NoError(t, err)

	assert.True(t, result.Complete)
	assert.Equal(t, 1, result.Cached)
	assert.Equal(t, 0, result.Missing)
}

func TestVerifyCmd_JSONOutputIncomplete(t *testing.T) {
	// Create a temporary project with MODULE.bazel
	projectDir := t.TempDir()
	moduleBazelPath := filepath.Join(projectDir, "MODULE.bazel")
	moduleBazelContent := `module(name = "test_project", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "gazelle", version = "0.38.0")
`
	require.NoError(t, os.WriteFile(moduleBazelPath, []byte(moduleBazelContent), 0o644))

	// Create cache with only one of the required modules
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 100)

	// Change to project directory
	t.Chdir(projectDir)

	verifyFormat = "text"
	cmd := resetVerifyCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--format=json"})

	err := cmd.Execute()
	assert.Error(t, err)

	// Parse JSON output
	var result verifyResult
	err = json.Unmarshal(stdout.Bytes(), &result)
	require.NoError(t, err)

	assert.False(t, result.Complete)
	assert.Equal(t, 1, result.Cached)
	assert.Equal(t, 1, result.Missing)
	assert.Contains(t, result.MissingModules, "gazelle@0.38.0")
}

func TestVerifyCmd_MalformedCachedModuleIsIncomplete(t *testing.T) {
	projectDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "MODULE.bazel"), []byte(`module(name = "test_project", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
`), 0o644))

	cacheDir := t.TempDir()
	modulePath := filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "MODULE.bazel")
	require.NoError(t, os.MkdirAll(filepath.Dir(modulePath), 0o755))
	require.NoError(t, os.WriteFile(modulePath, []byte("bazel_dep("), 0o644))

	t.Chdir(projectDir)
	verifyFormat = "text"
	cmd := resetVerifyCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--format=json"})

	err := cmd.Execute()
	require.Error(t, err)
	var result verifyResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	assert.False(t, result.Complete)
	assert.Equal(t, []string{"rules_go@0.50.1"}, result.MissingModules)
}

func TestReadCachedModuleBazel_RejectsModulesSymlink(t *testing.T) {
	cacheDir := t.TempDir()
	externalModules := t.TempDir()
	modulePath := filepath.Join(externalModules, "rules_go", "0.50.1", "MODULE.bazel")
	require.NoError(t, os.MkdirAll(filepath.Dir(modulePath), 0o755))
	require.NoError(t, os.WriteFile(modulePath, []byte(`module(name = "rules_go", version = "0.50.1")`), 0o644))
	if err := os.Symlink(externalModules, filepath.Join(cacheDir, "modules")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	_, err := registry.NewCacheRegistry(cacheDir).GetModuleBazel(context.Background(), "rules_go", "0.50.1")
	assert.Error(t, err)
}

func TestVerifyCmd_WalksCyclesVersionsAndDevDependencies(t *testing.T) {
	projectDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "MODULE.bazel"), []byte(`module(name = "project", version = "1.0.0")
bazel_dep(name = "a", version = "1.0.0")
`), 0o644))
	cacheDir := t.TempDir()
	writeCachedModule := func(name, version, content string) {
		t.Helper()
		path := filepath.Join(cacheDir, "modules", name, version, "MODULE.bazel")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "modules", name, "metadata.json"), []byte(`{"versions": []}`), 0o644))
	}
	writeCachedModule("a", "1.0.0", `module(name = "a", version = "1.0.0")
bazel_dep(name = "b", version = "1.0.0")
bazel_dep(name = "b", version = "2.0.0")
bazel_dep(name = "dev", version = "1.0.0", dev_dependency = True)
`)
	writeCachedModule("b", "1.0.0", `module(name = "b", version = "1.0.0")
bazel_dep(name = "a", version = "1.0.0")
`)
	writeCachedModule("b", "2.0.0", `module(name = "b", version = "2.0.0")
`)
	writeCachedModule("dev", "1.0.0", `module(name = "dev", version = "1.0.0")`)

	t.Chdir(projectDir)
	verifyFormat = "text"
	cmd := resetVerifyCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--format=json"})

	require.NoError(t, cmd.Execute())
	var result verifyResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	assert.True(t, result.Complete)
	assert.ElementsMatch(t, []string{"a@1.0.0", "b@1.0.0", "b@2.0.0", "dev@1.0.0"}, result.CachedModules)
}

func TestPrintVerifyText_QuotesInvalidCoordinate(t *testing.T) {
	var stdout bytes.Buffer
	printVerifyText(&stdout, []moduleStatus{{name: "\x1b[31mspoof", version: "1.0.0"}})
	assert.NotContains(t, stdout.String(), "\x1b")
	assert.Contains(t, stdout.String(), `"\x1b[31mspoof"@"1.0.0"`)
}

func TestVerifyCmd_NoMODULEBazel(t *testing.T) {
	// Create a temporary directory without MODULE.bazel
	projectDir := t.TempDir()

	// Change to project directory
	t.Chdir(projectDir)

	cacheDir := t.TempDir()

	verifyFormat = "text"
	cmd := resetVerifyCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir})

	err := cmd.Execute()
	assert.Error(t, err) // Should error because no MODULE.bazel found
}

func TestVerifyCmd_SkipsOverriddenDeps(t *testing.T) {
	projectDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "MODULE.bazel"), []byte(`module(name = "test_project", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "local_dep", version = "")
local_path_override(module_name = "local_dep", path = "../local_dep")
`), 0o644))
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 100)
	t.Chdir(projectDir)

	verifyFormat = "text"
	cmd := resetVerifyCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir})
	require.NoError(t, cmd.Execute())
	out := stdout.String()
	assert.Contains(t, out, "  - local_dep (skipped: overridden, no registry version)\n")
	assert.Contains(t, out, "note: 1 module(s) skipped: an override replaces their registry version, so the cache cannot hold them and their own dependencies were not checked\n")
	assert.Contains(t, out, "COMPLETE")

	cmd = resetVerifyCmd()
	stdout.Reset()
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--format=json"})
	require.NoError(t, cmd.Execute())
	var result verifyResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	assert.True(t, result.Complete)
	assert.Equal(t, 1, result.Skipped)
	assert.Equal(t, []string{"local_dep"}, result.SkippedModules)
	assert.Equal(t, []string{"rules_go@0.50.1"}, result.CachedModules)
	assert.Empty(t, result.MissingModules)
}

func TestVerifyCmd_EmptyVersionNeedsOverride(t *testing.T) {
	const rulesGo = `bazel_dep(name = "rules_go", version = "0.50.1")` + "\n"
	tests := []struct {
		name    string
		files   map[string]string
		want    string
		wantErr string
	}{
		{
			name: "no override stays missing",
			files: map[string]string{"MODULE.bazel": `module(name = "p", version = "1.0.0")
` + rulesGo + `bazel_dep(name = "ghost", version = "")
`},
			want: "Verifying cache for MODULE.bazel dependencies...\n\n" +
				"  ✓ rules_go@0.50.1\n  ✗ ghost (missing: no version, and no override supplies one)\n\n" +
				"Cache is INCOMPLETE for declared MODULE.bazel closure. Run 'bz cache download' to fix.\n",
			wantErr: "cache incomplete: 1 module(s) missing",
		},
		{
			name: "version omitted and no override stays missing",
			files: map[string]string{"MODULE.bazel": `module(name = "p", version = "1.0.0")
` + rulesGo + `bazel_dep(name = "nover")
`},
			want: "Verifying cache for MODULE.bazel dependencies...\n\n" +
				"  ✓ rules_go@0.50.1\n  ✗ nover (missing: no version, and no override supplies one)\n\n" +
				"Cache is INCOMPLETE for declared MODULE.bazel closure. Run 'bz cache download' to fix.\n",
			wantErr: "cache incomplete: 1 module(s) missing",
		},
		{
			name: "override in an included file",
			files: map[string]string{
				"MODULE.bazel": `module(name = "p", version = "1.0.0")
` + rulesGo + `bazel_dep(name = "local_dep", version = "")
include("//deps:o.MODULE.bazel")
`,
				"deps/o.MODULE.bazel": `local_path_override(module_name = "local_dep", path = "../local_dep")` + "\n",
			},
			want: "Verifying cache for MODULE.bazel dependencies...\n\n" +
				"  ✓ rules_go@0.50.1\n  - local_dep (skipped: overridden, no registry version)\n\n" +
				"note: 1 module(s) skipped: an override replaces their registry version, so the cache cannot hold them and their own dependencies were not checked\n\n" +
				"Cache is COMPLETE for declared MODULE.bazel closure.\n",
		},
		{
			name: "only overridden dependencies",
			files: map[string]string{"MODULE.bazel": `module(name = "p", version = "1.0.0")
bazel_dep(name = "local_dep", version = "")
local_path_override(module_name = "local_dep", path = "../local_dep")
`},
			want: "Verifying cache for MODULE.bazel dependencies...\n\n" +
				"  - local_dep (skipped: overridden, no registry version)\n\n" +
				"note: 1 module(s) skipped: an override replaces their registry version, so the cache cannot hold them and their own dependencies were not checked\n\n" +
				"Nothing to verify: every declared dependency is overridden, so none comes from the registry cache.\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			projectDir := t.TempDir()
			for name, content := range tt.files {
				p := filepath.Join(projectDir, filepath.FromSlash(name))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
			}
			cacheDir := t.TempDir()
			createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 100)
			t.Chdir(projectDir)

			verifyFormat = "text"
			cmd := resetVerifyCmd()
			var stdout bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetArgs([]string{"--cache-dir=" + cacheDir})
			err := cmd.Execute()
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tt.wantErr)
			}
			assert.Equal(t, tt.want, stdout.String())
		})
	}
}

func TestVerifyCmd_RootOverrideDoesNotSkipTransitiveDeps(t *testing.T) {
	projectDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "MODULE.bazel"), []byte(`module(name = "p", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "loc", version = "")
local_path_override(module_name = "loc", path = "../loc")
`), 0o644))
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 100)
	createMockCacheEntry(t, cacheDir, "loc", "1.0", 100)
	require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "MODULE.bazel"), []byte(`module(name = "rules_go", version = "0.50.1")
bazel_dep(name = "loc", version = "1.0")
bazel_dep(name = "ghost", version = "")
`), 0o644))
	t.Chdir(projectDir)

	verifyFormat = "text"
	cmd := resetVerifyCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--format=json"})
	require.EqualError(t, cmd.Execute(), "cache incomplete: 1 module(s) missing")
	var result verifyResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	assert.Equal(t, []string{"loc"}, result.SkippedModules)
	assert.Equal(t, []string{"rules_go@0.50.1", "loc@1.0"}, result.CachedModules)
	assert.Equal(t, []string{"ghost"}, result.MissingModules)
}

func TestVerifyCmd_IncompleteVersionFilesAreReported(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, versionDir string)
		want   string
	}{
		{"metadata.json missing", func(t *testing.T, d string) {
			require.NoError(t, os.Remove(filepath.Join(d, "..", "metadata.json")))
		}, "  x rules_go@0.50.1 (incomplete: metadata.json is missing)\n"},
		{"metadata.json not JSON", func(t *testing.T, d string) {
			require.NoError(t, os.WriteFile(filepath.Join(d, "..", "metadata.json"), []byte(`{"versions":`), 0o644))
		}, "  x rules_go@0.50.1 (incomplete: metadata.json is not valid JSON)\n"},
		{"source.json not JSON", func(t *testing.T, d string) {
			require.NoError(t, os.WriteFile(filepath.Join(d, "source.json"), []byte(`{"url":`), 0o644))
		}, "  x rules_go@0.50.1 (incomplete: source.json is not valid JSON)\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			projectDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(projectDir, "MODULE.bazel"), []byte(`module(name = "p", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
`), 0o644))
			cacheDir := t.TempDir()
			createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 10)
			require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "MODULE.bazel"), []byte(`module(name = "rules_go", version = "0.50.1")`), 0o644))
			tt.mutate(t, filepath.Join(cacheDir, "modules", "rules_go", "0.50.1"))
			t.Chdir(projectDir)
			verifyFormat = "text"
			cmd := resetVerifyCmd()
			var stdout bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetArgs([]string{"--cache-dir=" + cacheDir})

			err := cmd.Execute()

			require.EqualError(t, err, "cache incomplete: 1 module(s) missing")
			assert.Contains(t, stdout.String(), strings.TrimPrefix(tt.want, "  x "))
			assert.Contains(t, stdout.String(), "INCOMPLETE")
		})
	}
}

func TestVerifyCmd_JSONExplainsIncompleteVersion(t *testing.T) {
	projectDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "MODULE.bazel"), []byte(`module(name = "p", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
`), 0o644))
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 10)
	require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "MODULE.bazel"), []byte(`module(name = "rules_go", version = "0.50.1")`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "source.json"), []byte("<html>"), 0o644))
	t.Chdir(projectDir)
	verifyFormat = "text"
	cmd := resetVerifyCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--format=json"})

	require.Error(t, cmd.Execute())

	var result verifyResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	assert.False(t, result.Complete)
	assert.Equal(t, []string{"rules_go@0.50.1"}, result.MissingModules)
	assert.Equal(t, []incompleteModule{{Module: "rules_go@0.50.1", Reason: "source.json is not valid JSON"}}, result.IncompleteModules)
}

// A download stopped before MODULE.bazel was written (it goes last) must not
// look like a cached version.
func TestVerifyCmd_VersionWithoutModuleBazelIsMissing(t *testing.T) {
	projectDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "MODULE.bazel"), []byte(`module(name = "p", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
`), 0o644))
	cacheDir := t.TempDir()
	versionDir := filepath.Join(cacheDir, "modules", "rules_go", "0.50.1")
	require.NoError(t, os.MkdirAll(versionDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "modules", "rules_go", "metadata.json"), []byte(`{"versions": ["0.50.1"]}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(versionDir, "source.json"), []byte(`{}`), 0o644))
	t.Chdir(projectDir)
	verifyFormat = "text"
	cmd := resetVerifyCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir})

	require.EqualError(t, cmd.Execute(), "cache incomplete: 1 module(s) missing")
	assert.Contains(t, stdout.String(), "rules_go@0.50.1 (missing)")
}

func TestVerifyCmd_FollowsTheSameRootRuleAsDownload(t *testing.T) {
	projectDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "MODULE.bazel"), []byte(`module(name = "test_project", version = "1.0.0")
bazel_dep(name = "vp")
bazel_dep(name = "pinned", version = "1.0.0")
bazel_dep(name = "viareg", version = "1.0.0")
bazel_dep(name = "forked", version = "1.0.0")
single_version_override(module_name = "vp", version = "2.0.0")
single_version_override(module_name = "pinned", version = "2.0.0")
single_version_override(module_name = "viareg", registry = "https://example.com/reg")
git_override(module_name = "forked", remote = "https://example.com/f.git", commit = "0123456789abcdef")
`), 0o644))
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "vp", "2.0.0", 100)
	createMockCacheEntry(t, cacheDir, "pinned", "2.0.0", 100)
	createMockCacheEntry(t, cacheDir, "forked", "1.0.0", 100)
	t.Chdir(projectDir)

	verifyFormat = "text"
	cmd := resetVerifyCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--format=json"})
	require.NoError(t, cmd.Execute())
	var result verifyResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	assert.True(t, result.Complete)
	assert.Equal(t, []string{"vp@2.0.0", "pinned@2.0.0", "forked@1.0.0"}, result.CachedModules)
	assert.Equal(t, []string{"viareg"}, result.SkippedModules)
	assert.Empty(t, result.MissingModules)
}

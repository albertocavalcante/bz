package cache

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/testutil"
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
	return cmd
}

// runVerifyIn writes files (MODULE.bazel and any others, by slash path)
// into a new project directory, points the cache at cacheDir and runs verify
// there with args.
func runVerifyIn(t *testing.T, files map[string]string, cacheDir string, args ...string) (string, error) {
	t.Helper()
	projectDir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(projectDir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	t.Chdir(projectDir)
	verifyFormat = "text"
	cmd := resetVerifyCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&bytes.Buffer{})
	setCacheDir(t, cacheDir)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), err
}

// verifyJSON runs verify with --format=json and decodes its report.
func verifyJSON(t *testing.T, files map[string]string, cacheDir string) (verifyResult, error) {
	t.Helper()
	out, err := runVerifyIn(t, files, cacheDir, "--format=json")
	var result verifyResult
	require.NoError(t, json.Unmarshal([]byte(out), &result), out)
	return result, err
}

// rulesGoCache is a cache that bz cache download filled with rules_go@0.50.1.
func rulesGoCache(t *testing.T) string {
	t.Helper()
	return testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"0.50.1"}}})
}

const rulesGoProject = `module(name = "p", version = "1.0.0")
bazel_dep(name = "rules_go", version = "0.50.1")
`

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
	out, err := runVerifyIn(t, map[string]string{"MODULE.bazel": rulesGoProject}, rulesGoCache(t))
	require.NoError(t, err)
	assert.Equal(t, "Verifying cache for MODULE.bazel dependencies...\n\n"+
		"  ✓ rules_go@0.50.1\n\n"+
		"Cache is COMPLETE for declared MODULE.bazel closure.\n", out)
}

// Resolution stops at the first module file the cache lacks, so verify names
// that module, says others may be missing, and points at bz cache download.
func TestVerifyCmd_IncompleteCache(t *testing.T) {
	out, err := runVerifyIn(t, map[string]string{"MODULE.bazel": rulesGoProject + `bazel_dep(name = "gazelle", version = "0.38.0")
`}, rulesGoCache(t))
	require.EqualError(t, err, "cache incomplete: 1 module(s) missing")
	assert.Equal(t, "Verifying cache for MODULE.bazel dependencies...\n\n"+
		"  ✗ gazelle@0.38.0 (missing)\n\n"+
		"note: resolution stops at the first module file the cache lacks, so other modules may be missing too\n\n"+
		"Cache is INCOMPLETE for declared MODULE.bazel closure. Run 'bz cache download' to fix.\n", out)
}

func TestVerifyCmd_JSONOutput(t *testing.T) {
	result, err := verifyJSON(t, map[string]string{"MODULE.bazel": rulesGoProject}, rulesGoCache(t))
	require.NoError(t, err)
	assert.True(t, result.Complete)
	assert.Equal(t, 1, result.Cached)
	assert.Equal(t, 0, result.Missing)
	assert.Equal(t, []string{"rules_go@0.50.1"}, result.CachedModules)
}

func TestVerifyCmd_JSONOutputIncomplete(t *testing.T) {
	result, err := verifyJSON(t, map[string]string{"MODULE.bazel": rulesGoProject + `bazel_dep(name = "gazelle", version = "0.38.0")
`}, rulesGoCache(t))
	require.Error(t, err)
	assert.False(t, result.Complete)
	assert.True(t, result.Partial, "resolution stopped at the missing module")
	assert.Equal(t, 1, result.Missing)
	assert.Equal(t, []string{"gazelle@0.38.0"}, result.MissingModules)
	// Resolution stopped before any module was checked, so none is counted
	// as cached, though rules_go is.
	assert.Equal(t, 0, result.Cached)
	assert.Empty(t, result.CachedModules)
}

// A damaged cached MODULE.bazel fails verify with the resolver's error,
// which names the file, and help that points at bz cache download.
func TestVerifyCmd_MalformedCachedModuleFails(t *testing.T) {
	cacheDir := rulesGoCache(t)
	modulePath := filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "MODULE.bazel")
	require.NoError(t, os.WriteFile(modulePath, []byte("bazel_dep("), 0o644))

	out, err := runVerifyIn(t, map[string]string{"MODULE.bazel": rulesGoProject}, cacheDir)

	require.Error(t, err)
	assert.Empty(t, out)
	assert.Contains(t, err.Error(), "fetch rules_go@0.50.1: parse local module file "+modulePath)
	assert.Contains(t, err.Error(), "\nhelp: a file in the bz cache at "+cacheDir+" may be damaged; run `bz cache download` while online to replace it")

	result, jsonErr := verifyJSON(t, map[string]string{"MODULE.bazel": rulesGoProject}, cacheDir)
	require.Error(t, jsonErr)
	assert.False(t, result.Complete)
	assert.Equal(t, jsonErr.Error(), result.Error)
	assert.Contains(t, result.Error, "parse local module file "+modulePath)
	assert.Empty(t, result.CachedModules)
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

// Verify checks every version the resolution reads, selected or not, with the
// root's dev dependencies and without those of other modules, which Bazel
// ignores; a cycle is no problem.
func TestVerifyCmd_ChecksTheVersionsResolutionReads(t *testing.T) {
	cacheDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"a": {
			Versions: []string{"1.0.0"},
			Deps:     map[string][]string{"1.0.0": {"b@1.0.0"}},
			DevDeps:  map[string][]string{"1.0.0": {"notcached@1.0.0"}},
		},
		"b": {
			Versions: []string{"1.0.0", "2.0.0"},
			Deps:     map[string][]string{"1.0.0": {"a@1.0.0"}},
		},
		"rootdev": {Versions: []string{"1.0.0"}},
	})
	result, err := verifyJSON(t, map[string]string{"MODULE.bazel": `module(name = "project", version = "1.0.0")
bazel_dep(name = "a", version = "1.0.0")
bazel_dep(name = "b", version = "2.0.0")
bazel_dep(name = "rootdev", version = "1.0.0", dev_dependency = True)
`}, cacheDir)
	require.NoError(t, err)
	assert.True(t, result.Complete)
	assert.Equal(t, []string{"a@1.0.0", "b@1.0.0", "b@2.0.0", "rootdev@1.0.0"}, result.CachedModules)

	require.NoError(t, os.RemoveAll(filepath.Join(cacheDir, "modules", "rootdev")))
	result, err = verifyJSON(t, map[string]string{"MODULE.bazel": `module(name = "project", version = "1.0.0")
bazel_dep(name = "a", version = "1.0.0")
bazel_dep(name = "rootdev", version = "1.0.0", dev_dependency = True)
`}, cacheDir)
	require.EqualError(t, err, "cache incomplete: 1 module(s) missing")
	assert.Equal(t, []string{"rootdev@1.0.0"}, result.MissingModules)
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
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{})

	err := cmd.Execute()
	assert.Error(t, err) // Should error because no MODULE.bazel found
}

func TestVerifyCmd_SkipsOverriddenDeps(t *testing.T) {
	files := map[string]string{"MODULE.bazel": rulesGoProject + `bazel_dep(name = "local_dep", version = "")
local_path_override(module_name = "local_dep", path = "LOCAL")
`}
	localPath := localDepDir(t)
	files["MODULE.bazel"] = strings.Replace(files["MODULE.bazel"], "LOCAL", filepath.ToSlash(localPath), 1)
	cacheDir := rulesGoCache(t)

	out, err := runVerifyIn(t, files, cacheDir)
	require.NoError(t, err)
	assert.Equal(t, "Verifying cache for MODULE.bazel dependencies...\n\n"+
		"  ✓ rules_go@0.50.1\n"+
		"  - local_dep (skipped: local_path override)\n\n"+
		"note: 1 module(s) skipped: an override takes them from outside the registry the cache holds, so the cache cannot hold them\n\n"+
		"Cache is COMPLETE for declared MODULE.bazel closure.\n", out)

	result, err := verifyJSON(t, files, cacheDir)
	require.NoError(t, err)
	assert.True(t, result.Complete)
	assert.Equal(t, 1, result.Skipped)
	assert.Equal(t, []string{"local_dep"}, result.SkippedModules)
	assert.Equal(t, []string{"rules_go@0.50.1"}, result.CachedModules)
	assert.Empty(t, result.MissingModules)
}

// localDepDir creates a local module named local_dep for local_path_override
// and returns its absolute path.
func localDepDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "local_dep")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte(`module(name = "local_dep")`+"\n"), 0o644))
	return dir
}

// A root bazel_dep without a version needs an override that gives it one, as
// in Bazel; without one, verify fails as resolution and download do.
func TestVerifyCmd_EmptyVersionNeedsOverride(t *testing.T) {
	const noVersion = "MODULE.bazel:3:1: bad bazel_dep on module '%s' with no version. " +
		"Did you forget to specify a version, or a non-registry override?\n" +
		"help: add a version, or override the module with git_override, archive_override, local_path_override " +
		"or a single_version_override that sets version"
	tests := []struct {
		name    string
		files   map[string]string
		want    string
		wantErr string
	}{
		{
			name:    "no override is an error",
			files:   map[string]string{"MODULE.bazel": rulesGoProject + `bazel_dep(name = "ghost", version = "")` + "\n"},
			wantErr: strings.Replace(noVersion, "%s", "ghost", 1),
		},
		{
			name:    "version omitted and no override is an error",
			files:   map[string]string{"MODULE.bazel": rulesGoProject + `bazel_dep(name = "nover")` + "\n"},
			wantErr: strings.Replace(noVersion, "%s", "nover", 1),
		},
		{
			name: "override in an included file",
			files: map[string]string{
				"MODULE.bazel": rulesGoProject + `bazel_dep(name = "local_dep", version = "")
include("//deps:o.MODULE.bazel")
`,
				"deps/o.MODULE.bazel": `local_path_override(module_name = "local_dep", path = "LOCAL")` + "\n",
			},
			want: "Verifying cache for MODULE.bazel dependencies...\n\n" +
				"  ✓ rules_go@0.50.1\n  - local_dep (skipped: local_path override)\n\n" +
				"note: 1 module(s) skipped: an override takes them from outside the registry the cache holds, so the cache cannot hold them\n\n" +
				"Cache is COMPLETE for declared MODULE.bazel closure.\n",
		},
		{
			name: "only overridden dependencies",
			files: map[string]string{"MODULE.bazel": `module(name = "p", version = "1.0.0")
bazel_dep(name = "local_dep", version = "")
local_path_override(module_name = "local_dep", path = "LOCAL")
`},
			want: "Verifying cache for MODULE.bazel dependencies...\n\n" +
				"  - local_dep (skipped: local_path override)\n\n" +
				"note: 1 module(s) skipped: an override takes them from outside the registry the cache holds, so the cache cannot hold them\n\n" +
				"Nothing to verify: every dependency is overridden, so none comes from the registry cache.\n",
		},
		{
			name:  "no dependencies",
			files: map[string]string{"MODULE.bazel": `module(name = "p", version = "1.0.0")` + "\n"},
			want: "Verifying cache for MODULE.bazel dependencies...\n\n" +
				"No dependencies found in MODULE.bazel\n\n" +
				"Cache is COMPLETE for declared MODULE.bazel closure.\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			localPath := filepath.ToSlash(localDepDir(t))
			files := make(map[string]string, len(tt.files))
			for name, content := range tt.files {
				files[name] = strings.ReplaceAll(content, "LOCAL", localPath)
			}
			out, err := runVerifyIn(t, files, rulesGoCache(t))
			if tt.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, tt.want, out)
			} else {
				require.EqualError(t, err, tt.wantErr)
			}
		})
	}
}

// The root module's overrides apply to the whole graph: a module only a
// dependency names is skipped when the root takes it from a local path, and
// read at the version a root single_version_override pins.
func TestVerifyCmd_RootOverridesApplyToTransitiveDeps(t *testing.T) {
	cacheDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}, Deps: map[string][]string{"0.50.1": {"loc@1.0", "pinned@1.0"}}},
		"pinned":   {Versions: []string{"2.0"}},
	})
	localPath := filepath.ToSlash(localDepDir(t))
	result, err := verifyJSON(t, map[string]string{"MODULE.bazel": rulesGoProject + `local_path_override(module_name = "loc", path = "` + localPath + `")
single_version_override(module_name = "pinned", version = "2.0")
`}, cacheDir)
	require.NoError(t, err)
	assert.True(t, result.Complete)
	assert.Equal(t, []string{"loc"}, result.SkippedModules)
	assert.Equal(t, []string{"pinned@2.0", "rules_go@0.50.1"}, result.CachedModules)
}

func TestVerifyCmd_IncompleteVersionFilesAreReported(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, versionDir string)
		want   string
	}{
		{"metadata.json missing", func(t *testing.T, d string) {
			require.NoError(t, os.Remove(filepath.Join(d, "..", "metadata.json")))
		}, "rules_go@0.50.1 (incomplete: metadata.json is missing)\n"},
		{"metadata.json not JSON", func(t *testing.T, d string) {
			require.NoError(t, os.WriteFile(filepath.Join(d, "..", "metadata.json"), []byte(`{"versions":`), 0o644))
		}, "rules_go@0.50.1 (incomplete: metadata.json is not valid JSON)\n"},
		{"source.json missing", func(t *testing.T, d string) {
			require.NoError(t, os.Remove(filepath.Join(d, "source.json")))
		}, "rules_go@0.50.1 (incomplete: source.json is missing)\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cacheDir := rulesGoCache(t)
			tt.mutate(t, filepath.Join(cacheDir, "modules", "rules_go", "0.50.1"))

			out, err := runVerifyIn(t, map[string]string{"MODULE.bazel": rulesGoProject}, cacheDir)

			require.EqualError(t, err, "cache incomplete: 1 module(s) missing")
			assert.Contains(t, out, tt.want)
			assert.Contains(t, out, "INCOMPLETE")
		})
	}
}

// The resolver reads source.json of the versions it selects, so one that is
// not JSON fails verify with the resolver's error naming it.
func TestVerifyCmd_InvalidSelectedSourceJSONFails(t *testing.T) {
	cacheDir := rulesGoCache(t)
	sourcePath := filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "source.json")
	require.NoError(t, os.WriteFile(sourcePath, []byte("<html>"), 0o644))

	result, err := verifyJSON(t, map[string]string{"MODULE.bazel": rulesGoProject}, cacheDir)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse local source file "+sourcePath)
	assert.Contains(t, err.Error(), "may be damaged; run `bz cache download` while online to replace it")
	assert.False(t, result.Complete)
	assert.Equal(t, err.Error(), result.Error)
}

func TestVerifyCmd_JSONExplainsIncompleteVersion(t *testing.T) {
	cacheDir := rulesGoCache(t)
	require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "modules", "rules_go", "metadata.json"), []byte("<html>"), 0o644))

	result, err := verifyJSON(t, map[string]string{"MODULE.bazel": rulesGoProject}, cacheDir)

	require.Error(t, err)
	assert.False(t, result.Complete)
	assert.Equal(t, []string{"rules_go@0.50.1"}, result.MissingModules)
	assert.Equal(t, []incompleteModule{{Module: "rules_go@0.50.1", Reason: "metadata.json is not valid JSON"}}, result.IncompleteModules)
}

// A download stopped before MODULE.bazel was written (it goes last) must not
// look like a cached version.
func TestVerifyCmd_VersionWithoutModuleBazelIsMissing(t *testing.T) {
	cacheDir := rulesGoCache(t)
	require.NoError(t, os.Remove(filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "MODULE.bazel")))

	out, err := runVerifyIn(t, map[string]string{"MODULE.bazel": rulesGoProject}, cacheDir)

	require.EqualError(t, err, "cache incomplete: 1 module(s) missing")
	assert.Contains(t, out, "rules_go@0.50.1 (missing)")
}

// A cache directory that does not exist yet is an empty cache.
func TestVerifyCmd_MissingCacheDirIsEmpty(t *testing.T) {
	result, err := verifyJSON(t, map[string]string{"MODULE.bazel": rulesGoProject}, filepath.Join(t.TempDir(), "absent"))
	require.EqualError(t, err, "cache incomplete: 1 module(s) missing")
	assert.Equal(t, []string{"rules_go@0.50.1"}, result.MissingModules)
}

// Verify checks the cache itself: a registry the user named is neither
// refused nor contacted, since cache entries do not record their registry.
func TestVerifyCmd_ReadsTheCacheWhateverTheRegistry(t *testing.T) {
	t.Setenv("BZ_REGISTRY", "https://registry.invalid")
	result, err := verifyJSON(t, map[string]string{"MODULE.bazel": rulesGoProject}, rulesGoCache(t))
	require.NoError(t, err)
	assert.Equal(t, []string{"rules_go@0.50.1"}, result.CachedModules)
}

// The cache holds the modules download takes from the registry: a version a
// root override pins, but not a module an override takes from a git
// repository or another file registry, whatever version the bazel_dep
// declares.
func TestVerifyCmd_FollowsTheSameRuleAsDownload(t *testing.T) {
	cacheDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"vp":     {Versions: []string{"2.0.0"}},
		"pinned": {Versions: []string{"2.0.0"}},
	})
	otherRegistry := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"viareg": {Versions: []string{"1.0.0"}}})
	result, err := verifyJSON(t, map[string]string{"MODULE.bazel": `module(name = "test_project", version = "1.0.0")
bazel_dep(name = "vp")
bazel_dep(name = "pinned", version = "1.0.0")
bazel_dep(name = "viareg", version = "1.0.0")
bazel_dep(name = "forked", version = "1.0.0")
single_version_override(module_name = "vp", version = "2.0.0")
single_version_override(module_name = "pinned", version = "2.0.0")
single_version_override(module_name = "viareg", registry = "` + fileURL(otherRegistry) + `")
git_override(module_name = "forked", remote = "https://example.com/f.git", commit = "0123456789abcdef")
`}, cacheDir)
	require.NoError(t, err)
	assert.True(t, result.Complete)
	assert.Equal(t, []string{"pinned@2.0.0", "vp@2.0.0"}, result.CachedModules)
	assert.ElementsMatch(t, []string{"viareg", "forked"}, result.SkippedModules)
	assert.Empty(t, result.MissingModules)
}

// Offline commands cannot read a remote registry an override names, and the
// cache does not hold it, so verify fails on one online as well as offline,
// without contacting it (the .invalid host could not answer).
func TestVerifyCmd_RefusesARemoteOverrideRegistry(t *testing.T) {
	const want = `the single_version_override at MODULE.bazel:4:1 takes module "viareg" from http://registry.invalid/reg, ` +
		"which the bz cache does not hold, so offline commands cannot resolve MODULE.bazel\n" +
		"help: drop the override's registry to take the module from the default registry, or name a file:// registry that is available offline"
	files := map[string]string{"MODULE.bazel": rulesGoProject + `bazel_dep(name = "viareg", version = "1.0.0")
single_version_override(module_name = "viareg", registry = "http://registry.invalid/reg")
`}
	for _, offline := range []string{"", "1"} {
		t.Run("BZ_OFFLINE="+offline, func(t *testing.T) {
			t.Setenv("BZ_OFFLINE", offline)
			result, err := verifyJSON(t, files, rulesGoCache(t))
			require.EqualError(t, err, want)
			assert.False(t, result.Complete)
			assert.Equal(t, want, result.Error)

			out, err := runVerifyIn(t, files, rulesGoCache(t))
			require.EqualError(t, err, want)
			assert.Empty(t, out)
		})
	}
}

// A file registry an override names that lacks the version is not a cache
// miss: bz cache download skips that module, so verify must not suggest it.
func TestVerifyCmd_OverrideFileRegistryMissingVersionIsNotACacheMiss(t *testing.T) {
	otherRegistry := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"viareg": {Versions: []string{"0.9.0"}}})
	result, err := verifyJSON(t, map[string]string{"MODULE.bazel": rulesGoProject + `bazel_dep(name = "viareg", version = "1.0.0")
single_version_override(module_name = "viareg", registry = "` + fileURL(otherRegistry) + `")
`}, rulesGoCache(t))
	require.Error(t, err)
	assert.False(t, result.Partial)
	assert.Empty(t, result.MissingModules)
	assert.Contains(t, err.Error(), `module "viareg@1.0.0" is not in registry `)
	assert.Contains(t, err.Error(), filepath.ToSlash(otherRegistry))
	assert.NotContains(t, err.Error(), "bz cache download")
	assert.Equal(t, err.Error(), result.Error)
}

// fileURL is the file:// URL of a local registry directory.
func fileURL(dir string) string {
	return (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(dir), "/")}).String()
}

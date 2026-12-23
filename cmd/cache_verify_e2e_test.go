package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestRun_CacheVerifyReportsMissingTransitiveModule(t *testing.T) {
	syncEnv(t)
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"parent": {
			Versions: []string{"1.0.0"},
			Deps:     map[string][]string{"1.0.0": {"child@2.0.0"}},
		},
		"child": {Versions: []string{"2.0.0"}},
	})
	cacheDir := t.TempDir()
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(`module(name = "project", version = "1.0.0")
bazel_dep(name = "parent", version = "1.0.0")
`), 0o644))

	t.Setenv("BZ_CACHE_DIR", cacheDir)
	stdout, stderr, code := runCLI(t, "cache", "download", "--registry="+registryDir)
	require.Equalf(t, 0, code, "stdout=%s\nstderr=%s", stdout, stderr)

	stdout, stderr, code = runCLI(t, "cache", "verify", "--format=json")
	require.Equalf(t, 0, code, "stdout=%s\nstderr=%s", stdout, stderr)
	var complete struct {
		Complete      bool     `json:"complete"`
		CachedModules []string `json:"cached_modules"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &complete))
	require.True(t, complete.Complete)
	require.ElementsMatch(t, []string{"parent@1.0.0", "child@2.0.0"}, complete.CachedModules)

	require.NoError(t, os.Remove(filepath.Join(cacheDir, "modules", "child", "2.0.0", "MODULE.bazel")))

	stdout, stderr, code = runCLI(t, "cache", "verify", "--format=json")
	require.Equalf(t, 1, code, "stdout=%s\nstderr=%s", stdout, stderr)
	var incomplete struct {
		Complete       bool     `json:"complete"`
		MissingModules []string `json:"missing_modules"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &incomplete))
	require.False(t, incomplete.Complete)
	require.Contains(t, incomplete.MissingModules, "child@2.0.0")
}

// verifyAfterDownload writes MODULE.bazel and the local child module that
// local_path_override names, downloads the closure from a registry built from
// modules, and returns what verify reports as cached and skipped, failing
// unless download, verify and an offline mod graph all succeed.
func verifyAfterDownload(t *testing.T, modules map[string]testutil.TestModule, moduleBazel string) (cached, skipped []string) {
	t.Helper()
	syncEnv(t)
	registryDir := testutil.SetupTestRegistry(t, modules)
	t.Setenv("BZ_CACHE_DIR", t.TempDir())
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(moduleBazel), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join("third_party", "child"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join("third_party", "child", "MODULE.bazel"), []byte(`module(name = "child", version = "2.0.0")
`), 0o644))

	stdout, stderr, code := runCLI(t, "cache", "download", "--registry="+registryDir)
	require.Equalf(t, 0, code, "download: stdout=%s\nstderr=%s", stdout, stderr)

	stdout, stderr, code = runCLI(t, "cache", "verify", "--format=json")
	require.Equalf(t, 0, code, "verify: stdout=%s\nstderr=%s", stdout, stderr)
	var result struct {
		Complete       bool     `json:"complete"`
		CachedModules  []string `json:"cached_modules"`
		MissingModules []string `json:"missing_modules"`
		SkippedModules []string `json:"skipped_modules"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &result))
	require.True(t, result.Complete)
	require.Empty(t, result.MissingModules)

	stdout, stderr, code = runCLI(t, "cache", "verify")
	require.Equalf(t, 0, code, "verify: stdout=%s\nstderr=%s", stdout, stderr)
	require.Contains(t, stdout, "Cache is COMPLETE")

	// What verify passes, offline resolution can read.
	stdout, stderr, code = runCLI(t, "mod", "graph", "--offline")
	require.Equalf(t, 0, code, "mod graph --offline: stdout=%s\nstderr=%s", stdout, stderr)
	return result.CachedModules, result.SkippedModules
}

// A root dependency with a version whose override takes it from outside the
// registry is not downloaded, so verify must not look for it in the cache.
func TestRun_CacheVerifySkipsVersionedRootDepWithSourceOverride(t *testing.T) {
	cached, skipped := verifyAfterDownload(t, map[string]testutil.TestModule{
		"child": {Versions: []string{"2.0.0"}},
		"other": {Versions: []string{"1.0.0"}},
	}, `module(name = "project", version = "1.0.0")
bazel_dep(name = "child", version = "2.0.0")
bazel_dep(name = "other", version = "1.0.0")
local_path_override(module_name = "child", path = "third_party/child")
`)
	require.Equal(t, []string{"other@1.0.0"}, cached)
	require.Equal(t, []string{"child"}, skipped)
}

// Bazel ignores dev dependencies outside the root module, so download does
// not fetch them and verify must not ask for them.
func TestRun_CacheVerifyIgnoresDevDepsOfNonRootModules(t *testing.T) {
	cached, skipped := verifyAfterDownload(t, map[string]testutil.TestModule{
		"parent":   {Versions: []string{"1.0.0"}, DevDeps: map[string][]string{"1.0.0": {"testonly@3.0.0"}}},
		"testonly": {Versions: []string{"3.0.0"}},
	}, `module(name = "project", version = "1.0.0")
bazel_dep(name = "parent", version = "1.0.0")
`)
	require.Equal(t, []string{"parent@1.0.0"}, cached)
	require.Empty(t, skipped)
}

// The root module's overrides apply to the whole graph, including modules
// that only transitive dependencies name.
func TestRun_CacheVerifyAppliesRootOverridesToTransitiveModules(t *testing.T) {
	modules := map[string]testutil.TestModule{
		"parent": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"child@2.0.0"}}},
		"child":  {Versions: []string{"2.0.0", "2.1.0"}},
	}
	const root = `module(name = "project", version = "1.0.0")
bazel_dep(name = "parent", version = "1.0.0")
`
	t.Run("single_version_override", func(t *testing.T) {
		cached, skipped := verifyAfterDownload(t, modules, root+`single_version_override(module_name = "child", version = "2.1.0")
`)
		require.ElementsMatch(t, []string{"parent@1.0.0", "child@2.1.0"}, cached)
		require.Empty(t, skipped)
	})
	t.Run("local_path_override", func(t *testing.T) {
		cached, skipped := verifyAfterDownload(t, modules, root+`local_path_override(module_name = "child", path = "third_party/child")
`)
		require.Equal(t, []string{"parent@1.0.0"}, cached)
		require.Equal(t, []string{"child"}, skipped)
	})
}

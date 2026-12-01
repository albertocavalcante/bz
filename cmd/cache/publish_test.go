package cache

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestDownloadModule_FailedFetchLeavesNothing(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	cacheDir := t.TempDir()

	err := downloadModule(context.Background(), registry.NewFileRegistry(registryDir), cacheDir, "rules_go", "9.9.9")

	require.EqualError(t, err, "get MODULE.bazel: "+registry.ErrVersionNotFound.Error())
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "rules_go"))
}

func TestDownloadModule_FailedWriteRemovesWhatItCreated(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	cacheDir := t.TempDir()
	// metadata.json is written last; a directory in its place makes that write fail.
	require.NoError(t, os.MkdirAll(filepath.Join(cacheDir, "modules", "rules_go", "metadata.json", "keep"), 0o755))

	err := downloadModule(context.Background(), registry.NewFileRegistry(registryDir), cacheDir, "rules_go", "0.50.1")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "write metadata:")
	assert.Equal(t, []string{"metadata.json"}, listDir(t, filepath.Join(cacheDir, "modules", "rules_go")),
		"the version directory this call created and its temporary files are gone")
}

func TestDownloadModule_RejectsInvalidSourceJSONBeforeWriting(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	require.NoError(t, os.WriteFile(filepath.Join(registryDir, "modules", "rules_go", "0.50.1", "source.json"), []byte(`{"url":`), 0o644))
	cacheDir := t.TempDir()

	err := downloadModule(context.Background(), registry.NewFileRegistry(registryDir), cacheDir, "rules_go", "0.50.1")

	require.EqualError(t, err, "get source.json: the registry returned invalid JSON")
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "rules_go"))
}

func TestDownloadModule_KeepsExistingVersionWhenRedownloadFails(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	cacheDir := t.TempDir()
	reg := registry.NewFileRegistry(registryDir)
	require.NoError(t, downloadModule(context.Background(), reg, cacheDir, "rules_go", "0.50.1"))
	moduleBazel := filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "MODULE.bazel")
	before, err := os.ReadFile(moduleBazel)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(registryDir, "modules", "rules_go", "0.50.1", "source.json"), []byte(`{"url":`), 0o644))

	require.Error(t, downloadModule(context.Background(), reg, cacheDir, "rules_go", "0.50.1"))

	after, err := os.ReadFile(moduleBazel)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.Equal(t, []string{"MODULE.bazel", "source.json"}, listDir(t, filepath.Dir(moduleBazel)))
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { root.Close() })
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f"), []byte("old"), 0o644))

	require.NoError(t, writeFileAtomic(root, "f", []byte("new content")))
	got, err := os.ReadFile(filepath.Join(dir, "f"))
	require.NoError(t, err)
	assert.Equal(t, "new content", string(got))
	assert.Equal(t, []string{"f"}, listDir(t, dir), "no temporary file is left")

	// A target that cannot be replaced fails without leaving the temporary file
	// and without touching what is there.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "d", "child"), 0o755))
	require.Error(t, writeFileAtomic(root, "d", []byte("x")))
	assert.ElementsMatch(t, []string{"f", "d"}, listDir(t, dir))
	assert.DirExists(t, filepath.Join(dir, "d", "child"))

	require.Error(t, writeFileAtomic(root, "missing/f", []byte("x")))
}

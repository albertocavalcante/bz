package cache

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cmdutil"
)

// resetStatsCmd resets the stats command state for testing.
func resetStatsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           statsCmd.Use,
		Short:         statsCmd.Short,
		Long:          statsCmd.Long,
		Args:          statsCmd.Args,
		RunE:          runStats,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmdutil.AddFormatFlag(cmd, &statsFormat)
	return cmd
}

func TestStatsCmd_Help(t *testing.T) {
	statsFormat = "text"
	cmd := resetStatsCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--help"})

	err := cmd.Execute()
	assert.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "stats")
	assert.Contains(t, output, "statistics")
}

func TestStatsCmd_EmptyCache(t *testing.T) {
	cacheDir := t.TempDir()
	modulesDir := filepath.Join(cacheDir, "modules")
	require.NoError(t, os.MkdirAll(modulesDir, 0o755))

	statsFormat = "text"
	cmd := resetStatsCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{})

	err := cmd.Execute()
	require.NoError(t, err)

	output := stdout.String()
	assert.True(t, strings.HasPrefix(output, "Cache: "+cacheDir+" (environment BZ_CACHE_DIR)\n"), output)
	assert.Contains(t, output, "Total modules:")
	assert.Contains(t, output, "Total size:      0 bytes\n")
}

func TestStatsCmd_WithModules(t *testing.T) {
	cacheDir := t.TempDir()

	// Create some mock cache entries
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)
	createMockCacheEntry(t, cacheDir, "gazelle", "0.38.0", 2048)

	statsFormat = "text"
	cmd := resetStatsCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{})

	err := cmd.Execute()
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "Cache: ")
	assert.Contains(t, output, "Total modules:")
	assert.Contains(t, output, "2")
	assert.Contains(t, output, "Total size:")
}

func TestStatsCmd_JSONOutput(t *testing.T) {
	cacheDir := t.TempDir()

	// Create some mock cache entries
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)

	statsFormat = "text"
	cmd := resetStatsCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{"--format=json"})

	err := cmd.Execute()
	require.NoError(t, err)

	// Parse JSON output
	var result statsResult
	err = json.Unmarshal(stdout.Bytes(), &result)
	require.NoError(t, err)

	assert.Equal(t, cacheDir, result.CacheDir)
	assert.Equal(t, "environment BZ_CACHE_DIR", result.CacheDirSource)
	assert.Equal(t, 1, result.TotalModules)
	assert.Greater(t, result.TotalSizeBytes, int64(0))
}

func TestStatsCmd_NonExistentCache(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "nonexistent")

	statsFormat = "text"
	cmd := resetStatsCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{})

	err := cmd.Execute()
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "Cache: ")
	assert.Contains(t, output, "Total modules:")
	assert.Contains(t, output, "0")
}

// createMockCacheEntry creates a mock cache entry for testing.
func createMockCacheEntry(t *testing.T, cacheDir, name, version string, size int) {
	t.Helper()

	moduleDir := filepath.Join(cacheDir, "modules", name)
	versionDir := filepath.Join(moduleDir, version)
	require.NoError(t, os.MkdirAll(versionDir, 0o755))

	// Create metadata.json
	metadataPath := filepath.Join(moduleDir, "metadata.json")
	metadata := []byte(`{"versions": ["` + version + `"]}`)
	require.NoError(t, os.WriteFile(metadataPath, metadata, 0o644))

	// Create MODULE.bazel with specified size
	moduleBazelPath := filepath.Join(versionDir, "MODULE.bazel")
	content := make([]byte, size)
	for i := range content {
		content[i] = 'a'
	}
	require.NoError(t, os.WriteFile(moduleBazelPath, content, 0o644))
}

func TestStatsCmd_RejectsArguments(t *testing.T) {
	statsFormat = "text"
	cmd := resetStatsCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"/some/cache"})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Equal(t, "unexpected argument \"/some/cache\": \"stats\" takes no arguments\nhelp: run 'stats --help' for usage", err.Error())
}

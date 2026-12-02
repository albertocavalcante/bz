package cache

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cmdutil"
)

// resetClearCmd resets the clear command state for testing.
func resetClearCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           clearCmd.Use,
		Short:         clearCmd.Short,
		Long:          clearCmd.Long,
		RunE:          runClear,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmdutil.AddFormatFlag(cmd, &clearFormat)
	cmd.Flags().BoolVarP(&clearForce, "force", "f", false, "Skip confirmation prompt")
	cmd.Flags().StringVar(&clearCacheDir, "cache-dir", "", "Cache directory (default: ~/.cache/bz)")
	return cmd
}

func TestClearCmd_Help(t *testing.T) {
	clearFormat = "text"
	clearForce = false
	cmd := resetClearCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--help"})

	err := cmd.Execute()
	assert.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "clear")
	assert.Contains(t, output, "Clears")
}

func TestClearCmd_EmptyCache(t *testing.T) {
	cacheDir := t.TempDir()
	modulesDir := filepath.Join(cacheDir, "modules")
	require.NoError(t, os.MkdirAll(modulesDir, 0o755))

	clearFormat = "text"
	clearForce = false
	cmd := resetClearCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force"})

	err := cmd.Execute()
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "cleared")
}

func TestClearCmd_WithModules(t *testing.T) {
	cacheDir := t.TempDir()

	// Create some mock cache entries
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)
	createMockCacheEntry(t, cacheDir, "gazelle", "0.38.0", 2048)

	// Verify entries exist
	assert.DirExists(t, filepath.Join(cacheDir, "modules", "rules_go"))
	assert.DirExists(t, filepath.Join(cacheDir, "modules", "gazelle"))

	clearFormat = "text"
	clearForce = false
	cmd := resetClearCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force"})

	err := cmd.Execute()
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "2 modules")
	assert.Contains(t, output, "cleared")

	// Verify cache was cleared
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "rules_go"))
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "gazelle"))
}

func TestClearCmd_JSONOutput(t *testing.T) {
	cacheDir := t.TempDir()

	// Create some mock cache entries
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)

	clearFormat = "text"
	clearForce = false
	cmd := resetClearCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force", "--format=json"})

	err := cmd.Execute()
	require.NoError(t, err)

	// Parse JSON output
	var result clearResult
	err = json.Unmarshal(stdout.Bytes(), &result)
	require.NoError(t, err)

	assert.Equal(t, 1, result.ModulesCleared)
	assert.Greater(t, result.BytesCleared, int64(0))
}

func TestClearCmd_NonExistentCache(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "nonexistent")

	clearFormat = "text"
	clearForce = false
	cmd := resetClearCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force"})

	err := cmd.Execute()
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "cleared")
}

func TestClearCmd_NoForce(t *testing.T) {
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)

	clearFormat = "text"
	clearForce = false
	cmd := resetClearCmd()

	var stdout bytes.Buffer
	var stdin bytes.Buffer
	stdin.WriteString("n\n") // Simulate "no" input

	cmd.SetOut(&stdout)
	cmd.SetIn(&stdin)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir})

	err := cmd.Execute()
	// Without force and with "n" input, should abort
	assert.NoError(t, err) // Command completes without error, just doesn't clear

	// Verify cache was NOT cleared
	assert.DirExists(t, filepath.Join(cacheDir, "modules", "rules_go"))
}

func TestClearCmd_SpecificModule(t *testing.T) {
	cacheDir := t.TempDir()

	// Create some mock cache entries
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)
	createMockCacheEntry(t, cacheDir, "gazelle", "0.38.0", 2048)

	clearFormat = "text"
	clearForce = false
	cmd := resetClearCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force", "rules_go"})

	err := cmd.Execute()
	require.NoError(t, err)

	// Verify only rules_go was cleared
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "rules_go"))
	assert.DirExists(t, filepath.Join(cacheDir, "modules", "gazelle"))
}

func TestClearCmd_ModuleNotInTheCacheIsAnErrorAndClearsNothing(t *testing.T) {
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)
	modulesDir := filepath.Join(cacheDir, "modules")
	const tail = "\nnote: nothing was cleared\nhelp: name modules that are cached, or run bz cache clear with no names to clear them all"

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"one absent name", []string{"nosuch"}, `cannot clear "nosuch": not in the cache at ` + modulesDir + tail},
		{"present and absent: nothing is cleared", []string{"rules_go", "nosuch", "other", "nosuch"}, `cannot clear "nosuch", "other": not in the cache at ` + modulesDir + tail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearFormat, clearForce = "text", false
			cmd := resetClearCmd()
			var stdout bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetArgs(append([]string{"--cache-dir=" + cacheDir, "--force"}, tt.args...))

			err := cmd.Execute()

			require.EqualError(t, err, tt.want)
			assert.Empty(t, stdout.String(), "no \"Cleared\" or \"Cache cleared.\" line")
			assert.DirExists(t, filepath.Join(modulesDir, "rules_go"))
		})
	}
}

func TestClearCmd_NamedModuleWithNoCacheAtAll(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "nonexistent")
	clearFormat, clearForce = "text", false
	cmd := resetClearCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force", "rules_go"})

	err := cmd.Execute()

	require.EqualError(t, err, `cannot clear "rules_go": not in the cache at `+filepath.Join(cacheDir, "modules")+
		"\nnote: nothing was cleared\nhelp: name modules that are cached, or run bz cache clear with no names to clear them all")
	assert.Empty(t, stdout.String())
}

func TestClearCmd_NamedCachedModuleIsStillCleared(t *testing.T) {
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)
	createMockCacheEntry(t, cacheDir, "gazelle", "0.38.0", 2048)
	clearFormat, clearForce = "text", false
	cmd := resetClearCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force", "rules_go"})

	require.NoError(t, cmd.Execute())

	assert.Contains(t, stdout.String(), "Cleared 1 module")
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "rules_go"))
	assert.DirExists(t, filepath.Join(cacheDir, "modules", "gazelle"))
}

func TestClearCmd_ANameGivenTwiceIsClearedAndCountedOnce(t *testing.T) {
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)
	clearFormat, clearForce = "text", false
	cmd := resetClearCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force", "rules_go", "rules_go"})

	require.NoError(t, cmd.Execute())

	assert.Contains(t, stdout.String(), "Cleared 1 module (")
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "rules_go"))
}

// failRemoval makes removing the named modules fail.
func failRemoval(t *testing.T, names ...string) {
	t.Helper()
	old := removeModule
	t.Cleanup(func() { removeModule = old })
	removeModule = func(root *os.Root, name string) error {
		for _, n := range names {
			if n == name {
				return errors.New("permission denied")
			}
		}
		return root.RemoveAll(name)
	}
}

func TestClearCmd_AFailedRemovalIsAnErrorAndIsNotCounted(t *testing.T) {
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "gazelle", "0.38.0", 2048)
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)
	failRemoval(t, "gazelle")
	clearFormat, clearForce = "text", false
	cmd := resetClearCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force"})

	err := cmd.Execute()

	require.EqualError(t, err, "failed to clear 1 of 2 modules\n  - \"gazelle\": permission denied\nnote: cleared 1 module (1.0 KB); the rest are still in the cache")
	assert.Empty(t, stdout.String(), "the failure is reported once, in the error")
	assert.DirExists(t, filepath.Join(cacheDir, "modules", "gazelle"))
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "rules_go"))
}

func TestClearCmd_EveryRemovalFailing(t *testing.T) {
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)
	failRemoval(t, "rules_go")
	clearFormat, clearForce = "text", false
	cmd := resetClearCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force", "rules_go"})

	require.EqualError(t, cmd.Execute(), "failed to clear 1 of 1 module\n  - \"rules_go\": permission denied\nnote: nothing was cleared")
}

func TestClearCmd_AFailedRemovalInJSONModeIsReportedAndFails(t *testing.T) {
	cacheDir := t.TempDir()
	createMockCacheEntry(t, cacheDir, "gazelle", "0.38.0", 2048)
	createMockCacheEntry(t, cacheDir, "rules_go", "0.50.1", 1024)
	failRemoval(t, "gazelle")
	clearFormat, clearForce = "text", false
	cmd := resetClearCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--cache-dir=" + cacheDir, "--force", "--format=json"})

	err := cmd.Execute()

	require.Error(t, err, "exit status is non-zero")
	var result clearResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	assert.Equal(t, 1, result.ModulesCleared)
	assert.Equal(t, []string{"rules_go"}, result.Modules)
	assert.Equal(t, []clearFailure{{Name: "gazelle", Error: "permission denied"}}, result.Failed)
	assert.Less(t, result.BytesCleared, int64(2048+1024), "the failed module's bytes are not counted")
}

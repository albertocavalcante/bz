package cmd

import (
	"bytes"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
)

// resetOfflineFlag puts --offline back to unset: pflag cannot "unset" a
// flag, so the OptionalBool is reset through its own value.
func resetOfflineFlag() {
	cli.Global.Offline = nil
	rootCmd.PersistentFlags().Lookup("offline").Changed = false
}

func resetFlags() {
	// Reset the global CLI options
	cli.Global = cli.Options{}
	// Reset the flags to their default values
	rootCmd.PersistentFlags().Set("no-color", "false")
	resetOfflineFlag()
	rootCmd.PersistentFlags().Set("registry", "")
}

func TestRootCmd_NoColorFlag(t *testing.T) {
	resetFlags()

	// Ensure NO_COLOR env is not set for this test
	oldVal, hadVal := os.LookupEnv("NO_COLOR")
	os.Unsetenv("NO_COLOR")
	defer func() {
		if hadVal {
			os.Setenv("NO_COLOR", oldVal)
		}
	}()

	err := rootCmd.PersistentFlags().Parse([]string{"--no-color"})
	assert.NoError(t, err)
	assert.True(t, cli.Global.NoColor, "NoColor flag should be set")
	assert.False(t, cli.IsColorEnabled(), "Color should be disabled")
}

func TestRootCmd_BothFlags(t *testing.T) {
	resetFlags()

	err := rootCmd.PersistentFlags().Parse([]string{"--offline", "--no-color"})
	assert.NoError(t, err)
	require.NotNil(t, cli.Global.Offline)
	assert.True(t, *cli.Global.Offline, "Offline flag should be set")
	assert.True(t, cli.Global.NoColor, "NoColor flag should be set")
}

func TestRootCmd_FlagsHaveCorrectDefaults(t *testing.T) {
	resetFlags()

	// Verify the default values
	assert.False(t, cli.Global.NoColor, "NoColor should be false by default")
}

func TestIsColorEnabled_NoColorEnvVar(t *testing.T) {
	// Reset global state
	cli.Global = cli.Options{}

	// Set NO_COLOR env var
	oldVal, hadVal := os.LookupEnv("NO_COLOR")
	os.Setenv("NO_COLOR", "1")
	defer func() {
		if hadVal {
			os.Setenv("NO_COLOR", oldVal)
		} else {
			os.Unsetenv("NO_COLOR")
		}
	}()

	assert.False(t, cli.IsColorEnabled(), "Color should be disabled when NO_COLOR env var is set")
}

func TestIsColorEnabled_Default(t *testing.T) {
	// Reset global state
	cli.Global = cli.Options{}

	// Ensure NO_COLOR is not set
	oldVal, hadVal := os.LookupEnv("NO_COLOR")
	os.Unsetenv("NO_COLOR")
	defer func() {
		if hadVal {
			os.Setenv("NO_COLOR", oldVal)
		}
	}()

	assert.True(t, cli.IsColorEnabled(), "Color should be enabled by default")
}

func TestRootCmd_HelpShowsAllCommands(t *testing.T) {
	// This test verifies that all expected commands appear in the help output.
	// The bz CLI should show: init, mod, registry, version commands.

	// Capture help output
	buf := new(bytes.Buffer)
	rootCmd.SetOut(buf)
	rootCmd.SetArgs([]string{"--help"})

	err := rootCmd.Execute()
	assert.NoError(t, err)

	helpOutput := buf.String()

	// All these commands should appear in the help output
	expectedCommands := []string{
		"init",     // Initialize a new Bazel module project
		"mod",      // Manage Bazel module dependencies
		"registry", // Registry operations
		"tui",      // Launch interactive terminal UI
		"version",  // Print version information
	}

	for _, cmd := range expectedCommands {
		assert.Contains(t, helpOutput, cmd,
			"Help output should contain the '%s' command", cmd)
	}
}

func TestRootCmd_UnknownCommandExitCode(t *testing.T) {
	resetFlags()

	// Create a fresh command for testing to avoid side effects
	buf := new(bytes.Buffer)
	errBuf := new(bytes.Buffer)
	rootCmd.SetOut(buf)
	rootCmd.SetErr(errBuf)
	rootCmd.SetArgs([]string{"unknowncommand"})

	err := rootCmd.Execute()

	// Unknown command should return an error
	assert.Error(t, err, "Unknown command should return an error")
}

func TestRootCmd_TypoSuggestions(t *testing.T) {
	resetFlags()

	buf := new(bytes.Buffer)
	errBuf := new(bytes.Buffer)
	rootCmd.SetOut(buf)
	rootCmd.SetErr(errBuf)
	rootCmd.SetArgs([]string{"versoin"}) // typo of "version"

	err := rootCmd.Execute()

	// Should return an error
	assert.Error(t, err)

	// Cobra errors are printed by run(), so the suggestion lives in the error.
	assert.Contains(t, err.Error()+errBuf.String(), "version", "Should suggest 'version' for typo 'versoin'")
}

func TestRootCmd_OfflineFlag(t *testing.T) {
	resetFlags()

	err := rootCmd.PersistentFlags().Parse([]string{"--offline"})
	assert.NoError(t, err)
	require.NotNil(t, cli.Global.Offline)
	assert.True(t, *cli.Global.Offline, "Offline flag should be set")
}

func TestRootCmd_OfflineFlagIsTriState(t *testing.T) {
	for _, tt := range []struct {
		arg  string
		want *bool
	}{
		{"", nil},
		{"--offline", new(true)},
		{"--offline=true", new(true)},
		{"--offline=false", new(false)},
	} {
		t.Run(tt.arg, func(t *testing.T) {
			resetFlags()
			if tt.arg != "" {
				require.NoError(t, rootCmd.PersistentFlags().Parse([]string{tt.arg}))
			}
			assert.Equal(t, tt.want, cli.Global.Offline)
		})
	}
}

func TestRootCmd_RegistryFlag(t *testing.T) {
	resetFlags()

	err := rootCmd.PersistentFlags().Parse([]string{"--registry", "https://custom.registry.io"})
	assert.NoError(t, err)
	assert.Equal(t, "https://custom.registry.io", cli.Global.Registry, "Registry flag should be set")
}

func TestRootCmd_NewFlagsHaveCorrectDefaults(t *testing.T) {
	resetFlags()

	// Verify the default values for new flags
	assert.Nil(t, cli.Global.Offline, "Offline should be unset by default")
	assert.Empty(t, cli.Global.Registry, "Registry should be empty by default")
}

func TestRootCmd_HelpShowsOfflineFlags(t *testing.T) {
	resetFlags()

	buf := new(bytes.Buffer)
	rootCmd.SetOut(buf)
	rootCmd.SetArgs([]string{"--help"})

	err := rootCmd.Execute()
	assert.NoError(t, err)

	helpOutput := buf.String()

	// All new flags should appear in the help output
	assert.Contains(t, helpOutput, "--offline", "Help should mention --offline flag")
	assert.NotContains(t, helpOutput, "prefer-offline", "the removed flag stays out of help")
	assert.Contains(t, helpOutput, "--registry", "Help should mention --registry flag")
	assert.Contains(t, helpOutput, "Air-gapped use", "Help should mention air-gapped usage")
}

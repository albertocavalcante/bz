package cmd

import (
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
	rootCmd.PersistentFlags().Set("color", "auto")
	resetOfflineFlag()
	rootCmd.PersistentFlags().Set("registry", "")
}

func TestRootCmd_ColorFlag(t *testing.T) {
	resetFlags()

	err := rootCmd.PersistentFlags().Parse([]string{"--color=never"})
	assert.NoError(t, err)
	assert.Equal(t, "never", cli.Global.Color)
}

func TestRootCmd_BothFlags(t *testing.T) {
	resetFlags()

	err := rootCmd.PersistentFlags().Parse([]string{"--offline", "--color=always"})
	assert.NoError(t, err)
	require.NotNil(t, cli.Global.Offline)
	assert.True(t, *cli.Global.Offline, "Offline flag should be set")
	assert.Equal(t, "always", cli.Global.Color)
}

func TestRootCmd_FlagsHaveCorrectDefaults(t *testing.T) {
	resetFlags()

	// Verify the default values
	assert.Equal(t, "auto", cli.Global.Color, "color should be auto by default")
}

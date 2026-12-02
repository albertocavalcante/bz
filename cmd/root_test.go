package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/albertocavalcante/bz/internal/cli"
)

func resetFlags() {
	// Reset the global CLI options
	cli.Global = cli.Options{}
	// Reset the flags to their default values
	rootCmd.PersistentFlags().Set("color", "auto")
	rootCmd.PersistentFlags().Set("offline", "false")
	rootCmd.PersistentFlags().Set("prefer-offline", "false")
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
	assert.True(t, cli.Global.Offline, "Offline flag should be set")
	assert.Equal(t, "always", cli.Global.Color)
}

func TestRootCmd_FlagsHaveCorrectDefaults(t *testing.T) {
	resetFlags()

	// Verify the default values
	assert.Equal(t, "auto", cli.Global.Color, "color should be auto by default")
}
